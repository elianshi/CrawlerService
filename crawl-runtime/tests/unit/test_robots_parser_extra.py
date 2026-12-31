"""robots 解析器补充用例（RFC 9309 边界）。"""

from __future__ import annotations

from crawl_runtime.robots.parser import parse_robots

UA = "CrawlerServiceBot/0.1"


def test_empty_disallow_allows_all() -> None:
    """空 Disallow 语义：允许所有。"""
    rf = parse_robots("User-agent: *\nDisallow:\n")
    assert rf.allowed(UA, "/anything")[0] is True


def test_dollar_anchor_with_wildcard() -> None:
    rf = parse_robots("User-agent: *\nDisallow: /*.pdf$\n")
    assert rf.allowed(UA, "/a/b.pdf")[0] is False
    assert rf.allowed(UA, "/a/b.pdf?x=1")[0] is True  # $ 锚定结尾（query 不计入）
    assert rf.allowed(UA, "/a/b.pdft")[0] is True


def test_wildcard_middle() -> None:
    rf = parse_robots("User-agent: *\nDisallow: /*/tmp/\n")
    assert rf.allowed(UA, "/a/tmp/x")[0] is False
    assert rf.allowed(UA, "/tmp/x")[0] is True


def test_longest_match_allows_subpath() -> None:
    rf = parse_robots("User-agent: *\nDisallow: /docs/\nAllow: /docs/public/\n")
    assert rf.allowed(UA, "/docs/x")[0] is False
    assert rf.allowed(UA, "/docs/public/x")[0] is True


def test_comment_lines_ignored() -> None:
    rf = parse_robots("# 注释\nUser-agent: *\nDisallow: /x\n# 另一行注释\n")
    assert rf.allowed(UA, "/x")[0] is False
    assert rf.allowed(UA, "/y")[0] is True


def test_multiple_user_agents_in_group() -> None:
    rf = parse_robots("User-agent: bot1\nUser-agent: bot2\nDisallow: /z\n")
    assert rf.allowed("bot1/1.0", "/z")[0] is False
    assert rf.allowed("bot2/1.0", "/z")[0] is False


def test_group_without_rules_defaults_allow() -> None:
    """无匹配规则的组 → 允许（空规则列表）。"""
    rf = parse_robots("User-agent: otherbot\nDisallow: /z\n")
    assert rf.allowed(UA, "/z")[0] is True


def test_empty_robots_file() -> None:
    rf = parse_robots("")
    assert rf.allowed(UA, "/x")[0] is True
    assert rf.sitemaps == []


def test_only_whitespace() -> None:
    rf = parse_robots("\n\n   \n")
    assert rf.allowed(UA, "/x")[0] is True


def test_sitemap_multiple() -> None:
    rf = parse_robots(
        "User-agent: *\n"
        "Sitemap: https://example.com/s1.xml\n"
        "Sitemap: https://example.com/s2.xml\n"
    )
    assert rf.sitemaps == ["https://example.com/s1.xml", "https://example.com/s2.xml"]


def test_crawl_delay_invalid_ignored() -> None:
    rf = parse_robots("User-agent: *\nCrawl-delay: abc\n")
    assert rf.crawl_delay is None


def test_crawl_delay_numeric() -> None:
    rf = parse_robots("User-agent: *\nCrawl-delay: 2.5\n")
    assert rf.crawl_delay == 2.5


def test_truncation_flag_and_rules() -> None:
    big = "User-agent: *\nDisallow: /x/\n" * 40_000  # ~1.2MB
    rf = parse_robots(big, max_bytes=512 * 1024)
    assert rf.truncated is True
    assert rf.allowed(UA, "/x/a")[0] is False


def test_no_user_agent_header_disallow_implied_group() -> None:
    """无 user-agent 头的 Disallow：隐式 * 组（常见容错）。"""
    rf = parse_robots("Disallow: /secret\n")
    assert rf.allowed(UA, "/secret")[0] is False
    assert rf.allowed(UA, "/open")[0] is True


def test_mixed_case_fields() -> None:
    rf = parse_robots("USER-AGENT: *\nDISALLOW: /x\nALLOW: /x/ok\n")
    assert rf.allowed(UA, "/x")[0] is False
    assert rf.allowed(UA, "/x/ok")[0] is True


def test_allow_and_disallow_equal_length_allow_wins() -> None:
    rf = parse_robots("User-agent: *\nDisallow: /a\nAllow: /a\n")
    allowed, rule = rf.allowed(UA, "/a")
    assert allowed is True
    assert rule is not None and rule.allow
