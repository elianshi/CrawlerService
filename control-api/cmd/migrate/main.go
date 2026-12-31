// Command migrate — control schema 迁移执行器（T-P1-04/05）。
//
// 用法：migrate up | down <n> | version | force <version>
// 读取 MIGRATION_DATABASE_URL（别名 DATABASE_URL）；迁移文件内嵌于
// migrations 模块（control/*.sql，golang-migrate 格式 NNNNNN_name.up|down.sql）。
// 子命令与 compose `migrate` 一次性服务（command: ["/app/migrate","up"]）对齐。
package main

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3"

	"github.com/elianshi/CrawlerService/control-api/internal/platform"
	"github.com/elianshi/CrawlerService/migrations/control"
)

//go:embed all:control
var migrationsFS embed.FS

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "migrate: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	env, err := platform.Load()
	if err != nil {
		return err
	}
	if err := env.ValidateForMigrate(); err != nil {
		return err
	}

	ctx := context.Background()
	pool, err := pgxpool.New(ctx, env.MigrationDatabaseURL)
	if err != nil {
		return fmt.Errorf("连接迁移库: %w", err)
	}
	defer pool.Close()

	sub, err := fs.Sub(migrationsFS, "control")
	if err != nil {
		return fmt.Errorf("迁移文件: %w", err)
	}
	g, err := goose.NewProvider(goose.DialectPostgres, pool, sub)
	if err != nil {
		return fmt.Errorf("goose provider: %w", err)
	}

	if len(args) == 0 {
		return fmt.Errorf("用法: migrate up|down <n>|version|force <version>")
	}
	switch args[0] {
	case "up":
		n, err := g.Up(ctx, goose.AllUpMigrations)
		if err != nil {
			if errors.Is(err, goose.ErrNoMigrationFiles) {
				fmt.Println("migrate: 无迁移文件")
				return nil
			}
			return fmt.Errorf("up: %w", err)
		}
		fmt.Printf("migrate: up %d 个迁移\n", n)
		return nil
	case "down":
		steps := 1
		if len(args) > 1 {
			n, err := strconv.Atoi(args[1])
			if err != nil || n < 1 {
				return fmt.Errorf("down: 步数非法 %q", args[1])
			}
			steps = n
		}
		n, err := g.Down(ctx, goose.NSteps(steps))
		if err != nil {
			return fmt.Errorf("down: %w", err)
		}
		fmt.Printf("migrate: down %d 个迁移\n", n)
		return nil
	case "version":
		v, err := g.GetDBVersion(ctx)
		if err != nil {
			return fmt.Errorf("version: %w", err)
		}
		fmt.Printf("migrate: version %d\n", v)
		return nil
	case "force":
		if len(args) < 2 {
			return fmt.Errorf("force: 需要版本号")
		}
		v, err := strconv.ParseInt(args[1], 10, 64)
		if err != nil {
			return fmt.Errorf("force: 版本号非法 %q", args[1])
		}
		if err := g.SetDBVersion(ctx, v); err != nil {
			return fmt.Errorf("force: %w", err)
		}
		fmt.Printf("migrate: force version %d\n", v)
		return nil
	default:
		return fmt.Errorf("未知子命令 %q（up|down <n>|version|force <version>）", args[0])
	}
}

// 编译期确认 embed 目录存在（control 包提供嵌入文件列表）。
var _ = control.Files