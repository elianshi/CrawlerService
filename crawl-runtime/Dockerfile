# crawl-runtime 镜像（T-P1-06；多阶段 → 非 root 精简镜像）
# 构建上下文：crawl-runtime/（compose: context: ../crawl-runtime）
# 产出：uv 虚拟环境 /app/.venv + /app/src（crawl_runtime 包）；命令 python -m crawl_runtime serve
# 基础镜像 python:3.12-slim；Playwright Chromium 固定版本，浏览器层独立 COPY 可缓存。

# ── 阶段 1：uv 环境（依赖层缓存）──
FROM python:3.12-slim AS builder
ENV UV_LINK_MODE=copy \
    UV_PYTHON_DOWNLOADS=never
COPY --from=ghcr.io/astral-sh/uv:0.9 /uv /usr/local/bin/uv
WORKDIR /src
COPY pyproject.toml uv.lock ./
# 仅装运行依赖（browser extra 含 playwright）；dev 组不进镜像
RUN uv sync --frozen --no-install-project --extra browser

# ── 阶段 2：Playwright 浏览器层（独立层，依赖不变则可缓存）──
# Chromium 固定版本：playwright 1.66.1（uv.lock 锁定）；--with-deps 装系统依赖。
# 注意：uv sync 创建的 venv 在 /src/.venv，playwright CLI 用其绝对路径调用。
FROM builder AS browsers
ENV PLAYWRIGHT_BROWSERS_PATH=/ms-playwright
# playwright driver 需要 libatomic；--with-deps 之外的系统库先行安装。
RUN apt-get update \
 && apt-get install -y --no-install-recommends libatomic1 \
 && rm -rf /var/lib/apt/lists/*
RUN /src/.venv/bin/playwright install --with-deps chromium

# ── 阶段 3：运行镜像（非 root）──
FROM python:3.12-slim AS runtime
ENV UV_LINK_MODE=copy \
    UV_PYTHON_DOWNLOADS=never \
    PLAYWRIGHT_BROWSERS_PATH=/ms-playwright \
    PATH="/app/.venv/bin:$PATH" \
    PYTHONUNBUFFERED=1
# 浏览器系统依赖（与阶段 2 --with-deps 对应）+ curl（健康检查）
RUN apt-get update \
 && apt-get install -y --no-install-recommends \
      libnss3 libnspr4 libatk1.0-0 libatk-bridge2.0-0 libcups2 libdrm2 \
      libxkbcommon0 libxcomposite1 libxdamage1 libxfixes3 libxrandr2 \
      libgbm1 libpango-1.0-0 libcairo2 libasound2 libatspi2.0-0 libatomic1 \
      curl \
 && rm -rf /var/lib/apt/lists/*
COPY --from=ghcr.io/astral-sh/uv:0.9 /uv /usr/local/bin/uv
# 浏览器层（可缓存：仅当 playwright 版本或依赖变化时重建）
COPY --from=browsers /ms-playwright /ms-playwright
WORKDIR /app
COPY --from=builder /src/.venv /app/.venv
# README.md 为 pyproject readme 字段所需（uv build 校验）；.dockerignore 保留 README。
COPY pyproject.toml uv.lock README.md ./
COPY src ./src
# 安装项目本体（--extra browser 保留 playwright/greenlet，否则被 uv sync 卸载）
RUN uv sync --frozen --no-editable --extra browser
# 非 root：建 appuser 并接管 /app
RUN useradd --create-home --uid 10001 appuser \
 && chown -R appuser:appuser /app /ms-playwright
USER appuser
EXPOSE 8081
# health 无鉴权（app.py /internal/v1/health）
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
  CMD curl -fsS http://127.0.0.1:8081/internal/v1/health || exit 1
# 容器内入口与 compose command 对齐：python -m crawl_runtime serve
CMD ["python", "-m", "crawl_runtime", "serve"]