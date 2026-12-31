package main

import (
	"context"
	"fmt"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/elianshi/CrawlerService/control-api/internal/platform"
)

// newPromRegistry 创建默认注册器（含 Go/Process collector 由 platform.NewMetrics 注册）。
func newPromRegistry() prometheus.Registerer {
	return prometheus.NewRegistry()
}

// runMigrate 委托 cmd/migrate 的实现（同进程内复用，避免复制）。
func runMigrate(args []string) error {
	return migrateRun(context.Background(), args)
}

var _ = platform.NewMetrics
var _ = fmt.Sprintf