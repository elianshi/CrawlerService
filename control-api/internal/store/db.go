// Package store — pgx 连接池与就绪检查（T-P1-04）。
//
// 应用连接用 CONTROL_DATABASE_URL（compose 注入 control_app 角色）；
// 迁移连接由 cmd/migrate 单独建池（MIGRATION_DATABASE_URL）。
package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Pool 包装 pgxpool，提供就绪检查。
type Pool struct {
	*pgxpool.Pool
}

// NewPool 按 URL 建池。池参数保守（P1 单实例）：MaxConns=8、
// 连接/空闲超时 5s/30s、健康检查 30s。
func NewPool(ctx context.Context, url string) (*Pool, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("解析 CONTROL_DATABASE_URL: %w", err)
	}
	cfg.MaxConns = 8
	cfg.MinConns = 0
	cfg.MaxConnLifetime = time.Hour
	cfg.MaxConnIdleTime = 30 * time.Minute
	cfg.HealthCheckPeriod = 30 * time.Second
	cfg.ConnectTimeout = 5 * time.Second
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("建立连接池: %w", err)
	}
	return &Pool{Pool: pool}, nil
}

// Ready 执行一次轻量查询（SELECT 1），失败返回错误。
func (p *Pool) Ready(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var n int
	if err := p.Pool.QueryRow(ctx, "SELECT 1").Scan(&n); err != nil {
		return fmt.Errorf("postgres: %w", err)
	}
	return nil
}

// Ping 供 /readyz 使用：别名 Ready。
func (p *Pool) Ping(ctx context.Context) error { return p.Ready(ctx) }