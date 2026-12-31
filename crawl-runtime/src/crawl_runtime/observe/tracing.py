"""OpenTelemetry 最小接线（trace 关联；P1 不部署 Collector，ADR-017）。

无 Collector 时 SDK 默认 NoOp exporter 仍工作：trace_id 生成并贯穿日志/响应头，
P2 加 exporter 即生效。
"""

from __future__ import annotations

from opentelemetry import trace
from opentelemetry.sdk.resources import Resource
from opentelemetry.sdk.trace import TracerProvider
from opentelemetry.sdk.trace.export import BatchSpanProcessor
from opentelemetry.trace import Span, Tracer

_provider: TracerProvider | None = None
_tracer: Tracer | None = None


def init_tracing(service_name: str = "crawl-runtime") -> None:
    global _provider, _tracer  # noqa: PLW0603
    if _tracer is not None:
        return
    _provider = TracerProvider(resource=Resource.create({"service.name": service_name}))
    trace.set_tracer_provider(_provider)
    _tracer = trace.get_tracer("crawl_runtime")


def get_tracer() -> Tracer:
    global _tracer  # noqa: PLW0603
    if _tracer is None:
        init_tracing()
        assert _tracer is not None
    return _tracer


def current_trace_id() -> str | None:
    span = trace.get_current_span()
    ctx = span.get_span_context()
    if not ctx.is_valid:
        return None
    return format(ctx.trace_id, "032x")


def start_span(name: str, **attributes: object) -> Span:
    return get_tracer().start_span(name, attributes={k: str(v) for k, v in attributes.items()})