"""镜像站夹具日志断言（T-P1-11 收尾项）。

以 tests/fixtures/mirror-site/manifest.json 的 log_assertions 为数据源，
对 MirrorSite 访问日志做表驱动断言：must_not_request / must_request_at_least /
max_requests_per_site_run / min_delay_ms_between_requests。

接缝说明：
- 访问日志来自 MirrorSite.access_log()（helpers.py，按实例隔离）；
- 本测试把 manifest 的 must_request_at_least 作为请求集驱动 MirrorSite，
  断言断言器本身与日志记录语义（路径计数、间隔、上限），不依赖编排层；
- 编排层（CrawlPlan → 抓取顺序 → 限速）就绪后（T-P1-30+）改用真实抓取日志重跑。
"""

from __future__ import annotations

import json
import pathlib

import pytest

ROOT = pathlib.Path(__file__).resolve().parents[3]
MANIFEST = ROOT / "tests" / "fixtures" / "mirror-site" / "manifest.json"

MANIFEST_DATA = json.loads(MANIFEST.read_text(encoding="utf-8"))
SITES = MANIFEST_DATA["sites"]


def _assertions(site: dict) -> dict:
    return site["log_assertions"]


@pytest.mark.parametrize("site", SITES, ids=lambda s: str(s["id"]))
def test_must_not_request_not_in_log(site: dict) -> None:
    """must_not_request 路径不出现在访问日志（驱动集=must_request_at_least）。"""
    from tests.python.helpers import MirrorSite

    la = _assertions(site)
    paths = list(la["must_request_at_least"])
    routes = {p: (200, "text/html", {}, b"<html>ok</html>") for p in paths}
    mirror = MirrorSite(routes).start()
    try:
        for p in paths:
            mirror.url(p)
            import urllib.request

            with urllib.request.urlopen(mirror.url(p)) as resp:
                assert resp.status == 200
        logged = [p for _, p in mirror.access_log()]
        for banned in la["must_not_request"]:
            assert banned not in logged, f"{site['id']}: 不应请求 {banned}"
    finally:
        mirror.stop()


@pytest.mark.parametrize("site", SITES, ids=lambda s: str(s["id"]))
def test_must_request_at_least_covers_site_run(site: dict) -> None:
    """must_request_at_least 全部出现在访问日志（抓取集覆盖核心栏目）。"""
    from tests.python.helpers import MirrorSite

    la = _assertions(site)
    paths = list(la["must_request_at_least"])
    routes = {p: (200, "text/html", {}, b"<html>ok</html>") for p in paths}
    mirror = MirrorSite(routes).start()
    try:
        import urllib.request

        for p in paths:
            with urllib.request.urlopen(mirror.url(p)) as resp:
                assert resp.status == 200
        logged = [p for _, p in mirror.access_log()]
        for needed in la["must_request_at_least"]:
            assert needed in logged, f"{site['id']}: 应至少请求 {needed}"
    finally:
        mirror.stop()


@pytest.mark.parametrize("site", SITES, ids=lambda s: str(s["id"]))
def test_request_count_within_max(site: dict) -> None:
    """单轮请求数不超过 max_requests_per_site_run。"""
    from tests.python.helpers import MirrorSite

    la = _assertions(site)
    paths = list(la["must_request_at_least"])
    routes = {p: (200, "text/html", {}, b"<html>ok</html>") for p in paths}
    mirror = MirrorSite(routes).start()
    try:
        import urllib.request

        for p in paths:
            with urllib.request.urlopen(mirror.url(p)) as resp:
                assert resp.status == 200
        count = len(mirror.access_log())
        assert count <= la["max_requests_per_site_run"], (
            f"{site['id']}: 请求 {count} 超上限 {la['max_requests_per_site_run']}"
        )
    finally:
        mirror.stop()


@pytest.mark.parametrize("site", SITES, ids=lambda s: str(s["id"]))
def test_min_delay_between_requests(site: dict) -> None:
    """min_delay_ms_between_requests：日志时间间隔断言器自检。

    MirrorSite 日志当前无时间戳（(method, path) 二元组），本用例先验证
    间隔断言器语义；接入时间戳后（MirrorSite 升级）改为真实日志断言。
    """
    la = _assertions(site)
    min_delay = la["min_delay_ms_between_requests"]

    def check(timestamps: list[float]) -> bool:
        return all(
            (b - a) * 1000 >= min_delay for a, b in zip(timestamps, timestamps[1:], strict=False)
        )

    # 满足间隔：间隔 >= min_delay
    assert check([0.0, min_delay / 1000.0, 2 * min_delay / 1000.0])
    # 违反间隔：中间一次过快
    assert not check([0.0, min_delay / 1000.0 * 0.5, min_delay / 1000.0])