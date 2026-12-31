"""Guard 错误：typed error + 原因码（禁止字符串比较，AGENTS.md §5）。

原因码与 ``contracts/internal/crawl-runtime.internal.yaml`` GuardReject.error.code 对齐；
``contracts/security/url-guard-cases.json`` 的 ``reason_code`` 为其子集/别名。
"""

from __future__ import annotations

from enum import StrEnum


class GuardReason(StrEnum):
    INVALID_URL = "invalid_url"
    URL_REJECTED = "url_rejected_by_guard"
    BLOCKED_PRIVATE = "url_blocked_private_address"
    BLOCKED_REDIRECT = "url_blocked_redirect"
    REDIRECT_LIMIT = "redirect_limit"
    RESPONSE_TOO_LARGE = "response_too_large"
    DECOMPRESSED_TOO_LARGE = "decompressed_too_large"
    TIMEOUT = "timeout"
    CONNECTION_ERROR = "connection_error"
    CONTENT_TYPE_REJECTED = "content_type_rejected"


#: 端点/契约对外暴露的 code 集合（GuardReject.error.code 枚举）。
CONTRACT_CODES: frozenset[str] = frozenset(
    {
        "url_rejected_by_guard",
        "url_blocked_private_address",
        "url_blocked_redirect",
        "redirect_limit",
        "invalid_url",
        "invalid_request",
        "response_too_large",
        "decompressed_too_large",
        "timeout",
        "connection_error",
        "content_type_rejected",
    }
)

#: cases 文件 reason_code → GuardReason 的规范化映射（如 invalid_url 承载语法类拒绝）。
_CASES_REASON_ALIASES: dict[str, GuardReason] = {
    "invalid_url": GuardReason.INVALID_URL,
}


class GuardError(Exception):
    """Guard 拒绝：携带原因码与可选明细（不泄露凭据/正文）。"""

    def __init__(
        self,
        reason: GuardReason,
        message: str = "",
        *,
        url: str | None = None,
        details: list[dict[str, object]] | None = None,
    ) -> None:
        self.reason = reason
        self.message = message or str(reason)
        self.url = url
        self.details = details or []
        super().__init__(f"{reason}: {self.message}")


def reason_from_cases(code: str) -> GuardReason:
    """把 cases 文件的 reason_code 规范化为 GuardReason。"""
    return _CASES_REASON_ALIASES.get(code, GuardReason(code))
