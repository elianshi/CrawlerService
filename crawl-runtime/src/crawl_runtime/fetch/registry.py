"""Provider 注册表：按 ``FetchMode`` 分派；``browser_fallback`` 回退链。

回退顺序（docs/03 §3.5）：``http → headless_browser → provider（若已配置）``；
默认不自动回退 ``fingerprint_browser_mcp``（必须显式选择）。
"""

from __future__ import annotations

from crawl_runtime.config import Settings
from crawl_runtime.fetch.base import FetchMode, FetchProvider
from crawl_runtime.fetch.cli import CliFetchProvider
from crawl_runtime.fetch.headless_browser import HeadlessBrowserProvider
from crawl_runtime.fetch.http import HttpFetchProvider
from crawl_runtime.guard.guard import UrlGuard


class ProviderRegistry:
    def __init__(self, guard: UrlGuard, settings: Settings) -> None:
        self._providers: dict[FetchMode, FetchProvider] = {
            FetchMode.HTTP: HttpFetchProvider(guard),
            FetchMode.HEADLESS_BROWSER: HeadlessBrowserProvider(guard, enabled=settings.headless_enabled),
            FetchMode.CLI: CliFetchProvider(),
        }

    def get(self, mode: FetchMode) -> FetchProvider | None:
        return self._providers.get(mode)

    def resolve(self, mode: FetchMode, browser_fallback: bool = False) -> FetchProvider | None:
        """按 mode 取 provider；``browser_fallback`` 且 http 不可用时回退 headless_browser。"""
        provider = self._providers.get(mode)
        if provider is not None:
            return provider
        if browser_fallback and mode == FetchMode.HTTP:
            return self._providers.get(FetchMode.HEADLESS_BROWSER)
        return None

    def available_modes(self) -> list[str]:
        out: list[str] = []
        for mode, provider in self._providers.items():
            available = getattr(provider, "available", None)
            if available is None or callable(available) and available():
                out.append(str(mode))
        return out


__all__ = ["ProviderRegistry", "FetchMode"]
