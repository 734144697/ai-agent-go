package storage

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/url"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	"ai-agent-go/server/internal/config"
)

/*
 * minio 实现：MinIO 及任何 S3 兼容存储。
 * 阿里云 OSS / 腾讯云 COS 均提供 S3 兼容端点，通常可直接复用本实现，
 * 需要原生 SDK 特性（如图文处理）时再新增独立实现文件。
 */

type minioStore struct {
	client *minio.Client
	bucket string
	log    *slog.Logger
}

func newMinio(ctx context.Context, cfg config.StorageConfig, log *slog.Logger) (ObjectStore, error) {
	if cfg.Endpoint == "" || cfg.AccessKey == "" || cfg.SecretKey == "" {
		return nil, errors.New("storage: minio 配置不完整（需要 endpoint/access_key/secret_key）")
	}
	client, err := minio.New(cfg.Endpoint, &minio.Options{
		Creds:  credentials.NewStaticV4(cfg.AccessKey, cfg.SecretKey, ""),
		Secure: cfg.UseSSL,
	})
	if err != nil {
		return nil, err
	}
	// bucket 不存在则创建（region 任意，MinIO 忽略）
	exists, err := client.BucketExists(ctx, cfg.Bucket)
	if err != nil {
		return nil, err
	}
	if !exists {
		if err := client.MakeBucket(ctx, cfg.Bucket, minio.MakeBucketOptions{}); err != nil {
			return nil, err
		}
		log.Info("storage(minio) bucket created", "endpoint", cfg.Endpoint, "bucket", cfg.Bucket)
	} else {
		log.Info("storage(minio) ready", "endpoint", cfg.Endpoint, "bucket", cfg.Bucket)
	}
	return &minioStore{client: client, bucket: cfg.Bucket, log: log}, nil
}

func (s *minioStore) Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) error {
	_, err := s.client.PutObject(ctx, s.bucket, key, r, size, minio.PutObjectOptions{
		ContentType: contentType,
	})
	return err
}

func (s *minioStore) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	obj, err := s.client.GetObject(ctx, s.bucket, key, minio.GetObjectOptions{})
	if err != nil {
		return nil, err
	}
	return obj, nil
}

func (s *minioStore) Stat(ctx context.Context, key string) (*ObjectInfo, error) {
	fi, err := s.client.StatObject(ctx, s.bucket, key, minio.StatObjectOptions{})
	if err != nil {
		resp := minio.ToErrorResponse(err)
		if resp.Code == "NoSuchKey" {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &ObjectInfo{
		Key:         key,
		Size:        fi.Size,
		ContentType: fi.ContentType,
		UpdatedAt:   fi.LastModified,
	}, nil
}

func (s *minioStore) Delete(ctx context.Context, key string) error {
	return s.client.RemoveObject(ctx, s.bucket, key, minio.RemoveObjectOptions{})
}

func (s *minioStore) PresignURL(ctx context.Context, key string, ttl time.Duration) (string, error) {
	u, err := s.client.PresignedGetObject(ctx, s.bucket, key, ttl, url.Values{})
	if err != nil {
		return "", err
	}
	return u.String(), nil
}
