// Package platform 提供进程级基础设施：配置、日志、追踪、指标注册。
//
// 环境变量与 deploy/compose.yaml control-api 段对齐（T-P1-04）；
// 迁移命令使用 MIGRATION_DATABASE_URL（DATABASE_URL 为别名，见 release 详设 §5.2）。
package platform

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Env 是 control-api 进程的全部配置来源（仅环境变量；密钥不进日志）。
type Env struct {
	// 基础
	AppEnv      string // development | test | production
	LogLevel    string // debug | info | warn | error
	LogFormat   string // json | console
	ServiceName string

	// HTTP
	HTTPPort  int
	AdminPort int

	// PostgreSQL（应用连接，control_app 角色）
	ControlDatabaseURL string

	// 迁移（cmd/migrate；管理员/migrator 角色）
	MigrationDatabaseURL string

	// Redis
	RedisURL string

	// S3 / MinIO
	S3Endpoint        string
	S3BucketSnapshots string
	S3AccessKeyID     string
	S3SecretAccessKey string
	S3Region          string
	S3ForcePathStyle  bool

	// 引导租户（仅 dev/test 写入种子 API Key）
	BootstrapTenantID string
	BootstrapAPIKey   string

	// LLM（T-P1-17 消费；骨架阶段仅加载校验）
	LLMRoute          string
	LLMBaseURL        string
	LLMAPIKey         string
	LLMModelSmall     string
	LLMModelStrong    string
	LLMTimeoutSeconds int
	LLMMaxRetries     int
	AnalysisLLMBudget float64
	// LLMMaxTokens 单次调用输出 token 上限（LLM_MAX_TOKENS；默认 8192；0 = 不限）。
	// vLLM 系端点 reasoning 占输出 token 大头（qwen4-35b-a3b 实测 reasoning≈内容 3 倍），
	// 4096 常截断 plan_draft；8192 实测足够（冒烟 2027-01-01）。
	LLMMaxTokens int
	// LLMProvider 选择实现：mock（fixtures，CI/本地无网）| direct|openai（OpenAI 兼容端点）。
	// 默认 mock——R-003 定稿前不依赖外部端点；compose/部署显式 LLM_PROVIDER=direct。
	LLMProvider string
	// LLMPriceInputPerMillion / LLMPriceOutputPerMillion 价格表（每百万 token USD；
	// 默认 0——qwen4-35b-a3b 直连无网关计费，成本记 0；配置后 llm_invocations 记整数 micros）。
	LLMPriceInputPerMillion  float64
	LLMPriceOutputPerMillion float64

	// crawl-runtime 内部 API（T-P1-12 Guard 预检；T-P1-13 fetch/render-sample 代理；X-Service-Token 鉴权）
	CrawlRuntimeBaseURL string
	CrawlRuntimeToken   string

	// 分析编排（T-P1-13）
	AnalysisRunnerEnabled  bool   // ANALYSIS_RUNNER_ENABLED（false = 不启动后台 runner；测试/单实例）
	AnalysisMaxRequests    int    // 单分析请求数预算（侦察+抽样；默认 30，docs/03 §3.1）
	AnalysisMaxBytes       int64  // 单分析字节预算（默认 10MiB）
	AnalysisMaxDurationSec int    // 单分析时长预算（默认 20s×3=60s 覆盖侦察+抽样；可配）
	AnalysisMaxLLMCost     int64  // 单分析 LLM 成本预算（micros；默认 = AnalysisLLMBudget×1e6）
	AnalysisMaxLLMCalls    int    // 单分析 LLM 调用数预算
	AnalysisSamplePages    int    // 阶段 1 分层抽样上限（默认 12，docs/03 §3.2）
	AnalysisRenderPages    int    // 阶段 1 渲染采样上限（默认 4）
	RunnerLeaseSec         int    // runner 认领租约（秒；重启恢复窗口）
	AnalysisTestAllowlist  string // GUARD_TEST_ALLOWLIST 口径（dev/test 镜像站放行；空 = 不额外放行）

	// OTel（可选；未设 endpoint 时导出器 noop）
	OTelExporterOTLPEndpoint string

	// 边缘限流（每租户每分钟请求数；0 = 关闭）
	RateLimitPerMin int
}

// Load 读取环境变量；必填项缺失或非法即返回错误（fail-closed）。
// 必填集合按 compose 服务段：APP_ENV/LOG_LEVEL/LOG_FORMAT 有默认值，其余按用途分组校验。
func Load() (*Env, error) {
	e := &Env{
		AppEnv:                   getenv("APP_ENV", "development"),
		LogLevel:                 getenv("LOG_LEVEL", "info"),
		LogFormat:                getenv("LOG_FORMAT", "json"),
		ServiceName:              "control-api",
		HTTPPort:                 getenvInt("HTTP_PORT", 8080),
		AdminPort:                getenvInt("ADMIN_PORT", 9090),
		ControlDatabaseURL:       os.Getenv("CONTROL_DATABASE_URL"),
		MigrationDatabaseURL:     firstNonEmpty(os.Getenv("MIGRATION_DATABASE_URL"), os.Getenv("DATABASE_URL")),
		RedisURL:                 os.Getenv("REDIS_URL"),
		S3Endpoint:               os.Getenv("S3_ENDPOINT"),
		S3BucketSnapshots:        getenv("S3_BUCKET_SNAPSHOTS", "crawler-snapshots"),
		S3AccessKeyID:            os.Getenv("S3_ACCESS_KEY_ID"),
		S3SecretAccessKey:        os.Getenv("S3_SECRET_ACCESS_KEY"),
		S3Region:                 getenv("S3_REGION", "us-east-1"),
		S3ForcePathStyle:         getenvBool("S3_FORCE_PATH_STYLE", true),
		BootstrapTenantID:        getenv("BOOTSTRAP_TENANT_ID", "t_local"),
		BootstrapAPIKey:          os.Getenv("BOOTSTRAP_API_KEY"),
		LLMRoute:                 getenv("LLM_ROUTE", "direct"),
		LLMBaseURL:               os.Getenv("LLM_BASE_URL"),
		LLMAPIKey:                os.Getenv("LLM_API_KEY"),
		LLMModelSmall:            os.Getenv("LLM_MODEL_SMALL"),
		LLMModelStrong:           os.Getenv("LLM_MODEL_STRONG"),
		LLMTimeoutSeconds:        getenvInt("LLM_TIMEOUT_SECONDS", 60),
		LLMMaxRetries:            getenvInt("LLM_MAX_RETRIES", 2),
		LLMMaxTokens:             getenvInt("LLM_MAX_TOKENS", 8192),
		AnalysisLLMBudget:        getenvFloat("ANALYSIS_LLM_BUDGET_USD", 0.10),
		LLMProvider:              getenv("LLM_PROVIDER", "mock"),
		LLMPriceInputPerMillion:  getenvFloat("LLM_PRICE_INPUT_PER_MILLION", 0.0),
		LLMPriceOutputPerMillion: getenvFloat("LLM_PRICE_OUTPUT_PER_MILLION", 0.0),
		CrawlRuntimeBaseURL:      getenv("CRAWL_RUNTIME_BASE_URL", "http://crawl-runtime:8081"),
		CrawlRuntimeToken:        os.Getenv("CRAWL_RUNTIME_SERVICE_TOKEN"),
		AnalysisRunnerEnabled:    getenvBool("ANALYSIS_RUNNER_ENABLED", true),
		AnalysisMaxRequests:      getenvInt("ANALYSIS_MAX_REQUESTS", 30),
		AnalysisMaxBytes:         int64(getenvInt("ANALYSIS_MAX_BYTES", 10*1024*1024)),
		AnalysisMaxDurationSec:   getenvInt("ANALYSIS_MAX_DURATION_SEC", 60),
		AnalysisMaxLLMCalls:      getenvInt("ANALYSIS_MAX_LLM_CALLS", 10),
		AnalysisSamplePages:      getenvInt("ANALYSIS_SAMPLE_PAGES", 12),
		AnalysisRenderPages:      getenvInt("ANALYSIS_RENDER_PAGES", 4),
		RunnerLeaseSec:           getenvInt("RUNNER_LEASE_SEC", 120),
		AnalysisTestAllowlist:    os.Getenv("ANALYSIS_TEST_ALLOWLIST"),
		OTelExporterOTLPEndpoint: os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT"),
		RateLimitPerMin:          getenvInt("RATE_LIMIT_PER_MIN", 600),
	}
	if err := e.validate(); err != nil {
		return nil, err
	}
	return e, nil
}

// ValidateForServe 校验 serve 子命令所需配置（PG/Redis/MinIO/引导 Key/runtime）。
func (e *Env) ValidateForServe() error {
	var missing []string
	if e.ControlDatabaseURL == "" {
		missing = append(missing, "CONTROL_DATABASE_URL")
	}
	if e.RedisURL == "" {
		missing = append(missing, "REDIS_URL")
	}
	if e.S3Endpoint == "" {
		missing = append(missing, "S3_ENDPOINT")
	}
	if e.S3AccessKeyID == "" || e.S3SecretAccessKey == "" {
		missing = append(missing, "S3_ACCESS_KEY_ID", "S3_SECRET_ACCESS_KEY")
	}
	if e.BootstrapAPIKey == "" {
		missing = append(missing, "BOOTSTRAP_API_KEY")
	}
	if e.CrawlRuntimeBaseURL == "" {
		missing = append(missing, "CRAWL_RUNTIME_BASE_URL")
	}
	if len(missing) > 0 {
		return fmt.Errorf("配置缺失: %s", strings.Join(missing, ", "))
	}
	return nil
}

// ValidateForMigrate 校验 migrate 子命令所需配置。
func (e *Env) ValidateForMigrate() error {
	if e.MigrationDatabaseURL == "" {
		return fmt.Errorf("配置缺失: MIGRATION_DATABASE_URL（或别名 DATABASE_URL）")
	}
	return nil
}

func (e *Env) validate() error {
	switch e.AppEnv {
	case "development", "test", "production":
	default:
		return fmt.Errorf("APP_ENV 非法: %q（development|test|production）", e.AppEnv)
	}
	switch e.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("LOG_LEVEL 非法: %q（debug|info|warn|error）", e.LogLevel)
	}
	switch e.LogFormat {
	case "json", "console":
	default:
		return fmt.Errorf("LOG_FORMAT 非法: %q（json|console）", e.LogFormat)
	}
	if e.HTTPPort <= 0 || e.HTTPPort > 65535 {
		return fmt.Errorf("HTTP_PORT 非法: %d", e.HTTPPort)
	}
	if e.AdminPort <= 0 || e.AdminPort > 65535 {
		return fmt.Errorf("ADMIN_PORT 非法: %d", e.AdminPort)
	}
	if e.HTTPPort == e.AdminPort {
		return fmt.Errorf("HTTP_PORT 与 ADMIN_PORT 相同: %d", e.HTTPPort)
	}
	if e.LLMTimeoutSeconds <= 0 {
		return fmt.Errorf("LLM_TIMEOUT_SECONDS 非法: %d", e.LLMTimeoutSeconds)
	}
	if e.LLMMaxRetries < 0 {
		return fmt.Errorf("LLM_MAX_RETRIES 非法: %d", e.LLMMaxRetries)
	}
	if e.LLMMaxTokens < 0 {
		return fmt.Errorf("LLM_MAX_TOKENS 非法: %d", e.LLMMaxTokens)
	}
	switch e.LLMProvider {
	case "mock", "direct", "openai":
	default:
		return fmt.Errorf("LLM_PROVIDER 非法: %q（mock|direct|openai）", e.LLMProvider)
	}
	if e.LLMPriceInputPerMillion < 0 || e.LLMPriceOutputPerMillion < 0 {
		return fmt.Errorf("LLM_PRICE_*_PER_MILLION 非法（负值）")
	}
	if e.AnalysisMaxRequests <= 0 {
		return fmt.Errorf("ANALYSIS_MAX_REQUESTS 非法: %d", e.AnalysisMaxRequests)
	}
	if e.AnalysisMaxBytes <= 0 {
		return fmt.Errorf("ANALYSIS_MAX_BYTES 非法: %d", e.AnalysisMaxBytes)
	}
	if e.AnalysisMaxDurationSec <= 0 {
		return fmt.Errorf("ANALYSIS_MAX_DURATION_SEC 非法: %d", e.AnalysisMaxDurationSec)
	}
	if e.AnalysisMaxLLMCalls < 0 {
		return fmt.Errorf("ANALYSIS_MAX_LLM_CALLS 非法: %d", e.AnalysisMaxLLMCalls)
	}
	if e.AnalysisSamplePages <= 0 {
		return fmt.Errorf("ANALYSIS_SAMPLE_PAGES 非法: %d", e.AnalysisSamplePages)
	}
	if e.AnalysisRenderPages < 0 {
		return fmt.Errorf("ANALYSIS_RENDER_PAGES 非法: %d", e.AnalysisRenderPages)
	}
	if e.RunnerLeaseSec <= 0 {
		return fmt.Errorf("RUNNER_LEASE_SEC 非法: %d", e.RunnerLeaseSec)
	}
	return nil
}

// AnalysisMaxLLMCostMicros 是单分析 LLM 成本预算（micros）。
// 显式配置 ANALYSIS_MAX_LLM_COST_MICROS 优先；否则按 ANALYSIS_LLM_BUDGET_USD 换算。
func (e *Env) AnalysisMaxLLMCostMicros() int64 {
	if v := os.Getenv("ANALYSIS_MAX_LLM_COST_MICROS"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n >= 0 {
			return n
		}
	}
	return int64(e.AnalysisLLMBudget * 1_000_000)
}

// IsDevOrTest 返回 APP_ENV ∈ {development, test}（种子 Key、测试白名单等仅在此生效）。
func (e *Env) IsDevOrTest() bool {
	return e.AppEnv == "development" || e.AppEnv == "test"
}

// LLMTimeout 返回 LLM 调用超时 duration。
func (e *Env) LLMTimeout() time.Duration {
	return time.Duration(e.LLMTimeoutSeconds) * time.Second
}

// LLMModelForTier 按档位解析模型名（T-P1-17）。
// R-003 定稿单模型 qwen4-35b-a3b：SMALL/STRONG 相同；未配置时
// direct 模式回退 SMALL 再 STRONG，mock 模式返回空（mock 不消费模型名）。
func (e *Env) LLMModelForTier(tier string) string {
	switch tier {
	case "strong":
		if e.LLMModelStrong != "" {
			return e.LLMModelStrong
		}
		return e.LLMModelSmall
	default:
		if e.LLMModelSmall != "" {
			return e.LLMModelSmall
		}
		return e.LLMModelStrong
	}
}

func getenv(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func getenvInt(key string, def int) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return n
}

func getenvBool(key string, def bool) bool {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return def
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return def
	}
	return b
}

func getenvFloat(key string, def float64) float64 {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return def
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return def
	}
	return f
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
