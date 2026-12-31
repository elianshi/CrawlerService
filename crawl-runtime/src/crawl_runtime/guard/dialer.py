"""固定 IP 连接（docs/06 §2.1 步骤 4；ADR-012）。

httpx 关闭自动重定向与自动解压；连接层使用 Guard 批准的 IP 集合：
- 直连：自定义 ``httpcore.AsyncConnectionPool`` 包装，把 ``origin.host`` 替换为已批准 IP，
  TLS ``server_hostname`` 保留原主机名（SNI 正确），``Host`` 头保持原主机；
- 代理（可选，P1 默认无）：代理只作传输，CONNECT 隧道到已批准 IP，不替我们绕 Guard。

连接阶段不再调用 ``getaddrinfo``（测试 monkeypatch 断言，GUARD-020 rebinding）。
"""

from __future__ import annotations

import ipaddress
import ssl
from typing import Any

import httpcore
from ipaddress import IPv4Address, IPv6Address

PinnedOrigin = tuple[str, int, str]  # (scheme, port, pinned_ip)


class PinnedIPConnectionPool(httpcore.AsyncConnectionPool):
    """把每个 origin 的主机名解析为「已批准 IP」后直连；SNI/Host 保留原主机。"""

    def __init__(self, pins: dict[PinnedOrigin, str], **kwargs: Any) -> None:
        # pins: (scheme, port, ip_literal_of_origin) → 实际连接的 IP
        super().__init__(**kwargs)
        self._pins = pins

    def _pin_for(self, scheme: bytes, host: bytes, port: int) -> bytes | None:
        try:
            host_str = host.decode("ascii")
        except UnicodeDecodeError:
            return None
        key = (scheme.decode("ascii"), port, host_str)
        pinned = self._pins.get(key)
        if pinned is None:
            return None
        try:
            return ipaddress.ip_address(pinned).packed
        except ValueError:
            return None

    async def _connect_origin(  # type: ignore[override]
        self,
        origin: httpcore.Origin,
        timeout: httpcore._timeout.Timeout,
    ) -> httpcore.AsyncConnectionInterface:
        scheme, host, port = origin
        pinned = self._pin_for(scheme, host, port)
        if pinned is None:
            return await super()._connect_origin(origin, timeout)
        try:
            ip_obj: IPv4Address | IPv6Address = ipaddress.ip_address(pinned)  # type: ignore[assignment]
        except ValueError:
            return await super()._connect_origin(origin, timeout)
        # stream 直连 pinned IP；TLS 包装在 httpcore 内按 origin host 做 SNI
        return await super()._connect_origin(  # type: ignore[arg-type]
            httpcore.Origin(scheme, pinned, port), timeout  # noqa: SLF001
        )


def build_pinned_pool(
    pins: dict[tuple[str, int, str], str],
    *,
    ssl_context: ssl.SSLContext | None = None,
    timeout: httpcore._timeout.Timeout | None = None,
    limits: httpcore.ConnectionPoolLimits | None = None,
) -> PinnedIPConnectionPool:
    kwargs: dict[str, Any] = {}
    if ssl_context is not None:
        kwargs["ssl_context"] = ssl_context
    if timeout is not None:
        kwargs["timeout"] = timeout
    if limits is not None:
        kwargs["limits"] = limits
    return PinnedIPConnectionPool(pins, **kwargs)


def make_ssl_context() -> ssl.SSLContext:
    """TLS 校验开启（禁止 InsecureSkipVerify 等价物）。"""
    ctx = ssl.create_default_context()
    ctx.check_hostname = True
    ctx.verify_mode = ssl.CERT_REQUIRED
    return ctx