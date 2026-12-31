"""禁止网段表（docs/06 §2.1 步骤 3）与本地名规则。

IPv4-mapped / 6to4 / NAT64 / Teredo 内嵌地址解码后按对应 IPv4 判定；
``is_forbidden`` 对任一记录调用——混合公私网 DNS「任一命中即拒」。
"""

from __future__ import annotations

import ipaddress
from ipaddress import IPv4Address, IPv6Address

# IPv4 禁止网段（docs/06 §2.1）
FORBIDDEN_V4_NETS: tuple[ipaddress.IPv4Network, ...] = tuple(
    ipaddress.ip_network(cidr)
    for cidr in (
        "0.0.0.0/8",
        "10.0.0.0/8",
        "100.64.0.0/10",
        "127.0.0.0/8",
        "169.254.0.0/16",  # 含云元数据 169.254.169.254
        "172.16.0.0/12",
        "192.0.0.0/24",
        "192.0.2.0/24",
        "192.168.0.0/16",
        "198.18.0.0/15",
        "198.51.100.0/24",
        "203.0.113.0/24",
        "224.0.0.0/4",  # 组播
        "240.0.0.0/4",  # 保留（含 255.255.255.255）
    )
)

# IPv6 禁止网段
FORBIDDEN_V6_NETS: tuple[ipaddress.IPv6Network, ...] = tuple(
    ipaddress.ip_network(cidr)
    for cidr in (
        "::/128",
        "::1/128",
        "fc00::/7",  # ULA
        "fe80::/10",  # 链路本地
        "ff00::/8",  # 组播
    )
)

# 本地名（步骤 2：明显本地/内网名，语法层直接拒绝，不查 DNS）
LOCAL_NAME_EXACT: frozenset[str] = frozenset({"localhost"})
LOCAL_NAME_SUFFIXES: tuple[str, ...] = (".localhost", ".local", ".internal", ".lan", ".home.arpa")
LOCAL_NAME_PREFIXES: tuple[str, ...] = ("metadata.",)


def _decode_embedded_v4(ip: IPv6Address) -> IPv4Address | None:
    """内嵌 IPv4 解码：IPv4-mapped(::ffff:a.b.c.d)、IPv4-compatible(::a.b.c.d)、
    6to4(2002::/16)、Teredo(2001:0::/32 客户端地址异或 0xffffffff)。无内嵌返回 None。"""
    packed = ip.packed
    if packed[:10] == b"\x00" * 10 and packed[10:12] == b"\xff\xff":  # IPv4-mapped
        return IPv4Address(bytes(packed[12:16]))
    if packed[:12] == b"\x00" * 12:  # IPv4-compatible
        return IPv4Address(bytes(packed[12:16]))
    if packed[:2] == b" \x02":  # 6to4 2002::/16
        return IPv4Address(bytes(packed[2:6]))
    if packed[:4] == b"\x20\x01\x00\x00":  # Teredo 2001:0000::/32
        xor = b"\xff\xff\xff\xff"
        return IPv4Address(bytes(a ^ b for a, b in zip(packed[12:16], xor, strict=True)))
    return None


def _v4_forbidden(ip: IPv4Address) -> bool:
    return any(ip in net for net in FORBIDDEN_V4_NETS)


def is_forbidden(ip: IPv4Address | IPv6Address) -> bool:
    """任一禁止网段命中即 True（内嵌 IPv4 解码后判定）。"""
    if isinstance(ip, IPv4Address):
        return _v4_forbidden(ip)
    if any(ip in net for net in FORBIDDEN_V6_NETS):
        return True
    embedded = _decode_embedded_v4(ip)
    if embedded is not None:
        return _v4_forbidden(embedded)
    return False


def is_local_name(host: str) -> bool:
    """localhost / *.localhost / *.local / *.internal / metadata.* 等本地名。"""
    h = host.lower().rstrip(".")
    if h in LOCAL_NAME_EXACT:
        return True
    if any(h.endswith(sfx) for sfx in LOCAL_NAME_SUFFIXES):
        return True
    if any(h.startswith(pfx) for pfx in LOCAL_NAME_PREFIXES):
        return True
    return False


def classify(ip: IPv4Address | IPv6Address) -> str:
    """审计用 IP 分类（不泄露凭据；仅网段语义）。"""
    if is_forbidden(ip):
        return "forbidden"
    return "public"