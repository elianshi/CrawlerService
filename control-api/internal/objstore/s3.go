// Package objstore — S3/MinIO 对象存储封装（T-P1-04 骨架；键约定在后续任务卡落地）。
//
// P1：/readyz 需要桶 HEAD（BucketExists）。键约定
// tenant/{tid}/snapshots/{sha256[:2]}/{sha256}.raw.gz|.md 由 objstore 在 T-P1-13+ 实现。
package objstore

import (
	"context"
	"fmt"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

// Store 包装 minio Client。
type Store struct {
	*minio.Client
	bucket string
}

// Options 由 platform.Env 映射。
type Options struct {
	Endpoint        string
	Bucket          string
	AccessKeyID     string
	SecretAccessKey string
	Region          string
	ForcePathStyle  bool
}

// New 建客户端并校验桶存在（minio-init 已建桶；缺失即 fail-closed）。
func New(ctx context.Context, o Options) (*Store, error) {
	cli, err := minio.New(o.Endpoint, &minio.Options{
		Creds:  credentials.NewStaticV4(o.AccessKeyID, o.SecretAccessKey, ""),
		Region: o.Region,
		Secure: false, // P1 本地 MinIO 无 TLS；生产（P2+）按需切换
	})
	if err != nil {
		return nil, fmt.Errorf("minio client: %w", err)
	}
	s := &Store{Client: cli, bucket: o.Bucket}
	hctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	exists, err := cli.BucketExists(hctx, o.Bucket)
	if err != nil {
		return nil, fmt.Errorf("桶 %q 检查: %w", o.Bucket, err)
	}
	if !exists {
		return nil, fmt.Errorf("桶 %q 不存在（minio-init 未执行？）", o.Bucket)
	}
	return s, nil
}

// Ready 执行一次桶 HEAD（BucketExists），失败返回错误。
func (s *Store) Ready(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if _, err := s.Client.BucketExists(ctx, s.bucket); err != nil {
		return fmt.Errorf("object_store: %w", err)
	}
	return nil
}
