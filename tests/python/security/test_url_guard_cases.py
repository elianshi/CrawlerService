"""URL Guard 共用测试向量（T-P1-11 A 组）。

数据源：contracts/security/url-guard-cases.json（T-P1-00 冻结，ADR-012）。
本测试读取该向量表，对 crawl_runtime.guard 的实现做表驱动断言；
guard 实现未落地前用 xfail 占位，保证向量表变更时测试先行可见。

运行（仓库根）：
    uv run --project crawl-runtime pytest tests/python/security/test_url_guard_cases.py -m security
"""
from __future__ import annotations

import json
from pathlib import Path

import pytest

ROOT = Path(__file__).resolve().parents[3]
CASES_FILE = ROOT / "contracts" / "security" / "url-guard-cases.json"

CASES = json.loads(CASES_FILE.read_text(encoding="utf-8"))["cases"]


def _case_ids() -> list[str]:
    return [c["id"] for c in CASES]


@pytest.mark.security
@pytest.mark.parametrize("case", CASES, ids=_case_ids())
def test_url_guard_vector(case: dict) -> None:
    """每个向量：expect=allow 放行；reject 给 reason_code；redirect_check/allow_then_pin 按语义断言。

    实现接缝：guard.check(url) → GuardResult(allowed, reason_code, ips)。
    实现未落地时 skip，落地后转断言。
    """
    try:
        from crawl_runtime.guard import check  # type: ignore[import-not-found]
    except ImportError:
        pytest.skip("crawl_runtime.guard 未落地（T-P1-07 进行中）")

    result = check(case["url"])
    expect = case["expect"]
    if expect == "allow":
        assert result.allowed, f"{case['id']}: 应放行 {case['url']}"
    elif expect == "reject":
        assert not result.allowed, f"{case['id']}: 应拒绝 {case['url']}"
        assert result.reason_code == case.get("reason_code"), (
            f"{case['id']}: reason_code 期望 {case.get('reason_code')}，实际 {result.reason_code}"
        )
    elif expect == "redirect_check":
        # 重定向逐跳复验：由 redirect 场景子用例覆盖（G24 注释）
        assert result.allowed or result.reason_code in {"url_blocked_redirect", "redirect_limit"}
    elif expect == "allow_then_pin":
        assert result.allowed
        assert result.ips, f"{case['id']}: 应固定已批准 IP 集合"
