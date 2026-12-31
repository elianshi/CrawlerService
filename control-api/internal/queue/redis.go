// Package queue — Redis 客户端封装（T-P1-04 骨架；Streams/令牌桶在后续任务卡落地）。
//
// P1：/readyz 需要 Redis ping；投递层（cs.fetch.jobs|results、cs.rl:*）由
// analysis/crawl/queue 模块在 T-P1-12+ 接入。
package queue

import (
	"context"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

// Client 包装 go-redis Client，提供就绪检查。
type Client struct {
	*redis.Client
}

// NewClient 按 URL 建客户端。连接/读超时保守（P1 单实例）。
func NewClient(ctx context.Context, url string) (*Client, error) {
	opts, err := redis.ParseURL(url)
	if err != nil {
		return nil, fmt.Errorf("解析 REDIS_URL: %w", err)
	}
	opts.DialTimeout = 3 * time.Second
	opts.ReadTimeout = 3 * time.Second
	opts.WriteTimeout = 3 * time.Second
	c := redis.NewClient(opts)
	pingCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := c.Ping(pingCtx).Err(); err != nil {
		_ = c.Close()
		return nil, fmt.Errorf("redis ping: %w", err)
	}
	return &Client{Client: c}, nil
}

// Ready 执行一次 PING，失败返回错误（fail-closed 语义由调用方决定）。
func (c *Client) Ready(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := c.Ping(ctx).Err(); err != nil {
		return fmt.Errorf("redis: %w", err)
	}
	return nil
}
