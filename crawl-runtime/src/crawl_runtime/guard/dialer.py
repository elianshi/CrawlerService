"""固定 IP 连接（docs/06 §2.1 步骤 4；ADR-012）。

httpx 关闭自动重定向与自动解压；连接层使用 Guard 批准的 IP 集合：
- 自定义 ``httpcore.AsyncNetworkBackend``：``connect_tcp`` 收到的 host 若命中 pin 表
  则改连已批准 IP；连接池/连接对象仍按原主机名记账（Host 头、连接复用键不变）；
- TLS：``server_hostname`` 回退到 origin 主机名（SNI 正确），校验开启；
- 代理（可选，P1 默认无）：代理只作传输，不替我们绕 Guard。

连接阶段不再调用 ``getaddrinfo``（测试 monkeypatch 断言，GUARD-020 rebinding）。
"""

from __future__ import annotations

import ssl
import typing
from collections.abc import Iterable

import httpcore
from httpcore._backends.anyio import AnyIOBackend

SOCKET_OPTION = tuple[int, int, int] | tuple[int, int, bytes | bytearray] | tuple[int, int, None, int]


class PinnedNetworkBackend(AnyIOBackend):
    """把 origin host 替换为已批准 IP 后连接；其余委托 anyio backend。"""

    def __init__(self, pins: dict[str, str], fallback: AnyIOBackend | None = None) -> None:
        # pins: 规范化 host（小写）→ 已批准 IP 字面量
        self._pins = {h.lower(): ip for h, ip in pins.items()}
        self._fallback: AnyIOBackend = fallback or AnyIOBackend()
        self.connect_calls: list[tuple[str, int]] = []  # 测试断言：实际连接目标

    async def connect_tcp(
        self,
        host: str,
        port: int,
        timeout: float | None = None,
        local_address: str | None = None,
        socket_options: Iterable[SOCKET_OPTION] | None = None,
    ) -> httpcore.AsyncNetworkStream:
        pinned = self._pins.get(host.lower())
        actual_host = pinned if pinned is not None else host
        self.connect_calls.append((actual_host, port))
        stream: httpcore.AsyncNetworkStream = await self._fallback.connect_tcp(
            actual_host, port, timeout=timeout, local_address=local_address, socket_options=socket_options
        )
        return stream


def make_pinned_backend(pins: dict[str, str]) -> PinnedNetworkBackend:
    return PinnedNetworkBackend(pins)


def make_ssl_context() -> ssl.SSLContext:
    """TLS 校验开启（禁止 InsecureSkipVerify 等价物）。"""
    ctx = ssl.create_default_context()
    ctx.check_hostname = True
    ctx.verify_mode = ssl.CERT_REQUIRED
    return ctx


def build_pinned_pool(
    pins: dict[str, str],
    *,
    ssl_context: ssl.SSLContext | None = None,
    http2: bool = True,
) -> httpcore.AsyncConnectionPool:
    """带固定 IP 后端 + 原主机 SNI 的连接池（超时经 httpx.Timeout 传入请求）。"""
    kwargs: dict[str, typing.Any] = {
        "network_backend": make_pinned_backend(pins),
        "http2": http2,
        "http1": True,
    }
    if ssl_context is not None:
        kwargs["ssl_context"] = ssl_context
    return httpcore.AsyncConnectionPool(**kwargs)
