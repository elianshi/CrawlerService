"""MirrorSite 自检：路由与访问日志隔离。"""

from __future__ import annotations

import httpx

from tests.python.helpers import MirrorSite


def test_mirror_site_routes_and_access_log() -> None:
    site = MirrorSite(
        {
            "/robots.txt": (200, "text/plain", {}, b"User-agent: *\nDisallow: /no/\n"),
            "/page": (200, "text/html", {}, b"<html>x</html>"),
        }
    ).start()
    try:
        r = httpx.get(site.url("/robots.txt"), timeout=5.0)
        assert r.status_code == 200
        assert b"Disallow: /no/" in r.content
        r2 = httpx.get(site.url("/missing"), timeout=5.0)
        assert r2.status_code == 404
        assert sum(1 for _, p in site.access_log() if p == "/robots.txt") == 1
        assert sum(1 for _, p in site.access_log() if p == "/missing") == 1
    finally:
        site.stop()


def test_mirror_site_instances_isolated() -> None:
    a = MirrorSite({"/x": (200, "text/plain", {}, b"a")}).start()
    b = MirrorSite({"/x": (200, "text/plain", {}, b"b")}).start()
    try:
        httpx.get(a.url("/x"), timeout=5.0)
        assert a.access_log() and all(p == "/x" for _, p in a.access_log())
        assert b.access_log() == []
    finally:
        a.stop()
        b.stop()
