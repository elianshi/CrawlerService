"""URL Guard 语法/规范化单元用例（T-P1-07；docs/06 §2.1）。"""

from __future__ import annotations

import pytest

from crawl_runtime.guard.errors import GuardError, GuardReason
from crawl_runtime.guard.normalize import NormalizedUrl, classify_host_syntax, normalize_url


def test_normalize_basic() -> None:
    nu = normalize_url("http://Example.COM/a/../b?q=1#frag", allow_ports=[80, 443])
    assert nu.host == "example.com"
    assert nu.port == 80
    assert nu.url.startswith("http://example.com")
    assert nu.path.startswith("/")


def test_normalize_https_default_port() -> None:
    nu = normalize_url("https://example.com:443/x", allow_ports=[80, 443])
    assert nu.port == 443


def test_normalize_rejects_bad_scheme() -> None:
    with pytest.raises(GuardError) as exc:
        normalize_url("ftp://example.com/x", allow_ports=[80, 443])
    assert exc.value.reason == GuardReason.INVALID_URL


def test_normalize_rejects_bad_port() -> None:
    with pytest.raises(GuardError) as exc:
        normalize_url("http://example.com:8080/x", allow_ports=[80, 443])
    assert exc.value.reason == GuardReason.INVALID_URL


def test_normalize_rejects_userinfo() -> None:
    with pytest.raises(GuardError):
        normalize_url("http://user:pass@example.com/x", allow_ports=[80, 443])


def test_normalize_rejects_empty_host() -> None:
    with pytest.raises(GuardError):
        normalize_url("http:///path", allow_ports=[80, 443])


def test_normalize_rejects_too_long() -> None:
    with pytest.raises(GuardError) as exc:
        normalize_url("http://example.com/" + "a" * 3000, max_length=100, allow_ports=[80, 443])
    assert exc.value.reason == GuardReason.INVALID_URL


def test_normalize_ipv6_literal() -> None:
    nu = normalize_url("http://[2001:db8::1]:443/x", allow_ports=[80, 443])
    assert nu.host == "2001:db8::1"
    assert nu.port == 443


def test_normalize_rejects_control_chars() -> None:
    with pytest.raises(GuardError):
        normalize_url("http://example.com/\tbad", allow_ports=[80, 443])


# ── 主机语法分类 ──


def test_classify_ipv4_literal() -> None:
    kind, ip = classify_host_syntax("93.184.216.34")
    assert kind == "ipv4"
    assert ip is not None and str(ip) == "93.184.216.34"


def test_classify_short_form_ipv4() -> None:
    kind, ip = classify_host_syntax("2130706433")
    assert kind == "ipv4"
    assert ip is not None and str(ip) == "127.0.0.1"


def test_classify_octal_ipv4() -> None:
    kind, ip = classify_host_syntax("0177.0.0.1")
    assert kind == "ipv4"
    assert ip is not None and str(ip) == "127.0.0.1"


def test_classify_ipv6_literal() -> None:
    kind, ip = classify_host_syntax("2001:db8::1")
    assert kind == "ipv6"
    assert ip is not None


def test_classify_hostname() -> None:
    kind, ip = classify_host_syntax("example.com")
    assert kind == "hostname"
    assert ip is None


def test_classify_idn_punycode() -> None:
    kind, ip = classify_host_syntax("例え.テスト")
    assert kind == "hostname"
    assert ip is None
    # IDN 已转 punycode（xn-- 前缀）
    nu = normalize_url("http://例え.テスト/x", allow_ports=[80, 443])
    assert nu.host.startswith("xn--")


def test_normalize_idn() -> None:
    nu = normalize_url("http://Münchén.de/x", allow_ports=[80, 443])
    assert nu.host == "xn--mnchen-3ya.de"


def test_normalized_url_replace_host() -> None:
    nu = normalize_url("http://example.com/x", allow_ports=[80, 443])
    nu2 = nu.replace_host("example.org")
    assert isinstance(nu2, NormalizedUrl)
    assert nu2.host == "example.org"