"""FetchProvider 合同（T-P1-09；docs/03 §3.5、backend-init-input §1.5）。

业务层只认 ``FetchProvider`` 接口与能力声明，不 import 具体引擎类型。
``FetchRequest``/``FetchResult`` 字段与 ``contracts/internal/crawl-runtime.internal.yaml``
对齐（端点请求/响应为合同子集，P2 Streams 消息复用同合同）。
"""

from __future__ import annotations

from abc import ABC, abstractmethod
from enum import StrEnum
from typing import Any

from pydantic import BaseModel, Field


class FetchMode(StrEnum):
    HTTP = "http"
    HEADLESS_BROWSER = "headless_browser"
    FINGERPRINT_BROWSER_MCP = "fingerprint_browser_mcp"
    CLI = "cli"
    PROVIDER = "provider"


class Outcome(StrEnum):
    SUCCESS = "success"
    NOT_MODIFIED = "not_modified"
    RETRYABLE_ERROR = "retryable_error"
    PERMANENT_ERROR = "permanent_error"
    SKIPPED = "skipped"


class RobotsDecision(StrEnum):
    ALLOWED = "allowed"
    DISALLOWED = "disallowed"
    UNAVAILABLE = "unavailable"
    NOT_CHECKED = "not_checked"


class CostModel(BaseModel):
    unit: str = "page"
    micros_per_page: int = 0


class ProviderCapabilities(BaseModel):
    supports_js: bool = False
    supports_interaction: bool = False
    supports_screenshot: bool = False
    supports_conditional_request: bool = False
    max_concurrency: int = 1
    cost_model: CostModel = Field(default_factory=CostModel)


class ConditionalHeaders(BaseModel):
    etag: str | None = None
    last_modified: str | None = None


class Timeouts(BaseModel):
    connect_ms: int = 5000
    read_ms: int = 20000
    total_ms: int = 60000


class Limits(BaseModel):
    max_bytes: int = 10 * 1024 * 1024
    max_decompressed_bytes: int = 20 * 1024 * 1024
    max_redirects: int = 5


class PerHostPolicy(BaseModel):
    concurrency: int = 1
    delay_ms: int = 1000
    max_rps: float = 1.0


class FetchPolicy(BaseModel):
    respect_robots: bool = True
    per_host: PerHostPolicy = Field(default_factory=PerHostPolicy)
    allowed_hosts: list[str] | None = None


class RenderSpec(BaseModel):
    wait_for_selector: str | None = None
    wait_ms: int | None = None
    scroll: bool = False


class ExtractHints(BaseModel):
    engine: str = "trafilatura"
    selectors: dict[str, str | None] = Field(default_factory=dict)


class FetchRequest(BaseModel):
    """抓取请求（合同字段；端点/Streams 共用）。"""

    request_id: str = ""
    attempt_id: str = ""
    tenant_id: str = ""
    url: str
    mode: FetchMode = FetchMode.HTTP
    provider: str | None = None
    browser_fallback: bool = False
    headers: dict[str, str] = Field(default_factory=dict)
    conditional: ConditionalHeaders = Field(default_factory=ConditionalHeaders)
    timeouts: Timeouts = Field(default_factory=Timeouts)
    limits: Limits = Field(default_factory=Limits)
    render: RenderSpec = Field(default_factory=RenderSpec)
    extract_hints: ExtractHints = Field(default_factory=ExtractHints)
    policy: FetchPolicy = Field(default_factory=FetchPolicy)
    user_agent: str | None = None
    deadline_at: str | None = None  # RFC 3339


class RedirectHop(BaseModel):
    url: str
    status: int


class RateLimitInfo(BaseModel):
    waited_ms: int = 0
    retry_after_ms: int | None = None


class FetchResult(BaseModel):
    """抓取结果（不含正文；正文/大文本进对象存储或端点响应字段）。"""

    request_id: str = ""
    attempt_id: str = ""
    outcome: Outcome = Outcome.SUCCESS
    error_code: str | None = None
    url: str = ""
    final_url: str | None = None
    redirect_chain: list[RedirectHop] = Field(default_factory=list)
    http_status: int | None = None
    content_type: str | None = None
    encoding: str | None = None
    headers_allowed: dict[str, str] = Field(default_factory=dict)
    bytes_received: int = 0
    decompressed_bytes: int = 0
    duration_ms: int = 0
    body_sha256: str | None = None
    raw_key: str | None = None
    markdown_key: str | None = None
    extract_summary: dict[str, Any] = Field(default_factory=dict)
    rendered: dict[str, Any] = Field(default_factory=dict)
    network_log_summary: list[dict[str, Any]] | None = None
    blocked_signal: str | None = None
    robots_decision: RobotsDecision = RobotsDecision.NOT_CHECKED
    rate_limit: RateLimitInfo = Field(default_factory=RateLimitInfo)
    provider: str | None = None
    provider_config_hash: str | None = None
    fetch_mode: str = ""
    extraction_version: str | None = None
    tainted: bool = True  # 网页内容一律 tainted（docs/06 §4.1）


class FetchContext(BaseModel):
    """Provider 执行上下文（Guard 已校验的 URL 与批准 IP、取消信号）。"""

    guard_ips: tuple[str, ...] = ()
    cancelled: bool = False
    extra: dict[str, Any] = Field(default_factory=dict)


class FetchProvider(ABC):
    """抓取 Transport 合同：业务代码只依赖本接口（AGENTS.md §2）。"""

    mode: FetchMode
    name: str = ""

    @abstractmethod
    def capabilities(self) -> ProviderCapabilities: ...

    @abstractmethod
    async def fetch(self, req: FetchRequest, ctx: FetchContext) -> FetchResult: ...


def provider_config_hash(mode: str, provider: str | None, engine_version: str, **params: object) -> str:
    """``sha256(canonical_json({...}))``；永不包含凭据明文。"""
    import hashlib
    import json

    payload: dict[str, object] = {
        "mode": mode,
        "provider": provider,
        "engine_version": engine_version,
        **params,
    }
    canonical = json.dumps(payload, sort_keys=True, separators=(",", ":"), ensure_ascii=False)
    return hashlib.sha256(canonical.encode("utf-8")).hexdigest()
