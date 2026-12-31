"""限速 + orchestrator 集成：令牌桶等待、并发槽、Retry-After、fail-closed。"""

from __future__ import annotations

import asyncio

from crawl_runtime.config import Settings
from crawl_runtime.fetch.base import FetchRequest, Outcome
from crawl_runtime.fetch.orchestrator import FetchOrchestrator
from crawl_runtime.fetch.registry import ProviderRegistry
from crawl_runtime.guard.guard import UrlGuard
from crawl_runtime.ratelimit.token_bucket import (
    RateLimiter,
    RateLimitPolicy,
    RateLimitUnavailable,
)
from crawl_runtime.robots.policy import RobotsPolicy

from tests.python.conftest import make_settings
from tests.python.helpers import FakeRedis, MirrorSite


def _make_orchestrator(
    *,
    ratelimit_enabled: bool = True,
    wait_timeout_ms: int = 5000,
    allowlist: str | None = None,
) -> tuple[FetchOrchestrator, FakeRedis]:
    kw: dict[str, object] = {"guard_test_allowlist": allowlist} if allowlist else {}
    s = make_settings(
        ratelimit_enabled=ratelimit_enabled, wait_timeout_ms=wait_timeout_ms, **kw
    )
    guard = UrlGuard(s)
    robots = RobotsPolicy(guard, s)
    registry = ProviderRegistry(guard, s)
    redis = FakeRedis()
    limiter = RateLimiter(redis, backoff_max_s=300, wait_timeout_ms=wait_timeout_ms)
    orch = FetchOrchestrator(guard, robots, registry, ratelimiter=limiter)
    return orch, redis


def test_orchestrator_with_ratelimiter_succeeds() -> None:
    """带限速的 orchestrator：首抓成功、无等待。"""
    site = MirrorSite({"/page": (200, "text/html", {}, b"<html>hi</html>")}).start()
    try:
        orch, _ = _make_orchestrator(allowlist=f"127.0.0.1:{site.port}")
        result = asyncio.get_event_loop().run_until_complete(
            orch.fetch(FetchRequest(url=site.url("/page")))
        )
        assert result.outcome == Outcome.SUCCESS
        assert result.rate_limit.waited_ms == 0
    finally:
        site.stop()


def test_orchestrator_releases_slot_between_fetches() -> None:
    """T-P1-14 回归①：同 host 连续两次 fetch，第二次 waited_ms 不占满预算。

    机制：orchestrator 用 per_host 默认策略（concurrency=1、max_rps=1.0）经
    RateLimiter 限速（system_max_rps=1.0 不放大）。桶容量 1，第二次 fetch 必然
    等桶补令牌（两次 fetch 间隔 <1s 时 elapsed 已补部分令牌，故 waited_ms 为
    (0, 1000) 内的正值）。并发槽若不释放，槽满需反复轮询直至超预算；release
    生效后槽立即空闲，第二次只等桶补令牌（<1s）且成功返回。
    """
    site = MirrorSite({"/page": (200, "text/html", {}, b"<html>hi</html>")}).start()
    try:
        from crawl_runtime.fetch.base import FetchPolicy, PerHostPolicy

        s = make_settings(guard_test_allowlist=f"127.0.0.1:{site.port}")
        guard = UrlGuard(s)
        robots = RobotsPolicy(guard, s)
        registry = ProviderRegistry(guard, s)
        redis = FakeRedis()
        # 桶容量 = max(1, concurrency)；max_rps=1.0 → 补 1 令牌 1000ms。
        # 预算取 2000ms：容纳桶补令牌（≈1000ms）+ 槽轮询余量；
        # - 未 release：槽满需等 TTL，且桶等待（≥1000ms）在预算内会反复轮询
        #   → 最终 RateLimitWaitTimeout 或 waited_ms 显著放大 → retryable_error；
        # - 已 release：槽立即空闲，只等桶补令牌（≈1000ms）→ success。
        # 2000ms 同时远小于"未 release 时槽满反复等待"的放大值，保持判别力。
        limiter = RateLimiter(
            redis,
            backoff_max_s=300,
            wait_timeout_ms=2000,
            system_max_rps=1.0,
            system_max_concurrency=1,
        )
        orch = FetchOrchestrator(guard, robots, registry, ratelimiter=limiter)
        req = FetchRequest(
            url=site.url("/page"),
            policy=FetchPolicy(
                per_host=PerHostPolicy(concurrency=1, delay_ms=1000, max_rps=1.0),
                respect_robots=False,
            ),
        )

        r1 = asyncio.get_event_loop().run_until_complete(orch.fetch(req))
        assert r1.outcome == Outcome.SUCCESS
        # 槽已释放：ZSET 中无残留条目
        host = f"127.0.0.1:{site.port}"
        slot_key = f"cs.rl:conc:{host}"
        assert redis._zsets.get(slot_key, {}) == {}, "release 后并发槽应已清空"

        r2 = asyncio.get_event_loop().run_until_complete(orch.fetch(req))
        assert r2.outcome == Outcome.SUCCESS
        # 关键断言：槽路径未占满预算——第二次只是桶补令牌，而非槽满等待。
        # 两次 fetch 间隔 <1s 时 elapsed 已补部分令牌，故 waited_ms 为
        # (0, 1000) 区间内的正值；未 release 时会反复轮询直至超时（>=2000）。
        assert 0 < r2.rate_limit.waited_ms < 1000, (
            "第二次应只等桶补令牌（<1s），而非槽满等待"
        )
    finally:
        site.stop()


def test_orchestrator_release_failure_does_not_break_fetch() -> None:
    """T-P1-14 回归②：release 抛 redis_exc.ConnectionError 时 fetch 结果不受影响。"""

    import redis.exceptions as redis_exc

    class ReleaseFailRedis:
        """eval 先正常（acquire 成功），release 的 ZREM eval 抛错。"""

        def __init__(self) -> None:
            self._inner = FakeRedis()

        async def eval(self, script: str, numkeys: int, *args: object) -> list[object]:
            if "ZREM" in script and "ZREMRANGEBYSCORE" not in script:
                # release 脚本（无 ZREMRANGEBYSCORE 前导）→ 模拟连接故障
                raise redis_exc.ConnectionError("release down")
            return await self._inner.eval(script, numkeys, *args)

        async def get(self, key: str) -> str | None:
            return await self._inner.get(key)

        async def set(self, key: str, value: str, ex: int | None = None) -> bool:
            return await self._inner.set(key, value, ex=ex)

        async def ping(self) -> bool:
            return True

    site = MirrorSite({"/page": (200, "text/html", {}, b"<html>hi</html>")}).start()
    try:
        s = make_settings(guard_test_allowlist=f"127.0.0.1:{site.port}")
        guard = UrlGuard(s)
        robots = RobotsPolicy(guard, s)
        registry = ProviderRegistry(guard, s)
        limiter = RateLimiter(
            ReleaseFailRedis(), backoff_max_s=300, wait_timeout_ms=5000
        )  # type: ignore[arg-type]
        orch = FetchOrchestrator(guard, robots, registry, ratelimiter=limiter)
        result = asyncio.get_event_loop().run_until_complete(
            orch.fetch(FetchRequest(url=site.url("/page")))
        )
        # release 失败被容忍：fetch 结果照常返回（fail-tolerant）
        assert result.outcome == Outcome.SUCCESS
    finally:
        site.stop()


def test_ratelimiter_first_acquire_no_wait() -> None:
    redis = FakeRedis()
    limiter = RateLimiter(redis, backoff_max_s=300, wait_timeout_ms=1000)
    res = asyncio.get_event_loop().run_until_complete(
        limiter.acquire(
            "example.com", RateLimitPolicy(delay_ms=0, concurrency=2, max_rps=10.0)
        )
    )
    assert res.waited_ms == 0


def test_ratelimiter_bucket_drip() -> None:
    """令牌桶容量 1、速率 1/s：第二次桶空需等待（wait_ms>0）。

    注：桶容量 = max(1, concurrency)（与真实 Lua 的 capacity 参数一致），
    故 concurrency=1 即容量 1；补 1 令牌需 1000ms，预算 5000ms 足够。
    """
    redis = FakeRedis()
    limiter = RateLimiter(redis, backoff_max_s=300, wait_timeout_ms=5000)
    pol = RateLimitPolicy(delay_ms=0, concurrency=1, max_rps=1.0)
    first = asyncio.get_event_loop().run_until_complete(
        limiter.acquire("slow.example.com", pol)
    )
    assert first.waited_ms == 0
    second = asyncio.get_event_loop().run_until_complete(
        limiter.acquire("slow.example.com", pol)
    )
    assert second.waited_ms > 0


def test_ratelimiter_retry_after_backoff() -> None:
    redis = FakeRedis()
    limiter = RateLimiter(redis, backoff_max_s=300, wait_timeout_ms=5000)
    asyncio.get_event_loop().run_until_complete(
        limiter.note_retry_after("retry.example.com", 2000)
    )
    res = asyncio.get_event_loop().run_until_complete(
        limiter.acquire(
            "retry.example.com",
            RateLimitPolicy(delay_ms=0, concurrency=2, max_rps=10.0),
        )
    )
    # note_retry_after 单位为秒（429/Retry-After 语义）；backoff 上限 300s
    assert res.waited_ms == 300000
    assert res.retry_after_ms == 300000


def test_ratelimiter_fail_closed_on_redis_error() -> None:
    import redis.exceptions as redis_exc

    class BrokenRedis:
        async def eval(self, *args: object) -> list[object]:
            raise redis_exc.ConnectionError("redis down")

        async def get(self, key: str) -> str | None:
            raise redis_exc.ConnectionError("redis down")

        async def set(self, key: str, value: str, ex: int | None = None) -> bool:
            raise redis_exc.ConnectionError("redis down")

        async def ping(self) -> bool:
            return True

    limiter = RateLimiter(BrokenRedis(), backoff_max_s=300, wait_timeout_ms=500)  # type: ignore[arg-type]
    try:
        asyncio.get_event_loop().run_until_complete(
            limiter.acquire(
                "example.com", RateLimitPolicy(delay_ms=0, concurrency=1, max_rps=1.0)
            )
        )
        failed = False
    except RateLimitUnavailable:
        failed = True
    assert failed


def test_ratelimiter_wait_timeout() -> None:
    """桶耗尽且等待超时 → RateLimitWaitTimeout。"""
    redis = FakeRedis()
    # max_rps=0.1 → 每补 1 令牌需 10s；wait_timeout_ms=10ms 下第二次必超时
    # （waited=0 后单次 sleep 10s > deadline；累计 waited+wait_ms > 预算即抛）
    limiter = RateLimiter(redis, backoff_max_s=300, wait_timeout_ms=10)
    asyncio.get_event_loop().run_until_complete(
        limiter.acquire(
            "tight.example.com", RateLimitPolicy(delay_ms=0, concurrency=1, max_rps=0.1)
        )
    )
    from crawl_runtime.ratelimit.token_bucket import RateLimitWaitTimeout

    try:
        asyncio.get_event_loop().run_until_complete(
            limiter.acquire(
                "tight.example.com",
                RateLimitPolicy(delay_ms=0, concurrency=1, max_rps=0.1),
            )
        )
        raised = False
    except RateLimitWaitTimeout:
        raised = True
    assert raised


def test_ratelimit_unavailable_error_code() -> None:
    """orchestrator：Redis 故障 → retryable_error(rate_limit_unavailable)。"""

    import redis.exceptions as redis_exc

    class BrokenRedis:
        async def eval(self, *args: object) -> list[object]:
            raise redis_exc.ConnectionError("redis down")

        async def get(self, key: str) -> str | None:
            raise redis_exc.ConnectionError("redis down")

        async def set(self, key: str, value: str, ex: int | None = None) -> bool:
            raise redis_exc.ConnectionError("redis down")

        async def ping(self) -> bool:
            return True

    site = MirrorSite({"/page": (200, "text/html", {}, b"<html>hi</html>")}).start()
    try:
        s = make_settings(guard_test_allowlist=f"127.0.0.1:{site.port}")
        guard = UrlGuard(s)
        robots = RobotsPolicy(guard, s)
        registry = ProviderRegistry(guard, s)
        limiter = RateLimiter(BrokenRedis(), backoff_max_s=300, wait_timeout_ms=500)  # type: ignore[arg-type]
        orch = FetchOrchestrator(guard, robots, registry, ratelimiter=limiter)
        result = asyncio.get_event_loop().run_until_complete(
            orch.fetch(FetchRequest(url=site.url("/page")))
        )
        assert result.outcome == Outcome.RETRYABLE_ERROR
        assert result.error_code == "rate_limit_unavailable"
    finally:
        site.stop()


def test_settings_wait_timeout_default() -> None:
    s = Settings(app_env="test")
    assert s.ratelimit_wait_timeout_ms > 0
