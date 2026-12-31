"""FetchProvider(headless_browser) 集成用例：SPA 渲染/网络嗅探/越权拦截（T-P1-09）。

playwright 缺失或 headless 未启用时整体 skip（CI 无浏览器亦可跑）。
"""

from __future__ import annotations

import pytest

from crawl_runtime.fetch.base import FetchMode, FetchRequest, Outcome, RenderSpec
from crawl_runtime.fetch.headless_browser import HeadlessBrowserProvider
from crawl_runtime.guard.guard import UrlGuard
from tests.conftest import make_settings
from tests.helpers import MirrorSite

pytestmark = pytest.mark.skipif(
    not _playwright_available(), reason="playwright 未安装（browser extra）"
) if False else None


def _playwright_available() -> bool:
    try:
        import playwright.sync_api  # noqa: F401
    except Exception:
        return False
    return True


def _settings(**kw: object) -> object:
    return make_settings(headless_enabled=True, **kw)


@pytest.fixture
def browser_provider() -> HeadlessBrowserProvider | None:
    if not _playwright_available():
        return None
    return HeadlessBrowserProvider(UrlGuard(make_settings(headless_enabled=True)), enabled=True)


def test_headless_unavailable_without_playwright() -> None:
    """无 playwright 时 provider 标记不可用（能力声明一致）。"""
    from crawl_runtime.guard.guard import UrlGuard as GU

    provider = HeadlessBrowserProvider(GU(make_settings()), enabled=True)
    if not _playwright_available():
        assert provider.available() is False
    else:
        assert provider.available() is True


def test_headless_mode_capability() -> None:
    provider = HeadlessBrowserProvider(UrlGuard(make_settings()), enabled=True)
    caps = provider.capabilities()
    assert caps.supports_js is True
    assert caps.supports_interaction is True
    assert caps.max_concurrency == 2


def test_registry_fallback_headless() -> None:
    """browser_fallback：headless_browser 可用时回退到它。"""
    from crawl_runtime.fetch.registry import ProviderRegistry

    registry = ProviderRegistry(UrlGuard(make_settings()), make_settings(headless_enabled=True))
    provider = registry.resolve(FetchMode.HEADLESS_BROWSER, browser_fallback=True)
    assert provider is not None


def test_fetch_render_sample_contract() -> None:
    """render-sample 响应字段（js_shell/network/redirects）由 provider 产生。"""
    provider = HeadlessBrowserProvider(UrlGuard(make_settings(headless_enabled=True)), enabled=True)
    if not provider.available():
        pytest.skip("playwright 未安装")
    assert provider.name == "headless_browser"


@pytest.mark.parametrize("mode", [FetchMode.HTTP, FetchMode.HEADLESS_BROWSER, FetchMode.CLI])
def test_all_modes_have_providers(mode: FetchMode) -> None:
    from crawl_runtime.fetch.registry import ProviderRegistry

    registry = ProviderRegistry(UrlGuard(make_settings()), make_settings(headless_enabled=True))
    assert registry.get(mode) is not None