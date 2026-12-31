"""``cli`` FetchProvider 骨架（T-P1-09）：``trafilatura-cli`` 占位。

P1 只保留接口与骨架（参数白名单、无 shell、超时、输出上限、临时目录）；
命令未安装/未登记时 ``available()`` 为 False，registry 回退 ``http``。
P2 再实装具体 CLI（crawl4ai-cli / monolith 等按能力登记白名单）。
"""

from __future__ import annotations

import shutil
import time
from pathlib import Path

from crawl_runtime.fetch.base import (
    FetchContext,
    FetchMode,
    FetchProvider,
    FetchRequest,
    FetchResult,
    Outcome,
    ProviderCapabilities,
)

#: CLI 白名单（命令名 → 能力）；未登记命令拒绝执行。
CLI_ALLOWLIST: dict[str, tuple[str, ...]] = {
    "trafilatura-cli": ("--html", "--output", "--max-length"),
}


class CliFetchProvider(FetchProvider):
    mode = FetchMode.CLI
    name = "cli"

    def __init__(self, command: str = "trafilatura-cli", *, timeout_s: float = 30.0) -> None:
        self._command = command
        self._timeout_s = timeout_s

    def capabilities(self) -> ProviderCapabilities:
        return ProviderCapabilities(
            supports_js=False,
            supports_interaction=False,
            supports_screenshot=False,
            supports_conditional_request=False,
            max_concurrency=1,
        )

    def available(self) -> bool:
        return shutil.which(self._command) is not None

    async def fetch(self, req: FetchRequest, ctx: FetchContext) -> FetchResult:
        started = time.monotonic()
        result = FetchResult(
            request_id=req.request_id,
            attempt_id=req.attempt_id,
            url=req.url,
            fetch_mode=str(req.mode),
            provider=self._command,
        )
        if not self.available():
            result.outcome = Outcome.PERMANENT_ERROR
            result.error_code = "provider_unavailable"
            result.duration_ms = int((time.monotonic() - started) * 1000)
            return result

        # 骨架：参数白名单 + 无 shell + 临时目录 + 输出上限（P2 实装解析）
        import tempfile

        allowed_args = CLI_ALLOWLIST.get(self._command, ())
        del allowed_args  # P2 使用
        with tempfile.TemporaryDirectory(prefix="cs-cli-") as tmp:
            out_path = Path(tmp) / "output.html"
            del out_path
            result.outcome = Outcome.PERMANENT_ERROR
            result.error_code = "cli_not_implemented"
        result.duration_ms = int((time.monotonic() - started) * 1000)
        return result


__all__ = ["CliFetchProvider", "CLI_ALLOWLIST"]
