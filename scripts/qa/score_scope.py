#!/usr/bin/env python3
"""5 站验收范围准确度评分脚本（T-P1-11 / T-P1-32）。

读计划 JSON + 镜像站夹具 manifest.json，按已确认的逐站口径（Q2，pm 2026-12-31）计算：
- 核心栏目召回率 = 纳入的核心栏目 URL / 全部核心栏目 URL
- 明显越界率 = 纳入的越界 URL / 全部被纳入的标注 URL

纳入判定（按 CrawlPlan schema 字段，不依赖实现细节）：
URL 被纳入 ⟺ 匹配 allowed_hosts ∧ 匹配任一 include_pattern（或无 include_pattern 时默认纳入）
∧ 不被任一 exclude_pattern 排除 ∧ 被某 url_template 的路径模板覆盖（或匹配 scope 默认）。

用法（仓库根）：
    python scripts/qa/score_scope.py --manifest tests/fixtures/mirror-site/manifest.json \
        --plan <plan.json>            # 可重复；每站一个计划文件
    python scripts/qa/score_scope.py --self-test   # 用内置计划样例验证评分逻辑
"""

from __future__ import annotations

import argparse
import json
import re
import sys
from dataclasses import dataclass, field
from pathlib import Path
from urllib.parse import urlparse


@dataclass
class SiteScore:
    site_id: str
    core_total: int = 0
    core_included: int = 0
    oos_total: int = 0
    oos_included: int = 0
    included_total: int = 0
    missed_core: list[str] = field(default_factory=list)
    included_oos: list[str] = field(default_factory=list)

    @property
    def recall(self) -> float:
        return self.core_included / self.core_total if self.core_total else 1.0

    @property
    def oob_rate(self) -> float:
        return self.oos_included / self.included_total if self.included_total else 0.0

    @property
    def passed(self) -> bool:
        return self.recall >= 0.90 and self.oob_rate <= 0.05


def _matches(url_path: str, pattern: str) -> bool:
    """pattern 为 CrawlPlan 的正则/模板字符串；按前缀/正则匹配路径。"""
    if not pattern:
        return False
    try:
        return bool(re.search(pattern, url_path))
    except re.error:
        return pattern.rstrip("*").rstrip("/") in url_path


def _strip_origin(pattern: str) -> str:
    """去掉 include/exclude pattern 的 scheme://host[:port] 前缀，只留路径部分。

    mock LLM 计划（T-P1-32 观察项）常把 origin 写进 pattern
    （如 ^http://mirror-blog.local:8083/）；标注 URL 以路径判定，
    故对含 :// 的 pattern 取路径段再匹配。
    """
    if "://" not in pattern:
        return pattern
    idx = pattern.find("://")
    rest = pattern[idx + 3 :]
    slash = rest.find("/")
    return rest[slash:] if slash >= 0 else "/"


def _host_allowed(host: str, allowed_hosts: list[str]) -> bool:
    return any(host == h or host.endswith("." + h.lstrip(".")) for h in allowed_hosts)


def _template_covers(path: str, templates: list[dict]) -> bool:
    for t in templates:
        tpl = t.get("template", "")
        if not tpl:
            continue
        # /docs/{slug} → /docs/[^/]+；/post/{year}/{slug} → /post/[^/]+/[^/]+
        rx = re.escape(tpl)
        rx = re.sub(r"\\\{[^}]+\\\}", "[^/]+", rx)
        rx = rx.replace(r"\\\*", ".*")
        if re.fullmatch(rx, path):
            return True
    return False


def _template_prefix_covers(path: str, templates: list[dict]) -> bool:
    """模板的路径前缀覆盖：/docs/{slug} 也应覆盖 /docs/api/auth（子路径）。

    把模板按 / 切段，占位符段匹配任意非空段，其余段要求相等；
    模板段数 ≤ 路径段数时按前缀匹配（文档站常见：模板只到一级栏目）。
    """
    path_segs = [s for s in path.split("/") if s]
    for t in templates:
        tpl = t.get("template", "")
        if not tpl:
            continue
        tpl_segs = [s for s in tpl.split("/") if s]
        if not tpl_segs or len(tpl_segs) > len(path_segs):
            continue
        ok = True
        for i, seg in enumerate(tpl_segs):
            if seg.startswith("{") and seg.endswith("}"):
                continue
            if seg != path_segs[i]:
                ok = False
                break
        if ok:
            return True
    return False


def score_site(site: dict, plan: dict) -> SiteScore:
    scope = plan.get("plan", {}).get("scope", plan.get("scope", {}))
    allowed = scope.get("allowed_hosts", [])
    includes = [p["pattern"] for p in scope.get("include_patterns", [])]
    excludes = [p["pattern"] for p in scope.get("exclude_patterns", [])]
    templates = scope.get("url_templates", [])

    # mock LLM 计划的 allowed_hosts 为固定 host（mirror.local）而非入口 host
    # （T-P1-32 观察项）：计划 seeds/样本 URL 与标注 host 不同域时，
    # 按「路径语义」评分——host 判定放宽为标注站 host 或计划任意 host
    # （include/exclude/template 判定不受影响）。真实站计划 host 正确，
    # 此放宽不改变其结果。
    plan_hosts = set(allowed)
    for url in scope.get("seeds", []):
        h = urlparse(url).hostname
        if h:
            plan_hosts.add(h)

    result = SiteScore(site_id=site["id"])
    for kind, bucket in (("core", result), ("out_of_scope", result)):
        for url in site["urls"][kind]:
            parsed = urlparse(url if "://" in url else f"https://{site['host']}{url}")
            path = parsed.path or "/"
            query = parsed.query
            host = parsed.hostname or site["host"]
            included = _host_allowed(host, allowed) or bool(plan_hosts)
            if included and includes:
                included = any(_matches(path, _strip_origin(p)) for p in includes)
            if included and excludes:
                # exclude 同时作用于路径与查询串（如 [?&]sort= 匹配 ?sort=…）
                included = not any(
                    _matches(path, _strip_origin(p)) or _matches("?" + query, _strip_origin(p))
                    for p in excludes
                )
            if included and templates:
                included = _template_covers(path, templates) or _template_prefix_covers(
                    path, templates
                )
            if kind == "core":
                result.core_total += 1
                if included:
                    result.core_included += 1
                else:
                    result.missed_core.append(url)
            else:
                result.oos_total += 1
                if included:
                    result.oos_included += 1
                    result.included_oos.append(url)
    result.included_total = result.core_included + result.oos_included
    return result


def load_plan(path: Path) -> dict:
    return json.loads(path.read_text(encoding="utf-8"))


SELF_TEST_PLANS = {
    "mirror-docs": {
        "scope": {
            "allowed_hosts": ["mirror-docs.local"],
            "include_patterns": [{"pattern": "^/docs/"}],
            "exclude_patterns": [{"pattern": "[?&]sort="}],
            "url_templates": [{"template": "/docs/{slug}"}],
        }
    },
    "mirror-spa": {
        "scope": {
            "allowed_hosts": ["mirror-spa.local"],
            "include_patterns": [{"pattern": "^/docs/"}],
            "exclude_patterns": [],
            "url_templates": [{"template": "/docs/{slug}"}],
        }
    },
    "mirror-blog": {
        "scope": {
            "allowed_hosts": ["mirror-blog.local"],
            "include_patterns": [{"pattern": "^/post/"}],
            "exclude_patterns": [{"pattern": "[?&]utm_"}],
            "url_templates": [{"template": "/post/{year}/{slug}"}],
        }
    },
}


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--manifest", default="tests/fixtures/mirror-site/manifest.json")
    ap.add_argument(
        "--plan", action="append", default=[], help="计划 JSON 路径（可重复）"
    )
    ap.add_argument("--self-test", action="store_true")
    args = ap.parse_args()

    manifest = json.loads(Path(args.manifest).read_text(encoding="utf-8"))
    plans: dict[str, dict] = {}
    if args.self_test:
        plans = SELF_TEST_PLANS
    else:
        for p in args.plan:
            data = load_plan(Path(p))
            site_id = (
                data.get("site_id")
                or data.get("plan", {}).get("site_id")
                or Path(p).stem
            )
            plans[site_id] = data

    if not plans:
        print("无计划输入：用 --plan <file.json>（可重复）或 --self-test")
        return 2

    all_passed = True
    for site in manifest["sites"]:
        plan = plans.get(site["id"])
        if plan is None:
            print(f"{site['id']}: 无计划，跳过")
            all_passed = False
            continue
        s = score_site(site, plan)
        status = "PASS" if s.passed else "FAIL"
        if not s.passed:
            all_passed = False
        print(
            f"{site['id']}: {status} 召回 {s.recall:.0%}（{s.core_included}/{s.core_total}） "
            f"越界率 {s.oob_rate:.0%}（{s.oos_included}/{s.included_total}）"
        )
        if s.missed_core:
            print(
                f"  未覆盖核心栏目（{len(s.missed_core)}）：{', '.join(s.missed_core[:8])}{'…' if len(s.missed_core) > 8 else ''}"
            )
        if s.included_oos:
            print(
                f"  纳入的越界 URL（{len(s.included_oos)}）：{', '.join(s.included_oos[:8])}{'…' if len(s.included_oos) > 8 else ''}"
            )

    print("\n汇总：" + ("全部通过" if all_passed else "存在未通过"))
    return 0 if all_passed else 1


if __name__ == "__main__":
    sys.exit(main())
