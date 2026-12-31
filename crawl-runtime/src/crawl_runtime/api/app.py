"""FastAPI 内部服务（T-P1-06）：``/internal/v1/*`` 端点。

契约：``contracts/internal/crawl-runtime.internal.yaml``。
- ``/health``：无鉴权（Compose healthcheck）；
- 其余端点：``X-Service-Token`` 鉴权；
- 错误信封：``{error:{code,message,details}}``（GuardReject / invalid_request）。
"""

from __future__ import annotations

from contextlib import asynccontextmanager
from typing import Any

import redis.asyncio as aioredis
from fastapi import Depends, FastAPI, HTTPException, Request, status
from pydantic import BaseModel, Field

from crawl_runtime import __version__
from crawl_runtime.api.auth import require_service_token
from crawl_runtime.api.deps import Services, build_services
from crawl_runtime.config import Settings, get_settings
from crawl_runtime.extract.trafilatura_engine import extract_html
from crawl_runtime.fetch.base import FetchMode, FetchRequest, FetchResult, Outcome
from crawl_runtime.guard.errors import GuardError
from crawl_runtime.observe.logging import configure_logging, get_logger
from crawl_runtime.observe.metrics import METRICS
from crawl_runtime.observe.tracing import init_tracing

log = get_logger("api")


# ── 请求/响应模型（与 internal 契约对齐；additionalProperties 由端点显式处理）──


class GuardCheckRequest(BaseModel):
    url: str
    allow_ports: list[int] | None = None


class GuardCheckResponse(BaseModel):
    allowed: bool = True
    ips: list[str]
    host: str
    port: int


class FetchRequestModel(BaseModel):
    url: str
    mode: str
    provider: str | None = None
    browser_fallback: bool = False
    timeout_ms: int | None = Field(default=None, ge=100, le=600_000)
    max_bytes: int | None = Field(default=None, ge=1)
    max_redirects: int | None = Field(default=None, ge=0, le=10)
    conditional: dict[str, str | None] | None = None
    user_agent: str | None = None
    respect_robots: bool = True


class RenderSampleRequest(BaseModel):
    url: str
    wait_for_selector: str | None = None
    wait_ms: int | None = Field(default=None, ge=0, le=60_000)
    scroll: bool = False
    timeout_ms: int = Field(default=30_000, ge=1_000, le=120_000)


class ExtractRequest(BaseModel):
    url: str
    engine: str
    selectors: dict[str, str | None] | None = None
    remove_selectors: list[str] | None = None
    markdown: dict[str, bool] | None = None
    max_chars: int = Field(default=20_000, ge=1)
    html: str | None = Field(default=None, description="可选：已抓取的 HTML（缺省则按 url 抓取）")


class ValidateSelectorsRequest(BaseModel):
    url: str
    selectors: dict[str, str | None]
    sample_urls: list[str] | None = None
    html: str | None = Field(default=None, description="可选：样本 DOM（缺省则按 url 抓取）")


# ── app ──


def create_app(settings: Settings | None = None, *, services: Services | None = None) -> FastAPI:
    cfg = settings or get_settings()
    configure_logging(cfg.log_level, cfg.log_format)
    init_tracing("crawl-runtime")

    @asynccontextmanager
    async def lifespan(app: FastAPI) -> Any:  # noqa: ANN401
        redis_client: aioredis.Redis[bytes] | None = None
        if cfg.ratelimit_enabled:
            try:
                redis_client = aioredis.from_url(cfg.redis_url, decode_responses=True)
                await redis_client.ping()
            except Exception as exc:  # fail-closed：限速不可用不阻塞起服
                log.warning("redis_unavailable", error=str(exc))
                redis_client = None
        svc = services or build_services(cfg, redis_client=redis_client)
        app.state.services = svc
        log.info("crawl_runtime_started", version=__version__, env=cfg.app_env)
        yield
        if redis_client is not None:
            await redis_client.close()

    app = FastAPI(title="crawl-runtime internal API", version=__version__, lifespan=lifespan)

    def _services(request: Request) -> Services:
        return request.app.state.services  # type: ignore[no-any-return]

    def _auth(request: Request, svc: Services = Depends(_services)) -> None:
        require_service_token(request, svc.settings)

    # ── health（无鉴权）──

    @app.get("/internal/v1/health")
    async def health() -> dict[str, str]:
        return {"status": "ok", "version": __version__}

    @app.get("/internal/v1/metrics")
    async def metrics() -> dict[str, object]:
        return METRICS.render()

    # ── guard/check（仅解析分类，不发 HTTP）──

    @app.post("/internal/v1/guard/check", dependencies=[Depends(_auth)])
    async def guard_check(body: GuardCheckRequest, svc: Services = Depends(_services)) -> Any:
        try:
            verdict = svc.guard.check(body.url, allow_ports=body.allow_ports)
        except GuardError as exc:
            raise _guard_http_error(exc) from exc
        return GuardCheckResponse(
            allowed=True,
            ips=[str(ip) for ip in verdict.ips],
            host=verdict.url.host,
            port=verdict.url.port,
        ).model_dump()

    # ── fetch ──

    @app.post("/internal/v1/fetch", dependencies=[Depends(_auth)])
    async def fetch(body: FetchRequestModel, svc: Services = Depends(_services)) -> Any:
        try:
            mode = FetchMode(body.mode)
        except ValueError as exc:
            raise HTTPException(
                status_code=status.HTTP_400_BAD_REQUEST,
                detail={
                    "error": {
                        "code": "invalid_request",
                        "message": f"unknown mode {body.mode!r}",
                        "details": [{"allowed": [str(m) for m in FetchMode]}],
                    }
                },
            ) from exc
        req = FetchRequest(
            url=body.url,
            mode=mode,
            provider=body.provider,
            browser_fallback=body.browser_fallback,
            user_agent=body.user_agent or svc.settings.crawl_user_agent,
            policy=_fetch_policy(body, svc),
            limits=_fetch_limits(body, svc),
        )
        if body.timeout_ms:
            req.timeouts.total_ms = body.timeout_ms
        try:
            result = await svc.orchestrator.fetch(req)
        except GuardError as exc:
            raise _guard_http_error(exc) from exc
        return _fetch_response(result)

    # ── render-sample（headless_browser 渲染采样）──

    @app.post("/internal/v1/render-sample", dependencies=[Depends(_auth)])
    async def render_sample(body: RenderSampleRequest, svc: Services = Depends(_services)) -> Any:
        provider = svc.registry.get(FetchMode.HEADLESS_BROWSER)
        if provider is None or not getattr(provider, "available", lambda: False)():
            raise HTTPException(
                status_code=status.HTTP_422_UNPROCESSABLE_ENTITY,
                detail={
                    "error": {
                        "code": "provider_unavailable",
                        "message": (
                            "headless_browser not available (CS_HEADLESS_ENABLED=false or playwright missing)"
                        ),
                    }
                },
            )
        req = FetchRequest(
            url=body.url,
            mode=FetchMode.HEADLESS_BROWSER,
            render={
                "wait_for_selector": body.wait_for_selector,
                "wait_ms": body.wait_ms,
                "scroll": body.scroll,
            },
            timeouts={"total_ms": body.timeout_ms},
        )
        try:
            result = await provider.fetch(req, _empty_ctx(svc))
        except GuardError as exc:
            raise _guard_http_error(exc) from exc
        return _render_response(body.url, result)

    # ── extract ──

    @app.post("/internal/v1/extract", dependencies=[Depends(_auth)])
    async def extract(body: ExtractRequest, svc: Services = Depends(_services)) -> Any:
        if body.engine not in ("trafilatura", "readability", "crawl4ai", "llm"):
            raise HTTPException(
                status_code=status.HTTP_400_BAD_REQUEST,
                detail={"error": {"code": "invalid_request", "message": f"unknown engine {body.engine!r}"}},
            )
        html = body.html
        if html is None:
            # 经 orchestrator 抓取（Guard/robots/限速）
            req = FetchRequest(url=body.url, mode=FetchMode.HTTP)
            try:
                result = await svc.orchestrator.fetch(req)
            except GuardError as exc:
                raise _guard_http_error(exc) from exc
            if result.outcome != Outcome.SUCCESS:
                raise HTTPException(
                    status_code=status.HTTP_502_BAD_GATEWAY,
                    detail={
                        "error": {
                            "code": result.error_code or "fetch_failed",
                            "message": f"fetch failed: {result.error_code}",
                        }
                    },
                )
            html = str(result.extract_summary.get("body_html") or "")
            if not html:
                raise HTTPException(
                    status_code=status.HTTP_502_BAD_GATEWAY,
                    detail={"error": {"code": "empty_body", "message": "fetched body is empty"}},
                )
        if not html:
            raise HTTPException(
                status_code=status.HTTP_400_BAD_REQUEST,
                detail={"error": {"code": "invalid_request", "message": "no html to extract"}},
            )
        md = body.markdown or {}
        out = extract_html(
            html,
            url=body.url,
            selectors=body.selectors,
            remove_selectors=body.remove_selectors,
            keep_tables=md.get("keep_tables", True),
            keep_code=md.get("keep_code", True),
            max_chars=body.max_chars,
        )
        return {
            "url": body.url,
            "engine": body.engine,
            "title": out.title,
            "language": out.language,
            "markdown": out.markdown,
            "markdown_chars": out.markdown_chars,
            "quality": out.quality,
            "links": out.links,
            "tables": out.tables,
            "code_blocks": out.code_blocks,
        }

    # ── validate-selectors ──

    @app.post("/internal/v1/validate-selectors", dependencies=[Depends(_auth)])
    async def validate_selectors(body: ValidateSelectorsRequest, svc: Services = Depends(_services)) -> Any:
        from crawl_runtime.extract.selectors import classify_matches

        html = body.html
        urls = [body.url, *(body.sample_urls or [])]
        if html is None:
            fetched: list[str] = []
            for url in urls:
                req = FetchRequest(url=url, mode=FetchMode.HTTP)
                try:
                    result = await svc.orchestrator.fetch(req)
                except GuardError as exc:
                    raise _guard_http_error(exc) from exc
                if result.outcome == Outcome.SUCCESS:
                    fetched.append(str(result.extract_summary.get("body_html") or ""))
                else:
                    fetched.append("")
            html = fetched[0] if fetched else ""
            per_url_html = dict(zip(urls, fetched, strict=False))
        else:
            per_url_html = {body.url: html}

        results: list[dict[str, Any]] = []
        for url in urls:
            page_html = per_url_html.get(url, "")
            for name, selector in (body.selectors or {}).items():
                if not selector:
                    continue
                match = classify_matches(page_html, selector)
                results.append(
                    {
                        "url": url,
                        "selector": f"{name}:{selector}" if name != "content" else selector,
                        "matched": match.matched,
                        "is_content": match.is_content,
                        "is_nav_footer": match.is_nav_footer,
                    }
                )
        return {"results": results}

    return app


# ── helpers ──


def _empty_ctx(svc: Services) -> Any:
    from crawl_runtime.fetch.base import FetchContext

    return FetchContext()


def _fetch_policy(body: FetchRequestModel, svc: Services) -> Any:
    from crawl_runtime.fetch.base import FetchPolicy, PerHostPolicy

    return FetchPolicy(
        respect_robots=body.respect_robots,
        per_host=PerHostPolicy(
            delay_ms=svc.settings.ratelimit_default_delay_ms,
            concurrency=svc.settings.ratelimit_default_concurrency,
            max_rps=svc.settings.ratelimit_default_max_rps,
        ),
    )


def _fetch_limits(body: FetchRequestModel, svc: Services) -> Any:
    from crawl_runtime.fetch.base import Limits

    return Limits(
        max_bytes=body.max_bytes or svc.settings.guard_max_response_bytes,
        max_decompressed_bytes=svc.settings.guard_max_decompressed_bytes,
        max_redirects=body.max_redirects
        if body.max_redirects is not None
        else svc.settings.fetch_max_redirects,
    )


def _guard_http_error(exc: GuardError) -> HTTPException:
    code = status.HTTP_400_BAD_REQUEST
    if exc.reason.value in ("timeout", "connection_error", "rate_limited"):
        code = status.HTTP_502_BAD_GATEWAY
    return HTTPException(
        status_code=code,
        detail={
            "error": {
                "code": str(exc.reason),
                "message": exc.message,
                "details": exc.details,
            }
        },
    )


def _fetch_response(result: FetchResult) -> dict[str, Any]:
    return {
        "url": result.url,
        "final_url": result.final_url,
        "http_status": result.http_status,
        "content_type": result.content_type,
        "bytes_received": result.bytes_received,
        "encoding": result.encoding,
        "fetch_mode": result.fetch_mode,
        "provider": result.provider,
        "provider_config_hash": result.provider_config_hash,
        "robots_decision": str(result.robots_decision),
        "rate_limit": {
            "waited_ms": result.rate_limit.waited_ms,
            "retry_after_ms": result.rate_limit.retry_after_ms,
        },
        "redirects": [{"url": h.url, "status": h.status} for h in result.redirect_chain],
        "body_markdown": result.extract_summary.get("body_markdown"),
        # 正文原样带出（extract_summary 的 body_html/body_text）——分析编排器
        # 据此做信号解析、robots/sitemap/llms.txt 解析与模板聚类。
        "body_html": result.extract_summary.get("body_html"),
        "body_text": result.extract_summary.get("body_text"),
        "outcome": str(result.outcome),
        "error_code": result.error_code,
    }


def _render_response(url: str, result: FetchResult) -> dict[str, Any]:
    rendered = result.rendered or {}
    text_chars = int(rendered.get("text_chars") or 0)
    js_shell = bool(rendered.get("used")) and text_chars < 500
    return {
        "url": url,
        "rendered": {
            "text_chars": text_chars,
            "main_content_candidate": rendered.get("main_content_candidate"),
            "title": rendered.get("title"),
            "http_status": rendered.get("http_status"),
        },
        "js_shell": js_shell,
        "network": result.network_log_summary or [],
        "redirects": [{"url": h.url, "status": h.status} for h in result.redirect_chain],
    }


__all__ = ["create_app"]
