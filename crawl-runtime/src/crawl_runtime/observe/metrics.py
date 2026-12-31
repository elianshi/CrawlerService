"""进程内指标注册表（OTel 风格 counter/histogram）。

P1 不部署 Prometheus（ADR-017）：指标先聚合在进程内，经 ``/internal/v1/metrics``
以文本/JSON 暴露；P2 可无缝换 OTel exporter。高基数 ID（URL/request_id）不做 label。
"""

from __future__ import annotations

import threading
from collections import defaultdict
from collections.abc import Mapping


class Counter:
    def __init__(self, name: str, help_text: str = "") -> None:
        self.name = name
        self.help_text = help_text
        self._values: dict[tuple[str, ...], int] = defaultdict(int)
        self._lock = threading.Lock()

    def add(self, value: int = 1, **labels: str) -> None:
        key = tuple(sorted(labels.items()))
        with self._lock:
            self._values[key] += value

    def snapshot(self) -> dict[tuple[str, ...], int]:
        with self._lock:
            return dict(self._values)


class Histogram:
    def __init__(self, name: str, help_text: str = "") -> None:
        self.name = name
        self.help_text = help_text
        self._values: dict[tuple[str, ...], list[float]] = defaultdict(list)
        self._lock = threading.Lock()

    def observe(self, value: float, **labels: str) -> None:
        key = tuple(sorted(labels.items()))
        with self._lock:
            self._values[key].append(value)

    def snapshot(self) -> dict[tuple[str, ...], list[float]]:
        with self._lock:
            return {k: list(v) for k, v in self._values.items()}


class Registry:
    def __init__(self) -> None:
        self._counters: dict[str, Counter] = {}
        self._histograms: dict[str, Histogram] = {}
        self._lock = threading.Lock()

    def counter(self, name: str, help_text: str = "") -> Counter:
        with self._lock:
            if name not in self._counters:
                self._counters[name] = Counter(name, help_text)
            return self._counters[name]

    def histogram(self, name: str, help_text: str = "") -> Histogram:
        with self._lock:
            if name not in self._histograms:
                self._histograms[name] = Histogram(name, help_text)
            return self._histograms[name]

    def render(self) -> dict[str, Mapping[tuple[tuple[str, str], ...], object]]:
        """JSON 友好的全量快照（key 为 label 元组）。"""
        out: dict[str, object] = {}
        for name, c in self._counters.items():
            out[f"counter:{name}"] = {k: v for k, v in c.snapshot().items()}
        for name, h in self._histograms.items():
            stats: dict[str, object] = {}
            for k, values in h.snapshot().items():
                ordered = sorted(values)
                n = len(ordered)
                stats[k] = {
                    "count": n,
                    "sum": sum(ordered),
                    "p50": ordered[n // 2] if n else None,
                    "max": ordered[-1] if n else None,
                }
            out[f"histogram:{name}"] = stats
        return out


METRICS = Registry()

# 具名指标（AGENTS.md §2：Guard 拒绝 / robots 拒绝 / host 速率 / 抓取耗时）
URL_GUARD_REJECTED = METRICS.counter("url_guard_rejected_total", "Guard 拒绝（按 reason）")
ROBOTS_DECISIONS = METRICS.counter("robots_decision_total", "robots 判定（allowed/disallowed/unavailable）")
RATE_LIMIT_WAITED = METRICS.histogram("ratelimit_waited_ms", "限速等待毫秒")
FETCH_DURATION = METRICS.histogram("fetch_duration_ms", "抓取耗时毫秒")
FETCH_OUTCOMES = METRICS.counter("fetch_outcome_total", "抓取结局（按 outcome）")
ROBOTS_RETRIEVAL = METRICS.counter("robots_retrieval_total", "robots.txt 抓取结果")
EXTRACT_CALLED = METRICS.counter("extract_called_total", "抽取调用（按 engine）")