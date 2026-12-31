"""FetchProvider(http) 集成用例：正常/重定向/超限/取消（T-P1-09）。"""

from __future__ import annotations

import gzip
import httpx

from crawl_runtime.config import Settings
from crawl_runtime.fetch.base import (
    ConditionalHeaders,
    FetchRequest,
    Limits,
    Outcome,
)
from crawl_runtime.fetch.http import HttpFetchProvider
from crawl_runtime.guard.guard import UrlGuard
from crawl_runtime.robots.policy import RobotsPolicy
from tests.conftest import make_settings
from tests.helpers import MirrorSite


def _settings(**kw: object) -> Settings:
    return make_settings(**kw)


def test_fetch_success_plain() -> None:
    site = MirrorSite({"/page": (200, "text/html", {}, b"<html><body><p>hello</p></body></html>")}).start()
    try:
        s = _settings(guard_test_allowlist=f"127.0.0.1:{site.port}")
        guard = UrlGuard(s)
        provider = HttpFetchProvider(guard)
        result = guard_check_fetch(guard, provider, site.url("/page"))
        assert result.outcome == Outcome.SUCCESS
        assert result.http_status == 200
        assert result.body_sha256 is not None
        assert result.bytes_received > 0
        assert "hello" in (result.extract_summary.get("body_html") or "")
    finally:
        site.stop()


def test_fetch_success_with_etag_not_modified() -> None:
    site = MirrorSite(
        {
            "/page": (
                200,
                "text/plain",
                {"ETag": '"v1"'},
                b"version one",
            )
        }
    ).start()
    try:
        s = _settings(guard_test_allowlist=f"127.0.0.1:{site.port}")
        guard = UrlGuard(s)
        provider = HttpFetchProvider(guard)
        # 首次获取 ETag
        first = guard_check_fetch(guard, provider, site.url("/page"))
        assert first.outcome == Outcome.SUCCESS
        etag = first.headers_allowed.get("ETag") or first.headers_allowed.get("etag")
        assert etag == '"v1"'
        # 条件请求 304 → not_modified
        cond = FetchRequest(
            url=site.url("/page"),
            conditional=ConditionalHeaders(etag='"v1"'),
        )
        second = provider_fetch(provider, cond)
        assert second.outcome == Outcome.NOT_MODIFIED
    finally:
        site.stop()


def test_fetch_redirect_chain() -> None:
    routes = {
        "/a": (301, "text/html", {"Location": "/b"}, b""),
        "/b": (302, "text/html", {"Location": "/c"}, b""),
        "/c": (200, "text/html", {}, b"<html><body>final</body></html>"),
    }
    site = MirrorSite(routes).start()
    try:
        s = _settings(guard_test_allowlist=f"127.0.0.1:{site.port}")
        guard = UrlGuard(s)
        provider = HttpFetchProvider(guard)
        result = guard_check_fetch(guard, provider, site.url("/a"))
        assert result.outcome == Outcome.SUCCESS
        assert [hop.status for hop in result.redirect_chain] == [301, 302]
        assert result.final_url is not None and result.final_url.endswith("/c")
        assert "final" in (result.extract_summary.get("body_html") or "")
    finally:
        site.stop()


def test_fetch_redirect_limit() -> None:
    routes: dict[str, tuple[int, str, dict[str, str], bytes]] = {}
    for i in range(8):
        routes[f"/r{i}"] = (302, "text/plain", {"Location": f"/r{i + 1}"}, b"")
    routes["/r8"] = (200, "text/plain", {}, b"end")
    site = MirrorSite(routes).start()
    try:
        s = _settings(guard_test_allowlist=f"127.0.0.1:{site.port}")
        guard = UrlGuard(s)
        provider = HttpFetchProvider(guard)
        result = guard_check_fetch(guard, provider, site.url("/r0"))
        assert result.outcome == Outcome.PERMANENT_ERROR
        assert result.error_code == "redirect_limit"
    finally:
        site.stop()


def test_fetch_response_too_large() -> None:
    big = b"x" * (3 * 1024 * 1024)
    site = MirrorSite({"/big": (200, "text/plain", {}, big)}).start()
    try:
        s = _settings(guard_test_allowlist=f"127.0.0.1:{site.port}")
        guard = UrlGuard(s)
        provider = HttpFetchProvider(guard)
        req = FetchRequest(url=site.url("/big"), limits=Limits(max_bytes=1024 * 1024))
        result = provider_fetch(provider, req)
        assert result.outcome == Outcome.PERMANENT_ERROR
        assert result.error_code == "response_too_large"
    finally:
        site.stop()


def test_fetch_decompressed_too_large() -> None:
    big_raw = b"y" * (2 * 1024 * 1024)
    body = gzip.compress(big_raw)
    site = MirrorSite(
        {"/big.gz": (200, "text/plain", {"Content-Encoding": "gzip"}, body)}
    ).start()
    try:
        s = _settings(guard_test_allowlist=f"127.0.0.1:{site.port}")
        guard = UrlGuard(s)
        provider = HttpFetchProvider(guard)
        req = FetchRequest(url=site.url("/big.gz"), limits=Limits(max_decompressed_bytes=1024 * 1024))
        result = provider_fetch(provider, req)
        assert result.outcome == Outcome.PERMANENT_ERROR
        assert result.error_code == "decompressed_too_large"
    finally:
        site.stop()


def test_fetch_404_permanent_error() -> None:
    site = MirrorSite({"/nope": (404, "text/plain", {}, b"")}).start()
    try:
        s = _settings(guard_test_allowlist=f"127.0.0.1:{site.port}")
        guard = UrlGuard(s)
        provider = HttpFetchProvider(guard)
        result = guard_check_fetch(guard, provider, site.url("/nope"))
        assert result.outcome == Outcome.PERMANENT_ERROR
        assert result.http_status == 404
    finally:
        site.stop()


def test_fetch_500_retryable_error() -> None:
    site = MirrorSite({"/err": (500, "text/plain", {}, b"")}).start()
    try:
        s = _settings(guard_test_allowlist=f"127.0.0.1:{site.port}")
        guard = UrlGuard(s)
        provider = HttpFetchProvider(guard)
        result = guard_check_fetch(guard, provider, site.url("/err"))
        assert result.outcome == Outcome.RETRYABLE_ERROR
        assert result.http_status == 500
    finally:
        site.stop()


def test_fetch_encoding_detection() -> None:
    html = "<html><body><p>中文内容</p></body></html>"
    body = html.encode("gbk")
    site = MirrorSite(
        {"/gbk": (200, "text/html", {"Content-Type": "text/html; charset=gbk"}, body)}
    ).start()
    try:
        s = _settings(guard_test_allowlist=f"127.0.0.1:{site.port}")
        guard = UrlGuard(s)
        provider = HttpFetchProvider(guard)
        result = guard_check_fetch(guard, provider, site.url("/gbk"))
        assert result.outcome == Outcome.SUCCESS
        assert result.encoding and "gb" in result.encoding.lower()
        assert "中文内容" in (result.extract_summary.get("body_html") or "")
    finally:
        site.stop()


def test_fetch_403_blocked_signal() -> None:
    site = MirrorSite({"/forbidden": (403, "text/html", {}, b"<html>denied</html>")}).start()
    try:
        s = _settings(guard_test_allowlist=f"127.0.0.1:{site.port}")
        guard = UrlGuard(s)
        provider = HttpFetchProvider(guard)
        result = guard_check_fetch(guard, provider, site.url("/forbidden"))
        assert result.outcome == Outcome.PERMANENT_ERROR
        assert result.http_status == 403
    finally:
        site.stop()


# ── 辅助 ──


def guard_check_fetch(guard: UrlGuard, provider: HttpFetchProvider, url: str) -> object:
    import asyncio

    req = FetchRequest(url=url)
    return asyncio.get_event_loop().run_until_complete(
        _fetch_with_check(guard, provider, req)
    )


def provider_fetch(provider: HttpFetchProvider, req: FetchRequest) -> object:
    import asyncio

    return asyncio.get_event_loop().run_until_complete(provider.fetch(req, _ctx()))


def _ctx() -> object:
    from crawl_runtime.fetch.base import FetchContext

    return FetchContext(guard_ips=("127.0.0.1",))


async def _fetch_with_check(
    guard: UrlGuard, provider: HttpFetchProvider, req: FetchRequest
) -> object:
    verdict = guard.check(req.url)
    return await provider.fetch(req, _ctx_for(verdict))


def _ctx_for(verdict: object) -> object:
    from crawl_runtime.fetch.base import FetchContext

    ips = tuple(str(ip) for ip in getattr(verdict, "ips", ()))
    return FetchContext(guard_ips=ips)


def test_httpx_uses_pinned_client() -> None:
    """固定 IP client：connect 走 pin 表（Guard 已校验）。"""
    from crawl_runtime.fetch.base import FetchContext

    site = MirrorSite({"/page": (200, "text/plain", {}, b"pinned")}).start()
    try:
        s = _settings(guard_test_allowlist=f"127.0.0.1:{site.port}")
        guard = UrlGuard(s)
        verdict = guard.check(site.url("/page"))
        client = guard.client_for(verdict, follow_redirects=False)
        async def _get() -> str:
            async with client:
                r = await client.get(site.url("/page"))
                return r.text
        text = __import__("asyncio").get_event_loop().run_until_complete(_get())
        assert text == "pinned"
    finally:
        site.stop()