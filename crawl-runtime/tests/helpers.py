"""测试辅助：mock resolver、镜像站 HTTP server、样本 HTML。"""

from __future__ import annotations

import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from ipaddress import IPv4Address, IPv6Address

from crawl_runtime.guard.resolver import GuardResolver, Resolution


class MockResolverBuilder:
    """按 host 表注入 A/AAAA 记录；记录 resolve_calls 供 rebinding 断言。"""

    def __init__(self) -> None:
        self._records: dict[str, list[IPv4Address | IPv6Address]] = {}
        self._fail_hosts: set[str] = set()

    def add(self, host: str, *ips: str) -> MockResolverBuilder:
        self._records[host.lower()] = [
            IPv4Address(ip) if ":" not in ip else IPv6Address(ip) for ip in ips
        ]
        return self

    def fail(self, host: str) -> MockResolverBuilder:
        self._fail_hosts.add(host.lower())
        return self

    def _fn(self, host: str, timeout_s: float) -> list[IPv4Address | IPv6Address]:
        host = host.lower()
        if host in self._fail_hosts:
            raise OSError("dns failure")
        return list(self._records.get(host, []))

    def build(self, **kwargs: object) -> GuardResolver:
        return GuardResolver(resolver_fn=self._fn, **kwargs)  # type: ignore[arg-type]


class MirrorSiteHandler(BaseHTTPRequestHandler):
    """本地镜像站：路径 → 响应表；记录访问日志（限速/robots 断言用）。"""

    routes: dict[str, tuple[int, str, dict[str, str], bytes]] = {}
    access_log: list[tuple[str, str]] = []
    lock = threading.Lock()

    def do_GET(self) -> None:  # noqa: N802
        with MirrorSiteHandler.lock:
            MirrorSiteHandler.access_log.append((self.command or "GET", self.path))
        route = MirrorSiteHandler.routes.get(self.path)
        if route is None:
            self.send_response(404)
            self.end_headers()
            self.wfile.write(b"not found")
            return
        status, content_type, headers, body = route
        self.send_response(status)
        self.send_header("Content-Type", content_type)
        for k, v in headers.items():
            self.send_header(k, v)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, format: str, *args: object) -> None:  # noqa: A002
        pass


class MirrorSite:
    """起停本地镜像站（127.0.0.1:随机端口）；routes 为可变共享表。"""

    def __init__(self, routes: dict[str, tuple[int, str, dict[str, str], bytes]] | None = None) -> None:
        self.routes = routes or {}
        handler = type("H", (MirrorSiteHandler,), {"routes": self.routes})
        self._server = ThreadingHTTPServer(("127.0.0.1", 0), handler)
        self._thread = threading.Thread(target=self._server.serve_forever, daemon=True)
        self.port: int = self._server.server_address[1]  # type: ignore[union-attr]

    @property
    def base_url(self) -> str:
        return f"http://127.0.0.1:{self.port}"

    def url(self, path: str) -> str:
        return f"{self.base_url}{path}"

    def access_log(self) -> list[tuple[str, str]]:
        with MirrorSiteHandler.lock:
            return list(MirrorSiteHandler.access_log)

    def start(self) -> MirrorSite:
        self._thread.start()
        return self

    def stop(self) -> None:
        self._server.shutdown()
        self._server.server_close()


def make_resolution(host: str, *ips: str) -> Resolution:
    parsed: list[IPv4Address | IPv6Address] = [
        IPv4Address(ip) if ":" not in ip else IPv6Address(ip) for ip in ips
    ]
    return Resolution(host, tuple(parsed))