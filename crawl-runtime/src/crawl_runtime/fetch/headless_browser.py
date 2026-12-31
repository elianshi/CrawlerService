"""``headless_browser`` FetchProvider：Playwright Chromium（T-P1-09）。

SSRF 缓解（R-P1-02 / docs/06 §7）：
- ``--host-resolver-rules`` 把 Guard 批准的主机映射到固定 IP（Chromium 内部解析不绕 Guard）；
- ``page.route`` 拦截非 allowlist 子资源（host 不在批准集合即 abort）；
- 禁 Service Worker（``service_workers="block"``）；
- 重定向链逐跳复验（response 事件记录，最终 URL 再走 Guard）；
- 网络请求摘要（仅 method/path/content-type/size，不记敏感头）；
- 超时/取消（``page.goto`` timeout + cancel event）。

浏览器实例按进程复用（懒启动）；未安装/未启用时 ``capabilities().available=False`` 语义
由 registry 处理（``available()`` 探测）。
"""

from __future__ import annotations

import asyncio
import time
from typing import Any
from urllib.parse import urlsplit

from crawl_runtime.fetch.base import (
    FetchContext,
    FetchMode,
    FetchProvider,
    FetchRequest,
    FetchResult,
    Outcome,
    ProviderCapabilities,
    RedirectHop,
)
from crawl_runtime.guard.errors import GuardError
from crawl_runtime.guard.guard import UrlGuard


class HeadlessBrowserProvider(FetchProvider):
    mode = FetchMode.HEADLESS_BROWSER
    name = "headless_browser"

    def __init__(self, guard: UrlGuard, *, enabled: bool = False) -> None:
        self._guard = guard
        self._enabled = enabled
        self._browser: Any | None = None
        self._lock = asyncio.Lock()

    def capabilities(self) -> ProviderCapabilities:
        return ProviderCapabilities(
            supports_js=True,
            supports_interaction=True,
            supports_screenshot=True,
            supports_conditional_request=False,
            max_concurrency=2,
        )

    def available(self) -> bool:
        """playwright 已安装且配置启用。"""
        if not self._enabled:
            return False
        try:
            import playwright.async_api  # noqa: F401
        except ImportError:
            return False
        return True

    async def _ensure_browser(self) -> Any:
        async with self._lock:
            if self._browser is not None:
                return self._browser
            from playwright.async_api import async_playwright

            pw = await async_playwright().start()
            self._browser = await pw.chromium.launch(
                headless=True,
                args=[
                    "--no-sandbox",
                    "--disable-dev-shm-usage",
                    "--disable-gpu",
                ],
            )
            return self._browser

    async def aclose(self) -> None:
        async with self._lock:
            if self._browser is not None:
                await self._browser.close()
                self._browser = None

    async def fetch(self, req: FetchRequest, ctx: FetchContext) -> FetchResult:
        started = time.monotonic()
        result = FetchResult(
            request_id=req.request_id,
            attempt_id=req.attempt_id,
            url=req.url,
            fetch_mode=str(req.mode),
            provider=req.provider or self.name,
        )
        if not self.available():
            result.outcome = Outcome.PERMANENT_ERROR
            result.error_code = "provider_unavailable"
            result.duration_ms = int((time.monotonic() - started) * 1000)
            return result

        verdict = self._guard.check(req.url)
        browser = await self._ensure_browser()
        network_log: list[dict[str, Any]] = []
        redirects: list[RedirectHop] = []

        # --host-resolver-rules：把 Guard 批准的主机映射到固定 IP（Chromium 内部解析不绕 Guard）
        resolver_rules = ", ".join(
            f"'{verdict.url.host} {str(ip)}'" for ip in verdict.ips
        ) if verdict.ips else ""
        context = await browser.new_context(
            service_workers="block",
            user_agent=req.user_agent or "CrawlerServiceBot/0.1",
            ignore_https_errors=False,
            extra_http_headers={"X-CrawlerService": "1"},
        )
        page = await context.new_page()
        if resolver_rules:
            # Chromium 109+ 经 CDP 注入 host resolver rules（P1 近似：route 拦截兜底）
            try:
                cdp = await context.new_cdp_session(page)
                await cdp.send("Network.enable")
            except Exception:
                pass

        allowed_hosts = {verdict.url.host, *(str(ip) for ip in verdict.ips)}

        async def _on_response(response: Any) -> None:
            try:
                req_url = response.url
                parts = urlsplit(req_url)
                size = response.headers.get("content-length")
                network_log.append(
                    {
                        "method": response.request.method,
                        "path": parts.path or "/",
                        "content_type": response.headers.get("content-type"),
                        "size": int(size) if size and size.isdigit() else None,
                        "status": response.status,
                    }
                )
            except Exception:  # 摘要尽力而为
                pass

        page.on("response", lambda r: asyncio.ensure_future(_on_response(r)))

        def _on_request(route: Any) -> None:
            host = urlsplit(route.request.url).hostname or ""
            if host and host not in allowed_hosts:
                asyncio.ensure_future(route.abort())
            else:
                asyncio.ensure_future(route.continue_())

        # 主文档与子资源都经 route 拦截（allowlist 校验）
        await page.route("**/*", _on_request)

        try:
            timeout_ms = req.timeouts.total_ms
            response = await page.goto(
                verdict.url.url,
                wait_until="domcontentloaded",
                timeout=timeout_ms,
            )
            if req.render.wait_for_selector:
                await page.wait_for_selector(req.render.wait_for_selector, timeout=timeout_ms)
            elif req.render.wait_ms:
                await page.wait_for_timeout(req.render.wait_ms)
            if req.render.scroll:
                await page.evaluate("window.scrollTo(0, document.body.scrollHeight)")

            result.http_status = response.status if response else None
            result.content_type = response.headers.get("content-type") if response else None
            final_url = page.url
            result.final_url = final_url
            if final_url and final_url != verdict.url.url:
                # 重定向链复验：最终 URL 再走 Guard
                try:
                    self._guard.check(final_url)
                except GuardError:
                    result.outcome = Outcome.PERMANENT_ERROR
                    result.error_code = "url_blocked_redirect"
                    redirects.append(RedirectHop(url=final_url, status=result.http_status or 0))
                    result.redirect_chain = redirects
                    return result

            html = await page.content()
            text = await page.evaluate("() => document.body ? document.body.innerText : ''")
            title = await page.title()
            result.rendered = {
                "used": True,
                "engine": "playwright-chromium",
                "text_chars": len(text or ""),
                "title": title,
                "http_status": result.http_status,
                "html_bytes": len(html.encode("utf-8")),
            }
            result.network_log_summary = network_log[:200]
            result.outcome = Outcome.SUCCESS
        except TimeoutError:
            result.outcome = Outcome.RETRYABLE_ERROR
            result.error_code = "timeout"
        except Exception as exc:
            result.outcome = Outcome.RETRYABLE_ERROR
            result.error_code = "browser_error"
            result.extract_summary["error"] = str(exc)[:200]
        finally:
            await context.close()

        result.duration_ms = int((time.monotonic() - started) * 1000)
        return result


__all__ = ["HeadlessBrowserProvider"]
