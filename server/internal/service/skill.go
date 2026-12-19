package service

import (
	"archive/zip"
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"ai-agent-go/server/internal/errs"
	"ai-agent-go/server/internal/model"
	"ai-agent-go/server/internal/repository"
)

/*
 * 技能服务：zip 上传（SKILL.md 格式）与手写 markdown 两种来源。
 * zip 技能解压到 SkillDir/{skillID}/{entry}/ 真实目录树——后续 agent 沙箱直接挂载该目录使用；
 * zip 源文件本身走对象存储（内容寻址），恢复/分发用。
 */

type SkillService struct {
	Skills   repository.SkillRepository
	Agents   repository.AgentRepository
	Grants   repository.GrantRepository
	Tx       repository.TxRunner
	Files    *FileService
	Access   *AccessService
	Audit    *AuditService
	SkillDir string // 解压根目录（config.SkillDir）
}

const (
	skillMaxZipSize   = 200 << 20 // zip 包压缩上限 200MB
	skillMaxRawSize   = 400 << 20 // 解压后总大小上限（zip bomb 防护）
	skillMaxFileCount = 3000      // 包内文件数上限
)

// skillInfo zip 解析结果
type skillInfo struct {
	Name        string
	Description string
	Content     string // SKILL.md 原文
	EntryDir    string // SKILL.md 所在目录（相对 zip 根；根目录=空串）
	FileCount   int
}

// ParseSkillZip 解析 zip：定位 SKILL.md、解析 frontmatter、安全校验。
// 导出供 handler 做"上传预览"（先解析确认再入库）。
func ParseSkillZip(r io.ReaderAt, size int64) (*skillInfo, error) {
	zr, err := zip.NewReader(r, size)
	if err != nil {
		return nil, errs.BadRequest("不是合法的 zip 包")
	}
	// 1. 定位 SKILL.md（优先根目录，其次最浅层目录）
	var skillFile *zip.File
	entryDir := ""
	bestDepth := -1
	var fileCount int
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		fileCount++
		name := path.Clean(f.Name)
		if strings.HasPrefix(name, "../") || path.IsAbs(name) {
			return nil, errs.BadRequest("zip 包含非法路径: " + f.Name)
		}
		if name == "SKILL.md" || strings.HasSuffix(name, "/SKILL.md") {
			depth := strings.Count(name, "/")
			if bestDepth == -1 || depth < bestDepth {
				bestDepth = depth
				skillFile = f
				entryDir = strings.TrimSuffix(strings.TrimSuffix(name, "SKILL.md"), "/")
			}
		}
	}
	if fileCount == 0 {
		return nil, errs.BadRequest("zip 包是空的")
	}
	if skillFile == nil {
		return nil, errs.BadRequest("zip 包内未找到 SKILL.md（技能包根目录或子目录下须有 SKILL.md）")
	}
	if fileCount > skillMaxFileCount {
		return nil, errs.BadRequest("包内文件数过多（上限 3000）")
	}

	// 2. 读 SKILL.md + 解析 frontmatter
	content, err := readZipFile(skillFile, 4<<20)
	if err != nil {
		return nil, errs.BadRequest("读取 SKILL.md 失败: " + err.Error())
	}
	fm := ParseFrontmatter(string(content))
	info := &skillInfo{
		Name:        fm.Name,
		Description: fm.Description,
		Content:     string(content),
		EntryDir:    entryDir,
		FileCount:   fileCount,
	}
	if strings.TrimSpace(info.Name) == "" {
		info.Name = strings.TrimSuffix(path.Base(skillFile.Name), ".md")
	}
	return info, nil
}

// Frontmatter SKILL.md 头部元信息（--- 包围的 key: value 区块）
type Frontmatter struct {
	Name        string
	Description string
}

// ParseFrontmatter 解析 "---\nkey: value\n---" 区块（手写极简解析，不引 yaml 依赖）
func ParseFrontmatter(content string) Frontmatter {
	var fm Frontmatter
	lines := strings.Split(content, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return fm
	}
	for _, line := range lines[1:] {
		if strings.TrimSpace(line) == "---" {
			break
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		k = strings.TrimSpace(strings.ToLower(k))
		v = strings.Trim(strings.TrimSpace(v), `"'`)
		switch k {
		case "name":
			fm.Name = v
		case "description":
			fm.Description = v
		}
	}
	return fm
}

// Upload 上传技能 zip：解析 → 存 zip → 建记录 → 解压到 SkillDir/{id}/
func (s *SkillService) Upload(ctx context.Context, userID model.ID, zipName string, size int64, r io.Reader) (*model.Skill, error) {
	orgID, _, _, err := s.Access.ViewerInfo(ctx, userID)
	if err != nil {
		return nil, err
	}
	if size > skillMaxZipSize {
		return nil, errs.BadRequest("zip 包超过大小上限（200MB）")
	}

	// 落临时文件后用 ReaderAt 打开（zip.NewReader 需要）
	tmp, err := os.CreateTemp("", "skill-*")
	if err != nil {
		return nil, err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	written, err := io.Copy(tmp, r)
	if err != nil {
		_ = tmp.Close()
		return nil, errs.BadRequest("读取上传内容失败")
	}
	_, _ = tmp.Seek(0, 0)
	info, err := ParseSkillZip(tmp, written)
	_ = tmp.Close()
	if err != nil {
		return nil, err
	}

	// zip 源文件入库（对象存储，内容寻址）
	up, err := s.Files.SaveBytes(ctx, orgID, userID, filepath.Base(zipName), "application/zip", model.FilePurposeSkill, mustReadFile(tmpPath))
	if err != nil {
		return nil, err
	}

	skill := &model.Skill{
		OrgID:       orgID,
		OwnerUserID: userID,
		Name:        truncate(info.Name, 120),
		Description: truncate(info.Description, 500),
		Content:     info.Content,
		FileID:      &up.File.ID,
		EntryDir:    info.EntryDir,
		FileCount:   info.FileCount,
		Status:      "active",
	}
	if err := s.Skills.Create(ctx, skill); err != nil {
		return nil, err
	}

	// 解压到沙箱目录（失败回滚记录）
	if err := s.extractTo(ctx, tmpPath, skill); err != nil {
		_ = s.Skills.Delete(ctx, skill.ID)
		return nil, err
	}
	s.Audit.Record(ctx, orgID, "skill.upload", "skill", skill.ID, skill.Name, map[string]int{"files": info.FileCount})
	return skill, nil
}

// extractTo 解压 zip 到 SkillDir/{skillID}/{entry}/（覆盖式；跳过 zip bomb 与路径穿越）
func (s *SkillService) extractTo(ctx context.Context, zipPath string, skill *model.Skill) error {
	f, err := os.Open(zipPath)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, _ := f.Stat()
	zr, err := zip.NewReader(f, fi.Size())
	if err != nil {
		return err
	}
	destRoot := filepath.Join(s.SkillDir, fmt.Sprintf("%d", skill.ID), skill.EntryDir)
	if err := os.MkdirAll(destRoot, 0o755); err != nil {
		return err
	}
	var total uint64
	for _, zf := range zr.File {
		name := path.Clean(zf.Name)
		if strings.HasPrefix(name, "../") || path.IsAbs(name) || name == "." {
			continue
		}
		// 去掉 entry 前缀（SkillDir/{id}/{entry}/xxx）
		rel := name
		if skill.EntryDir != "" {
			if !strings.HasPrefix(name, skill.EntryDir+"/") {
				continue // entry 目录之外的文件不落盘
			}
			rel = strings.TrimPrefix(name, skill.EntryDir+"/")
		}
		if rel == "SKILL.md" || rel == "" {
			// SKILL.md 一定写入
		}
		target := filepath.Join(destRoot, filepath.FromSlash(rel))
		if !strings.HasPrefix(target, filepath.Join(s.SkillDir, fmt.Sprintf("%d", skill.ID))) {
			continue // 双保险：结果路径必须落在技能目录内
		}
		if zf.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		total += zf.UncompressedSize64
		if total > skillMaxRawSize {
			return errs.BadRequest("解压后总大小超过上限（400MB）")
		}
		src, err := zf.Open()
		if err != nil {
			return err
		}
		dst, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
		if err != nil {
			_ = src.Close()
			return err
		}
		_, cpErr := io.Copy(dst, src)
		_ = src.Close()
		_ = dst.Close()
		if cpErr != nil {
			return cpErr
		}
	}
	return nil
}

// ----- 常规 CRUD -----

type SkillReq struct {
	Name        string `json:"name" binding:"required"`
	Description string `json:"description"`
	Content     string `json:"content"`
	Status      string `json:"status"`
}

func (s *SkillService) List(ctx context.Context, userID model.ID) ([]model.Skill, error) {
	orgID, deptChain, isAdmin, err := s.Access.ViewerInfo(ctx, userID)
	if err != nil {
		return nil, err
	}
	return s.Skills.ListAccessible(ctx, orgID, userID, deptChain, isAdmin)
}

// Get 详情（内容一并返回）
func (s *SkillService) Get(ctx context.Context, userID, id model.ID) (*model.Skill, error) {
	orgID, _, _, err := s.Access.ViewerInfo(ctx, userID)
	if err != nil {
		return nil, err
	}
	sk, err := s.Skills.GetByID(ctx, id, orgID)
	if err != nil {
		return nil, err
	}
	if err := s.Access.RequireRole(ctx, model.ResourceSkill, sk.ID, sk.OrgID, sk.OwnerUserID, userID, RankViewer); err != nil {
		return nil, err
	}
	return sk, nil
}

// Create 手写技能（无 zip）
func (s *SkillService) Create(ctx context.Context, userID model.ID, req SkillReq) (*model.Skill, error) {
	orgID, _, _, err := s.Access.ViewerInfo(ctx, userID)
	if err != nil {
		return nil, err
	}
	sk := &model.Skill{
		OrgID:       orgID,
		OwnerUserID: userID,
		Name:        req.Name,
		Description: req.Description,
		Content:     req.Content,
		Status:      "active",
	}
	if err := s.Skills.Create(ctx, sk); err != nil {
		return nil, err
	}
	s.Audit.Record(ctx, orgID, "skill.create", "skill", sk.ID, sk.Name, nil)
	return sk, nil
}

// Update 更新（zip 技能的 content 同步重写磁盘上的 SKILL.md，保持沙箱目录一致）
func (s *SkillService) Update(ctx context.Context, userID, id model.ID, req SkillReq) (*model.Skill, error) {
	orgID, _, _, err := s.Access.ViewerInfo(ctx, userID)
	if err != nil {
		return nil, err
	}
	sk, err := s.Skills.GetByID(ctx, id, orgID)
	if err != nil {
		return nil, err
	}
	if err := s.Access.RequireRole(ctx, model.ResourceSkill, sk.ID, sk.OrgID, sk.OwnerUserID, userID, RankEditor); err != nil {
		return nil, err
	}
	sk.Name = req.Name
	sk.Description = req.Description
	if strings.TrimSpace(req.Content) != "" {
		sk.Content = req.Content
	}
	if req.Status != "" {
		sk.Status = req.Status
	}
	if err := s.Skills.Update(ctx, sk); err != nil {
		return nil, err
	}
	if sk.FileID != nil { // zip 技能：同步 SKILL.md
		p := filepath.Join(s.SkillDir, fmt.Sprintf("%d", sk.ID), sk.EntryDir, "SKILL.md")
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		_ = os.WriteFile(p, []byte(sk.Content), 0o644)
	}
	s.Audit.Record(ctx, orgID, "skill.update", "skill", sk.ID, sk.Name, nil)
	return sk, nil
}

// Delete 软删 + 清理 agent 挂载与授权行
func (s *SkillService) Delete(ctx context.Context, userID, id model.ID) error {
	orgID, _, _, err := s.Access.ViewerInfo(ctx, userID)
	if err != nil {
		return err
	}
	sk, err := s.Skills.GetByID(ctx, id, orgID)
	if err != nil {
		return err
	}
	if err := s.Access.RequireRole(ctx, model.ResourceSkill, sk.ID, sk.OrgID, sk.OwnerUserID, userID, rankOwner); err != nil {
		return err
	}
	if err := s.Skills.Delete(ctx, sk.ID); err != nil {
		return err
	}
	cleanupCtx := context.WithoutCancel(ctx)
	_ = s.Agents.DeleteSkillBindings(cleanupCtx, sk.ID)
	s.Audit.Record(ctx, orgID, "skill.delete", "skill", sk.ID, sk.Name, nil)
	return nil
}

// ----- 内部 -----

func readZipFile(f *zip.File, limit int64) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(io.LimitReader(rc, limit))
}

func mustReadFile(p string) []byte {
	b, _ := os.ReadFile(p)
	return b
}
