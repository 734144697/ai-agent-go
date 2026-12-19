package service

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"path"
	"path/filepath"
	"strings"

	"ai-agent-go/server/internal/config"
	"ai-agent-go/server/internal/model"
	"ai-agent-go/server/internal/repository"
	"ai-agent-go/server/internal/sandbox"
	"ai-agent-go/server/internal/softdoc"
)

/*
 * softdoc.go：软著材料工具的服务面（copyright_docs 内置工具后端）。
 *
 * 沙箱文件 → softdoc 扫描/画像/三件套 → docx 上传 /workspace/outputs/。
 * agent 包只依赖窄接口（见 agent/softtool.go）。
 */

// 软著常量
const (
	softMaxSourceBytes = 150 << 20 // 压缩包/目录下载总上限
	softMaxDirFiles    = 6000      // 目录模式单文件数上限
	softMaxVLMBytes    = 3 << 20   // 截图 VLM 单图上限
	softMaxShots       = 16        // 截图数量上限
	softOutputs        = "/workspace/outputs"
)

const softShotVlmPrompt = "这是某软件的一张界面截图。请用一句话（30字以内）说明它是哪个功能的什么界面（如：用户管理列表页/数据统计大屏/系统登录页）。"

// SoftDocService 软著材料服务
type SoftDocService struct {
	Providers repository.ModelProviderRepository
	Models    *ModelProviderService
	Cfg       config.Config
}

// SoftDocGenReq write_copyright_docs 入参
type SoftDocGenReq struct {
	OrgID          model.ID
	SourcePath     string // 源代码 zip/tar.gz 或目录（沙箱内路径）
	SoftwareName   string // 软件全称（空=用 LLM 候选）
	ShortName      string
	Version        string
	Holder         string   // 著作权人
	CompletionDate string   // 开发完成日期
	PublishDate    string   // 首次发表日期（空=未发表）
	DevMode        string   // 开发方式
	DocType        string   // 手册类型（用户手册/操作手册）
	Screenshots    []string // 界面截图沙箱路径
	Ins            sandbox.Instance
	Progress       func(string)
}

// chatLlm 嵌套 LLM（org 默认 chat → .env 兜底）
func (s *SoftDocService) chatLlm(ctx context.Context, orgID model.ID) (softdoc.Llm, error) {
	return nestedChatClient(ctx, orgID, s.Providers, s.Models, s.Cfg)
}

// CopyrightPlan 计划预览：只做代码扫描（无 LLM 调用）
func (s *SoftDocService) CopyrightPlan(ctx context.Context, ins sandbox.Instance, sourcePath string, screenshots []string) (*softdoc.CopyrightPlan, error) {
	if ins == nil {
		return nil, fmt.Errorf("沙箱未就绪")
	}
	files, err := s.loadSourceFiles(ctx, ins, sourcePath)
	if err != nil {
		return nil, err
	}
	scan := softdoc.ScanFiles(softScanRoot(sourcePath), files)
	if scan.TotalLines == 0 {
		return nil, fmt.Errorf("未在 %s 中发现源代码（支持 zip/tar.gz 压缩包或代码目录）", sourcePath)
	}
	plan := &softdoc.CopyrightPlan{
		Languages:  scan.Languages,
		TotalLines: scan.TotalLines,
		FileCount:  len(scan.Files),
		Shots:      countShots(ctx, ins, screenshots),
	}
	// 名称候选：README/manifest 里启发（无 LLM，快速提示）
	for _, m := range scan.Manifests {
		if name := guessNameFromManifest(m); name != "" && len(plan.NameCandidates) < 3 {
			plan.NameCandidates = append(plan.NameCandidates, name)
		}
	}
	plan.Missing = []string{"软件全称（建议以“软件/系统/平台”结尾）", "著作权人全称", "开发完成日期"}
	return plan, nil
}

// GenerateCopyright 生成三件套（申请表/源程序/用户手册）
func (s *SoftDocService) GenerateCopyright(ctx context.Context, req SoftDocGenReq) (*softdoc.CopyrightResult, error) {
	if req.Ins == nil {
		return nil, fmt.Errorf("沙箱未就绪")
	}
	report := bidProgress(req.Progress)

	files, err := s.loadSourceFiles(ctx, req.Ins, req.SourcePath)
	if err != nil {
		return nil, err
	}
	scan := softdoc.ScanFiles(softScanRoot(req.SourcePath), files)
	if scan.TotalLines == 0 {
		return nil, fmt.Errorf("未发现源代码")
	}
	report("代码扫描完成：%d 个文件、%d 行，分析软件画像…", len(scan.Files), scan.TotalLines)

	llm, err := s.chatLlm(ctx, req.OrgID)
	if err != nil {
		return nil, err
	}
	profile, err := softdoc.AnalyzeSoftware(ctx, llm, scan, req.SoftwareName)
	if err != nil {
		return nil, err
	}

	// 申请表信息组装（用户给的优先，LLM 推断兜底，都缺则红字占位）
	name := strings.TrimSpace(req.SoftwareName)
	if name == "" {
		name = profile.NameCandidates[0]
	}
	if name == "" {
		name = "【待补充：软件全称】"
	}
	version := strings.TrimSpace(req.Version)
	if version == "" {
		version = softdoc.DefaultVersion
	}
	info := &softdoc.CopyrightInfo{
		SoftwareName:   name,
		ShortName:      firstNonEmpty(req.ShortName, profile.ShortName),
		Version:        version,
		Holder:         strings.TrimSpace(req.Holder),
		CompletionDate: strings.TrimSpace(req.CompletionDate),
		PublishDate:    strings.TrimSpace(req.PublishDate),
		DevMode:        firstNonEmpty(req.DevMode, "独立开发"),
		HardwareEnv:    profile.HardwareEnv,
		SoftwareEnv:    profile.SoftwareEnv,
		Language:       profile.Language,
		SourceLines:    scan.TotalLines,
		Category:       profile.Category,
		Functions:      profile.TechFeatures,
	}

	// ① 登记申请表
	report("生成登记申请表…")
	formDocx := softdoc.BuildForm(info)
	base := SanitizeDocName(name)
	formPath := fmt.Sprintf("%s/%s-软件著作权登记申请表.docx", softOutputs, base)

	// ② 源程序文档
	report("生成源程序文档（每页50行、页眉含软件名与版本号）…")
	srcDocx, pages, lines := softdoc.BuildSourceDoc(files, scan, name, version)
	if len(srcDocx) == 0 {
		return nil, fmt.Errorf("源程序文档生成失败")
	}
	srcPath := fmt.Sprintf("%s/%s-源程序.docx", softOutputs, base)

	// ③ 用户手册（截图 → VLM 描述 → LLM 撰写 → 渲染）
	report("生成用户手册…")
	shots, err := s.collectShots(ctx, req.OrgID, req.Ins, req.Screenshots)
	if err == nil && len(shots) == 0 {
		report("（未提供界面截图，手册中将标注待补截图位置）")
	}
	manualMd, err := softdoc.GenerateManualMarkdown(ctx, llm, profile, info, shots)
	if err != nil {
		return nil, err
	}
	resolver := s.shotResolver(ctx, req.Ins, shots)
	docType := strings.TrimSpace(req.DocType)
	if docType == "" {
		docType = "用户手册"
	}
	manualDocx := softdoc.BuildManualDoc(manualMd, resolver, name+"　"+version, docType)
	manualPath := fmt.Sprintf("%s/%s-%s.docx", softOutputs, base, docType)

	// 上传三件套
	if err := req.Ins.MkdirAll(ctx, softOutputs); err != nil {
		return nil, fmt.Errorf("创建输出目录失败: %w", err)
	}
	for _, up := range []struct {
		path string
		data []byte
	}{{formPath, formDocx}, {srcPath, srcDocx}, {manualPath, manualDocx}} {
		if err := req.Ins.Upload(ctx, up.path, bytes.NewReader(up.data)); err != nil {
			return nil, fmt.Errorf("写入 %s 失败: %w", up.path, err)
		}
	}

	return &softdoc.CopyrightResult{
		FormPath:            formPath,
		SourcePath:          srcPath,
		ManualPath:          manualPath,
		Info:                info,
		SourcePages:         pages,
		SourceLinesIncluded: lines,
		Placeholders:        softdoc.ScanPlaceholders(manualMd),
	}, nil
}

// ---------- 内部 ----------

// loadSourceFiles 取源代码文件集：压缩包 → 解压；目录 → 过滤下载
func (s *SoftDocService) loadSourceFiles(ctx context.Context, ins sandbox.Instance, sourcePath string) ([]softdoc.ScannedFile, error) {
	sourcePath = strings.TrimSpace(sourcePath)
	if sourcePath == "" {
		return nil, fmt.Errorf("未指定源代码路径（请让用户上传源码 zip 压缩包，或给出沙箱内代码目录）")
	}
	stat, err := ins.Stat(ctx, sourcePath)
	if err != nil {
		return nil, fmt.Errorf("路径不存在: %s", sourcePath)
	}
	if !stat.IsDir {
		// 压缩包：下载 → Go 侧解压（ZipSlip 清洗在 softdoc 内）
		if sourcePath == "" {
			return nil, fmt.Errorf("路径为空")
		}
		name, data, err := s.download(ctx, ins, sourcePath)
		if err != nil {
			return nil, fmt.Errorf("读取 %s 失败: %w", sourcePath, err)
		}
		if len(data) > softMaxSourceBytes {
			return nil, fmt.Errorf("压缩包超过 %dMB 上限", softMaxSourceBytes>>20)
		}
		files, err := softdoc.ExtractArchive(name, data)
		if err != nil {
			return nil, err
		}
		if len(files) == 0 {
			return nil, fmt.Errorf("压缩包内没有可用文件")
		}
		return files, nil
	}

	// 目录：过滤扩展名 + 黑名单后逐个下载
	infos, err := ins.ListDirRecursive(ctx, sourcePath)
	if err != nil {
		return nil, fmt.Errorf("列目录失败: %w", err)
	}
	var out []softdoc.ScannedFile
	var total int64
	for _, fi := range infos {
		if fi.IsDir || fi.Size > 2<<20 {
			continue
		}
		if !softdoc.ShouldDownload(strings.TrimPrefix(fi.Path, sourcePath)) {
			continue
		}
		if len(out) >= softMaxDirFiles || total > softMaxSourceBytes {
			break
		}
		_, data, err := s.download(ctx, ins, fi.Path)
		if err != nil {
			continue
		}
		total += int64(len(data))
		out = append(out, softdoc.ScannedFile{
			Path: strings.TrimPrefix(strings.TrimPrefix(fi.Path, sourcePath), "/"),
			Data: data,
		})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("目录中没有可识别的源代码文件")
	}
	return out, nil
}

// collectShots 截图收集：下载 + VLM 描述
func (s *SoftDocService) collectShots(ctx context.Context, orgID model.ID, ins sandbox.Instance, paths []string) ([]softdoc.ShotAsset, error) {
	var shots []softdoc.ShotAsset
	var inputs []ImageDescInput
	for _, p := range paths {
		p = strings.TrimSpace(p)
		if p == "" || len(shots) >= softMaxShots {
			continue
		}
		if _, err := ins.Stat(ctx, p); err != nil {
			continue
		}
		name, data, err := s.download(ctx, ins, p)
		if err != nil || len(data) == 0 {
			continue
		}
		shots = append(shots, softdoc.ShotAsset{
			ID:   fmt.Sprintf("shot%d", len(shots)+1),
			Path: p,
			Name: name,
		})
		inputs = append(inputs, ImageDescInput{Data: data, Ext: filepath.Ext(name), Mime: mimeOfExtService(filepath.Ext(name))})
	}
	if len(shots) == 0 {
		return nil, nil
	}
	descs := vlmDescribeImages(ctx, orgID, s.Providers, s.Models, inputs, softShotVlmPrompt, softMaxVLMBytes, 3)
	for i := range shots {
		shots[i].Desc = descs[i]
	}
	return shots, nil
}

// shotResolver 手册渲染时按 ID 取回截图字节
func (s *SoftDocService) shotResolver(ctx context.Context, ins sandbox.Instance, shots []softdoc.ShotAsset) func(id string) ([]byte, string, bool) {
	byID := map[string]softdoc.ShotAsset{}
	for _, sh := range shots {
		byID[sh.ID] = sh
	}
	return func(id string) ([]byte, string, bool) {
		sh, ok := byID[strings.TrimSpace(id)]
		if !ok {
			return nil, "", false
		}
		_, data, err := s.download(ctx, ins, sh.Path)
		if err != nil || len(data) == 0 {
			return nil, "", false
		}
		return data, strings.TrimPrefix(filepath.Ext(sh.Path), "."), true
	}
}

// download 沙箱文件 → 内存
func (s *SoftDocService) download(ctx context.Context, ins sandbox.Instance, p string) (string, []byte, error) {
	rc, err := ins.Download(ctx, p)
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = rc.Close() }()
	data, err := io.ReadAll(io.LimitReader(rc, softMaxSourceBytes))
	if err != nil {
		return "", nil, fmt.Errorf("读取内容失败: %w", err)
	}
	return filepath.Base(p), data, nil
}

// softScanRoot 扫描根标签
func softScanRoot(p string) string {
	base := path.Base(strings.TrimSuffix(strings.TrimRight(p, "/"), path.Ext(p)))
	if base == "" || base == "." || base == "/" {
		return "src"
	}
	return base
}

// countShots 有效截图数（尽力而为，失败按 0）
func countShots(ctx context.Context, ins sandbox.Instance, paths []string) int {
	n := 0
	for _, p := range paths {
		if strings.TrimSpace(p) == "" {
			continue
		}
		if _, err := ins.Stat(ctx, strings.TrimSpace(p)); err == nil {
			n++
		}
	}
	return n
}

// guessNameFromManifest 从 README/manifest 启发软件名（plan 阶段无 LLM 的快速提示）
func guessNameFromManifest(m softdoc.Manifest) string {
	if !strings.HasPrefix(strings.ToLower(path.Base(m.Path)), "readme") {
		return ""
	}
	for _, line := range strings.Split(m.Content, "\n") {
		line = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "#"))
		if line == "" {
			continue
		}
		r := []rune(line)
		if len(r) > 30 {
			return ""
		}
		return line
	}
	return ""
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
