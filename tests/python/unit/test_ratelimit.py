"""限速单元测试：令牌桶/并发槽/退避逻辑（无 Redis 时用 FakeRedis）。

集成版（真实 Redis 跨进程）见 tests/integration/test_ratelimit_redis.py。
"""

from __future__ import annotations

import asyncio

import pytest

from crawl_runtime.ratelimit.token_bucket import (
    AcquireResult,
    RateLimiter,
    RateLimitPolicy,
    RateLimitUnavailable,
)
from tests.python.helpers import FakeRedis


@pytest.fixture
def limiter() -> RateLimiter:
    return RateLimiter(FakeRedis(), system_max_rps=1.0, system_max_concurrency=1)


def test_acquire_returns_result(limiter: RateLimiter) -> None:
    async def _run() -> AcquireResult:
        return await limiter.acquire(
            "example.com", RateLimitPolicy(delay_ms=1000, concurrency=1, max_rps=1.0)
        )

    result = asyncio.get_event_loop().run_until_complete(_run())
    assert isinstance(result, AcquireResult)
    assert result.waited_ms >= 0


def test_retry_after_backoff(limiter: RateLimiter) -> None:
    """429 + Retry-After：写退避；后续 acquire 直接返回退避等待。"""
    redis = FakeRedis()
    lim = RateLimiter(redis)

    async def _run() -> tuple[AcquireResult, AcquireResult]:
        await lim.note_retry_after("example.com", 5)
        first = await lim.acquire("example.com", RateLimitPolicy())
        second = await lim.acquire("example.com", RateLimitPolicy())
        return first, second

    first, second = asyncio.get_event_loop().run_until_complete(_run())
    assert first.retry_after_ms == 5000
    assert second.retry_after_ms == 5000


def test_backoff_capped(limiter: RateLimiter) -> None:
    """Retry-After 上限 300s。"""
    async def _run() -> AcquireResult:
        await limiter.note_retry_after("example.com", 9999)
        return await limiter.acquire("example.com", RateLimitPolicy())

    result = asyncio.get_event_loop().run_until_complete(_run())
    assert result.retry_after_ms == 300_000


def test_policy_clamped_to_system_limits() -> None:
    """计划只能收紧：max_rps/concurrency 受系统上限约束。"""
    redis = FakeRedis()
    lim = RateLimiter(redis, system_max_rps=1.0, system_max_concurrency=1)
    pol = RateLimitPolicy(delay_ms=100, concurrency=8, max_rps=10.0)
    clamped = lim._clamp(pol)  # noqa: SLF001
    assert clamped.max_rps == 1.0
    assert clamped.concurrency == 1
    assert clamped.delay_ms >= 1000


def test_redis_unavailable_fail_closed() -> None:
    import redis.exceptions

    class BrokenRedis:
        async def eval(self, *args: object) -> list[object]:
            raise redis.exceptions.ConnectionError("down")

        async def get(self, *args: object) -> None:
            raise redis.exceptions.ConnectionError("down")

    lim = RateLimiter(BrokenRedis())  # type: ignore[arg-type]

    async def _run() -> None:
        with pytest.raises(RateLimitUnavailable):
            await lim.acquire("example.com", RateLimitPolicy())

    asyncio.get_event_loop().run_until_complete(_run())
