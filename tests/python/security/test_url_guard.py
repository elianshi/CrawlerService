"""URL Guard 安全用例（qa 矩阵 A 组 + contracts/security/url-guard-cases.json）。

用例来源：``contracts/security/url-guard-cases.json``（T-P1-00 冻结，Go/Python 共用）。
``expect=allow`` → 放行且批准 IP 非空；``reject`` → 拒绝且 reason_code 匹配
（G24–G28 为重定向/响应类用例，在 fetch/http 集成层验证，此处按 note 归类跳过）。
"""

from __future__ import annotations

import contextlib
import json
import pathlib

import pytest
from crawl_runtime.config import Settings
from crawl_runtime.guard.dialer import PinnedNetworkBackend
from crawl_runtime.guard.errors import GuardError, GuardReason
from crawl_runtime.guard.guard import UrlGuard
from crawl_runtime.guard.resolver import parse_hostmap

from tests.python.conftest import load_guard_cases, make_settings
from tests.python.helpers import MockResolverBuilder

# cases 中依赖 HTTP 行为的用例（redirect/响应/环），在 test_fetch_http 验证；
# G30 的契约 URL 带省略号（非合法 URL），按 note 语义单独验证（test_g30_long_url_rejected）。
_HTTP_DEPENDENT = {"G24", "G25", "G26", "G27", "G28", "G30"}


@pytest.fixture
def guard() -> UrlGuard:
    resolver = (
        MockResolverBuilder()
        .add("docs.example.com", "93.184.216.34")
        .add("example.com", "93.184.216.34", "2606:2800:21f:cb07:6805:80da:af6b:8b2c")
        .add("mix.example.com", "93.184.216.34", "10.0.0.5")  # 混合公私网
        .add("rebind.example.com", "93.184.216.34")
        .add("xn--fiqs8s.example", "93.184.216.34")
        .build()
    )
    return UrlGuard(make_settings(), resolver=resolver)


def test_cases_file_exists() -> None:
    path = (
        pathlib.Path(__file__).parents[3]
        / "contracts"
        / "security"
        / "url-guard-cases.json"
    )
    assert path.exists(), "contracts/security/url-guard-cases.json 缺失"
    data = json.loads(path.read_text(encoding="utf-8"))
    assert data["spec_version"] == "1.0"
    assert len(data["cases"]) >= 30


@pytest.mark.parametrize("case", load_guard_cases(), ids=lambda c: str(c["id"]))
def test_guard_case(guard: UrlGuard, case: dict[str, object]) -> None:
    case_id = str(case["id"])
    if case_id in _HTTP_DEPENDENT:
        pytest.skip(
            f"{case_id} 依赖 HTTP 行为（test_fetch_http / test_fetch_redirects 验证）"
        )
    url = str(case["url"])
    expect = str(case["expect"])
    reason_code = case.get("reason_code")

    if expect == "allow":
        verdict = guard.check(url)
        assert verdict.allowed
        assert verdict.ips, f"{case_id}: 批准 IP 集合为空"
        return

    with pytest.raises(GuardError) as exc_info:
        guard.check(url)
    if reason_code:
        assert str(exc_info.value.reason) == str(reason_code), (
            f"{case_id}: expected {reason_code}, got {exc_info.value.reason}"
        )


def test_g30_long_url_rejected() -> None:
    """G30 的 note 语义：URL 长度上限（>2048 拒绝）——契约文件 URL 带省略号，
    此处按 note 构造真实超长 URL 验证。"""
    from crawl_runtime.guard.errors import GuardReason

    guard = UrlGuard(make_settings())
    long_url = "https://example.com/" + "p" * 2100
    with pytest.raises(GuardError) as exc_info:
        guard.check(long_url)
    assert exc_info.value.reason == GuardReason.INVALID_URL


def test_mixed_public_private_dns_rejected(guard: UrlGuard) -> None:
    """G25：混合公网+私网 A 记录——任一禁止网段即拒绝（不只看第一个）。"""
    with pytest.raises(GuardError) as exc_info:
        guard.check("https://mix.example.com/")
    assert exc_info.value.reason == GuardReason.BLOCKED_PRIVATE


def test_rebinding_pins_approved_ip() -> None:
    """G26：TTL=0 rebinding——解析结果固定给连接层；连接阶段不再解析。"""
    from crawl_runtime.guard.dialer import PinnedNetworkBackend

    resolver = MockResolverBuilder().add("rebind.example.com", "93.184.216.34").build()
    settings = make_settings(guard_dns_cache_ttl_s=0)  # TTL=0：每次解析
    guard = UrlGuard(settings, resolver=resolver)
    verdict = guard.check("https://rebind.example.com/")
    assert str(verdict.ips[0]) == "93.184.216.34"

    backend = PinnedNetworkBackend({"rebind.example.com": "93.184.216.34"})
    assert backend._pins["rebind.example.com"] == "93.184.216.34"
    # 连接层用 pin 表替换 host（不重新解析）
    import asyncio

    calls_before = len(backend.connect_calls)
    asyncio.get_event_loop().run_until_complete(
        _capture_connect(backend, "rebind.example.com", 443)
    )
    assert backend.connect_calls[calls_before] == ("93.184.216.34", 443)


async def _capture_connect(backend: PinnedNetworkBackend, host: str, port: int) -> None:
    with contextlib.suppress(Exception):  # 连接目标断言不依赖真实连通
        await backend.connect_tcp(host, port, timeout=0.05)


def test_idn_punycode(guard: UrlGuard) -> None:
    """G29：IDN → punycode 后校验。"""
    verdict = guard.check("https://xn--fiqs8s.example/")
    assert verdict.url.host == "xn--fiqs8s.example"


def test_long_url_rejected(guard: UrlGuard) -> None:
    """G30：URL 长度上限（>2048 拒绝）。"""
    long_url = "https://example.com/" + "a" * 2100
    with pytest.raises(GuardError) as exc_info:
        guard.check(long_url)
    assert exc_info.value.reason == GuardReason.INVALID_URL


def test_userinfo_rejected(guard: UrlGuard) -> None:
    with pytest.raises(GuardError):
        guard.check("https://user:pass@example.com/")


def test_non_default_port_rejected(guard: UrlGuard) -> None:
    with pytest.raises(GuardError):
        guard.check("https://example.com:8443/x")


def test_test_allowlist_dev_only() -> None:
    """GUARD_TEST_ALLOWLIST 仅 dev/test 生效；production 启动即拒。"""
    s_dev = make_settings(app_env="dev", guard_test_allowlist="mirror.local:8080")
    assert s_dev.test_allowlist_hosts == frozenset({"mirror.local:8080"})
    s_prod = Settings(app_env="production", guard_test_allowlist="mirror.local:8080")
    with pytest.raises(ValueError, match="production"):
        UrlGuard(s_prod)
    s_prod_empty = Settings(app_env="production", guard_test_allowlist="")
    assert s_prod_empty.test_allowlist_hosts == frozenset()


def test_test_allowlist_allows_private(guard: UrlGuard) -> None:
    """测试态白名单：镜像站 127.0.0.1:PORT 放行（dev/test）。"""
    settings = make_settings(guard_test_allowlist="127.0.0.1:8080")
    g = UrlGuard(settings)
    verdict = g.check("http://127.0.0.1:8080/docs/")
    assert str(verdict.ips[0]) == "127.0.0.1"


def test_guard_hostmap_parses_entries() -> None:
    """GUARD_HOSTMAP：host=ip 条目（分号分隔）；非法条目忽略。"""
    hm = parse_hostmap(
        "mirror-docs.local=127.0.0.1;mirror-spa.local=192.168.65.254:8081; bad; ok.local="
    )
    assert str(hm["mirror-docs.local"]) == "127.0.0.1"
    assert str(hm["mirror-spa.local"]) == "192.168.65.254"
    assert "bad" not in hm and "ok.local" not in hm
    assert parse_hostmap("") == {}


def test_guard_hostmap_name_value_resolves() -> None:
    """GUARD_HOSTMAP 值可为名字（host.docker.internal），按系统解析器解析。"""
    hm = parse_hostmap("mirror-docs.local=127.0.0.1")
    assert str(hm["mirror-docs.local"]) == "127.0.0.1"
    # 名字值在解析失败（无此主机名）时静默忽略；解析成功时得到其 IP。
    hm2 = parse_hostmap("mirror.local=localhost")
    assert str(hm2["mirror.local"]) in ("127.0.0.1", "::1")


def test_guard_hostmap_resolver_seam(guard: UrlGuard) -> None:
    """hostmap 注入：镜像站域名在 Guard 内解析为映射 IP（不查 docker DNS）。

    容器内 dnspython 直查 127.0.0.11 且不读 /etc/hosts，compose 的
    extra_hosts 对 Guard 无效；T-P1-13 以 GUARD_HOSTMAP 提供注入接缝。
    """
    settings = make_settings(
        guard_test_allowlist="mirror.local:8080",
        guard_hostmap="mirror.local=192.168.65.254",
    )
    g = UrlGuard(settings)
    verdict = g.check("http://mirror.local:8080/docs/")
    assert verdict.allowed
    assert str(verdict.ips[0]) == "192.168.65.254"
    assert g.resolver.resolve_calls == 1


def test_guard_reject_metrics(guard: UrlGuard) -> None:
    from crawl_runtime.observe.metrics import URL_GUARD_REJECTED

    before = sum(URL_GUARD_REJECTED.snapshot().values())
    with pytest.raises(GuardError):
        guard.check("http://127.0.0.1/")
    after = sum(URL_GUARD_REJECTED.snapshot().values())
    assert after == before + 1
