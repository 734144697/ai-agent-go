package storage

import (
	"context"
	"io"
	"log/slog"
	"time"

	"ai-agent-go/server/internal/config"
)

/*
 * 对象存储抽象：业务代码只依赖 ObjectStore 接口，
 * 换 MinIO -> 阿里云 OSS / 腾讯云 COS 时，新增一个实现文件 + New() 里加一个 case。
 *
 * key 约定：全路径相对键，如 "user/1/avatar.png"、"run/abc/artifact.csv"。
 */

// ObjectInfo 对象元信息
type ObjectInfo struct {
	Key         string
	Size        int64
	ContentType string
	UpdatedAt   time.Time
}

type ObjectStore interface {
	// Put 写入对象（覆盖同 key）
	Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) error
	// Open 读取对象内容
	Open(ctx context.Context, key string) (io.ReadCloser, error)
	// Stat 查询对象元信息；对象不存在返回 ErrNotFound
	Stat(ctx context.Context, key string) (*ObjectInfo, error)
	// Delete 删除对象；对象不存在视为成功（幂等）
	Delete(ctx context.Context, key string) error
	// PresignURL 生成临时访问 URL（下载/预览）。不支持预签名的实现返回 ErrNotSupported
	PresignURL(ctx context.Context, key string, ttl time.Duration) (string, error)
}

// 预定义错误，业务侧 errors.Is 判断
var (
	ErrNotFound     = errStr("storage: object not found")
	ErrNotSupported = errStr("storage: operation not supported by this provider")
)

type errStr string

func (e errStr) Error() string { return string(e) }

// New 工厂：按配置选择实现。新增 provider 时在此加 case。
func New(ctx context.Context, cfg config.StorageConfig, log *slog.Logger) (ObjectStore, error) {
	switch cfg.Provider {
	case "local":
		return newLocal(cfg, log)
	case "minio":
		return newMinio(ctx, cfg, log)
	default:
		return nil, errStr("storage: 未知 provider: " + cfg.Provider)
	}
}
