"""fetch 编排层：Guard → robots → 限速 → provider → 结果（T-P1-08/09 接缝）。

``/internal/v1/fetch`` 与 P2 Streams worker 共用本层：
- robots 检查（``respect_robots``；拒绝 → ``skipped(robots_disallowed)``）；
- 限速 acquire（429/503 由调用方 ``note_retry_after`` 回报）；
- provider 分派（registry；``browser_fallback`` 回退）；
- 指标：``fetch_outcome_total`` / ``fetch_duration_ms`` / ``ratelimit_waited_ms``。
"""

from __future__ import annotations

import time
from urllib.parse import urlsplit

from crawl_runtime.fetch.base import (
    FetchContext,
    FetchMode,
    FetchRequest,
    FetchResult,
    Outcome,
    RobotsDecision,
)
from crawl_runtime.fetch.registry import ProviderRegistry
from crawl_runtime.guard.guard import UrlGuard
from crawl_runtime.observe.logging import get_logger
from crawl_runtime.observe.metrics import FETCH_DURATION, FETCH_OUTCOMES, RATE_LIMIT_WAITED
from crawl_runtime.robots.policy import RobotsPolicy

log = get_logger("fetch")


class FetchOrchestrator:
    def __init__(
        self,
        guard: UrlGuard,
        robots: RobotsPolicy,
        registry: ProviderRegistry,
        *,
        ratelimiter: object | None = None,
    ) -> None:
        self._guard = guard
        self._robots = robots
        self._registry = registry
        self._ratelimiter = ratelimiter

    async def fetch(self, req: FetchRequest) -> FetchResult:
        started = time.monotonic()
        verdict = self._guard.check(req.url)  # Guard 先行（拒绝即 400，无出站）
        host = urlsplit(verdict.url.url).hostname or verdict.url.host

        # robots（含重定向后最终 host 由 provider 复验；此处按入口 URL）
        if req.policy.respect_robots:
            rv = await self._robots.check(verdict.url.url)
            if rv.decision == RobotsDecision.DISALLOWED:
                result = FetchResult(
                    request_id=req.request_id,
                    attempt_id=req.attempt_id,
                    url=req.url,
                    final_url=verdict.url.url,
                    outcome=Outcome.SKIPPED,
                    error_code="robots_disallowed",
                    robots_decision=RobotsDecision.DISALLOWED,
                    fetch_mode=str(req.mode),
                    duration_ms=int((time.monotonic() - started) * 1000),
                )
                FETCH_OUTCOMES.add(outcome="skipped", reason="robots_disallowed")
                return result
            rv_decision = rv.decision
        else:
            rv_decision = RobotsDecision.NOT_CHECKED

        # 限速（Redis fail-closed）
        waited_ms = 0
        retry_after_ms: int | None = None
        slot_member: str | None = None
        if self._ratelimiter is not None:
            from crawl_runtime.ratelimit.token_bucket import (
                RateLimitPolicy,
                RateLimitUnavailable,
                RateLimitWaitTimeout,
            )

            policy = RateLimitPolicy(
                delay_ms=req.policy.per_host.delay_ms,
                concurrency=req.policy.per_host.concurrency,
                max_rps=req.policy.per_host.max_rps,
            )
            try:
                acq = await self._ratelimiter.acquire(host, policy)  # type: ignore[attr-defined]
                waited_ms = acq.waited_ms
                retry_after_ms = acq.retry_after_ms
                slot_member = acq.member
                RATE_LIMIT_WAITED.observe(float(waited_ms), host=host)
            except RateLimitWaitTimeout:
                result = FetchResult(
                    request_id=req.request_id,
                    attempt_id=req.attempt_id,
                    url=req.url,
                    outcome=Outcome.RETRYABLE_ERROR,
                    error_code="rate_limited",
                    robots_decision=rv_decision,
                    fetch_mode=str(req.mode),
                    rate_limit={"waited_ms": waited_ms, "retry_after_ms": retry_after_ms},
                    duration_ms=int((time.monotonic() - started) * 1000),
                )
                FETCH_OUTCOMES.add(outcome="retryable_error", reason="rate_limited")
                return result
            except RateLimitUnavailable as exc:
                log.warning("ratelimit_unavailable", host=host, error=str(exc))
                result = FetchResult(
                    request_id=req.request_id,
                    attempt_id=req.attempt_id,
                    url=req.url,
                    outcome=Outcome.RETRYABLE_ERROR,
                    error_code="rate_limit_unavailable",
                    robots_decision=rv_decision,
                    fetch_mode=str(req.mode),
                    duration_ms=int((time.monotonic() - started) * 1000),
                )
                FETCH_OUTCOMES.add(outcome="retryable_error", reason="rate_limit_unavailable")
                return result

        provider = self._registry.resolve(req.mode, browser_fallback=req.browser_fallback)
        if provider is None:
            result = FetchResult(
                request_id=req.request_id,
                attempt_id=req.attempt_id,
                url=req.url,
                outcome=Outcome.PERMANENT_ERROR,
                error_code="provider_unavailable",
                robots_decision=rv_decision,
                fetch_mode=str(req.mode),
                duration_ms=int((time.monotonic() - started) * 1000),
            )
            FETCH_OUTCOMES.add(outcome="permanent_error", reason="provider_unavailable")
            return result

        ctx = FetchContext(guard_ips=tuple(str(ip) for ip in verdict.ips))
        result = await provider.fetch(req, ctx)
        result.robots_decision = result.robots_decision or rv_decision
        result.rate_limit.waited_ms = waited_ms
        result.rate_limit.retry_after_ms = retry_after_ms
        if result.duration_ms == 0:
            result.duration_ms = int((time.monotonic() - started) * 1000)

        # 释放并发槽（T-P1-14）：fetch 完成后 release，失败容忍（租约 TTL 兜底）。
        if slot_member is not None:
            await self._ratelimiter.release(host, slot_member)  # type: ignore[union-attr]

        FETCH_OUTCOMES.add(outcome=str(result.outcome), reason=result.error_code or "ok")
        FETCH_DURATION.observe(float(result.duration_ms), mode=str(req.mode))
        return result


__all__ = ["FetchOrchestrator", "FetchMode"]
