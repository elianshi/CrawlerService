"""``X-Service-Token`` 鉴权（内网服务令牌；health 豁免）。"""

from __future__ import annotations

from fastapi import HTTPException, Request, status

from crawl_runtime.config import Settings


def require_service_token(request: Request, settings: Settings) -> None:
    """校验 ``X-Service-Token``；缺失/不匹配 → 401。令牌为空时仅 dev/test 放行。"""
    expected = settings.service_token_value
    if not expected:
        if settings.app_env == "production":
            raise HTTPException(
                status_code=status.HTTP_401_UNAUTHORIZED,
                detail={"error": {"code": "unauthorized", "message": "service token not configured"}},
            )
        return
    provided = request.headers.get("x-service-token", "")
    if provided != expected:
        raise HTTPException(
            status_code=status.HTTP_401_UNAUTHORIZED,
            detail={"error": {"code": "unauthorized", "message": "invalid service token"}},
        )


__all__ = ["require_service_token"]
