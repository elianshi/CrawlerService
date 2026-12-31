"""受控 DNS 解析（docs/06 §2.1 步骤 3）：dnspython、超时、TTL 缓存、全记录分类。

- 取全部 A/AAAA 记录；**任一**落入禁止网段即拒绝（不只取第一个）；
- 缓存按 TTL（负缓存短 TTL）；解析失败抛 ``GuardError(CONNECTION_ERROR)``；
- 测试/镜像站可注入 ``ResolverFn``（mock resolver 接缝，qa 矩阵 GUARD-020）。
"""

from __future__ import annotations

import re
import socket
import time
from collections.abc import Callable
from dataclasses import dataclass, field
from ipaddress import IPv4Address, IPv6Address

import dns.exception
import dns.rdatatype
import dns.resolver

from crawl_runtime.guard.errors import GuardError, GuardReason
from crawl_runtime.guard.iprules import is_forbidden, is_local_name

ResolverFn = Callable[[str, float], list[IPv4Address | IPv6Address]]

# GUARD_HOSTMAP 条目：`host=值[:port]`（分号分隔；端口段仅作对齐校验，忽略）。
# 值可为 IPv4/IPv6 字面量，也可为名字（如 host.docker.internal，经系统解析器解析）。
_HOSTMAP_ENTRY_RE = re.compile(r"^\s*([A-Za-z0-9._-]+)\s*=\s*([A-Za-z0-9.:-]+)\s*$")


def parse_hostmap(spec: str) -> dict[str, IPv4Address | IPv6Address]:
    """解析 ``GUARD_HOSTMAP``（``mirror-docs.local=127.0.0.1;mirror-spa.local=192.168.65.254``）。

    容器内 dnspython 直查 docker DNS（127.0.0.11），不读 /etc/hosts，故
    compose 的 ``extra_hosts`` 对 Guard 无效；测试/镜像站用本映射注入。
    非法条目静默忽略（空串亦合法）。
    """
    hosts: dict[str, IPv4Address | IPv6Address] = {}
    for chunk in spec.split(";"):
        chunk = chunk.strip()
        if not chunk:
            continue
        m = _HOSTMAP_ENTRY_RE.match(chunk)
        if not m:
            continue
        host, ip = m.group(1).lower(), m.group(2)
        try:
            if ":" in ip:
                # 可能形如 ip:port（IPv4）或裸 IPv6；剥端口后优先按 IPv4 试。
                ip, _, _port = ip.partition(":")
                hosts[host] = IPv4Address(ip) if "." in ip else IPv6Address(ip)
            else:
                hosts[host] = IPv4Address(ip) if "." in ip else IPv6Address(ip)
        except ValueError:
            # 非字面量 IP（如 host.docker.internal）：按系统解析器解析一次。
            # compose 的 extra_hosts 会写入容器 /etc/hosts，getaddrinfo 可见。
            try:
                hosts[host] = IPv4Address(socket.gethostbyname(ip))
            except OSError:
                continue
    return hosts


def _hostmap_resolver_fn(
    hostmap: dict[str, IPv4Address | IPv6Address],
    default: ResolverFn,
) -> ResolverFn:
    """先查 hostmap，未命中回退默认解析（dnspython）。"""

    def fn(host: str, timeout_s: float) -> list[IPv4Address | IPv6Address]:
        if hit := hostmap.get(host.lower()):
            return [hit]
        return default(host, timeout_s)

    return fn


@dataclass(frozen=True)
class Resolution:
    host: str
    ips: tuple[IPv4Address | IPv6Address, ...]
    cached: bool = False
    resolved_at: float = field(default_factory=time.time)

    @property
    def age_s(self) -> float:
        return time.time() - self.resolved_at


class TtlCache:
    def __init__(self) -> None:
        self._store: dict[str, tuple[float, Resolution]] = {}

    def get(self, host: str) -> Resolution | None:
        entry = self._store.get(host)
        if entry is None:
            return None
        expires_at, res = entry
        if time.time() >= expires_at:
            del self._store[host]
            return None
        return res

    def set(self, host: str, res: Resolution, ttl_s: int, negative_ttl_s: int) -> None:
        ttl = ttl_s if res.ips else negative_ttl_s
        self._store[host] = (time.time() + ttl, res)


def _default_resolver_fn(host: str, timeout_s: float) -> list[IPv4Address | IPv6Address]:
    # IP 字面量：不查 DNS（Guard 已分类；镜像站 127.0.0.1 等直连）
    try:
        literal: IPv4Address | IPv6Address = IPv4Address(host)
        return [literal]
    except ValueError:
        pass
    try:
        return [IPv6Address(host)]
    except ValueError:
        pass

    resolver = dns.resolver.Resolver(configure=True)
    resolver.timeout = timeout_s
    resolver.lifetime = timeout_s
    ips: list[IPv4Address | IPv6Address] = []
    for rdtype in (dns.rdatatype.A, dns.rdatatype.AAAA):
        try:
            answers = resolver.resolve(host, rdtype, raise_on_no_answer=False)
        except (dns.exception.DNSException, OSError):
            continue
        for rdata in answers:
            try:
                ip: IPv4Address | IPv6Address = (
                    rdata.address
                    if isinstance(rdata.address, IPv4Address | IPv6Address)
                    else _parse_ip(str(rdata.address))
                )
            except ValueError:
                continue
            ips.append(ip)
    # 去重保序
    seen: set[IPv4Address | IPv6Address] = set()
    ordered: list[IPv4Address | IPv6Address] = []
    for ip in ips:
        if ip not in seen:
            seen.add(ip)
            ordered.append(ip)
    return ordered


def _parse_ip(text: str) -> IPv4Address | IPv6Address:
    try:
        return IPv4Address(text)
    except ValueError:
        return IPv6Address(text)


def _literal_ip(host: str) -> IPv4Address | IPv6Address | None:
    """IP 字面量（规范或短格式）→ 地址；否则 None。"""
    try:
        return IPv4Address(host)
    except ValueError:
        pass
    if ":" in host:
        try:
            return IPv6Address(host)
        except ValueError:
            return None
    # 短格式（2130706433 / 0177.0.0.1 / 0x7f.1 / 127.1）
    from crawl_runtime.guard.normalize import _short_form_ip

    return _short_form_ip(host)


class GuardResolver:
    """Guard 的 DNS 层：全记录解析 + 禁止网段分类 + TTL 缓存。"""

    def __init__(
        self,
        *,
        timeout_s: float = 2.0,
        cache_ttl_s: int = 300,
        negative_ttl_s: int = 60,
        resolver_fn: ResolverFn | None = None,
        hostmap: dict[str, IPv4Address | IPv6Address] | None = None,
    ) -> None:
        self.timeout_s = timeout_s
        self.cache_ttl_s = cache_ttl_s
        self.negative_ttl_s = negative_ttl_s
        if resolver_fn is not None:
            self._resolver_fn = resolver_fn
        elif hostmap:
            self._resolver_fn = _hostmap_resolver_fn(hostmap, _default_resolver_fn)
        else:
            self._resolver_fn = _default_resolver_fn
        self._cache = TtlCache()
        self.resolve_calls = 0  # 测试断言：rebinding 后连接层不再解析

    def resolve(self, host: str) -> Resolution:
        """解析并分类；返回全部记录（调用方固定使用）。拒绝逻辑在 ``check``。"""
        cached = self._cache.get(host)
        if cached is not None:
            return Resolution(host, cached.ips, cached=True, resolved_at=cached.resolved_at)

        self.resolve_calls += 1
        try:
            ips = self._resolver_fn(host, self.timeout_s)
        except Exception as exc:  # dns 异常/OSError 统一转 Guard 错误
            # 负缓存：失败结果也缓存（negative_ttl_s），避免反复解析
            self._cache.set(host, Resolution(host, ()), self.cache_ttl_s, self.negative_ttl_s)
            raise GuardError(GuardReason.CONNECTION_ERROR, f"dns resolve failed: {exc}") from exc
        res = Resolution(host, tuple(ips))
        self._cache.set(host, res, self.cache_ttl_s, self.negative_ttl_s)
        return res

    def check(self, host: str) -> Resolution:
        """解析 + 分类：本地名拒绝、任一禁止网段即拒。

        IP 字面量（含短格式）不查 DNS 直接分类（cases G06–G12：字面量即拒）。
        """
        if is_local_name(host):
            raise GuardError(GuardReason.BLOCKED_PRIVATE, f"local name: {host}")
        literal = _literal_ip(host)
        if literal is not None:
            if is_forbidden(literal):
                raise GuardError(
                    GuardReason.BLOCKED_PRIVATE,
                    f"host {host} is forbidden ip {literal}",
                    details=[{"host": host, "ip": str(literal)}],
                )
            return Resolution(host, (literal,))
        res = self.resolve(host)
        if not res.ips:
            raise GuardError(GuardReason.CONNECTION_ERROR, f"dns no records: {host}")
        for ip in res.ips:
            if is_forbidden(ip):
                raise GuardError(
                    GuardReason.BLOCKED_PRIVATE,
                    f"host {host} resolves to forbidden ip {ip}",
                    details=[{"host": host, "ip": str(ip)}],
                )
        return res

    def invalidate(self, host: str) -> None:
        self._cache._store.pop(host, None)  # noqa: SLF001 — 测试/强制刷新用
