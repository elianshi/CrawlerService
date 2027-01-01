#!/usr/bin/env python3
"""T-P1-31 site-to-crawl-plan Skill 端到端验证（MCP JSON-RPC 走查）。

按 specs/skills/site-to-crawl-plan/SKILL.md 步骤，用 MCP 6 工具走通
「链接→计划」端到端（本地镜像站；LLM provider=mock 保证可重复）：

1. analyze_site → 轮询 get_analysis 至 ready → get_plan → dry_run_plan →
   轮询 get_plan 至 validated + dry_run passed → approve_plan(confirm:true)；
2. 人工确认点：approve_plan 缺 confirm / confirm=false → schema 拒绝；
3. 失败路径：
   - Guard 拒绝：169.254.169.254（link-local）→ url_blocked_private_address；
   - 编辑→干跑→批准（edit_plan requires_dry_run → dry_run_plan → approve）；
   - plan_version_conflict：过期 base_version（REST/MCP 层 409，见记录）。
4. 一致性断言：tools/list 的 6 工具与 SKILL.md frontmatter tools 一致。

运行（compose 起环境后，仓库根）：
    python tests/e2e/skill_e2e.py [--base-url http://127.0.0.1:8080]
    [--token smokekey] [--url http://mirror-docs.local:8081/docs/getting-started]

退出码：0 全过；1 有失败。输出：stdout 摘要 + JSON 记录（--out 指定，
默认 tests/e2e/last-run.json）。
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
SKILL_TOOLS = ["analyze_site", "get_analysis", "get_plan", "edit_plan", "dry_run_plan", "approve_plan"]

PASS = "PASS"
FAIL = "FAIL"


class E2E:
    def __init__(self, base_url: str, token: str) -> None:
        self.base_url = base_url.rstrip("/")
        self.token = token
        self.results: list[dict[str, object]] = []
        self._rpc_id = 0
        self.audit_rows: list[dict[str, object]] = []
        self._edit_chain_plan_id = ""

    def rpc(self, method: str, params: dict[str, object] | None = None) -> dict[str, object]:
        self._rpc_id += 1
        body = {"jsonrpc": "2.0", "id": self._rpc_id, "method": method}
        if params is not None:
            body["params"] = params
        req = urllib.request.Request(
            f"{self.base_url}/mcp/control",
            data=json.dumps(body).encode("utf-8"),
            headers={"Content-Type": "application/json", "Authorization": f"Bearer {self.token}"},
        )
        try:
            with urllib.request.urlopen(req, timeout=60) as resp:
                return json.loads(resp.read().decode("utf-8"))
        except urllib.error.HTTPError as exc:
            return {"jsonrpc": "2.0", "id": self._rpc_id, "error": {"http_status": exc.code}}

    def call(self, tool: str, arguments: dict[str, object]) -> dict[str, object]:
        return self.rpc("tools/call", {"name": tool, "arguments": arguments})

    def record(self, name: str, ok: bool, detail: str) -> None:
        self.results.append({"name": name, "status": PASS if ok else FAIL, "detail": detail})
        print(f"[{PASS if ok else FAIL}] {name}: {detail}")

    # ── 断言步骤 ──────────────────────────────────────────────

    def step_tools_consistency(self) -> None:
        resp = self.rpc("tools/list")
        tools = resp.get("result", {}).get("tools", [])
        names = sorted(t["name"] for t in tools)
        expected = sorted(SKILL_TOOLS)
        self.record(
            "tools/list 与 SKILL.md 一致",
            names == expected,
            f"tools/list={names} SKILL={expected}",
        )

    def step_guard_reject(self) -> None:
        resp = self.call("analyze_site", {"url": "http://169.254.169.254/latest/meta-data"})
        err = resp.get("error", {})
        code = err.get("data", {}).get("code") if isinstance(err.get("data"), dict) else None
        self.record(
            "Guard 拒绝（link-local）",
            code == "url_blocked_private_address",
            f"error.data.code={code}",
        )

    def step_analyze_poll(self, url: str) -> tuple[str, str] | None:
        resp = self.call("analyze_site", {"url": url})
        result = resp.get("result")
        if not result:
            self.record("analyze_site 提交", False, str(resp.get("error")))
            return None
        analysis_id = str(result["analysis_id"])
        self.record("analyze_site 提交", True, f"analysis_id={analysis_id}")
        deadline = time.monotonic() + 120
        while time.monotonic() < deadline:
            time.sleep(3)
            poll = self.call("get_analysis", {"analysis_id": analysis_id})
            pr = poll.get("result", {})
            status = pr.get("status")
            if status == "ready":
                latest = pr.get("latest_plan") or {}
                plan_id = str(latest.get("plan_id", ""))
                self.record("get_analysis → ready", True, f"plan_id={plan_id}")
                return analysis_id, plan_id
            if status in ("failed", "error"):
                self.record("get_analysis → ready", False, f"status={status}")
                return None
        self.record("get_analysis → ready", False, "轮询 120s 超时")
        return None

    def step_dry_run_and_wait(self, plan_id: str, version: int) -> bool:
        resp = self.call("dry_run_plan", {"plan_id": plan_id, "base_version": version})
        r = resp.get("result", {})
        if r.get("status") not in ("running", "passed"):
            self.record("dry_run_plan 提交", False, str(resp.get("error")))
            return False
        self.record("dry_run_plan 提交", True, f"status={r.get('status')}")
        deadline = time.monotonic() + 120
        while time.monotonic() < deadline:
            time.sleep(3)
            poll = self.call("get_plan", {"plan_id": plan_id, "version": "latest"})
            pr = poll.get("result", {})
            dr = pr.get("dry_run") or {}
            if pr.get("status") == "validated" and dr.get("status") == "passed":
                checks = {c["check_id"]: c["status"] for c in dr.get("checks", [])}
                self.record(
                    "get_plan → validated + dry_run passed",
                    True,
                    f"version={pr.get('version')} checks={checks}",
                )
                return True
            if dr.get("status") == "failed":
                self.record("get_plan → validated + dry_run passed", False, "dry_run failed")
                return False
        self.record("get_plan → validated + dry_run passed", False, "轮询 120s 超时")
        return False

    def step_confirm_gate(self, plan_id: str, version: int) -> None:
        # 缺 confirm → schema 拒绝（required）
        r1 = self.call("approve_plan", {"plan_id": plan_id, "base_version": version})
        ok1 = bool(r1.get("error"))
        # confirm=false → schema 拒绝（const true）
        r2 = self.call("approve_plan", {"plan_id": plan_id, "base_version": version, "confirm": False})
        ok2 = bool(r2.get("error"))
        self.record(
            "approve 确认门禁（缺 confirm / confirm=false 拒绝）",
            ok1 and ok2,
            f"missing confirm → error={ok1}; confirm=false → error={ok2}",
        )

    def step_approve(self, plan_id: str, version: int) -> bool:
        body = {
            "plan_id": plan_id,
            "base_version": version,
            "confirm": True,
            "note": "T-P1-31 e2e approve",
        }
        resp = self.call("approve_plan", body)
        r = resp.get("result", {})
        ok = r.get("status") == "approved"
        self.record("approve_plan(confirm:true)", ok, f"status={r.get('status')} err={resp.get('error')}")
        return ok

    def step_edit_and_redry(self, plan_id: str, version: int) -> bool:
        body = {
            "plan_id": plan_id,
            "base_version": version,
            "edits": [{"op": "set", "path": "/scope/max_pages", "value": 15}],
            "note": "T-P1-31 e2e edit",
        }
        resp = self.call("edit_plan", body)
        r = resp.get("result", {})
        if not r:
            self.record("edit_plan", False, str(resp.get("error")))
            return False
        new_plan = str(r.get("plan_id", plan_id))
        new_version = int(r.get("version", version + 1))
        self._edit_chain_plan_id = new_plan
        self.record(
            "edit_plan → 新版本 + requires_dry_run",
            r.get("requires_dry_run") is True and new_version > version,
            f"plan={new_plan} version={new_version} requires_dry_run={r.get('requires_dry_run')}",
        )
        if not self.step_dry_run_and_wait(new_plan, new_version):
            return False
        return self.step_approve(new_plan, new_version)

    def step_stale_version_conflict(self, plan_id: str, latest_version: int) -> None:
        # 编辑用过期 base_version（latest-1）→ plan_version_conflict（409，MCP 透传）。
        # 注意：编辑生成新版本后旧版本即 superseded，故本步骤在编辑之后执行，
        # 且对"当前最新版本"用 stale=latest-1 触发冲突。
        stale = max(1, latest_version - 1)
        resp = self.call(
            "edit_plan",
            {
                # 编辑链沿用同一 plan_id（edit 返回的 plan_id 即新 plan_id，
                # 与 get_plan 查询一致——见 step_edit_and_redry 返回值）。
                "plan_id": self._edit_chain_plan_id,
                "base_version": stale,
                "edits": [{"op": "set", "path": "/scope/max_pages", "value": 12}],
                "note": "T-P1-31 e2e stale version",
            },
        )
        err = resp.get("error", {})
        code = err.get("data", {}).get("code") if isinstance(err.get("data"), dict) else None
        self.record(
            "过期 base_version → plan_version_conflict",
            code == "plan_version_conflict",
            f"edit base_version={stale}（latest={latest_version}）→ error.data.code={code}",
        )

    def run(self, url: str) -> int:
        self.step_tools_consistency()
        self.step_guard_reject()
        pair = self.step_analyze_poll(url)
        if pair:
            analysis_id, plan_id = pair
            if self.step_dry_run_and_wait(plan_id, 1):
                self.step_confirm_gate(plan_id, 1)
                self.step_approve(plan_id, 1)
                # 编辑链：v1 approved → edit 生成 v2（新 plan_id）→ dry-run → approve v2；
                # 然后对 v2 用 base_version=1 触发 plan_version_conflict。
                ok_edit = self.step_edit_and_redry(plan_id, 1)
                if ok_edit:
                    self.step_stale_version_conflict(self._edit_chain_plan_id, 2)
        failed = sum(1 for r in self.results if r["status"] == FAIL)
        print(f"\n结果：{len(self.results) - failed} 过 / {failed} 失败")
        return 0 if failed == 0 else 1


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--base-url", default="http://127.0.0.1:8080")
    ap.add_argument("--token", default="smokekey")
    ap.add_argument("--url", default="http://mirror-docs.local:8081/docs/getting-started")
    ap.add_argument("--out", default=str(ROOT / "tests" / "e2e" / "last-run.json"))
    args = ap.parse_args()

    e2e = E2E(args.base_url, args.token)
    code = e2e.run(args.url)
    out = pathlib.Path(args.out)
    out.parent.mkdir(parents=True, exist_ok=True)
    out.write_text(
        json.dumps({"base_url": args.base_url, "url": args.url, "results": e2e.results}, ensure_ascii=False, indent=2),
        encoding="utf-8",
    )
    print(f"记录：{out}")
    return code


if __name__ == "__main__":
    sys.exit(main())