// Command migrate — control schema 迁移执行器（T-P1-04/05）。
//
// 用法：migrate up | down <n> | version | force <version>
// 读取 MIGRATION_DATABASE_URL（别名 DATABASE_URL）；迁移文件内嵌于
// migrations 模块（control/*.sql，golang-migrate 格式 NNNNNN_name.up|down.sql）。
// 子命令与 compose `migrate` 一次性服务（command: ["/app/migrate","up"]）对齐。
package main

import (
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"

	"github.com/golang-migrate/migrate/v4"
	pgx5 "github.com/golang-migrate/migrate/v4/database/pgx/v5"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/elianshi/CrawlerService/control-api/internal/platform"
	migrationsql "github.com/elianshi/CrawlerService/migrations/control"
)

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

	// migrations/control 的 embed.FS 根即 control/ 目录（embed.go 在 control/ 内），
	// iofs 直接以 "." 为路径。
	src, err := iofs.New(fs.FS(migrationsFS{}), ".")
	if err != nil {
		return fmt.Errorf("迁移文件: %w", err)
	}
	sqlDB, err := sql.Open("pgx/v5", env.MigrationDatabaseURL)
	if err != nil {
		return fmt.Errorf("迁移库连接: %w", err)
	}
	db, err := pgx5.WithInstance(sqlDB, &pgx5.Config{MigrationsTable: "schema_migrations"})
	if err != nil {
		return fmt.Errorf("迁移库驱动: %w", err)
	}
	m, err := migrate.NewWithInstance("iofs", src, "pgx5", db)
	if err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	defer func() { _, _ = m.Close() }()

	if len(args) == 0 {
		return fmt.Errorf("用法: migrate up|down <n>|version|force <version>")
	}
	switch args[0] {
	case "up":
		if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
			return fmt.Errorf("up: %w", err)
		}
		v, _, _ := m.Version()
		fmt.Printf("migrate: up 完成，version=%d\n", v)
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
		if err := m.Steps(-steps); err != nil && !errors.Is(err, migrate.ErrNoChange) {
			return fmt.Errorf("down: %w", err)
		}
		v, _, _ := m.Version()
		fmt.Printf("migrate: down %d 完成，version=%d\n", steps, v)
		return nil
	case "version":
		v, dirty, err := m.Version()
		if err != nil {
			return fmt.Errorf("version: %w", err)
		}
		fmt.Printf("migrate: version=%d dirty=%t\n", v, dirty)
		return nil
	case "force":
		if len(args) < 2 {
			return fmt.Errorf("force: 需要版本号")
		}
		v, err := strconv.ParseInt(args[1], 10, 64)
		if err != nil {
			return fmt.Errorf("force: 版本号非法 %q", args[1])
		}
		if err := m.Force(int(v)); err != nil {
			return fmt.Errorf("force: %w", err)
		}
		fmt.Printf("migrate: force version=%d\n", v)
		return nil
	default:
		return fmt.Errorf("未知子命令 %q（up|down <n>|version|force <version>）", args[0])
	}
}

// migrationsFS 把 migrations 模块的 embed.FS 适配为 fs.FS（iofs.New 需要）。
type migrationsFS struct{}

func (migrationsFS) Open(name string) (fs.File, error) {
	return migrationsql.FS.Open(name)
}
