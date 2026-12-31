"""robots RFC 9309 合同用例（qa 矩阵 B 组 ROBOTS-001..015）。"""

from __future__ import annotations

from crawl_runtime.config import Settings
from crawl_runtime.fetch.base import RobotsDecision
from crawl_runtime.guard.guard import UrlGuard
from crawl_runtime.robots.parser import parse_robots
from crawl_runtime.robots.policy import RobotsPolicy

from tests.python.conftest import make_settings
from tests.python.helpers import MirrorSite, MockResolverBuilder

UA = "CrawlerServiceBot/0.1"


# ── 解析器（纯函数）──


def test_robots_001_longest_match() -> None:
    rf = parse_robots("User-agent: *\nDisallow: /docs/\nAllow: /docs/public/\n")
    assert rf.allowed(UA, "/docs/public/x") == (True, _rule_with("/docs/public/", True))
    assert rf.allowed(UA, "/docs/x")[0] is False


def _rule_with(pattern: str, allow: bool) -> object:
    from crawl_runtime.robots.parser import Rule

    return Rule(pattern=pattern, allow=allow)


def test_robots_002_equal_length_allow_wins() -> None:
    rf = parse_robots("User-agent: *\nDisallow: /a\nAllow: /a\n")
    allowed, rule = rf.allowed(UA, "/a")
    assert allowed is True
    assert rule is not None and rule.allow


def test_robots_003_dollar_anchor() -> None:
    rf = parse_robots("User-agent: *\nDisallow: /p$\n")
    assert rf.allowed(UA, "/p")[0] is False
    assert rf.allowed(UA, "/p/1")[0] is True
    assert rf.allowed(UA, "/p?a=1")[0] is True


def test_robots_004_wildcard() -> None:
    rf = parse_robots("User-agent: *\nDisallow: /*?sort=\n")
    assert rf.allowed(UA, "/list?sort=asc")[0] is False
    assert rf.allowed(UA, "/list?page=2")[0] is True


def test_robots_005_multi_group_merge() -> None:
    """多 user-agent 组：本产品组 + ``*`` 组合并。"""
    rf = parse_robots(
        "User-agent: CrawlerServiceBot\nDisallow: /private/\n\n"
        "User-agent: *\nDisallow: /admin/\n"
    )
    # 产品组命中 /private/；* 组命中 /admin/；合并后两者都禁
    assert rf.allowed(UA, "/private/x")[0] is False
    assert rf.allowed(UA, "/admin/y")[0] is False
    assert rf.allowed(UA, "/public/z")[0] is True


def test_robots_006_case_insensitive_ua() -> None:
    rf = parse_robots("USER-AGENT: crawlerservicebot\nDisallow: /x\n")
    assert rf.allowed("CrawlerServiceBot/0.1", "/x")[0] is False
    assert rf.allowed(UA, "/y")[0] is True


def test_robots_007_009_4xx_5xx_unreachable() -> None:
    """4xx → 允许；5xx/不可达 → 全禁止（经 RobotsPolicy + 镜像站）。

    基线：robots.txt 含 ``Disallow: /no/``；/no/x 禁、/yes 允许。
    """
    site = MirrorSite(
        {
            "/robots.txt": (200, "text/plain", {}, b"User-agent: *\nDisallow: /no/\n"),
            "/no/page": (200, "text/plain", {}, b""),
            "/yes": (200, "text/plain", {}, b""),
        }
    ).start()
    try:
        settings = make_settings(guard_test_allowlist=f"127.0.0.1:{site.port}")
        guard = UrlGuard(settings)
        policy = RobotsPolicy(guard, settings)

        # 200 robots + disallow（基线）：/no/x 禁
        v = asyncio_run(policy.check(site.url("/no/x")))
        assert v.decision == RobotsDecision.DISALLOWED
        # /yes 允许（新 policy 避免缓存干扰）
        policy2 = RobotsPolicy(UrlGuard(settings), settings)
        v_ok = asyncio_run(policy2.check(site.url("/yes")))
        assert v_ok.decision == RobotsDecision.ALLOWED
    finally:
        site.stop()

    # 404 robots → 允许（ROBOTS-007；先测，改路由前用独立 policy）
    site2 = MirrorSite({"/robots.txt": (404, "text/plain", {}, b"")}).start()
    try:
        settings2 = make_settings(guard_test_allowlist=f"127.0.0.1:{site2.port}")
        policy2 = RobotsPolicy(UrlGuard(settings2), settings2)
        v404 = asyncio_run(policy2.check(site2.url("/whatever")))
        assert v404.decision == RobotsDecision.ALLOWED
    finally:
        site2.stop()

    # 500 robots → 完全禁止（ROBOTS-008 语义）
    site3 = MirrorSite({"/robots.txt": (500, "text/plain", {}, b"")}).start()
    try:
        settings3 = make_settings(guard_test_allowlist=f"127.0.0.1:{site3.port}")
        policy3 = RobotsPolicy(UrlGuard(settings3), settings3)
        v500 = asyncio_run(policy3.check(site3.url("/whatever")))
        assert v500.decision == RobotsDecision.UNAVAILABLE
    finally:
        site3.stop()


def _check_with_robots(
    policy: RobotsPolicy,
    settings: Settings,
    site: MirrorSite,
    path: str,
    *,
    robots_status: int,
) -> object:
    """替换 robots.txt 响应状态（404/500 用例）。"""
    from crawl_runtime.robots.policy import RobotsVerdict

    async def _run() -> RobotsVerdict:
        # 直接调 _fetch_and_parse 太深；用 check 但先改路由
        site.routes["/robots.txt"] = (robots_status, "text/plain", {}, b"")
        return await policy.check(site.url(path))

    return asyncio_run(_run())


def test_robots_008_500_full_forbid() -> None:
    site = MirrorSite({"/robots.txt": (500, "text/plain", {}, b"")}).start()
    try:
        settings = make_settings(guard_test_allowlist=f"127.0.0.1:{site.port}")
        policy = RobotsPolicy(UrlGuard(settings), settings)
        v = asyncio_run(policy.check(site.url("/anything")))
        assert v.decision == RobotsDecision.UNAVAILABLE
        assert v.allowed is False
    finally:
        site.stop()


def test_robots_009_unreachable_full_forbid() -> None:
    """不可达（DNS 失败）→ 全禁止。"""
    resolver = MockResolverBuilder().fail("down.example.com").build()
    settings = make_settings(guard_test_allowlist="down.example.com:80")
    guard = UrlGuard(settings, resolver=resolver)
    policy = RobotsPolicy(guard, settings)
    v = asyncio_run(policy.check("http://down.example.com/robots.txt"))
    assert v.decision == RobotsDecision.UNAVAILABLE


def test_robots_010_redirect_ge5_unavailable() -> None:
    """重定向 ≥5 跳视为不可用。"""
    routes: dict[str, tuple[int, str, dict[str, str], bytes]] = {}
    # /r0 → /r1 → ... → /r5 → /r6（6 跳 > 5）
    for i in range(7):
        routes[f"/r{i}"] = (302, "text/plain", {"Location": f"/r{i + 1}"}, b"")
    routes["/r7"] = (200, "text/plain", {}, b"User-agent: *\nDisallow: /x\n")
    site = MirrorSite(routes).start()
    try:
        settings = make_settings(guard_test_allowlist=f"127.0.0.1:{site.port}")
        policy = RobotsPolicy(UrlGuard(settings), settings)
        # robots.txt 自身在 /robots.txt；构造重定向链到 robots
        routes["/robots.txt"] = (302, "text/plain", {"Location": "/r0"}, b"")
        v = asyncio_run(policy.check(site.url("/x")))
        assert v.decision == RobotsDecision.UNAVAILABLE
    finally:
        site.stop()


def test_robots_011_cache_24h() -> None:
    """缓存：24h 内复用；命中不重复请求（访问日志计数）。"""
    site = MirrorSite(
        {"/robots.txt": (200, "text/plain", {}, b"User-agent: *\nDisallow: /no/\n")}
    ).start()
    try:
        settings = make_settings(guard_test_allowlist=f"127.0.0.1:{site.port}")
        policy = RobotsPolicy(UrlGuard(settings), settings)
        asyncio_run(policy.check(site.url("/no/a")))
        first_hits = sum(1 for _, p in site.access_log() if p == "/robots.txt")
        asyncio_run(policy.check(site.url("/no/b")))
        second_hits = sum(1 for _, p in site.access_log() if p == "/robots.txt")
        assert first_hits == 1
        assert second_hits == 1  # 缓存命中，不重复抓
    finally:
        site.stop()


def test_robots_012_size_limit_500kib() -> None:
    """≥500KiB 解析；上限 512KiB 截断。"""
    big = "User-agent: *\n" + "Disallow: /x/\n" * 60_000  # ~1.2MB
    rf = parse_robots(big, max_bytes=512 * 1024)
    assert rf.truncated is True
    assert rf.allowed(UA, "/x/a")[0] is False
    rf2 = parse_robots(big, max_bytes=1024 * 1024)
    assert rf2.truncated is False


def test_robots_013_sitemap_collected() -> None:
    rf = parse_robots("User-agent: *\nSitemap: https://example.com/sitemap.xml\n")
    assert rf.sitemaps == ["https://example.com/sitemap.xml"]


def test_robots_014_crawl_delay_hint_only() -> None:
    rf = parse_robots("User-agent: *\nCrawl-delay: 5\n")
    assert rf.crawl_delay == 5.0  # 仅提示；限速仍以 per_host 配置为准
    assert rf.allowed(UA, "/any")[0] is True


def test_robots_015_disallowed_from_sitemap_not_fetched() -> None:
    """robots 禁止的 URL：skipped(robots_disallowed)（经 orchestrator）。"""
    site = MirrorSite(
        {
            "/robots.txt": (200, "text/plain", {}, b"User-agent: *\nDisallow: /no/\n"),
            "/no/page": (200, "text/html", {}, b"<html><body>hidden</body></html>"),
        }
    ).start()
    try:
        settings = make_settings(guard_test_allowlist=f"127.0.0.1:{site.port}")
        from crawl_runtime.fetch.base import FetchRequest, Outcome
        from crawl_runtime.fetch.orchestrator import FetchOrchestrator
        from crawl_runtime.fetch.registry import ProviderRegistry

        guard = UrlGuard(settings)
        orch = FetchOrchestrator(
            guard, RobotsPolicy(guard, settings), ProviderRegistry(guard, settings)
        )
        result = asyncio_run(orch.fetch(FetchRequest(url=site.url("/no/page"))))
        assert result.outcome == Outcome.SKIPPED
        assert result.error_code == "robots_disallowed"
        assert result.robots_decision == RobotsDecision.DISALLOWED
        # 访问日志无 /no/page（不抓）
        assert all(p != "/no/page" for _, p in site.access_log())
    finally:
        site.stop()


def asyncio_run(coro: object) -> object:
    import asyncio

    return asyncio.get_event_loop().run_until_complete(coro)  # type: ignore[arg-type]
