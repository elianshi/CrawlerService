// Command control-api — 控制面服务入口（T-P1-04）。
//
// 子命令：serve（默认）| migrate | version | healthcheck。
// serve：加载配置 → 日志/trace/指标 → PG/Redis/MinIO 连接 → 引导种子 Key（dev/test）
// → 双端口 HTTP（:8080 gateway / :9090 admin）→ 信号优雅关停。
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/elianshi/CrawlerService/control-api/internal/analysis"
	"github.com/elianshi/CrawlerService/control-api/internal/analysis/dryrun"
	"github.com/elianshi/CrawlerService/control-api/internal/analysis/validator"
	"github.com/elianshi/CrawlerService/control-api/internal/gateway"
	"github.com/elianshi/CrawlerService/control-api/internal/gateway/mcp"
	"github.com/elianshi/CrawlerService/control-api/internal/guard"
	"github.com/elianshi/CrawlerService/control-api/internal/llm"
	"github.com/elianshi/CrawlerService/control-api/internal/objstore"
	"github.com/elianshi/CrawlerService/control-api/internal/platform"
	"github.com/elianshi/CrawlerService/control-api/internal/queue"
	"github.com/elianshi/CrawlerService/control-api/internal/store"
)

// Version 由构建注入（-ldflags "-X main.Version=..."）；缺省 0.1.0。
var Version = "0.1.0"

func main() {
	args := os.Args[1:]
	// 子命令显式分发；其余（含空参数）一律 serve。
	// /app/control-api serve 与 /app/control-api（CMD 默认）都走 serve。
	if len(args) > 0 && !isFlag(args[0]) {
		switch args[0] {
		case "serve":
			args = args[1:]
		case "migrate", "version", "healthcheck":
			if err := runSubcommand(args[0], args[1:]); err != nil {
				fmt.Fprintf(os.Stderr, "control-api %s: %v\n", args[0], err)
				os.Exit(1)
			}
			return
		default:
			fmt.Fprintf(os.Stderr, "control-api: 未知子命令 %q（serve|migrate|version|healthcheck）\n", args[0])
			os.Exit(2)
		}
	}
	if err := serve(args); err != nil {
		fmt.Fprintf(os.Stderr, "control-api serve: %v\n", err)
		os.Exit(1)
	}
}

func isFlag(s string) bool { return len(s) > 1 && s[0] == '-' }

func runSubcommand(name string, args []string) error {
	switch name {
	case "version":
		fmt.Println(Version)
		return nil
	case "migrate":
		return runMigrate(args)
	case "healthcheck":
		return runHealthcheck(args)
	}
	return fmt.Errorf("未知子命令 %q", name)
}

func serve(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	_ = fs.Parse(args)

	env, err := platform.Load()
	if err != nil {
		return err
	}
	if err := env.ValidateForServe(); err != nil {
		return err
	}

	logger := platform.NewLogger(env.LogLevel, env.LogFormat, env.ServiceName, Version, env.AppEnv)
	slog.SetDefault(logger)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	telemetry, err := platform.InitTelemetry(ctx, env.ServiceName, Version, env.AppEnv, env.OTelExporterOTLPEndpoint)
	if err != nil {
		return fmt.Errorf("telemetry: %w", err)
	}
	defer func() { _ = telemetry.Shutdown(context.WithoutCancel(ctx)) }()

	promRegistry := newPromRegistry()
	metrics := platform.NewMetrics(promRegistry, env.ServiceName, Version)

	// ── 依赖连接（fail-closed：任一失败即启动失败）──
	pool, err := store.NewPool(ctx, env.ControlDatabaseURL)
	if err != nil {
		return fmt.Errorf("postgres: %w", err)
	}
	defer pool.Close()

	redisCli, err := queue.NewClient(ctx, env.RedisURL)
	if err != nil {
		return fmt.Errorf("redis: %w", err)
	}
	defer redisCli.Close()

	objects, err := objstore.New(ctx, objstore.Options{
		Endpoint:        env.S3Endpoint,
		Bucket:          env.S3BucketSnapshots,
		AccessKeyID:     env.S3AccessKeyID,
		SecretAccessKey: env.S3SecretAccessKey,
		Region:          env.S3Region,
		ForcePathStyle:  env.S3ForcePathStyle,
	})
	if err != nil {
		return fmt.Errorf("object_store: %w", err)
	}

	// ── 鉴权与幂等（骨架内存实现；T-P1-12 换 PG 表）──
	keys := store.NewMemoryKeyStore()
	if env.IsDevOrTest() && env.BootstrapAPIKey != "" {
		keys.Seed("key_bootstrap", env.BootstrapTenantID, env.BootstrapAPIKey,
			[]string{"analysis:read", "analysis:write", "plan:read", "plan:write", "mcp:approve", "crawl:read", "crawl:write", "kb:admin", "kb:query"})
		logger.Info("auth.bootstrap_key_seeded",
			platform.FieldTenantID, env.BootstrapTenantID,
		)
	}
	idempotency := store.NewMemoryIdempotencyStore(24 * time.Hour)

	checker := gateway.NewAggregateChecker(
		gateway.CheckItem{Name: "postgres", Check: func(c context.Context) string {
			if err := pool.Ready(c); err != nil {
				return "fail"
			}
			return "ok"
		}},
		gateway.CheckItem{Name: "redis", Check: func(c context.Context) string {
			if err := redisCli.Ready(c); err != nil {
				return "fail"
			}
			return "ok"
		}},
		gateway.CheckItem{Name: "object_store", Check: func(c context.Context) string {
			if err := objects.Ready(c); err != nil {
				return "fail"
			}
			return "ok"
		}},
	)

	// T-P1-12：Guard 预检客户端（失败关闭）+ 分析用例层（nil 时 /v1/analyses 501）。
	guardClient := guard.NewClient(guard.Options{
		BaseURL: env.CrawlRuntimeBaseURL,
		Token:   env.CrawlRuntimeToken,
	})
	analysisSvc := analysis.NewService(pool, guardClient).WithEditLogger(logger)

	// T-P1-13：分析编排器（后台 runner；FOR UPDATE SKIP LOCKED 认领 + 侦察/抽样/预算）。
	// T-P1-20：计划详情复用 analysisSvc（实现 gateway.PlanService）。
	runtimeClient := analysis.NewRuntimeClient(analysis.RuntimeOptions{
		BaseURL: env.CrawlRuntimeBaseURL,
		Token:   env.CrawlRuntimeToken,
	})
	orchestrator := analysis.NewOrchestrator(pool, runtimeClient, nil, analysis.RunnerConfig{
		Enabled:         env.AnalysisRunnerEnabled,
		MaxRequests:     env.AnalysisMaxRequests,
		MaxBytes:        env.AnalysisMaxBytes,
		MaxDurationSec:  env.AnalysisMaxDurationSec,
		MaxLLMCostMicro: env.AnalysisMaxLLMCostMicros(),
		MaxLLMCalls:     env.AnalysisMaxLLMCalls,
		SamplePages:     env.AnalysisSamplePages,
		RenderPages:     env.AnalysisRenderPages,
		LeaseSec:        env.RunnerLeaseSec,
	}).WithLogger(logger)

	// T-P1-17：LLM 阶段（LLM_PROVIDER=mock 无网可用；direct/openai 走 OpenAI 兼容端点）。
	// StructuredOK 待真实端点冒烟（response_format json_schema，R-003）后打开。
	provider, err := newLLMProvider(env)
	if err != nil {
		return err
	}
	llmStage, err := analysis.NewLLMStage(analysis.LLMStageConfig{
		Provider:     provider,
		StructuredOK: env.LLMProvider != "mock",
		MaxTokens:    env.LLMMaxTokens,
		ModelForTier: env.LLMModelForTier,
	}, nil, llm.DefaultPricing(), logger)
	if err != nil {
		return fmt.Errorf("llm stage: %w", err)
	}
	orchestrator = orchestrator.WithLLM(llmStage)
	if env.AnalysisRunnerEnabled {
		go orchestrator.Run(ctx, 2*time.Second)
		logger.Info("analysis.runner.started")
	}

	// T-P1-23：干跑（校验 + 范围仿真 + 抽样质量；202 异步受理）。
	// SchemaValidator 与 LLM 阶段同源（internal/llm embed schema）。
	planSchemaRaw, serr := llm.SchemaForTask("plan_draft")
	if serr != nil {
		return fmt.Errorf("validator schema: %w", serr)
	}
	sv, verr := validator.NewSchemaValidator(planSchemaRaw)
	if verr != nil {
		return fmt.Errorf("validator schema: %w", verr)
	}
	dryRunSvc := dryrun.NewService(pool, runtimeClient, nil, guardClient, sv, logger).
		WithPrices(llm.DefaultPricing()).
		// T-P1-24：干跑失败自动修订 ≤2 轮（plan_repair；与 LLM 阶段同
		// provider/registry/pricing——StructuredOK 同口径）。
		WithRepair(provider, nil, env.LLMProvider != "mock", 0.1, env.LLMMaxTokens, env.LLMModelForTier)
	// T-P1-26：白名单编辑重校验复用同一 SchemaValidator（编辑 failed →
	// 400 plan_validation_failed，不留脏版本）。
	analysisSvc.WithPlanValidator(sv)

	// T-P1-29：MCP 端点（复用既有 service 实例；审计落库 = analysisSvc）。
	mcpServer, mErr := mcp.NewServerDefault(analysisSvc, dryRunSvc, logger)
	if mErr != nil {
		return fmt.Errorf("mcp: %w", mErr)
	}
	mcpServer = mcpServer.WithAudit(analysisSvc)

	router := gateway.NewRouter(gateway.Dependencies{
		Logger:      logger,
		Metrics:     metrics,
		Keys:        keys,
		Idempotency: idempotency,
		Readiness:   checker,
		RatePerMin:  env.RateLimitPerMin,
		Analyses:    analysisSvc,
		Plans:       analysisSvc,
		PlanDryRuns: dryRunSvc,
		// T-P1-26：白名单编辑 + 修订列表（同一 analysis.Service 实现）。
		PlanEditor:    analysisSvc,
		PlanRevisions: analysisSvc,
		// T-P1-27：批准/拒绝（同一 analysis.Service 实现）。
		PlanApprovals: analysisSvc,
		PlanRejecters: analysisSvc,
		// T-P1-29：MCP /mcp/control（复用既有 service 实例；审计 = analysisSvc）。
		MCP: mcpServer,
	})
	admin := gateway.NewAdminRouter(promRegistry)

	srv := gateway.NewServer(router, admin, env.HTTPPort, env.AdminPort)
	errCh := srv.Start()
	logger.Info("http.listen",
		"port", env.HTTPPort,
		"admin_port", env.AdminPort,
		"env", env.AppEnv,
		"version", Version,
	)

	select {
	case err := <-errCh:
		if err != nil && err != http.ErrServerClosed {
			return err
		}
		return nil
	case <-ctx.Done():
		logger.Info("http.shutdown")
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	}
}

// newLLMProvider 按 LLM_PROVIDER 构造 provider：
// mock → fixtures（CI/本地无网）；direct|openai → OpenAI 兼容端点。
func newLLMProvider(env *platform.Env) (llm.Provider, error) {
	switch env.LLMProvider {
	case "mock":
		return llm.NewMockProvider(nil), nil
	case "direct", "openai":
		return llm.NewOpenAI(llm.OpenAIOptions{
			BaseURL:    env.LLMBaseURL,
			APIKey:     env.LLMAPIKey,
			Timeout:    env.LLMTimeout(),
			MaxRetries: env.LLMMaxRetries,
		}, nil), nil
	default:
		return nil, fmt.Errorf("llm provider: 未知 LLM_PROVIDER %q（mock|direct|openai）", env.LLMProvider)
	}
}

func runHealthcheck(args []string) error {
	fs := flag.NewFlagSet("healthcheck", flag.ExitOnError)
	port := fs.Int("port", 8080, "gateway 端口")
	url := fs.String("url", "", "完整 URL（覆盖 --port）")
	_ = fs.Parse(args)
	target := fmt.Sprintf("http://127.0.0.1:%d/healthz", *port)
	if *url != "" {
		target = *url
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get(target)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("healthz: status %d", resp.StatusCode)
	}
	return nil
}
