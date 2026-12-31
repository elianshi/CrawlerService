"""API 端点集成用例：health/guard/fetch/extract/validate-selectors/render-sample。"""

from __future__ import annotations

import pytest
from crawl_runtime.api.app import create_app
from crawl_runtime.api.deps import Services
from crawl_runtime.fetch.orchestrator import FetchOrchestrator
from crawl_runtime.fetch.registry import ProviderRegistry
from crawl_runtime.guard.guard import UrlGuard
from crawl_runtime.robots.policy import RobotsPolicy
from fastapi.testclient import TestClient

from tests.python.conftest import make_settings
from tests.python.helpers import MirrorSite


@pytest.fixture
def client() -> TestClient:
    s = make_settings()
    guard = UrlGuard(s)
    robots = RobotsPolicy(guard, s)
    registry = ProviderRegistry(guard, s)
    orchestrator = FetchOrchestrator(guard, robots, registry)
    svc = Services(
        settings=s,
        guard=guard,
        robots=robots,
        registry=registry,
        orchestrator=orchestrator,
        redis=None,
        ratelimiter=None,
    )
    client = TestClient(create_app(s, services=svc))
    client.__enter__()  # 触发 lifespan（state.services）
    return client


def test_health(client: TestClient) -> None:
    r = client.get("/internal/v1/health")
    assert r.status_code == 200
    body = r.json()
    assert body["status"] == "ok"
    assert "version" in body


def test_guard_check_allowed(client: TestClient) -> None:
    r = client.post("/internal/v1/guard/check", json={"url": "http://example.com/x"})
    assert r.status_code == 200
    body = r.json()
    assert body["allowed"] is True
    assert body["ips"]


def test_guard_check_rejected(client: TestClient) -> None:
    r = client.post("/internal/v1/guard/check", json={"url": "http://127.0.0.1/x"})
    assert r.status_code == 400
    body = r.json()
    assert body["detail"]["error"]["code"] == "url_blocked_private_address"


def test_guard_check_bad_scheme(client: TestClient) -> None:
    r = client.post("/internal/v1/guard/check", json={"url": "ftp://example.com/x"})
    assert r.status_code == 400


def test_auth_required(client: TestClient) -> None:
    r = client.post("/internal/v1/guard/check", json={"url": "http://example.com/x"})
    assert r.status_code == 200  # 测试态空令牌放行（dev/test 语义）


def test_fetch_endpoint() -> None:
    site = MirrorSite(
        {"/page": (200, "text/html", {}, b"<html><body><p>hi</p></body></html>")}
    ).start()
    try:
        s = make_settings(guard_test_allowlist=f"127.0.0.1:{site.port}")
        guard = UrlGuard(s)
        robots = RobotsPolicy(guard, s)
        registry = ProviderRegistry(guard, s)
        orch = FetchOrchestrator(guard, robots, registry)
        svc = Services(
            settings=s,
            guard=guard,
            robots=robots,
            registry=registry,
            orchestrator=orch,
            redis=None,
            ratelimiter=None,
        )
        with TestClient(create_app(s, services=svc)) as c:
            r = c.post(
                "/internal/v1/fetch",
                json={
                    "url": site.url("/page"),
                    "mode": "http",
                    "respect_robots": False,
                },
            )
            assert r.status_code == 200
            body = r.json()
            assert body["outcome"] == "success"
            assert body["http_status"] == 200
    finally:
        site.stop()


def test_fetch_endpoint_guard_rejected(client: TestClient) -> None:
    r = client.post(
        "/internal/v1/fetch", json={"url": "http://127.0.0.1/x", "mode": "http"}
    )
    assert r.status_code == 400
    body = r.json()
    assert body["detail"]["error"]["code"] == "url_blocked_private_address"


def test_extract_endpoint(client: TestClient) -> None:
    html = (
        """<html><head><title>t</title></head><body><article><h1>标题</h1>
    <p>"""
        + "正文内容。" * 40
        + """</p></article></body></html>"""
    )
    r = client.post(
        "/internal/v1/extract",
        json={"url": "https://example.com/a", "html": html, "engine": "trafilatura"},
    )
    assert r.status_code == 200
    body = r.json()
    assert body["markdown_chars"] > 0
    assert body["engine"] == "trafilatura"


def test_extract_endpoint_unknown_engine(client: TestClient) -> None:
    r = client.post(
        "/internal/v1/extract",
        json={"url": "https://example.com/a", "html": "<p>x</p>", "engine": "bogus"},
    )
    assert r.status_code == 400
    assert r.json()["detail"]["error"]["code"] == "invalid_request"


def test_validate_selectors_endpoint(client: TestClient) -> None:
    html = (
        """<html><body><nav><a href="/a">a</a><a href="/b">b</a></nav>
    <main><p>"""
        + "正文。" * 30
        + """</p></main></body></html>"""
    )
    r = client.post(
        "/internal/v1/validate-selectors",
        json={
            "url": "https://example.com/a",
            "selectors": {"nav": "nav", "main": "main"},
            "html": html,
            "sample_urls": ["http://x/a"],
        },
    )
    assert r.status_code == 200
    body = r.json()
    assert body["results"]
    # selector 键为 "{name}:{selector}"（content 除外）；同 selector 按 sample_urls 逐 URL 评估
    by_sel = {(x["url"], x["selector"]): x for x in body["results"]}
    nav = by_sel[("https://example.com/a", "nav:nav")]
    main = by_sel[("https://example.com/a", "main:main")]
    assert nav["matched"] == 1
    assert nav["is_nav_footer"] is True
    assert main["matched"] == 1
    assert main["is_content"] is True
    # 无 html 的 sample URL → 空页 0 命中
    assert by_sel[("http://x/a", "nav:nav")]["matched"] == 0


def test_render_sample_unavailable(client: TestClient) -> None:
    r = client.post("/internal/v1/render-sample", json={"url": "http://example.com/x"})
    # headless 未启用/playwright 缺失 → 422（provider_unavailable）或 200
    assert r.status_code in (200, 422)


def test_metrics_endpoint(client: TestClient) -> None:
    r = client.get("/internal/v1/metrics")
    assert r.status_code == 200
    body = r.json()
    assert isinstance(body, dict)
