"""测试辅助：mock resolver、FakeRedis、镜像站 HTTP server、样本 HTML。"""

from __future__ import annotations

import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from ipaddress import IPv4Address, IPv6Address
from typing import Any, ClassVar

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


class FakeRedis:
    """最小 Redis 替身：eval（令牌桶/并发槽 Lua 语义）+ get/set（退避）。"""

    def __init__(self) -> None:
        self._hashes: dict[str, dict[str, str]] = {}
        self._zsets: dict[str, dict[str, float]] = {}
        self._strings: dict[str, str] = {}

    async def eval(self, script: str, numkeys: int, *args: Any) -> list[Any]:
        keys = [str(a) for a in args[:numkeys]]
        argv = [str(a) for a in args[numkeys:]]
        if "HMGET" in script:
            return self._bucket_eval(keys[0], argv)
        if "ZREMRANGEBYSCORE" in script and "ZADD" in script:
            return self._conc_eval(keys[0], argv)
        if "ZREM" in script:
            return self._release_eval(keys[0], argv)
        return [1, 0, 0]

    def _bucket_eval(self, key: str, argv: list[str]) -> list[Any]:
        rate = float(argv[0])
        capacity = float(argv[1])
        now = float(argv[2])
        bucket = self._hashes.setdefault(key, {"tokens": str(capacity), "ts": str(now)})
        tokens = float(bucket["tokens"])
        ts = float(bucket["ts"])
        elapsed = max(0.0, (now - ts) / 1000.0)
        tokens = min(capacity, tokens + elapsed * rate)
        wait_ms = 0
        if tokens >= 1:
            tokens -= 1
        else:
            wait_ms = int(((1 - tokens) / rate) * 1000)
        bucket["tokens"] = str(tokens)
        bucket["ts"] = str(now)
        return [1 if wait_ms == 0 else 0, wait_ms, int(tokens)]

    def _conc_eval(self, key: str, argv: list[str]) -> list[Any]:
        # 约定：argv = [now_ms, ttl_ms, limit, member]（numkeys=2 时 key 已剥离）
        now = float(argv[0])
        ttl_ms = float(argv[1])
        limit = int(argv[2])
        member = argv[3]
        zset = self._zsets.setdefault(key, {})
        for m, exp in list(zset.items()):
            if exp <= now:
                del zset[m]
        if len(zset) >= limit:
            return [0, "", 0]
        zset[member] = now + ttl_ms
        return [1, member, int(ttl_ms)]

    def _release_eval(self, key: str, argv: list[str]) -> list[Any]:
        now = float(argv[0])
        member = argv[1]
        zset = self._zsets.setdefault(key, {})
        for m, exp in list(zset.items()):
            if exp <= now:
                del zset[m]
        zset.pop(member, None)
        return [1]

    async def get(self, key: str) -> str | None:
        return self._strings.get(key)

    async def set(self, key: str, value: str, ex: int | None = None) -> bool:
        self._strings[key] = value
        return True

    async def ping(self) -> bool:
        return True

    async def close(self) -> None:
        return None


class MirrorSiteHandler(BaseHTTPRequestHandler):
    """本地镜像站：路径 → 响应表；记录访问日志（限速/robots 断言用）。"""

    routes: ClassVar[dict[str, tuple[int, str, dict[str, str], bytes]]] = {}
    access_log: ClassVar[list[tuple[str, str]]] = []
    lock = threading.Lock()

    def do_GET(self) -> None:
        with MirrorSiteHandler.lock:
            self.access_log.append((self.command or "GET", self.path))
        route = self.routes.get(self.path)  # type: ignore[attr-defined]  # 子类注入
        if route is None:
            self.send_response(404)
            self.end_headers()
            self.wfile.write(b"not found")
            return
        status, content_type, headers, body = route
        # 条件请求：If-None-Match 命中 ETag → 304（空体）
        inm = self.headers.get("If-None-Match")
        etag = headers.get("ETag") or headers.get("etag")
        if status == 200 and inm and etag and inm == etag:
            self.send_response(304)
            self.end_headers()
            return
        self.send_response(status)
        self.send_header("Content-Type", content_type)
        for k, v in headers.items():
            self.send_header(k, v)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, format: str, *args: object) -> None:
        pass


class MirrorSite:
    """起停本地镜像站（127.0.0.1:随机端口）；routes 为可变共享表。

    访问日志按实例隔离（每站独立 handler 子类与 log 列表）。
    """

    def __init__(
        self, routes: dict[str, tuple[int, str, dict[str, str], bytes]] | None = None
    ) -> None:
        self.routes = routes or {}
        self._access_log: list[tuple[str, str]] = []
        handler = type(
            "H",
            (MirrorSiteHandler,),
            {"routes": self.routes, "access_log": self._access_log},
        )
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
            return list(self._access_log)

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
