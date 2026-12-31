# specs/ — AI 可用性规范文件（权威）

> 本目录是 CrawlerService “AI 可通过 MCP / Skill 正确执行”的**规范文件**。详细说明见 [docs/08-ai-surface-and-contracts.md](../docs/08-ai-surface-and-contracts.md)。  
> **强制规则**：业务逻辑、接口、状态机、枚举、阈值、抓取/解析/检索能力发生变化时，必须在**同一个 commit/PR** 中同步更新本目录对应文件与相关文档，并保证 `python scripts/check-ai-surface.py` 通过。否则不得合并。

## 1. 文件

| 文件 | 作用 | 变更触发 |
|---|---|---|
| `ai-surface.json` | 服务、MCP Server、Skill、外部消费 MCP 的机器可读总清单 | 新增/删除服务、MCP Server、工具、Skill；外部 MCP 白名单或用途变化 |
| `mcp/tools.json` | 每个 MCP 工具的权威定义：name/description/input_schema/output_schema/side_effects/idempotent/async/required_scopes/error_codes/contract_version/skill_ids | 接口字段、校验、错误码、幂等/异步语义、权限 scope、工具行为描述变化 |
| `skills/<id>/SKILL.md` | 典型工作流的 AI 操作手册（何时用、步骤、工具顺序、人工确认点、失败处理、输出、变更记录） | 业务流程、状态机、审批/确认规则、工具集合或顺序、约束/限额变化 |
| `../contracts/crawl-plan.schema.json` | CrawlPlan 的 JSON Schema（与 `tools.json` 中计划相关工具联动） | CrawlPlan 字段/枚举/约束变化 |

## 2. 变更联动规则（必读）

1. **单一事实源**：接口与领域行为以 `docs/05-api-contract.md`、`docs/02-domain-model.md`、`contracts/*.json` 为准；`mcp/tools.json` 与 `skills/*/SKILL.md` 是它们的 AI 投影，必须同源同步。
2. **同 PR 同步**：任何改变外部可观察行为的代码变更，必须同 PR 更新：对应 `mcp/tools.json`（字段/Schema/description/error_codes/scopes）→ 受影响 `skills/*/SKILL.md`（步骤/确认点/示例/变更记录 + version 提升）→ `ai-surface.json`（若工具/Skill/服务清单变化）→ `docs/` 对应文档。
3. **版本**：
   - 工具：`contract_version`（`major.minor`）；破坏性变更（删字段、改语义、改枚举）升 major 并给出弃用窗口；新增可选字段升 minor。
   - Skill：`version`（semver）；步骤/工具/确认点变化必须提升并在“变更记录”写明。
   - 目录：`ai-surface.json.spec_version` 增删服务/Skill 或结构变化时提升。
4. **不得有 AI 旁路**：工具必须调用与 REST 相同的用例层；AI 不得拥有比 REST 更宽的权限、预算或范围。
5. **高风险操作必须显式确认**：`approve_plan`、`apply_plan_patch`、`delete_kb_document`、`create_knowledge_base` 需对应 scope 与 `confirm: true`，Skill 必须写明人工确认步骤。
6. **每个工具至少被一个 Skill 引用；每个 Skill 引用的工具必须存在于 `mcp/tools.json`；每个服务必须有 MCP Server 或明确的豁免理由**（`mcp_exemption`）。
7. **外部 MCP（无头指纹浏览器等）**登记在 `ai-surface.json.consumed_mcp_servers`，适配器、工具白名单、策略变化必须同步 `docs/03`、`docs/06`、`docs/07`。

## 3. 校验

```bash
python scripts/check-ai-surface.py
```

检查内容：JSON 可解析、工具必填字段、工具↔服务↔MCP Server↔Skill 双向一致、Skill 文件/前置元数据/工具引用、服务合同文件存在、外部 MCP 登记完整。CI 与 `AGENTS.md` 要求该命令常绿。

## 4. 新增工具 / Skill 的最小步骤

1. 先在 `docs/05-api-contract.md`（或对应领域文档）定义接口/错误码/权限，并实现用例层。
2. 在 `mcp/tools.json` 增加工具定义（含 Schema、scope、side_effects、async、error_codes、contract_version、skill_ids）。
3. 在 `ai-surface.json` 注册到对应服务的 `mcp_server.tools`、更新 `skills` 映射（或新增 Skill 文件）。
4. 更新相关 `skills/*/SKILL.md`（步骤、确认点、示例、变更记录、version）。
5. 如涉及 `CrawlPlan`/领域模型变化，同步 `contracts/` 与 `docs/02/03/04`。
6. 运行 `python scripts/check-ai-surface.py` 与相关合同测试/文档检查。
