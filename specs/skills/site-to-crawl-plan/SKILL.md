---
name: site-to-crawl-plan
description: 用户给出站点 URL（+ 可选意图/预算）时，驱动站点分析、审查 CrawlPlan、执行干跑并在用户确认后批准计划。
version: 1.0.0
service: control-api
risk_level: medium
tools: [analyze_site, get_analysis, get_plan, edit_plan, dry_run_plan, approve_plan]
---

# site-to-crawl-plan — 从链接到可执行的 CrawlPlan

## 适用场景

- 用户说：“帮我把 https://xxx 抓进知识库”“这个站点能抓什么、怎么抓、要花多少”。
- 需要先产出一份可审查的采集范围/采集策略（`CrawlPlan`），再进入采集。
- **不适用**：已有已批准计划、只需启动或监控任务（用 `crawl-and-monitor`）。

## 前置条件

- 已确认入口 URL（http/https）与目标（可选：知识库 `knowledge_base_id`、语言、页数/LLM 成本上限、意图）。
- 调用方 token 具备 `analysis:write`、`analysis:read`；批准还需 `mcp:approve`。

## 步骤

1. **确认需求**：若用户未说明意图，使用 `analysis.options` 的默认值并在后续说明中提示；不要臆造预算。
2. **发起分析**：调用 `analyze_site`（带 `url`、`intent`、`options`，可带 `idempotency_key`），得到 `analysis_id`。
3. **等待分析**：轮询 `get_analysis(analysis_id)`（退避 2s→5s→10s，单次等待上限约 120s，总超时按服务端提示）。`status=ready` 后读取 `site_profile`（站点类型、栏目、风险、未知项、证据）与 `latest_plan`。
4. **读取计划**：调用 `get_plan(plan_id)`，获得完整 `CrawlPlan`、`dry_run` 与 `editable_fields`。
   - 若 `status=draft` 且 `dry_run` 未通过或不完整：调用 `dry_run_plan(plan_id, base_version=version)`，等待后再次 `get_plan`。
   - 仅当 `status=validated` 且 `dry_run.status=passed` 才可进入批准。
5. **向用户汇报**：用表格呈现 范围（seeds/allowed_hosts/include/exclude/max_depth/max_pages/languages）、策略（按原型的抓取模式、限速、抽取、分页）、知识输出（knowledge_base_id/切片/上下文增强）、预算与估算、`risks`、`unknowns`、`rationale`、`confidence`。**必须引用 evidence 中的关键证据，并明确列出 risks/unknowns。**
6. **按用户意见编辑（可选）**：只修改 `editable_fields` 允许的字段，调用 `edit_plan(plan_id, base_version, edits, note)`；若返回 `requires_dry_run=true`，重新执行第 4 步的 `dry_run_plan` + `get_plan`。不能通过编辑扩大用户未授权的预算或范围。
7. **请求确认**：向用户展示最终版本号、变更点、估算与风险，明确提问“是否批准该计划？”。**只有用户明确同意后**才继续。
8. **批准**：调用 `approve_plan(plan_id, base_version, confirm=true, note)`；返回 `status=approved` 后告知用户可继续 `crawl-and-monitor` 创建任务。

## 人工确认点

- **批准计划（`approve_plan`）必须获得用户明确确认**；助手不得自行批准，也不得把“看起来没问题”当作确认。
- 任何增加 `max_pages`、扩大 `allowed_hosts`、放宽 `exclude_patterns`、关闭 `respect_robots`、增加 LLM 预算的编辑都必须逐项取得用户同意；`respect_robots=false` 需要额外授权说明，校验器可能拒绝。
- 若 `risks` 含 `login_required`、`paywall_suspected`、`copyright_sensitive`、`bot_blocking`、`terms_restricted`、`robots_restricted`，必须提示用户并等待其决定（通常应缩小范围或放弃）。

## 输出

- 给用户的摘要：分析结论（站点类型、栏目、证据）、计划要点、干跑估算（页数/时长/LLM 成本）、风险与未知项、版本号与状态。
- 完成后状态：`status=approved` 的 `plan_id` + `version`（交接给 `crawl-and-monitor`）。
- 所有结论必须带 `evidence` 或明确标注为估算/假设（`unknowns`）。

## 失败处理

- `url_rejected_by_guard` / `url_blocked_private_address` / `url_blocked_redirect`：**停止**，说明被拒绝原因（不可访问内网/元数据/非 http(s)），不要尝试绕过或改写 URL。
- `analysis_budget_exceeded` / `rate_limited`：告知用户；可在用户同意后降低抽样/预算重试或稍后再试。
- `plan_validation_failed`：读取 `details` 中的失败检查项（schema/正则/选择器/抽取产出/估算），可调用 `edit_plan` 修复（受 `editable_fields` 限制）后重新干跑；修复超过 2 轮仍失败则停止并报告。
- `plan_not_editable` / `conflict`：重新 `get_plan` 获取最新版本后用新 `base_version` 重试；不要覆盖他人/系统的新版本。
- `forbidden`（缺 `mcp:approve`）：告知需要审批权限的用户完成批准。
- `not_found`：检查 ID；不要猜测其他 ID。

## 示例（概要）

1. 用户：“把 docs.example.com 的产品文档抓进知识库 kb_01J，中文优先，最多 500 页。”
2. `analyze_site(url="https://docs.example.com", intent="产品文档，中文优先", options={knowledge_base_id:"kb_01J", max_pages:500})` → `an_...`
3. `get_analysis` 轮询 → `ready`，站点类型 `docs`，sitemap 1280 URL，`llms_txt_present=true`。
4. `get_plan` → v2 `validated`，`dry_run.status=passed`，估算 420 页 / ~12 分钟 / $0.035；risks: `bot_blocking(low)`；unknowns: 版本化文档路径。
5. 向用户汇报并询问版本化路径取舍；用户说“只抓最新版”→ `edit_plan` 添加 exclude `^/docs/v1/` → `dry_run_plan` → 新版本 v3。
6. 用户确认批准 → `approve_plan(plan_id, base_version=3, confirm=true)` → 交接 `crawl-and-monitor`。

## 变更记录

- 2026-12-31 · 1.0.0 · 初始版本（对应 P0 文档基线；工具定义见 `specs/mcp/tools.json`）。
