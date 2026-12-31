"""``http`` FetchProvider：httpx 经 Guard 固定 IP（T-P1-09）。

- 关闭自动重定向（手动逐跳 ≤5，每跳复验 Guard）与自动解压（自管流式计数）；
- ETag/Last-Modified 条件头（304 → ``not_modified``）；
- 大小上限（压缩/解压双预算）、超时、编码检测；
- robots 与限速在调用方（fetch 编排层）检查后写入结果。
"""

from __future__ import annotations

import gzip
import time
import zlib
from typing import Any

import httpx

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
from crawl_runtime.guard.errors import GuardError, GuardReason
from crawl_runtime.guard.guard import UrlGuard
from crawl_runtime.guard.response_limits import ResponseBudget, check_content_type, detect_encoding


class HttpFetchProvider(FetchProvider):
    mode = FetchMode.HTTP
    name = "http"

    def __init__(self, guard: UrlGuard) -> None:
        self._guard = guard

    def capabilities(self) -> ProviderCapabilities:
        return ProviderCapabilities(
            supports_js=False,
            supports_interaction=False,
            supports_screenshot=False,
            supports_conditional_request=True,
            max_concurrency=4,
        )

    async def fetch(self, req: FetchRequest, ctx: FetchContext) -> FetchResult:
        started = time.monotonic()
        result = FetchResult(
            request_id=req.request_id,
            attempt_id=req.attempt_id,
            url=req.url,
            fetch_mode=str(req.mode),
            provider=req.provider or self.name,
        )
        verdict = self._guard.check(req.url)
        client = self._guard.client_for(
            verdict,
            timeout=httpx.Timeout(
                connect=req.timeouts.connect_ms / 1000,
                read=req.timeouts.read_ms / 1000,
                write=req.timeouts.read_ms / 1000,
                pool=req.timeouts.total_ms / 1000,
            ),
            follow_redirects=False,
            headers={"Accept-Encoding": "gzip, deflate"},
        )
        try:
            async with client:
                await self._fetch_with_redirects(req, ctx, client, verdict.url.url, result, started)
        except GuardError as exc:
            result.outcome = (
                Outcome.PERMANENT_ERROR if exc.reason in _PERMANENT_REASONS else Outcome.RETRYABLE_ERROR
            )
            result.error_code = str(exc.reason)
        except httpx.TimeoutException:
            result.outcome = Outcome.RETRYABLE_ERROR
            result.error_code = "timeout"
        except httpx.HTTPError as exc:
            result.outcome = Outcome.RETRYABLE_ERROR
            result.error_code = "connection_error"
            result.extract_summary["error"] = str(exc)
        result.duration_ms = int((time.monotonic() - started) * 1000)
        return result

    async def _fetch_with_redirects(
        self,
        req: FetchRequest,
        ctx: FetchContext,
        client: httpx.AsyncClient,
        url: str,
        result: FetchResult,
        started: float,
    ) -> None:
        current = url
        hops = 0
        while True:
            headers = dict(req.headers)
            if req.conditional.etag:
                headers["If-None-Match"] = req.conditional.etag
            if req.conditional.last_modified:
                headers["If-Modified-Since"] = req.conditional.last_modified
            request = client.build_request("GET", current, headers=headers)
            response = await client.send(request, stream=True)
            try:
                if response.status_code in (301, 302, 303, 307, 308):
                    location = response.headers.get("location")
                    await response.aclose()
                    if not location:
                        result.outcome = Outcome.PERMANENT_ERROR
                        result.error_code = "url_blocked_redirect"
                        return
                    hops += 1
                    if hops > req.limits.max_redirects:
                        result.outcome = Outcome.PERMANENT_ERROR
                        result.error_code = "redirect_limit"
                        result.redirect_chain.append(RedirectHop(url=current, status=response.status_code))
                        return
                    next_url = _resolve_location(current, location)
                    result.redirect_chain.append(RedirectHop(url=current, status=response.status_code))
                    # 逐跳复验 Guard（重定向目标重新走 1–3 步）
                    verdict = self._guard.check(next_url)
                    current = verdict.url.url
                    result.final_url = current
                    continue

                result.http_status = response.status_code
                result.content_type = response.headers.get("content-type")
                result.final_url = str(response.url)
                result.headers_allowed = {
                    k: response.headers[k]
                    for k in ("content-type", "etag", "last-modified", "cache-control", "content-encoding")
                    if k in response.headers
                }
                if response.status_code == 304:
                    result.outcome = Outcome.NOT_MODIFIED
                    return
                if not check_content_type(result.content_type):
                    result.outcome = Outcome.PERMANENT_ERROR
                    result.error_code = "content_type_rejected"
                    return

                budget = ResponseBudget(
                    max_bytes=req.limits.max_bytes,
                    max_decompressed_bytes=req.limits.max_decompressed_bytes,
                )
                body, encoding = await self._read_body(response, budget)
                result.bytes_received = budget.compressed
                result.decompressed_bytes = budget.decompressed
                result.encoding = encoding
                result.body_sha256 = _sha256(body)
                result.outcome = Outcome.SUCCESS
                result.extract_summary["body_preview_chars"] = min(len(body), 2000)
                result.extract_summary["body_bytes"] = len(body)
                # HTML 时带出正文供 extract 端点复用；文本类（robots/sitemap/
                # llms.txt 等）带出原文供分析编排器解析（大响应由对象存储承接，P2）
                ct = (result.content_type or "").lower()
                if "html" in ct:
                    result.extract_summary["body_html"] = body.decode(encoding, "replace")
                elif ct.startswith(("text/", "application/xml", "application/json")):
                    result.extract_summary["body_text"] = body.decode(encoding, "replace")
                return
            finally:
                await response.aclose()

    async def _read_body(self, response: httpx.Response, budget: ResponseBudget) -> tuple[bytes, str]:
        """流式读取 + 双预算计数；gzip/deflate 自管解压（关自动解压）。

        压缩体按 ``aiter_raw`` 计数、解压体按 ``aiter_bytes`` 计数（两个独立流）。
        """
        enc = (response.headers.get("content-encoding") or "").lower()
        raw_chunks: list[bytes] = []
        async for chunk in response.aiter_raw():
            budget.add_compressed(len(chunk))
            raw_chunks.append(chunk)
        raw = b"".join(raw_chunks)

        if enc == "gzip":
            body = gzip.decompress(raw)
        elif enc == "deflate":
            try:
                body = zlib.decompress(raw)
            except zlib.error:
                body = zlib.decompress(raw, -zlib.MAX_WBITS)
        else:
            body = raw
        budget.decompressed = len(body)
        if budget.decompressed > budget.max_decompressed_bytes:
            raise GuardError(
                GuardReason.DECOMPRESSED_TOO_LARGE,
                f"decompressed {budget.decompressed} > {budget.max_decompressed_bytes}",
            )
        header_cs = _charset_from_content_type(response.headers.get("content-type"))
        encoding = detect_encoding(header_cs, body[:4096])
        return body, encoding


_PERMANENT_REASONS = frozenset(
    {
        GuardReason.INVALID_URL,
        GuardReason.URL_REJECTED,
        GuardReason.BLOCKED_PRIVATE,
        GuardReason.BLOCKED_REDIRECT,
        GuardReason.REDIRECT_LIMIT,
        GuardReason.RESPONSE_TOO_LARGE,
        GuardReason.DECOMPRESSED_TOO_LARGE,
        GuardReason.CONTENT_TYPE_REJECTED,
    }
)


def _resolve_location(current: str, location: str) -> str:
    from urllib.parse import urljoin

    return urljoin(current, location)


def _charset_from_content_type(ct: str | None) -> str | None:
    if not ct:
        return None
    for part in ct.split(";")[1:]:
        part = part.strip()
        if part.lower().startswith("charset="):
            return part[len("charset=") :].strip().strip('"')
    return None


def _sha256(data: bytes) -> str:
    import hashlib

    return hashlib.sha256(data).hexdigest()


def _headers_snapshot(headers: httpx.Headers) -> dict[str, Any]:
    return {k: headers[k] for k in ("content-type", "etag", "last-modified", "cache-control") if k in headers}


__all__ = ["HttpFetchProvider", "_headers_snapshot"]
