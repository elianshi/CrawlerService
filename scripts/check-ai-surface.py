#!/usr/bin/env python3
"""CrawlerService AI 可用性规范文件检查（零第三方依赖）。

校验：specs/ai-surface.json、specs/mcp/tools.json、specs/skills/*/SKILL.md、
服务合同文件、外部 MCP 登记，以及 工具 ↔ 服务 ↔ MCP Server ↔ Skill 的双向一致性。

用法：python scripts/check-ai-surface.py
"""

from __future__ import annotations

import json
import re
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
SURFACE = ROOT / "specs" / "ai-surface.json"
TOOLS = ROOT / "specs" / "mcp" / "tools.json"

TOOL_REQUIRED = [
    "name",
    "title",
    "description",
    "service",
    "contract_version",
    "side_effects",
    "idempotent",
    "async",
    "required_scopes",
    "error_codes",
    "skill_ids",
    "input_schema",
    "output_schema",
]
SKILL_FM_REQUIRED = ["name", "description", "version", "service", "risk_level", "tools"]
SKILL_SECTIONS = [
    "## 适用场景",
    "## 前置条件",
    "## 步骤",
    "## 人工确认点",
    "## 输出",
    "## 失败处理",
    "## 变更记录",
]
SIDE_EFFECTS = {"read", "write", "destructive"}

errors: list[str] = []


def err(msg: str) -> None:
    errors.append(msg)


def load_json(path: Path) -> dict:
    try:
        return json.loads(path.read_text(encoding="utf-8"))
    except Exception as exc:  # noqa: BLE001
        err(f"无法解析 JSON {path.relative_to(ROOT)}: {exc}")
        return {}


def parse_frontmatter(text: str, rel: str) -> tuple[dict[str, str], str]:
    if not text.startswith("---"):
        err(f"{rel}: 缺少 YAML frontmatter（需以 --- 开头）")
        return {}, text
    parts = text.split("---", 2)
    if len(parts) < 3:
        err(f"{rel}: frontmatter 未闭合")
        return {}, text
    fm: dict[str, str] = {}
    for line in parts[1].strip().splitlines():
        if not line.strip() or ":" not in line:
            continue
        key, value = line.split(":", 1)
        fm[key.strip()] = value.strip()
    return fm, parts[2]


def parse_list(value: str) -> list[str]:
    value = value.strip()
    if value.startswith("[") and value.endswith("]"):
        value = value[1:-1]
    return [item.strip().strip("'\"") for item in value.split(",") if item.strip()]


def check_schema(value: object, where: str) -> None:
    if not isinstance(value, dict) or value.get("type") != "object":
        err(f"{where}: Schema 必须是 type=object 的 JSON Schema 对象")


def main() -> int:
    surface = load_json(SURFACE)
    tools_doc = load_json(TOOLS)
    if not surface or not tools_doc:
        return report()

    services = {s.get("id"): s for s in surface.get("services", []) if s.get("id")}
    servers = {
        s.get("name"): s for s in surface.get("mcp_servers", []) if s.get("name")
    }
    skills = {s.get("id"): s for s in surface.get("skills", []) if s.get("id")}
    tools: dict[str, dict] = {}
    for tool in tools_doc.get("tools", []):
        name = tool.get("name")
        if not name:
            err("tools.json: 存在缺少 name 的工具")
            continue
        if name in tools:
            err(f"tools.json: 工具名重复 {name}")
        tools[name] = tool

    # 1) 工具必填字段
    for name, tool in tools.items():
        for key in TOOL_REQUIRED:
            if key not in tool:
                err(f"tools.json: 工具 {name} 缺少字段 {key}")
        if not re.fullmatch(r"[a-z][a-z0-9_]+", name):
            err(f"tools.json: 工具名 {name} 不是 snake_case")
        if tool.get("side_effects") not in SIDE_EFFECTS:
            err(
                f"tools.json: 工具 {name} side_effects 非法: {tool.get('side_effects')}"
            )
        if not isinstance(tool.get("idempotent"), bool) or not isinstance(
            tool.get("async"), bool
        ):
            err(f"tools.json: 工具 {name} 的 idempotent/async 必须为布尔值")
        if not re.fullmatch(r"\d+\.\d+", str(tool.get("contract_version", ""))):
            err(f"tools.json: 工具 {name} contract_version 需为 major.minor")
        if (
            not isinstance(tool.get("required_scopes"), list)
            or not tool["required_scopes"]
        ):
            err(f"tools.json: 工具 {name} required_scopes 需为非空数组")
        if not isinstance(tool.get("error_codes"), list):
            err(f"tools.json: 工具 {name} error_codes 需为数组")
        check_schema(tool.get("input_schema"), f"tools.json:{name}.input_schema")
        check_schema(tool.get("output_schema"), f"tools.json:{name}.output_schema")
        svc = tool.get("service")
        if svc not in services:
            err(
                f"tools.json: 工具 {name} 的 service 未在 ai-surface.json.services 中定义: {svc}"
            )

    # 2) 服务 ↔ MCP Server ↔ 工具
    for server_name, server in servers.items():
        svc = server.get("service")
        if svc not in services:
            err(f"ai-surface.json: mcp_server {server_name} 的 service 未定义: {svc}")
            continue
        if not str(server.get("path", "")).startswith("/mcp"):
            err(f"ai-surface.json: mcp_server {server_name} 的 path 需以 /mcp 开头")
        server_tools = server.get("tools", [])
        if len(server_tools) != len(set(server_tools)):
            err(f"ai-surface.json: mcp_server {server_name} 的 tools 有重复")
        for tool_name in server_tools:
            if tool_name not in tools:
                err(
                    f"ai-surface.json: mcp_server {server_name} 引用了不存在的工具 {tool_name}"
                )
            elif tools[tool_name].get("service") != svc:
                err(
                    f"ai-surface.json: 工具 {tool_name} 属于 {tools[tool_name].get('service')}，却被注册在 {server_name}({svc})"
                )
        expected = {n for n, t in tools.items() if t.get("service") == svc}
        if expected != set(server_tools):
            err(
                f"ai-surface.json: mcp_server {server_name} 的 tools 与 tools.json 中该服务工具不一致；缺 {sorted(expected - set(server_tools))} 多 {sorted(set(server_tools) - expected)}"
            )

    for svc_id, svc in services.items():
        server_name = svc.get("mcp_server")
        if server_name is None:
            if not svc.get("mcp_exemption"):
                err(
                    f"ai-surface.json: 服务 {svc_id} 无 mcp_server 时必须提供 mcp_exemption 理由"
                )
        elif server_name not in servers:
            err(f"ai-surface.json: 服务 {svc_id} 的 mcp_server 未定义: {server_name}")
        elif servers[server_name].get("service") != svc_id:
            err(
                f"ai-surface.json: 服务 {svc_id} 的 mcp_server {server_name} 归属不一致"
            )
        for contract in svc.get("contracts", []):
            if not (ROOT / contract).exists():
                err(f"ai-surface.json: 服务 {svc_id} 的合同文件不存在: {contract}")
        for skill_id in svc.get("skills", []):
            if skill_id not in skills:
                err(f"ai-surface.json: 服务 {svc_id} 引用了未定义的 Skill {skill_id}")

    # 3) Skills 文件与 frontmatter
    ref_by_skill: dict[str, set[str]] = {}
    for skill_id, skill in skills.items():
        rel = skill.get("path", "")
        path = ROOT / rel
        if not rel or not path.exists():
            err(f"ai-surface.json: Skill {skill_id} 文件不存在: {rel}")
            continue
        text = path.read_text(encoding="utf-8")
        fm, body = parse_frontmatter(text, rel)
        for key in SKILL_FM_REQUIRED:
            if not fm.get(key):
                err(f"{rel}: frontmatter 缺少 {key}")
        if fm.get("name") != skill_id:
            err(f"{rel}: frontmatter.name 与 skill id 不一致")
        if fm.get("service") != skill.get("service"):
            err(f"{rel}: frontmatter.service 与 ai-surface.json 不一致")
        if skill.get("service") not in services:
            err(
                f"ai-surface.json: Skill {skill_id} 的 service 未定义: {skill.get('service')}"
            )
        if not re.fullmatch(r"\d+\.\d+\.\d+", fm.get("version", "")):
            err(f"{rel}: version 需为 semver（如 1.0.0）")
        fm_tools = parse_list(fm.get("tools", ""))
        catalog_tools = list(skill.get("tools", []))
        if fm_tools != catalog_tools:
            err(
                f"{rel}: frontmatter.tools {fm_tools} 与 ai-surface.json.skills[].tools {catalog_tools} 不一致"
            )
        ref_by_skill[skill_id] = set(catalog_tools)
        for tool_name in catalog_tools:
            if tool_name not in tools:
                err(f"{rel}: 引用了不存在的工具 {tool_name}")
            elif skill_id not in tools[tool_name].get("skill_ids", []):
                err(f"tools.json: 工具 {tool_name}.skill_ids 缺少反向引用 {skill_id}")
        for section in SKILL_SECTIONS:
            if section not in body:
                err(f"{rel}: 缺少必需章节 {section}")

    # 4) 工具 ↔ Skill 双向 & 每个工具至少被一个 Skill 引用
    for name, tool in tools.items():
        referenced = {sid for sid, ts in ref_by_skill.items() if name in ts}
        declared = set(tool.get("skill_ids", []))
        if not referenced:
            err(
                f"tools.json: 工具 {name} 未被任何 Skill 引用（AI 可用性要求至少一个 Skill 覆盖）"
            )
        if declared != referenced:
            err(
                f"tools.json: 工具 {name}.skill_ids {sorted(declared)} 与 Skill 引用集合 {sorted(referenced)} 不一致"
            )
        for sid in declared:
            if sid not in skills:
                err(f"tools.json: 工具 {name}.skill_ids 引用了未定义的 Skill {sid}")

    # 5) 外部消费 MCP（如无头指纹浏览器）
    for ext in surface.get("consumed_mcp_servers", []):
        for key in (
            "name",
            "purpose",
            "consumer",
            "adapter",
            "tool_allowlist",
            "policy_refs",
        ):
            if not ext.get(key):
                err(
                    f"ai-surface.json: consumed_mcp_servers[{ext.get('name', '?')}] 缺少 {key}"
                )
        if ext.get("consumer") not in services:
            err(
                f"ai-surface.json: consumed_mcp_servers[{ext.get('name')}] consumer 未定义: {ext.get('consumer')}"
            )
        for ref in ext.get("policy_refs", []):
            if not (ROOT / ref).exists():
                err(
                    f"ai-surface.json: consumed_mcp_servers[{ext.get('name')}] policy_ref 不存在: {ref}"
                )

    # 6) 其他路径
    check_script = surface.get("policy", {}).get("check_script", "")
    if check_script and not (ROOT / check_script).exists():
        err(f"ai-surface.json: policy.check_script 不存在: {check_script}")
    for key, rel in surface.get("documents", {}).items():
        if not (ROOT / rel).exists():
            err(f"ai-surface.json: documents.{key} 不存在: {rel}")

    return report(len(services), len(servers), len(tools), len(skills))


def report(
    n_services: int = 0, n_servers: int = 0, n_tools: int = 0, n_skills: int = 0
) -> int:
    if errors:
        print(f"AI surface check FAILED ({len(errors)} error(s)):")
        for item in errors:
            print(f"  - {item}")
        return 1
    print(
        f"AI surface check OK: {n_services} services, {n_servers} MCP servers, {n_tools} tools, {n_skills} skills"
    )
    return 0


if __name__ == "__main__":
    sys.exit(main())
