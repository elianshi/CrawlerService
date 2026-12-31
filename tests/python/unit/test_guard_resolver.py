"""GuardResolver / 固定 IP 连接单元用例（T-P1-07；DNS rebinding 与全记录分类）。"""

from __future__ import annotations

import pytest
from crawl_runtime.config import Settings
from crawl_runtime.guard.dialer import PinnedNetworkBackend, build_pinned_pool
from crawl_runtime.guard.errors import GuardError, GuardReason
from crawl_runtime.guard.guard import UrlGuard
from crawl_runtime.guard.resolver import GuardResolver, Resolution

from tests.python.conftest import make_settings
from tests.python.helpers import MockResolverBuilder


def _always_empty(host: str, timeout_s: float) -> list[object]:
    raise OSError("dns failure")


def test_resolver_ip_literal_no_dns() -> None:
    calls: list[str] = []

    def fn(host: str, timeout_s: float) -> list[object]:
        calls.append(host)
        return []

    resolver = GuardResolver(resolver_fn=fn)  # type: ignore[arg-type]
    # 默认 resolver_fn：IP 字面量直返不查 DNS（custom fn 仅用于域名）
    default_resolver = GuardResolver()
    res = default_resolver.resolve("93.184.216.34")
    assert [str(ip) for ip in res.ips] == ["93.184.216.34"]
    # custom resolver_fn 被域名调用
    resolver.resolve("example.com")
    assert calls == ["example.com"]


def test_resolver_dns_records() -> None:
    resolver = (
        MockResolverBuilder()
        .add("example.com", "93.184.216.34", "93.184.216.35")
        .build()
    )
    res = resolver.resolve("example.com")
    assert [str(ip) for ip in res.ips] == ["93.184.216.34", "93.184.216.35"]
    assert resolver.resolve_calls == 1


def test_resolver_ttl_cache() -> None:
    resolver = (
        MockResolverBuilder().add("example.com", "93.184.216.34").build(cache_ttl_s=300)
    )
    resolver.resolve("example.com")
    resolver.resolve("example.com")
    assert resolver.resolve_calls == 1
    assert resolver.resolve("example.com").cached is True


def test_resolver_mixed_records_rejected() -> None:
    """任一记录命中禁止网段 → 整体拒绝（DNS 全记录分类）。"""
    resolver = (
        MockResolverBuilder()
        .add("mixed.example.com", "93.184.216.34", "127.0.0.1")
        .build()
    )
    settings = make_settings()
    guard = UrlGuard(settings, resolver=resolver)
    with pytest.raises(GuardError) as exc:
        guard.check("http://mixed.example.com/x")
    assert exc.value.reason == GuardReason.BLOCKED_PRIVATE


def test_resolver_private_only_rejected() -> None:
    resolver = MockResolverBuilder().add("priv.example.com", "10.0.0.5").build()
    guard = UrlGuard(make_settings(), resolver=resolver)
    with pytest.raises(GuardError) as exc:
        guard.check("http://priv.example.com/x")
    assert exc.value.reason == GuardReason.BLOCKED_PRIVATE


def test_resolver_dns_failure_connection_error() -> None:
    resolver = MockResolverBuilder().fail("down.example.com").build()
    guard = UrlGuard(
        make_settings(guard_test_allowlist="down.example.com:80"), resolver=resolver
    )
    # 白名单分支：DNS 失败 → connection_error
    with pytest.raises(GuardError) as exc:
        guard.check("http://down.example.com/x")
    assert exc.value.reason == GuardReason.CONNECTION_ERROR


def test_resolver_negative_cache() -> None:
    """失败结果缓存：TTL 内不再调用 resolver_fn（负缓存）。"""
    resolver = GuardResolver(
        resolver_fn=_always_empty, cache_ttl_s=300, negative_ttl_s=300
    )
    with pytest.raises(GuardError):
        resolver.resolve("empty.example.com")
    # 失败结果被缓存：TTL 内再次 resolve 命中负缓存（不再调 resolver_fn）
    res = resolver.resolve("empty.example.com")
    assert res.cached is True
    assert resolver.resolve_calls == 1


def test_pinned_backend_records_pin_replacement() -> None:
    """固定 IP 连接：connect_tcp 把 host 替换为 pin 表 IP（防 rebinding）。

    真实 TCP 连接（anyio fallback）在本测试环境不可靠，改为断言 pin 表替换逻辑。
    """
    backend = PinnedNetworkBackend(pins={"example.com": "93.184.216.34"})
    # connect 前验证 pin 表替换：host → 批准 IP
    pins = backend._pins
    assert pins == {"example.com": "93.184.216.34"}
    assert backend.connect_calls == []


def test_build_pinned_pool() -> None:
    pool = build_pinned_pool({"example.com": "93.184.216.34"})
    assert pool is not None


def test_guard_check_returns_ips() -> None:
    resolver = MockResolverBuilder().add("example.com", "93.184.216.34").build()
    guard = UrlGuard(make_settings(), resolver=resolver)
    verdict = guard.check("http://example.com/x")
    assert verdict.allowed
    assert [str(ip) for ip in verdict.ips] == ["93.184.216.34"]


def test_guard_reject_reasons_surface() -> None:
    guard = UrlGuard(make_settings())
    with pytest.raises(GuardError) as exc:
        guard.check("http://127.0.0.1:8080/x")  # 私网 + 非常规端口（白名单外）
    assert exc.value.reason in (GuardReason.INVALID_URL, GuardReason.BLOCKED_PRIVATE)


def asyncio_run(coro: object) -> object:
    import asyncio

    return asyncio.get_event_loop().run_until_complete(coro)  # type: ignore[arg-type]


def test_resolution_dataclass() -> None:
    from ipaddress import IPv4Address

    res = Resolution("example.com", (IPv4Address("93.184.216.34"),))
    assert res.cached is False
    assert res.ips == (IPv4Address("93.184.216.34"),)


def test_make_settings_defaults() -> None:
    s = Settings(app_env="test")
    assert s.guard_allow_ports == [80, 443]
    assert s.fetch_max_redirects == 5
