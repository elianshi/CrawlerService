"""pytest 共享夹具：Guard/Robots/Orchestrator 构造与镜像站基座。"""

from __future__ import annotations

import pathlib

import pytest
from crawl_runtime.config import Settings
from crawl_runtime.fetch.orchestrator import FetchOrchestrator
from crawl_runtime.fetch.registry import ProviderRegistry
from crawl_runtime.guard.guard import UrlGuard
from crawl_runtime.guard.resolver import GuardResolver
from crawl_runtime.robots.policy import RobotsPolicy

CASES_PATH = (
    pathlib.Path(__file__).parents[2]
    / "contracts"
    / "security"
    / "url-guard-cases.json"
)


def make_settings(**overrides: object) -> Settings:
    base: dict[str, object] = {
        "app_env": "test",
        "ratelimit_enabled": False,
        "guard_dns_cache_ttl_s": 0,  # 测试默认不缓存（缓存用例显式开启）
    }
    base.update(overrides)
    return Settings(**base)  # type: ignore[arg-type]


@pytest.fixture
def settings() -> Settings:
    return make_settings()


@pytest.fixture
def mock_resolver() -> GuardResolver:
    """mock resolver 接缝（qa 矩阵 GUARD-019/020）：按 host 表注入记录。"""
    from tests.python.helpers import MockResolverBuilder

    return MockResolverBuilder().build()


@pytest.fixture
def guard(settings: Settings, mock_resolver: GuardResolver) -> UrlGuard:
    return UrlGuard(settings, resolver=mock_resolver)


@pytest.fixture
def robots(settings: Settings, guard: UrlGuard) -> RobotsPolicy:
    return RobotsPolicy(guard, settings)


@pytest.fixture
def registry(guard: UrlGuard, settings: Settings) -> ProviderRegistry:
    return ProviderRegistry(guard, settings)


@pytest.fixture
def orchestrator(
    guard: UrlGuard, robots: RobotsPolicy, registry: ProviderRegistry
) -> FetchOrchestrator:
    return FetchOrchestrator(guard, robots, registry)


def load_guard_cases() -> list[dict[str, object]]:
    import json

    data = json.loads(CASES_PATH.read_text(encoding="utf-8"))
    return list(data["cases"])
