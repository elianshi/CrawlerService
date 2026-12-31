# 08 — AI 可用性契约：MCP、Skill 与规范文件

> 评审要求（2026-12-31）：通过 AI 模型执行时，**各个服务需要提供相应的 MCP 或 Skill**；项目下形成**规范文件**；业务逻辑等发生变化时，**Skill、MCP 等必须同步变化**，才能保证 AI 的可用性保持一致。  
> 规范文件的权威目录：[specs/](../specs/README.md)（清单 [ai-surface.json](../specs/ai-surface.json)、工具定义 [mcp/tools.json](../specs/mcp/tools.json)、技能 [skills/](../specs/skills/)）；机器门禁：[scripts/check-ai-surface.py](../scripts/check-ai-surface.py)。

## 1. 目标与原则

1. **AI 与人类走同一条能力路径**：每个 MCP 工具必须复用与 REST 相同的应用用例/领域规则，不允许为 AI 另开旁路；鉴权、租户、预算、审计、安全控制完全一致。
2. **每个服务都有 AI 入口**：`control-api`、`knowledge-service`、`doc-parse` 各自暴露 MCP 服务；`crawl-runtime` 不直接暴露（它是执行面），但通过 `FetchProvider` 合同**消费**外部无头指纹浏览器 MCP，并把可用 Provider 能力写入规范文件。
3. **每个典型工作流都有 Skill**：Skill 用自然语言 + 工具引用描述“何时用、按什么顺序用、哪里需要人工确认、失败如何处理、输出是什么”。
4. **单一事实源**：接口/领域行为以 OpenAPI、JSON Schema（如 `contracts/crawl-plan.schema.json`）和 `specs/ai-surface.json` 为准；`mcp/tools.json` 与 `skills/*/SKILL.md` 从属于同一变更集，不允许“代码已变、AI 契约未变”。
5. **机器可校验**：`python scripts/check-ai-surface.py` 在 CI 中强制运行；校验失败即阻断合并。
6. **AI 可安全自治**：只读工具可自由调用；写操作有 scope 与预算；审批/删除类高风险操作必须显式 scope 并要求人工确认；长耗时操作统一异步句柄 + 查询工具，不阻塞、不猜测状态。

## 2. 规范文件结构

```text
specs/
├── README.md                     # 规范总则与变更联动规则（权威）
├── ai-surface.json               # 机器可读：服务、MCP Server、工具清单、Skill 清单、外部消费的 MCP
├── mcp/
│   └── tools.json                # 每个 MCP 工具的权威定义（name/description/input_schema/output_schema/scopes/errors/async）
└── skills/
    ├── site-to-crawl-plan/SKILL.md
    ├── crawl-and-monitor/SKILL.md
    ├── incremental-refresh/SKILL.md
    ├── knowledge-ingest-and-curate/SKILL.md
    ├── knowledge-retrieval-qa/SKILL.md
    └── document-parse/SKILL.md
```

- `specs/ai-surface.json` 记录：`spec_version`、`updated_at`、`policy`、`services[]`（职责、数据所有权、MCP Server、contracts、skills）、`mcp_servers[]`（name、service、path、tools）、`skills[]`（id、path、service、tools）、`consumed_mcp_servers[]`（如无头指纹浏览器 MCP：用途、适配器、工具白名单、策略引用）、`check_script`。
- `specs/mcp/tools.json` 是工具的唯一权威定义；OpenAPI 与 Go/Python 的 MCP 注册代码在 P1 起由它生成或做合同测试对拍。
- `SKILL.md` 含 YAML frontmatter（`name`、`description`、`version`、`service`、`tools`、`risk_level`）+ 正文（适用场景、前置条件、步骤、人工确认点、输出、失败处理、示例、变更记录）。

## 3. 各服务的 AI 接口面

| 服务 | MCP Server / 端点 | 工具（权威见 `specs/mcp/tools.json`） | 覆盖 Skill |
|---|---|---|---|
| `control-api` | `crawler-control` · `/mcp/control` | `analyze_site`、`get_analysis`、`get_plan`、`edit_plan`、`dry_run_plan`、`approve_plan`、`crawl_site`、`get_crawl_status`、`get_task_events`、`list_pages`、`get_page`、`crawl_action`、`list_plan_patches`、`apply_plan_patch`、`refresh_task`、`get_page_diff` | `site-to-crawl-plan`、`crawl-and-monitor`、`incremental-refresh` |
| `knowledge-service` | `crawler-knowledge` · `/mcp/knowledge` | `list_knowledge_bases`、`create_knowledge_base`、`list_chunk_templates`、`get_ingestion_status`、`list_kb_documents`、`get_kb_document`、`delete_kb_document`、`kb_retrieve`、`kb_ask`、`get_kb_ask_result` | `knowledge-ingest-and-curate`、`knowledge-retrieval-qa` |
| `doc-parse` | `crawler-docs` · `/mcp/docs` | `parse_document`、`get_parse_status` | `document-parse` |
| `crawl-runtime` | 不暴露 MCP（`mcp_exemption`: 执行面，仅消费任务） | 通过 `FetchProvider` 合同消费外部 MCP（见 §6） | — |
| `web` | 不暴露 MCP | 纯前端 | — |

- MCP 聚合：外部 Agent 只连接 Gateway 的 `/mcp/control`、`/mcp/knowledge`、`/mcp/docs`（或统一 `/mcp` 前缀按路径路由）；鉴权、租户、工具级 scope 与限流在 Gateway 统一执行。
- `tools/list` 的描述来自 `specs/mcp/tools.json`；Skill 文件通过仓库或 MCP resources 方式提供给 Agent（P1 先落仓库文件，P6 可加 resources 端点）。

## 4. 工具与 Skill 编写规范

### 4.1 MCP 工具（`specs/mcp/tools.json` 必填字段）

| 字段 | 要求 |
|---|---|
| `name` | `snake_case`，动词开头，全局唯一，如 `analyze_site`、`kb_retrieve` |
| `title` / `description` | 说明“做什么 + 何时用 + 边界/约束”；描述里不写实现细节，不承诺未实现能力 |
| `service` | 所属服务（必须在 `ai-surface.json.services` 中存在） |
| `input_schema` / `output_schema` | JSON Schema（`type: object`，`additionalProperties: false`）；与 REST DTO 同源字段 |
| `side_effects` | `read | write | destructive` |
| `idempotent` | 布尔；写操作需说明幂等键（`Idempotency-Key`、`task_id` 等） |
| `async` | 布尔；`true` 时返回句柄（`analysis_id`/`task_id`/`job_id`）并用查询工具轮询/订阅 |
| `required_scopes` | 如 `analysis:write`、`crawl:write`、`mcp:approve`、`kb:admin` |
| `error_codes` | 引用 `docs/05-api-contract.md` 的 typed error 子集；AI 据此判断重试/中止/请人工 |
| `contract_version` | `major.minor`；破坏性变更升 major 并给出弃用窗口 |
| `skill_ids` | 引用包含该工具的 Skill（≥1） |

约定：工具输出不返回网页正文全文、凭据、内部提示词；网页内容只以 `snapshot_id`/`chunk_key`/片段引用传递并标记 `tainted: true`。工具错误统一返回 `error.code/message/details/request_id`，不返回堆栈。

### 4.2 Skill（`specs/skills/<id>/SKILL.md`）

- `description` 写清触发条件（用户说什么时使用），便于 Agent 路由。
- `tools` 必须与 `ai-surface.json.skills[].tools` 完全一致，且每个工具都存在于 `tools.json`。
- 正文必须包含：**适用场景 → 前置条件 → 步骤（工具调用顺序与分支）→ 人工确认点 → 输出/引用要求 → 失败与重试策略 → 示例 → 变更记录**。
- 高风险步骤（批准计划、自动应用重规划、删除文档/知识库）必须在 Skill 中显式写明“需用户确认”与所需 scope。
- Skill 中的任何副作用说明必须与工具 `side_effects` 一致；不得描述工具不支持的能力。
- 版本规则：行为/步骤/工具引用变化 → 提升 `version` 并在“变更记录”追加一段（日期 + 原因 + 关联 PR/需求）。

## 5. 业务变化 → AI 契约同步规则（强制）

任何改变**外部可观察行为**的变更，必须在**同一个变更集（commit/PR）**中更新对应规范文件，并让 `scripts/check-ai-surface.py` 通过：

| 变化类型 | 必须同步更新 |
|---|---|
| REST/内部 API 路由、请求/响应字段、分页/错误码 | `docs/05-api-contract.md`、OpenAPI（P1 生成）、`specs/mcp/tools.json` 对应 `input_schema/output_schema/error_codes`、相关 `SKILL.md` |
| `CrawlPlan` 字段/枚举/约束（如抓取模式、切片配置） | `contracts/crawl-plan.schema.json`、`docs/03-ai-crawl-planning.md`、`docs/05-api-contract.md`、`specs/mcp/tools.json`（`get_plan`/`edit_plan`/`dry_run_plan`/`approve_plan`）、`specs/skills/site-to-crawl-plan/SKILL.md` |
| 任务状态机、`actions`、`stop_reason`、Frontier/重试语义 | `docs/02-domain-model.md`、`docs/05-api-contract.md`、`specs/mcp/tools.json`（`crawl_site`/`get_crawl_status`/`crawl_action`/`get_task_events`）、`specs/skills/crawl-and-monitor/SKILL.md` |
| PlanPatch 操作白名单/触发阈值/审批策略 | `docs/03-ai-crawl-planning.md`、`docs/05-api-contract.md`、`specs/mcp/tools.json`（`list_plan_patches`/`apply_plan_patch`）、`specs/skills/crawl-and-monitor/SKILL.md` |
| 抓取 Transport（CLI/无头浏览器/无头指纹浏览器 MCP/Provider）能力或策略 | `docs/01-architecture.md`、`docs/03-ai-crawl-planning.md`、`docs/06-security-and-compliance.md`、`docs/07-service-decomposition.md`、`specs/ai-surface.json.consumed_mcp_servers` |
| 知识入库流水线、切片模板、检索模式/重排/引用格式、问答模式 | `docs/04-knowledge-pipeline.md`、`docs/05-api-contract.md`、`specs/mcp/tools.json`（`kb_*`/`get_*`/`list_*`）、`specs/skills/knowledge-*.md` |
| 文档解析格式/能力/限制 | `docs/04-knowledge-pipeline.md`、`specs/mcp/tools.json`（`parse_document`/`get_parse_status`）、`specs/skills/document-parse/SKILL.md` |
| 新增/删除服务、MCP Server、工具、Skill | `specs/ai-surface.json`、`specs/mcp/tools.json`、新增/更新 `specs/skills/*/SKILL.md`、`README.md` 文档导航、`MILESTONES.md` 对应阶段 |
| 鉴权 scope、租户、审批、安全策略 | `docs/06-security-and-compliance.md`、`specs/mcp/tools.json.required_scopes`、相关 `SKILL.md` 的确认点说明 |
| 预算默认值、限额、提示词版本 | `docs/05-api-contract.md §9` / 相关文档、`SKILL.md` 中给出的约束与示例、`tools.json` 描述（若影响工具行为） |

**门禁**：

1. CI 运行 `python scripts/check-ai-surface.py`：校验结构、引用完整性、Skill↔工具一致性、契约文件存在、每个服务有 MCP 或豁免理由、每个工具至少被一个 Skill 引用。
2. 代码评审清单（`AGENTS.md`）：改动是否影响 AI 可观察行为？对应 `tools.json`/`SKILL.md`/`ai-surface.json` 是否已更新？`contract_version`/`version` 是否按规则提升？
3. 合同测试（P1 起）：REST 与 MCP 工具调用同一用例，验证字段/错误码/权限一致；Skill 引用的工具名必须存在于 `tools/list` 响应。

## 6. 外部 MCP 消费：无头/指纹浏览器（`crawl-runtime`）

- `crawl-runtime` 通过 `FetchProvider` 合同封装多类抓取方式：`http`、`cli`、`headless_browser`、`fingerprint_browser_mcp`、`provider`。
- `fingerprint_browser_mcp` 适配器作为 **MCP Client** 连接独立运行的无头指纹浏览器 MCP 服务（容器隔离、独立网络段），仅允许工具白名单：`navigate`、`snapshot`、`screenshot`、`pdf`、`click`、`type`、`scroll`、`evaluate`（以实际 MCP 服务声明为准，必须登记在 `specs/ai-surface.json.consumed_mcp_servers`）。
- 约束（详见 [06](06-security-and-compliance.md)）：
  - URL 仍由 `URL Guard` 校验并固定 IP，MCP 工具不得自选目标地址；
  - 仅用于正常渲染兼容/经授权的采集场景；**不得用于绕过登录、付费墙、访问控制、验证码**；robots 默认遵守不变；
  - 每次使用记录 `provider`、`provider_config_hash`、工具调用摘要与凭证 `secret_ref`（不落明文）；返回内容按不可信数据处理；
  - MCP 服务不可信输出不得触发本地文件访问/执行，Worker 只解析白名单结构（DOM/Markdown/截图）。
- 该外部 MCP 的变更（新增工具/改名/改参数）必须同步 `consumed_mcp_servers` 与 `docs/03/06`，并跑 `check-ai-surface.py`。

## 7. AI 使用流程（端到端）

```mermaid
sequenceDiagram
    participant Agent as AI Agent / MCP Client
    participant GW as Gateway /mcp
    participant T as control-api 工具
    participant K as knowledge-service 工具
    participant D as doc-parse 工具
    Agent->>GW: tools/list（按 scope 过滤）
    Agent->>GW: 载入 Skill（如 site-to-crawl-plan）
    Agent->>T: analyze_site(url, intent, budget)
    T-->>Agent: analysis_id（poll get_analysis）
    Agent->>T: get_plan(plan_id) → 建议编辑/干跑（edit_plan, dry_run_plan）
    Agent->>Agent: 需用户确认（approve_plan 需 mcp:approve + 人工确认）
    Agent->>T: crawl_site(plan_id) → task_id
    Agent->>T: get_crawl_status / get_task_events（轮询/游标）
    Agent->>T: list_plan_patches → apply_plan_patch（用户确认）
    Agent->>K: get_ingestion_status / kb_retrieve / kb_ask
    Agent-->>Agent: 基于 citations 回答，标注来源与快照
```

- **审批边界**：`approve_plan`、`apply_plan_patch`（自动应用）、`delete_kb_document`、`create_knowledge_base` 均为显式 scope + 人工确认；Skill 必须写明。
- **异步约定**：所有长耗时工具返回 ID/状态；Agent 轮询 `get_*` 工具（尊重退避），不得假设一次调用即完成。
- **幂等**：写操作工具在参数中支持 `idempotency_key` 或复用领域幂等键；Agent 重试不产生重复任务/文档。
- **失败语义**：Agent 遇到 `retryable` 类错误遵循工具声明的重试上限；遇到 `requires_human`/`forbidden`/`plan_validation_failed` 时停止并说明。

## 8. 维护与版本

- `spec_version`（`ai-surface.json`）：目录结构变化或新增服务/Skill 时递增 minor，破坏性变更递增 major。
- 工具 `contract_version` 与 Skill `version` 独立演进；破坏性变更（删字段/改语义/改枚举）须在 `MILESTONES.md` 记录迁移窗口并在 Tool/Skill 中保留弃用说明。
- `updated_at` 在每次规范变更时更新（由变更人填写，CI 可对拍 git 变更日期作为提示）。
- 每次里程碑关闭前检查：`ai-surface` 覆盖所有新能力；`check-ai-surface.py` 通过；至少一个 Skill 的端到端示例用真实工具输出验证（不只是文档）。
