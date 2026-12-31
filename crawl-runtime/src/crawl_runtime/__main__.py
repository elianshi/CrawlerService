"""CLI 入口：``python -m crawl_runtime`` / ``crawl-runtime``（T-P1-06）。

- ``serve``：起 FastAPI 内部服务（默认 :8081）；
- ``fetch-once <url>``：调试——单 URL 抓取并打印结果摘要；
- ``guard-check <url>``：调试——Guard 预检。
"""

from __future__ import annotations

import asyncio
import json

import typer

app = typer.Typer(add_completion=False, help="crawl-runtime 内部服务与调试命令")


@app.command()
def serve(
    host: str = typer.Option(None, help="监听地址（默认 CS_HOST 或 0.0.0.0）"),
    port: int = typer.Option(None, help="监听端口（默认 CS_PORT 或 8081）"),
) -> None:
    """起服（容器内 ``python -m crawl_runtime`` 即此命令）。"""
    import uvicorn

    from crawl_runtime.config import get_settings

    settings = get_settings()
    uvicorn.run(
        "crawl_runtime.api.app:create_app",
        factory=True,
        host=host or settings.host,
        port=port or settings.port,
        log_level=settings.log_level,
    )


@app.command("fetch-once")
def fetch_once(url: str) -> None:
    """调试：单 URL 抓取（http 模式）并打印结果。"""
    from crawl_runtime.api.deps import build_services
    from crawl_runtime.config import get_settings
    from crawl_runtime.fetch.base import FetchRequest

    async def _run() -> None:
        settings = get_settings()
        svc = build_services(settings)
        result = await svc.orchestrator.fetch(FetchRequest(url=url))
        print(json.dumps(result.model_dump(mode="json"), ensure_ascii=False, indent=2, default=str))

    asyncio.run(_run())


@app.command("guard-check")
def guard_check(url: str) -> None:
    """调试：Guard 预检（仅解析分类）。"""
    from crawl_runtime.config import get_settings
    from crawl_runtime.guard.guard import UrlGuard

    settings = get_settings()
    guard = UrlGuard(settings)
    verdict = guard.check(url)
    print(
        json.dumps(
            {
                "allowed": verdict.allowed,
                "host": verdict.url.host,
                "port": verdict.url.port,
                "ips": [str(ip) for ip in verdict.ips],
            },
            ensure_ascii=False,
        )
    )


def main() -> None:
    app()


if __name__ == "__main__":
    main()
