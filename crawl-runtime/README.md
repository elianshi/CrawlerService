# crawl-runtime

CrawlerService 的 Python 执行面：**唯一可访问公网站点的服务**（AGENTS.md §2）。
P1 为内部 HTTP 服务（control-api 经 `X-Service-Token` 调用）；P2 换 Redis Streams Worker（合同复用）。

模块：`guard/`（URL Guard，docs/06 §2）、`robots/`（RFC 9309）、`ratelimit/`（Redis 令牌桶 + 并发槽）、
`fetch/`（FetchProvider 合同：http / headless_browser / cli 骨架）、`extract/`（trafilatura + 选择器校验 + 框架信号）、
`api/`（FastAPI 内部端点）、`observe/`（结构化日志/指标/追踪）。

不连接 PostgreSQL、不拥有业务表。

## 开发

```sh
uv sync --all-extras          # 依赖（含 browser extra = playwright）
uv run ruff check . && uv run ruff format --check .
uv run mypy src
uv run pytest -q              # 单元 + 安全用例
uv run pytest -m integration  # 集成（Redis/浏览器/镜像站）
uv run crawl-runtime serve    # 起服（:8081）
uv run crawl-runtime fetch-once <url>   # 调试：单 URL 抓取
```

容器：`Dockerfile`（python:3.12-slim + Playwright Chromium 固定版本，非 root，浏览器层可缓存）。
配置全部环境变量（前缀 `CS_`，见 `src/crawl_runtime/config.py`）。

## 契约

- 内部 API：`contracts/internal/crawl-runtime.internal.yaml`（权威）。
- Guard 共用向量：`contracts/security/url-guard-cases.json`（qa 安全矩阵 A 组）。
- 信号字段：`contracts/site-profile.schema.json` signals。