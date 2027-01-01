# CrawlerService — 本地开发命令（Windows Git Bash / Linux / macOS）
# Windows PowerShell 用 scripts/ci.ps1（等价检查）；make 缺失时可用 `sh Makefile <target>` 或改用 scripts/ci.ps1
COMPOSE := docker compose -f deploy/compose.yaml
ENV_FILE := deploy/compose/.env
ECHO := @printf

# ── 环境 ──
up: ## 启动全部服务（含 migrate）
	$(COMPOSE) up -d

down: ## 停止（保留数据）
	$(COMPOSE) down

down-v: ## 停止并清空数据卷（仅本地）
	$(COMPOSE) down -v

logs: ## 跟踪日志（可加 service 参数：make logs service=control-api）
	$(COMPOSE) logs -f $(service)

ps: ## 服务状态
	$(COMPOSE) ps

validate: ## 校验 compose 与 .env（不启动）
	$(COMPOSE) config --quiet

health: ## 健康检查（healthz/readyz）
	curl -fsS http://127.0.0.1:8080/healthz && echo
	curl -fsS http://127.0.0.1:8080/readyz && echo
	curl -fsS http://127.0.0.1:9090/metrics | head -5

# ── 迁移（control-api cmd/migrate；T-P1-04 落地后生效）──
migrate: ## 执行 control schema 迁移 up
	$(COMPOSE) run --rm migrate up

migrate-down: ## 回退 1 步（仅本地）
	$(COMPOSE) run --rm migrate down 1

migrate-version: ## 查看当前迁移版本
	$(COMPOSE) run --rm migrate version

llm-check: ## 容器内探测 LLM 端点可达性（LLM_BASE_URL）
	$(COMPOSE) run --rm control-api sh -c 'wget -q -O- --timeout=5 $(LLM_BASE_URL)/models 2>/dev/null | head -c 200; echo'

backup-db: ## pg_dump 到 deploy/compose/backups/
	@mkdir -p deploy/compose/backups
	$(COMPOSE) exec -T postgres sh -c 'pg_dump -U $$POSTGRES_USER -Fc -d $$POSTGRES_DB' > deploy/compose/backups/crawler-$$(date +%Y%m%d-%H%M%S).dump

# ── CI 等价（与 .github/workflows/ci.yml 相同检查）──
ci: ai-surface lint test build ## 全部本地检查
	@echo "CI ok"

ai-surface: ## check-ai-surface.py 门禁
	python scripts/check-ai-surface.py

lint: ## 各服务 lint（目录存在才跑）
	@if [ -d control-api ] && [ -f control-api/go.mod ]; then \
		cd control-api && gofmt -l . && go vet ./... && cd ..; \
	fi
	@if [ -d crawl-runtime ] && [ -f crawl-runtime/pyproject.toml ]; then \
		cd crawl-runtime && uv run ruff check . && uv run ruff format --check . && uv run mypy src && cd ..; \
	fi
	@if [ -d web ] && [ -f web/package.json ]; then \
		cd web && npm run lint && npm run typecheck && cd ..; \
	fi

test: ## 各服务测试
	@if [ -d control-api ] && [ -f control-api/go.mod ]; then \
		cd control-api && go test -race ./... && cd ..; \
	fi
	@if [ -d crawl-runtime ] && [ -f crawl-runtime/pyproject.toml ]; then \
		uv run --project crawl-runtime pytest -q; \
	fi
	@if [ -d web ] && [ -f web/package.json ]; then \
		cd web && npm run test:unit -- --run && cd ..; \
	fi

build: ## 各服务构建
	@if [ -d control-api ] && [ -f control-api/go.mod ]; then \
		cd control-api && go build ./... && cd ..; \
	fi
	@if [ -d crawl-runtime ] && [ -f crawl-runtime/pyproject.toml ]; then \
		cd crawl-runtime && uv build && cd ..; \
	fi
	@if [ -d web ] && [ -f web/package.json ]; then \
		cd web && npm run build && cd ..; \
	fi

# ── 其他 ──
gen-env: ## 从 .env.example 生成 deploy/compose/.env（随机密码占位，LLM_API_KEY 由主人手填）
	@[ -f $(ENV_FILE) ] || (cp deploy/compose/.env.example $(ENV_FILE) && echo "created $(ENV_FILE) — fill LLM_API_KEY & models manually")

gen-contracts: ## contracts → Go 生成物（oapi-codegen；CI contracts-drift 用 git diff --exit-code）
	cd control-api && python scripts/gen-contracts.py && git diff --exit-code -- api/

.PHONY: up down down-v logs ps health validate migrate migrate-down migrate-version backup-db ci ai-surface lint test build gen-env llm-check gen-contracts
