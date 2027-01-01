#!/usr/bin/env python3
"""T-P1-32 五站验收：MCP 6 工具逐站走查 + score_scope.py 召回/越界评分。

站点（qa/five-site-acceptance-plan.md 定稿）：
- S3 mirror-docs（http://mirror-docs.local:8081）——静态文档站（镜像）
- S2 mirror-blog（http://mirror-blog.local:8083）——分页列表/博客（镜像）
- S5 mirror-spa（http://mirror-spa.local:8082）——SPA/混合站（镜像）
- S4 vitepress.dev——真实公网静态文档站
- S1 act.quark.cn hot_news——真实/自有 SPA（冒烟）

每站：analyze_site → 轮询 get_analysis → dry_run_plan → 轮询 get_plan →
（approved 后）记录 checks/估算/样本产出；计划 JSON 落 qa/reports/p1-acceptance/。
召回/越界：对镜像站用 manifest 标注 URL 宇宙 + scripts/qa/score_scope.py --plan。

运行（compose 起环境后，仓库根）：
    python tests/e2e/five_site_acceptance.py [--base-url http://127.0.0.1:8080]
输出：qa/reports/p1-acceptance/*.json + 摘要表（stdout）。
"""

from __future__ import annotations

import argparse
import json
import pathlib
import sys
import time
import urllib.error
import urllib.request

ROOT = pathlib.Path(__file__).resolve().parents[2]
REPORTS = ROOT / "qa" / "reports" / "p1-acceptance"
MANIFEST = ROOT / "tests" / "fixtures" / "mirror-site" / "manifest.json"

SITES = [
    {"id": "S3-mirror-docs", "url": "http://mirror-docs.local:8081/docs/getting-started", "kind": "mirror-docs", "real": False},
    {"id": "S2-mirror-blog", "url": "http://mirror-blog.local:8083/post/2026/crawler-design", "kind": "mirror-blog", "real": False},
    {"id": "S5-mirror-spa", "url": "http://mirror-spa.local:8082/docs/overview", "kind": "mirror-spa", "real": False},
    {"id": "S4-vitepress", "url": "https://vitepress.dev", "kind": "real-docs", "real": True},
    {"id": "S1-quark-hot-news", "url": "https://act.quark.cn/apps/qknewshours/routes/hot_news", "kind": "real-spa", "real": True},
]


class MCP:
    def __init__(self, base_url: str, token: str) -> None:
        self.base_url = base_url.rstrip("/")
        self.token = token
        self._id = 0

    def call(self, tool: str, arguments: dict[str, object]) -> dict[str, object]:
        self._id += 1
        body = {
            "jsonrpc": "2.0",
            "id": self._id,
            "method": "tools/call",
            "params": {"name": tool, "arguments": arguments},
        }
        req = urllib.request.Request(
            f"{self.base_url}/mcp/control",
            data=json.dumps(body).encode("utf-8"),
            headers={"Content-Type": "application/json", "Authorization": f"Bearer {self.token}"},
        )
        try:
            with urllib.request.urlopen(req, timeout=90) as resp:
                return json.loads(resp.read().decode("utf-8"))
        except urllib.error.HTTPError as exc:
            return {"jsonrpc": "2.0", "id": self._id, "error": {"http_status": exc.code, "body": exc.read().decode("utf-8", "replace")[:400]}}


def run_site(mcp: MCP, site: dict[str, object], timeout_s: float = 180) -> dict[str, object]:
    """单站走查：返回 {site, analysis_id, plan_id, version, status, dry_run, checks, estimates, error}。"""
    out: dict[str, object] = {"site": site["id"], "url": site["url"], "real": site["real"]}
    resp = mcp.call("analyze_site", {"url": site["url"]})
    result = resp.get("result")
    if not result:
        out["error"] = resp.get("error")
        out["status"] = "analyze_failed"
        return out
    analysis_id = str(result["analysis_id"])
    out["analysis_id"] = analysis_id
    deadline = time.monotonic() + timeout_s
    plan_id = ""
    while time.monotonic() < deadline:
        time.sleep(4)
        poll = mcp.call("get_analysis", {"analysis_id": analysis_id})
        pr = poll.get("result", {})
        if pr.get("status") == "ready":
            plan_id = str((pr.get("latest_plan") or {}).get("plan_id", ""))
            out["plan_id"] = plan_id
            break
        if pr.get("status") in ("failed", "error"):
            out["status"] = pr.get("status")
            out["error"] = pr
            return out
    if not plan_id:
        out["status"] = "poll_timeout"
        return out

    # 干跑
    dr = mcp.call("dry_run_plan", {"plan_id": plan_id, "base_version": 1})
    r = dr.get("result", {})
    out["dry_run_submitted"] = r.get("status")
    deadline = time.monotonic() + timeout_s
    while time.monotonic() < deadline:
        time.sleep(4)
        poll = mcp.call("get_plan", {"plan_id": plan_id, "version": "latest"})
        pr = poll.get("result", {})
        d = pr.get("dry_run") or {}
        # 修订路径：自动修订生成新版本（新 plan_id），get_plan(latest) 应跟随
        # 最新版本；若 latest 返回旧版本（修复竞态），按 plan_id 重查。
        if pr.get("version", 0) > 1 or d.get("status") in ("passed", "failed"):
            out["version"] = pr.get("version")
            out["plan_status"] = pr.get("status")
            out["dry_run_status"] = d.get("status")
            out["checks"] = {c["check_id"]: c["status"] for c in d.get("checks", [])}
            out["estimated_pages"] = d.get("estimated_pages")
            out["estimated_duration_sec"] = d.get("estimated_duration_sec")
            out["estimated_llm_cost_micros"] = d.get("estimated_llm_cost_micros")
            out["sample_yield_n"] = len(d.get("sample_yield", []))
            out["plan_json"] = pr
            return out
        if pr.get("status") == "approved":
            out["plan_status"] = "approved"
            out["dry_run_status"] = d.get("status")
            return out
    # 超时兜底：按 analysis 的最新计划重查（修订可能换了 plan_id）
    fresh = mcp.call("get_analysis", {"analysis_id": analysis_id})
    fr = fresh.get("result", {})
    latest = fr.get("latest_plan") or {}
    if latest.get("plan_id") and latest.get("plan_id") != plan_id:
        poll2 = mcp.call("get_plan", {"plan_id": latest["plan_id"], "version": "latest"})
        pr2 = poll2.get("result", {})
        d2 = pr2.get("dry_run") or {}
        out["version"] = pr2.get("version")
        out["plan_status"] = pr2.get("status")
        out["dry_run_status"] = d2.get("status")
        out["checks"] = {c["check_id"]: c["status"] for c in d2.get("checks", [])}
        out["estimated_pages"] = d2.get("estimated_pages")
        out["estimated_duration_sec"] = d2.get("estimated_duration_sec")
        out["estimated_llm_cost_micros"] = d2.get("estimated_llm_cost_micros")
        out["sample_yield_n"] = len(d2.get("sample_yield", []))
        out["plan_json"] = pr2
        out["repaired_plan_id"] = latest["plan_id"]
        return out
    out["status"] = "dry_run_poll_timeout"
    return out


def score_mirror(mcp: MCP, site: dict[str, object], plan_json: dict[str, object]) -> dict[str, object] | None:
    """镜像站：manifest 标注 URL 宇宙 + score_scope.py 评分（召回/越界）。"""
    kind = site.get("kind")
    if kind not in ("mirror-docs", "mirror-blog", "mirror-spa"):
        return None
    manifest = json.loads(MANIFEST.read_text(encoding="utf-8"))
    ms = next((s for s in manifest["sites"] if s["id"] == kind), None)
    if ms is None:
        return None
    # 写计划 JSON（score_scope 输入；site_id 键对齐 manifest sites[].id）
    REPORTS.mkdir(parents=True, exist_ok=True)
    plan_file = REPORTS / f"{site['id']}-plan.json"
    scored = {"site_id": ms["id"], **plan_json}
    plan_file.write_text(json.dumps(scored, ensure_ascii=False, indent=2), encoding="utf-8")
    ann_file = REPORTS / f"{site['id']}-annotations.json"
    ann_file.write_text(
        json.dumps(
            {
                "core": ms["urls"]["core"],
                "out_of_scope": ms["urls"]["out_of_scope"],
                "trap": ms["urls"].get("trap", []),
            },
            ensure_ascii=False,
            indent=2,
        ),
        encoding="utf-8",
    )
    return {"plan_file": str(plan_file), "annotations": str(ann_file), "site_id": ms["id"]}


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--base-url", default="http://127.0.0.1:8080")
    ap.add_argument("--token", default="smokekey")
    ap.add_argument("--only", default=None, help="只跑指定 site id（逗号分隔）")
    args = ap.parse_args()

    mcp = MCP(args.base_url, args.token)
    results: list[dict[str, object]] = []
    for site in SITES:
        if args.only and site["id"] not in args.only.split(","):
            continue
        print(f"--- {site['id']} ({site['url']}) ---")
        r = run_site(mcp, site)
        if r.get("plan_json") and not r.get("real"):
            r["scoring"] = score_mirror(mcp, site, r["plan_json"])
        results.append(r)
        summary = {k: v for k, v in r.items() if k != "plan_json"}
        print(json.dumps(summary, ensure_ascii=False))

    REPORTS.mkdir(parents=True, exist_ok=True)
    out = REPORTS / "five-site-results.json"
    out.write_text(json.dumps(results, ensure_ascii=False, indent=2), encoding="utf-8")
    print(f"\n记录：{out}")

    ok = all(
        r.get("dry_run_status") == "passed" and r.get("plan_status") in ("validated", "approved")
        for r in results
    )
    print("五站干跑全过" if ok else "存在未过站点")
    return 0 if ok else 1


if __name__ == "__main__":
    sys.exit(main())