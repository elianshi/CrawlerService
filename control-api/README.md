# control-api

CrawlerService 控制面（Go 模块化单体）：Gateway（REST/SSE/MCP 聚合、鉴权、租户、边缘限流）、
analysis（侦察/画像/CrawlPlan/校验/干跑）、crawl（任务/预算，P2 扩展）、events（Outbox/SSE）、
llm（结构化输出/用量）、audit。

> 状态：T-P1-04 骨架（服务可启动；/healthz /readyz /metrics；中间件与错误信封 + 单测）。
> 业务路由（/v1/analyses、/v1/plans、/mcp/control）随 T-P1-12+ 落地。

## 命令

| 命令 | 说明 |
|---|---|
| `go run ./cmd/control-api serve` | 启动服务（:8080 gateway / :9090 admin） |
| `go run ./cmd/control-api version` | 打印版本 |
| `go run ./cmd/control-api healthcheck` | 进程内 /healthz 探测（镜像 healthcheck 子命令） |
| `go run ./cmd/migrate up` | control schema 迁移 up（compose `migrate` 服务同款） |
| `go run ./cmd/migrate down 1` | 回退 1 步（仅本地） |
| `go run ./cmd/migrate version` | 当前迁移版本 |
| `go run ./cmd/migrate force <n>` | 修复脏状态 |

## 配置（环境变量）

与 `deploy/compose.yaml` control-api 段对齐（`APP_ENV`、`LOG_LEVEL`、`LOG_FORMAT`、
`CONTROL_DATABASE_URL`、`REDIS_URL`、`S3_*`、`BOOTSTRAP_*`、`LLM_*`、`HTTP_PORT`、`ADMIN_PORT`）；
迁移用 `MIGRATION_DATABASE_URL`（别名 `DATABASE_URL`）。必填缺失即启动失败（fail-closed）。
详见 `internal/platform/config.go`。

## 测试

```sh
go test ./...          # 单元（含 -race 由 CI/Makefile 提供）
go vet ./...
gofmt -l .
```

## 结构

```
cmd/control-api/   # serve|version|healthcheck|migrate 子命令
cmd/migrate/       # 迁移执行器（golang-migrate + 内嵌 migrations/control）
internal/platform/ # 配置、日志（slog）、trace（OTel）、指标（Prometheus）、ULID
internal/gateway/  # chi 路由、中间件（request_id/鉴权/幂等/限流/错误信封）、就绪聚合
internal/store/    # pgx 连接池、API Key 与幂等键（骨架内存实现，T-P1-12 换 PG）
internal/queue/    # Redis 客户端（Streams/令牌桶 T-P1-13+ 接入）
internal/objstore/ # MinIO/S3（桶 HEAD 就绪检查；键约定 T-P1-13+）
```

## 约定

- 错误信封 `{error:{code,message,details,request_id}}`（docs/05 §1.2）；typed error，不比较 message。
- 每个响应带 `X-Request-Id`；创建类 POST 支持 `Idempotency-Key`（24h 重放，`Idempotent-Replay: true`）。
- 指标低基数：label 不用 URL/host/tenant/analysis_id（AGENTS.md §5）。
- 日志 JSON（stdout）：公共字段 ts/level/service/version/env/msg/trace_id/span_id/request_id/tenant_id；
  网页正文、Cookie、Authorization、密钥不进日志。