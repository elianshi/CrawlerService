"""robots 抓取 + 缓存 + 决策（RFC 9309 / docs/06 §3；T-P1-08）。

- robots.txt 抓取经 Guard（复用 http provider 的固定 IP 客户端语义，这里直接走
  ``UrlGuard.client_for`` + 手动重定向 ≤5）；
- 4xx → 允许（全放行）；5xx/超时/不可达 → 完全禁止（``unavailable``）；
- 重定向 ≥5 跳视为不可用；缓存 24h（2xx）/ 短缓存（5xx/不可达，默认 5 分钟）；
- 决策写 ``robots_decision`` 与指标；被拒不抓、不重试、不绕过。
"""

from __future__ import annotations

import time
from dataclasses import dataclass
from urllib.parse import urljoin, urlsplit

import httpx

from crawl_runtime.config import Settings
from crawl_runtime.fetch.base import RobotsDecision
from crawl_runtime.guard.errors import GuardError
from crawl_runtime.guard.guard import UrlGuard
from crawl_runtime.observe.logging import get_logger
from crawl_runtime.observe.metrics import ROBOTS_DECISIONS, ROBOTS_RETRIEVAL
from crawl_runtime.robots.parser import RobotsFile, parse_robots

log = get_logger("robots")


@dataclass(frozen=True)
class RobotsVerdict:
    decision: RobotsDecision
    allowed: bool
    rule: str | None = None  # 命中规则（审计）
    sitemaps: tuple[str, ...] = ()
    cached: bool = False
    fetched_at: float = 0.0


@dataclass
class _CacheEntry:
    verdict: RobotsVerdict
    expires_at: float


class RobotsPolicy:
    """按 host 缓存的 robots 判定；``check(url)`` 返回决策。"""

    def __init__(self, guard: UrlGuard, settings: Settings, *, redis_client: object | None = None) -> None:
        self._guard = guard
        self._settings = settings
        self._cache: dict[str, _CacheEntry] = {}
        self._redis = redis_client  # P2：Redis 缓存（cs.robots:{host}）；P1 进程内

    def _cache_key(self, host: str) -> str:
        return f"cs.robots:{host}"

    async def check(self, url: str) -> RobotsVerdict:
        parts = urlsplit(url)
        host = parts.hostname or ""
        cached = self._cache.get(host)
        if cached is not None and cached.expires_at > time.time():
            return _with_cached(cached.verdict)

        verdict = await self._fetch_and_parse(url)
        ttl = (
            self._settings.robots_cache_ttl_s
            if verdict.decision != RobotsDecision.UNAVAILABLE
            else self._settings.robots_unavailable_ttl_s
        )
        self._cache[host] = _CacheEntry(verdict, time.time() + ttl)
        return verdict

    async def _fetch_and_parse(self, url: str) -> RobotsVerdict:
        parts = urlsplit(url)
        host = parts.hostname or ""
        # 保留端口（镜像站 127.0.0.1:PORT；robots 按 host:port 粒度）
        port_part = f":{parts.port}" if parts.port else ""
        robots_url = f"{parts.scheme}://{host}{port_part}/robots.txt"
        started = time.monotonic()
        try:
            verdict_verdict = self._guard.check(robots_url); print("DBG guard ok:", robots_url, verdict_verdict.ips)
        except GuardError as exc:
            ROBOTS_RETRIEVAL.add(result="guard_rejected")
            return RobotsVerdict(
                RobotsDecision.UNAVAILABLE, allowed=False, rule=str(exc.reason), fetched_at=started
            )

        try:
            client = self._guard.client_for(
                verdict_verdict,
                timeout=httpx.Timeout(
                    self._settings.guard_read_timeout_s,
                    connect=self._settings.guard_connect_timeout_s,
                    write=self._settings.guard_read_timeout_s,
                    pool=self._settings.guard_total_timeout_s,
                ),
                follow_redirects=False,
                headers={"User-Agent": self._settings.crawl_user_agent},
            )
            async with client:
                text, status, final_url = await self._get_with_redirects(client, verdict_verdict.url.url)
                print("DBG fetched:", status, repr(text[:40]), final_url)
        except (GuardError, httpx.HTTPError, TimeoutError) as exc:
            print("DBG unreachable:", type(exc).__name__, exc)
            ROBOTS_RETRIEVAL.add(result="unreachable")
            return RobotsVerdict(
                RobotsDecision.UNAVAILABLE, allowed=False, rule="unreachable", fetched_at=started
            )

        if status == 200:
            rf = parse_robots(text, max_bytes=self._settings.robots_max_bytes)
            print("DBG 200 groups:", rf.groups, "sitemaps:", rf.sitemaps)
            ROBOTS_RETRIEVAL.add(result="ok")
            decision, rule = _decide(rf, self._settings.crawl_user_agent, final_url)
            from urllib.parse import urlsplit as _us
            _p = _us(final_url); _path = _p.path or "/"
            print("DBG decide in:", decision, rule, "| parts:", _p, "| path:", _path, "| query:", _p.query)
            print("DBG rules_for:", rf.rules_for(self._settings.crawl_user_agent))
            print("DBG candidates:", [r for r in rf.rules_for(self._settings.crawl_user_agent) if r.matches(_path)])
            ROBOTS_DECISIONS.add(decision=str(decision), rule=rule or "none")
            return RobotsVerdict(
                decision,
                allowed=decision == RobotsDecision.ALLOWED,
                rule=rule,
                sitemaps=tuple(rf.sitemaps),
                fetched_at=started,
            )
        if 400 <= status < 500:
            # 4xx → 允许（全放行；404 常见）
            ROBOTS_RETRIEVAL.add(result=f"status_{status}")
            return RobotsVerdict(
                RobotsDecision.ALLOWED, allowed=True, rule=f"http_{status}", fetched_at=started
            )
        # 5xx → 完全禁止
        ROBOTS_RETRIEVAL.add(result=f"status_{status}")
        return RobotsVerdict(
            RobotsDecision.UNAVAILABLE, allowed=False, rule=f"http_{status}", fetched_at=started
        )

    async def _get_with_redirects(self, client: httpx.AsyncClient, url: str) -> tuple[str, int, str]:
        current = url
        hops = 0
        while True:
            response = await client.get(current)
            try:
                if response.status_code in (301, 302, 303, 307, 308):
                    location = response.headers.get("location")
                    hops += 1
                    if not location or hops > self._settings.fetch_max_redirects:
                        return "", response.status_code, current
                    current = urljoin(current, location)
                    continue
                return response.text, response.status_code, str(response.url)
            finally:
                await response.aclose()


def _decide(rf: RobotsFile, product_ua: str, url: str) -> tuple[RobotsDecision, str | None]:
    parts = urlsplit(url)
    path = parts.path or "/"
    if parts.query:
        path = f"{path}?{parts.query}"
    allowed, rule = rf.allowed(product_ua, path)
    if rule is None:
        return RobotsDecision.ALLOWED, None
    return (RobotsDecision.ALLOWED if allowed else RobotsDecision.DISALLOWED), rule.pattern


def _with_cached(v: RobotsVerdict) -> RobotsVerdict:
    return RobotsVerdict(v.decision, v.allowed, v.rule, v.sitemaps, cached=True, fetched_at=v.fetched_at)


__all__ = ["RobotsPolicy", "RobotsVerdict"]
