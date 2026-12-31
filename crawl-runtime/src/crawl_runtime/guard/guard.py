"""URL Guard 主对象（docs/06 §2；ADR-012：唯一强制实现）。

``check(url)`` → 语法/主机分类/IDN/端口/userinfo + DNS 全记录分类 + 测试态白名单，
返回批准 IP 集合（连接层固定使用，防 rebinding）。``guard_check`` 端点即此函数
（仅解析分类，不发 HTTP）。

``client_for(url)`` → 固定 IP 的 httpx AsyncClient（pinned dialer + SNI/Host 保留）。
"""

from __future__ import annotations

from dataclasses import dataclass
from ipaddress import IPv4Address, IPv6Address

import httpx

from crawl_runtime.config import Settings
from crawl_runtime.guard.dialer import build_pinned_pool, make_ssl_context
from crawl_runtime.guard.errors import GuardError, GuardReason
from crawl_runtime.guard.iprules import is_local_name
from crawl_runtime.guard.normalize import NormalizedUrl, classify_host_syntax, normalize_url
from crawl_runtime.guard.resolver import GuardResolver, parse_hostmap
from crawl_runtime.observe.logging import get_logger
from crawl_runtime.observe.metrics import URL_GUARD_REJECTED

log = get_logger("guard")


@dataclass(frozen=True)
class GuardVerdict:
    allowed: bool
    url: NormalizedUrl
    ips: tuple[IPv4Address | IPv6Address, ...]
    reason: GuardReason | None = None


class UrlGuard:
    """docs/06 §2.1 步骤 1–3（连接/重定向/响应在 fetch 层复用本对象）。"""

    def __init__(self, settings: Settings, resolver: GuardResolver | None = None) -> None:
        self.settings = settings
        self.resolver = resolver or GuardResolver(
            timeout_s=settings.guard_dns_timeout_ms / 1000.0,
            cache_ttl_s=settings.guard_dns_cache_ttl_s,
            negative_ttl_s=settings.guard_dns_cache_negative_ttl_s,
            hostmap=parse_hostmap(settings.guard_hostmap),
        )
        self._test_allowlist = settings.test_allowlist_hosts
        if settings.app_env == "production" and settings.guard_test_allowlist.strip():
            raise ValueError(
                "GUARD_TEST_ALLOWLIST must be empty in production (fail-closed); "
                f"got {settings.guard_test_allowlist!r}"
            )

    # ── 步骤 1–3：校验 + 解析分类 ──

    def check(self, raw_url: str, *, allow_ports: list[int] | None = None) -> GuardVerdict:
        """返回批准 IP 集合；拒绝抛 ``GuardError`` 并记指标/审计日志。"""
        ports = allow_ports or self.settings.guard_allow_ports
        # 测试态白名单命中时放宽端口（镜像站非常规端口；仅 dev/test 生效）
        effective_ports = list(ports)
        try:
            nu = normalize_url(raw_url, max_length=self.settings.guard_max_url_length, allow_ports=ports)
        except GuardError as exc:
            # 端口拒绝但白名单 host:port 命中 → 以放宽端口重试（测试态语义）
            if self._test_allowlist and _may_match_allowlist(raw_url, self._test_allowlist):
                effective_ports = sorted({*ports, *_allowlist_ports(self._test_allowlist)})
                nu = normalize_url(
                    raw_url,
                    max_length=self.settings.guard_max_url_length,
                    allow_ports=effective_ports,
                )
            else:
                self._reject(nu_host=raw_url, reason=exc.reason, message=exc.message)
                raise

        # 测试态白名单：精确 host[:port]，仅 dev/test 生效（production 构造即拒）。
        # 白名单 host 视为「测试可信目标」：字面量直接用；域名仍经解析（镜像站映射），
        # 但跳过禁止网段判定（127.0.0.1 类目标在测试环境合法）。
        allow_key = f"{nu.host}:{nu.port}"
        if allow_key in self._test_allowlist or nu.host in self._test_allowlist:
            _, literal_ip = classify_host_syntax(nu.host)
            if literal_ip is not None:
                return GuardVerdict(allowed=True, url=nu, ips=(literal_ip,))
            res = self.resolver.resolve(nu.host)
            if not res.ips:
                raise GuardError(GuardReason.CONNECTION_ERROR, f"dns no records: {nu.host}", url=nu.url)
            return GuardVerdict(allowed=True, url=nu, ips=res.ips)

        if is_local_name(nu.host):
            self._reject(nu.host, GuardReason.BLOCKED_PRIVATE, f"local name: {nu.host}", url=nu.url)
            raise GuardError(GuardReason.BLOCKED_PRIVATE, f"local name: {nu.host}", url=nu.url)

        try:
            res = self.resolver.check(nu.host)
        except GuardError as exc:
            self._reject(nu.host, exc.reason, exc.message, url=nu.url)
            raise
        return GuardVerdict(allowed=True, url=nu, ips=res.ips)

    def _reject(self, nu_host: str, reason: GuardReason, message: str, url: str | None = None) -> None:
        URL_GUARD_REJECTED.add(reason=str(reason))
        log.info(
            "guard_rejected",
            reason=str(reason),
            host=nu_host,
            url=url,
            message=message,
        )

    # ── 步骤 4：固定 IP 客户端 ──

    def client_for(self, verdict: GuardVerdict, **client_kwargs: object) -> httpx.AsyncClient:
        """按批准 IP 集合构造固定 IP 连接池的 httpx client（SNI/Host 保留原主机）。

        多记录时以第一条为连接目标（Guard 已确认全部记录非禁止网段）；
        如需逐 IP 重试由 fetch 层处理。
        """
        if not verdict.ips:
            raise GuardError(GuardReason.CONNECTION_ERROR, "no approved ips")
        pinned_ip = str(verdict.ips[0])
        pins = {verdict.url.host: pinned_ip}
        pool = build_pinned_pool(pins, ssl_context=make_ssl_context(), http2=True)
        transport = httpx.AsyncHTTPTransport()
        transport._pool = pool  # 固定 IP 连接池（httpx 0.28 无 pool 参数）
        kwargs: dict[str, object] = {"transport": transport}
        kwargs.update(client_kwargs)
        return httpx.AsyncClient(**kwargs)  # type: ignore[arg-type]


def _allowlist_ports(allowlist: frozenset[str]) -> set[int]:
    ports: set[int] = set()
    for entry in allowlist:
        host_part, _, port_part = entry.rpartition(":")
        if host_part and port_part.isdigit():
            ports.add(int(port_part))
    return ports


def _may_match_allowlist(raw_url: str, allowlist: frozenset[str]) -> bool:
    """raw URL 的 host[:port] 是否可能命中白名单（端口拒绝后的放宽重试判定）。"""
    from urllib.parse import urlsplit

    try:
        split = urlsplit(raw_url)
        host = (split.hostname or "").lower()
    except ValueError:
        return False
    if not host:
        return False
    if host in allowlist:
        return True
    port = split.port
    return port is not None and f"{host}:{port}" in allowlist


def guard_reject_response(exc: GuardError) -> dict[str, object]:
    """GuardReject 信封（internal 契约 ``GuardReject``）。"""
    details: list[dict[str, object]] = list(exc.details)
    if exc.url:
        details.append({"url": exc.url})
    return {
        "error": {
            "code": str(exc.reason),
            "message": exc.message,
            "details": details,
        }
    }
