"""依赖注入：Settings / UrlGuard / RobotsPolicy / ProviderRegistry / FetchOrchestrator / Redis。

P1 单实例：对象在 app.state 上构建一次；P2 Worker 复用同合同。
"""

from __future__ import annotations

from dataclasses import dataclass

import redis.asyncio as aioredis

from crawl_runtime.config import Settings
from crawl_runtime.fetch.orchestrator import FetchOrchestrator
from crawl_runtime.fetch.registry import ProviderRegistry
from crawl_runtime.guard.guard import UrlGuard
from crawl_runtime.ratelimit.token_bucket import RateLimiter
from crawl_runtime.robots.policy import RobotsPolicy


@dataclass
class Services:
    settings: Settings
    guard: UrlGuard
    robots: RobotsPolicy
    registry: ProviderRegistry
    orchestrator: FetchOrchestrator
    redis: aioredis.Redis[bytes] | None = None
    ratelimiter: RateLimiter | None = None


def build_services(settings: Settings, *, redis_client: aioredis.Redis[bytes] | None = None) -> Services:
    guard = UrlGuard(settings)
    redis = redis_client
    ratelimiter: RateLimiter | None = None
    if redis is not None and settings.ratelimit_enabled:
        ratelimiter = RateLimiter(
            redis,
            backoff_max_s=settings.ratelimit_backoff_max_s,
            wait_timeout_ms=settings.ratelimit_wait_timeout_ms,
        )
    robots = RobotsPolicy(guard, settings, redis_client=redis)
    registry = ProviderRegistry(guard, settings)
    orchestrator = FetchOrchestrator(guard, robots, registry, ratelimiter=ratelimiter)
    return Services(
        settings=settings,
        guard=guard,
        robots=robots,
        registry=registry,
        orchestrator=orchestrator,
        redis=redis,
        ratelimiter=ratelimiter,
    )


__all__ = ["Services", "build_services"]
