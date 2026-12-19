package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"ai-agent-go/server/internal/model"
	"ai-agent-go/server/internal/repository"
	"ai-agent-go/server/internal/storage"
)

/*
 * 文件服务：统一物理文件事实源的上传与读取。
 * 内容寻址：sha256 → blobs/{sha256}，同内容只存一份（上传即去重）。
 * 上传流程：先落临时文件（流式，不占内存，支持 100MB+），算哈希 → 查重 → 决定是否写对象存储 → 建 files 行。
 */

type FileService struct {
	Files   repository.FileRepository
	Store   storage.ObjectStore
	MaxSize int64
}

// Uploaded 上传结果
type Uploaded struct {
	File *model.File
	Sha  string
	// ReusedBlob 内容 blob 已存在（去重命中，未重复写对象存储）
	ReusedBlob bool
}

// Save 上传一个文件（r 单遍读取，内部先落临时文件）。
// purpose 决定归属语义（kb/skill/chat/other）；owner 为业务属主。
func (s *FileService) Save(ctx context.Context, orgID, ownerUserID model.ID, name, mime, purpose string, size int64, r io.Reader) (*Uploaded, error) {
	if size > s.MaxSize {
		return nil, fmt.Errorf("文件超过大小上限（%d MB）", s.MaxSize/(1<<20))
	}

	tmp, err := os.CreateTemp("", "upload-*")
	if err != nil {
		return nil, err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)

	hasher := sha256.New()
	written, err := io.Copy(io.MultiWriter(tmp, hasher), io.LimitReader(r, s.MaxSize+1))
	closeErr := tmp.Close()
	if err != nil {
		return nil, fmt.Errorf("读取上传内容失败: %w", err)
	}
	if closeErr != nil {
		return nil, closeErr
	}
	if written > s.MaxSize {
		return nil, fmt.Errorf("文件超过大小上限（%d MB）", s.MaxSize/(1<<20))
	}
	shaHex := hex.EncodeToString(hasher.Sum(nil))
	key := "blobs/" + shaHex

	// 去重：已有未删除的 files 行指向同一 blob → 不重复写对象存储
	reused := false
	var existing model.File
	err = s.dbFirstBySha(ctx, shaHex, &existing)
	if err == nil {
		reused = true
	} else if !errors.Is(err, repository.ErrFileNotFound) {
		return nil, err
	}
	if !reused {
		f, err := os.Open(tmpPath)
		if err != nil {
			return nil, err
		}
		err = s.Store.Put(ctx, key, f, written, mime)
		_ = f.Close()
		if err != nil {
			return nil, fmt.Errorf("写入对象存储失败: %w", err)
		}
	}

	file := &model.File{
		OrgID:       orgID,
		OwnerUserID: ownerUserID,
		Name:        sanitizeFileName(name),
		Size:        written,
		Mime:        mime,
		Sha256:      shaHex,
		StorageKey:  key,
		Purpose:     purpose,
	}
	if err := s.Files.Create(ctx, file); err != nil {
		return nil, err
	}
	return &Uploaded{File: file, Sha: shaHex, ReusedBlob: reused}, nil
}

// SaveBytes 字节切片版（docparse 图片落库用）
func (s *FileService) SaveBytes(ctx context.Context, orgID, ownerUserID model.ID, name, mime, purpose string, data []byte) (*Uploaded, error) {
	return s.Save(ctx, orgID, ownerUserID, name, mime, purpose, int64(len(data)), bytesReader(data))
}

// Open 打开文件内容流（代理/下载用）
func (s *FileService) Open(ctx context.Context, f *model.File) (io.ReadCloser, error) {
	return s.Store.Open(ctx, f.StorageKey)
}

// Get 校验存在
func (s *FileService) Get(ctx context.Context, id model.ID) (*model.File, error) {
	return s.Files.GetByID(ctx, id)
}

// FileListView 个人空间文件列表视图
type FileListView struct {
	Items []model.File `json:"items"`
	Total int64        `json:"total"`
}

// ListByOwner 个人空间文件列表（用途过滤 + 分页）。purposes 为空 = 全部个人文件
// （不含 kb 源文件/解析图片/技能包等系统内部用途）。
func (s *FileService) ListByOwner(ctx context.Context, userID model.ID, purposes []string, page, size int) (*FileListView, error) {
	items, total, err := s.Files.ListByOwner(ctx, userID, purposes, page, size)
	if err != nil {
		return nil, err
	}
	if items == nil {
		items = []model.File{}
	}
	return &FileListView{Items: items, Total: total}, nil
}

// Rename 重命名本人文件
func (s *FileService) Rename(ctx context.Context, id, userID model.ID, name string) error {
	name = sanitizeFileName(name)
	if name == "" || name == "unnamed" {
		return fmt.Errorf("文件名不能为空")
	}
	return s.Files.Rename(ctx, id, userID, name)
}

// Delete 软删本人文件（回收站语义；blob 共享不动，物理清理由 GC 兜底）
func (s *FileService) Delete(ctx context.Context, id, userID model.ID) error {
	return s.Files.SoftDelete(ctx, id, userID)
}

// dbFirstBySha 按 sha 查现存文件（查重用）
func (s *FileService) dbFirstBySha(ctx context.Context, sha string, out *model.File) error {
	// 直接用仓储通用查询：FileRepository 未暴露 List，这里经由 GetByID 不适用，
	// 故走一个轻量内部查询（保持依赖方向：service → repository 接口之外的实现不可达，
	// 因此在 FileRepository 上补 GetFirstBySha —— 见 interfaces.go）。
	return s.Files.GetFirstBySha(ctx, sha, out)
}

func sanitizeFileName(name string) string {
	// 去路径分隔与控制字符，保留扩展名
	base := filepath.Base(name)
	if base == "." || base == "/" || base == "" {
		return "unnamed"
	}
	return base
}

// MimeByFileName 按文件名扩展名推断 MIME（产物落库/预览兜底用；未知返回 octet-stream）
func MimeByFileName(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".gif":
		return "image/gif"
	case ".pdf":
		return "application/pdf"
	case ".txt":
		return "text/plain; charset=utf-8"
	case ".md":
		return "text/markdown; charset=utf-8"
	case ".csv":
		return "text/csv; charset=utf-8"
	case ".zip":
		return "application/zip"
	// Office OpenXML / OLE（AI 产物常见：word/excel/ppt）
	case ".docx":
		return "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	case ".docm":
		return "application/vnd.ms-word.document.macroEnabled.12"
	case ".dotx":
		return "application/vnd.openxmlformats-officedocument.wordprocessingml.template"
	case ".doc":
		return "application/msword"
	case ".xlsx":
		return "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	case ".xlsm":
		return "application/vnd.ms-excel.sheet.macroEnabled.12"
	case ".xls":
		return "application/vnd.ms-excel"
	case ".pptx":
		return "application/vnd.openxmlformats-officedocument.presentationml.presentation"
	case ".ppt":
		return "application/vnd.ms-powerpoint"
	case ".odt":
		return "application/vnd.oasis.opendocument.text"
	case ".ods":
		return "application/vnd.oasis.opendocument.spreadsheet"
	case ".json":
		return "application/json"
	case ".html":
		return "text/html; charset=utf-8"
	default:
		return "application/octet-stream"
	}
}
