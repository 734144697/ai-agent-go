package storage

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ai-agent-go/server/internal/config"
)

/*
 * local 实现：对象存本地磁盘，开发/单机用，零外部依赖。
 * 目录结构：<LocalDir>/<key>，key 中的 "/" 自然映射为子目录。
 */

type localStore struct {
	root string
	log  *slog.Logger
}

func newLocal(cfg config.StorageConfig, log *slog.Logger) (ObjectStore, error) {
	if cfg.LocalDir == "" {
		cfg.LocalDir = "./data/objects"
	}
	if err := os.MkdirAll(cfg.LocalDir, 0o755); err != nil {
		return nil, err
	}
	log.Info("storage(local) ready", "dir", cfg.LocalDir)
	return &localStore{root: cfg.LocalDir, log: log}, nil
}

// path key -> 绝对路径，并确保不会逃出 root（防路径穿越）
func (s *localStore) path(key string) (string, error) {
	p := filepath.Join(s.root, filepath.FromSlash(key))
	if !strings.HasPrefix(p, filepath.Clean(s.root)+string(os.PathSeparator)) && p != filepath.Clean(s.root) {
		return "", errors.New("storage: 非法 key（路径穿越）")
	}
	return p, nil
}

func (s *localStore) Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) error {
	p, err := s.path(key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	f, err := os.Create(p)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(f, r)
	return err
}

func (s *localStore) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	p, err := s.path(key)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(p)
	if os.IsNotExist(err) {
		return nil, ErrNotFound
	}
	return f, err
}

func (s *localStore) Stat(ctx context.Context, key string) (*ObjectInfo, error) {
	p, err := s.path(key)
	if err != nil {
		return nil, err
	}
	fi, err := os.Stat(p)
	if os.IsNotExist(err) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &ObjectInfo{
		Key:       key,
		Size:      fi.Size(),
		UpdatedAt: fi.ModTime(),
	}, nil
}

func (s *localStore) Delete(ctx context.Context, key string) error {
	p, err := s.path(key)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// PresignURL 本地实现不支持预签名（没有签名机制），业务侧应改为走 API 代理下载
func (s *localStore) PresignURL(ctx context.Context, key string, ttl time.Duration) (string, error) {
	return "", ErrNotSupported
}
