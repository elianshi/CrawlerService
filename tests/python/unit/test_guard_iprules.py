"""URL Guard 禁止网段/本地名规则单元用例（T-P1-07；docs/06 §2.1 禁止网段表）。"""

from __future__ import annotations

from ipaddress import IPv4Address, IPv6Address

import pytest
from crawl_runtime.guard.iprules import is_forbidden, is_local_name


@pytest.mark.parametrize(
    "ip",
    [
        "10.0.0.1",
        "10.255.255.255",
        "127.0.0.1",
        "127.1.2.3",
        "169.254.169.254",
        "172.16.0.1",
        "172.31.255.255",
        "192.168.1.1",
        "100.64.0.1",
        "198.18.0.1",
        "198.51.100.1",
        "203.0.113.1",
        "192.0.2.1",
        "0.0.0.0",
        "224.0.0.1",
        "240.0.0.1",
        "255.255.255.255",
    ],
)
def test_forbidden_ipv4(ip: str) -> None:
    assert is_forbidden(IPv4Address(ip)) is True


@pytest.mark.parametrize(
    "ip",
    ["93.184.216.34", "8.8.8.8", "172.32.0.1", "192.169.1.1", "11.0.0.1"],
)
def test_allowed_ipv4(ip: str) -> None:
    assert is_forbidden(IPv4Address(ip)) is False


@pytest.mark.parametrize(
    "ip",
    [
        "::",
        "::1",
        "fc00::1",
        "fdff:ffff:ffff:ffff:ffff:ffff:ffff:ffff",
        "fe80::1",
        "ff02::1",
    ],
)
def test_forbidden_ipv6(ip: str) -> None:
    assert is_forbidden(IPv6Address(ip)) is True


@pytest.mark.parametrize(
    "ip",
    ["2001:db8::1", "2606:2800:220:1:248:1893:25c8:1946"],
)
def test_allowed_ipv6(ip: str) -> None:
    assert is_forbidden(IPv6Address(ip)) is False


# IPv4-mapped / 6to4 / Teredo 内嵌解码判定
def test_ipv4_mapped_forbidden() -> None:
    assert is_forbidden(IPv6Address("::ffff:10.0.0.1")) is True


def test_ipv4_mapped_allowed() -> None:
    assert is_forbidden(IPv6Address("::ffff:93.184.216.34")) is False


def test_6to4_embedded_forbidden() -> None:
    # 2002:0a00:0001:: → 内嵌 10.0.0.1
    assert is_forbidden(IPv6Address("2002:0a00:0001::")) is True


def test_6to4_embedded_allowed() -> None:
    # 2002:5db8:d822:: → 内嵌 93.184.216.34
    assert is_forbidden(IPv6Address("2002:5db8:d822::")) is False


# ── 本地名 ──


@pytest.mark.parametrize(
    "host",
    [
        "localhost",
        "LOCALHOST",
        "a.localhost",
        "x.local",
        "y.internal",
        "metadata.google.internal",
    ],
)
def test_local_name(host: str) -> None:
    assert is_local_name(host) is True


@pytest.mark.parametrize("host", ["example.com", "localhost.example.com"])
def test_not_local_name(host: str) -> None:
    assert is_local_name(host) is False
