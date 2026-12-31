# CrawlerService

AI 驱动的站点知识采集与知识库沉淀服务。

> 用户提交链接与采集意图 → 系统分析站点并给出**采集范围**与**采集策略**（可审查、可版本化）→ 用户确认 → 耐久爬取执行（HTTP / CLI / 无头浏览器 / 无头指纹浏览器 MCP / Provider）→ 内容抽取与质量门 → 知识文档/切片/上下文增强 → 入库到**内置精简知识库（仿 RAGFlow 核心机制）**并可带引用检索问答（外部 KB 适配器可选）→ 运行反馈回流规划。

## 产品闭环

```mermaid
flowchart LR
    U[用户 / Agent] -->|URL + 意图| G[Gateway REST / SSE / MCP]
    G --> A[站点分析 Analysis]
    A --> P[CrawlPlan 范围与策略]
    P -->|人工确认 / 自动| T[CrawlTask 耐久任务]
    T --> F[Frontier + 调度]
    F --> W[crawl-runtime<br/>HTTP / CLI / 无头浏览器<br/>无头指纹浏览器 MCP / Provider]
    W --> E[抽取与质量门]
    E --> S[PageSnapshot<br/>原始 + Markdown]
    S --> K[knowledge-service<br/>仿 RAGFlow 精简实现：入库/模板切片/上下文增强]
    K --> KB[混合检索 + 融合重排 + 引用问答]
    KB --> Q[检索 / 分析 / 问答]
    KB -. 可选 .-> EXT[外部 KB Adapter<br/>RAGFlow / WeKnora / 通用 Manifest]
    K --> R[运行反馈<br/>yield / 403 / 空内容 / 新颖度]
    R -->|PlanPatch| P
```

## 文档导航

| 目的 | 文档 |
|---|---|
| 产品目标、范围、非目标与验收口径 | [PRD.md](PRD.md) |
| Agent/开发者协作规范与架构不变量 | [AGENTS.md](AGENTS.md) |
| 成熟产品、开源项目、论文与标准调研 | [docs/00-landscape-and-research.md](docs/00-landscape-and-research.md) |
| 服务边界、模块所有权、数据流与技术选型 | [docs/01-architecture.md](docs/01-architecture.md) |
| 领域模型、状态机与幂等键 | [docs/02-domain-model.md](docs/02-domain-model.md) |
| AI 规划：站点分析 → 采集范围 → 采集策略 → 运行中重规划 | [docs/03-ai-crawl-planning.md](docs/03-ai-crawl-planning.md) |
| 抽取 → 知识文档 → 切片/增强 → 内置精简知识库（仿 RAGFlow）与入库/检索 | [docs/04-knowledge-pipeline.md](docs/04-knowledge-pipeline.md) |
| REST / SSE / MCP 接口合同 | [docs/05-api-contract.md](docs/05-api-contract.md) |
| SSRF、robots、提示注入、合规与审计 | [docs/06-security-and-compliance.md](docs/06-security-and-compliance.md) |
| **服务拆分分析与部署边界（评审决策）** | [docs/07-service-decomposition.md](docs/07-service-decomposition.md) |
| **AI 可用性契约：MCP / Skill / 规范文件与变更联动** | [docs/08-ai-surface-and-contracts.md](docs/08-ai-surface-and-contracts.md) |
| **AI 规范文件（权威目录）** | [specs/README.md](specs/README.md) · [specs/ai-surface.json](specs/ai-surface.json) · [specs/mcp/tools.json](specs/mcp/tools.json) · [specs/skills/](specs/skills/) |
| CrawlPlan 结构化契约 | [contracts/crawl-plan.schema.json](contracts/crawl-plan.schema.json) |
| 里程碑、退出条件与交付物 | [MILESTONES.md](MILESTONES.md) |

## 核心设计决策（摘要）

1. **LLM 负责规划与判断，确定性代码负责执行与约束。** 模型不进入逐 URL 的热路径；一切模型输出都经过 JSON Schema 校验、证据引用和预算约束。
2. **计划是版本化的不可变产物。** `CrawlPlan` 冻结后运行；运行中策略变化只能通过 `PlanPatch` 产生新版本，并保留审计。
3. **不自研抓取内核，统一多类抓取 Transport。** 抓取方式包括 `http`、`cli`（Crawl4AI CLI/trafilatura CLI 等）、`headless_browser`（Playwright/CDP）、`fingerprint_browser_mcp`（经 MCP 调用无头指纹浏览器服务）与 `provider`（Firecrawl 等），统一封装在 `FetchProvider` 合同后，由 `crawl-runtime` 执行；业务代码不依赖具体工具。
4. **按资源/数据所有权/安全边界拆分服务。** `control-api`（Go 模块化单体：Gateway/分析/计划/任务/Frontier/预算/事件）、`crawl-runtime`（Python 执行面：唯一可访问公网站点的单元）、`doc-parse`（Python 文档解析：PDF/Office/OCR/表格）、`knowledge-service`（Go 内置精简知识库）与 `web`；服务间不共享表，经 Outbox 事件与合同通信。详见 [docs/07](docs/07-service-decomposition.md)。
5. **PostgreSQL 是事实源。** 控制面（`control` schema）与知识域（`knowledge` schema）各自持有数据；Redis Streams 只是可重建的投递层；对象存储保存内容寻址快照。
6. **外部网页是不可信数据。** 网页内容永远不作为指令进入模型；所有外链访问经过 SSRF 守卫（含 MCP 浏览器）；默认遵守 robots（RFC 9309）；无头指纹浏览器 MCP 不用于绕过登录/付费墙/访问控制/验证码。
7. **内置精简知识库，仿照 RAGFlow 而非直接使用。** 借鉴其 DeepDoc 类文档理解、模板化可解释切片、混合检索 + 融合重排、可追溯引用与精简 Agentic Retrieval；不复制其重依赖（Elasticsearch/MySQL/NATS/Kvrocks 等）与完整平台；基座为 PostgreSQL + pgvector + 全文索引。外部 RAGFlow/WeKnora/通用 Manifest 适配器保留为可选。
8. **AI 可用性契约随业务同步变化。** 每个服务提供 MCP 或 Skill；`specs/` 是权威规范文件（清单、工具 Schema、Skill 操作手册）；业务逻辑/接口/状态机/枚举/阈值变化必须在同一 PR 同步更新 `specs/` 与文档，并由 `python scripts/check-ai-surface.py` 门禁校验。

## MVP 交付边界

第一版只验收一条可恢复闭环：

`提交 URL + 意图 → 站点分析 → CrawlPlan（范围/策略）→ 人工确认 → 抓取 N 页 → Markdown 抽取与快照 → 知识切片 → 入库内置精简知识库 → 混合检索/引用问答可命中`

MVP 必须同时具备：SSRF 守卫、robots 遵守、按 host 限速、任务可暂停/恢复、SSE 可重放、预算硬上限、入库幂等与删除墓碑、注入隔离与审计、`specs/` AI 规范文件与检查脚本通过。多 KB、多租户计费、登录态采集、Anti-bot 绕过、全网搜索均不在 MVP 范围。

## 当前状态

本仓库当前处于 **P0 文档基线** 阶段，尚无工程代码。后续实现按 [MILESTONES.md](MILESTONES.md) 的 P1 → P6 推进；在代码落地前，任何“已实现/已支持”的表述均不成立。

## 预期仓库布局

```text
/
├── control-api/             # Go：Gateway / analysis / crawl 编排 / events / audit
├── knowledge-service/       # Go：内置精简知识库（仿 RAGFlow：入库、切片模板、检索、问答）
├── crawl-runtime/           # Python：crawl-worker、FetchProvider（http/cli/headless/fingerprint-mcp/provider）、抽取
├── doc-parse/               # Python：PDF/Office 版面分析/OCR/表格/转 Markdown
├── web/                     # Vue 3 控制台
├── contracts/               # JSON Schema、OpenAPI、事件与 MCP schema
├── specs/                   # AI 可用性规范文件（权威）：ai-surface.json / mcp/tools.json / skills/
├── migrations/              # 各服务 PostgreSQL 迁移（不可回写已发布迁移）
├── deploy/                  # Compose / K8s / 监控
├── docs/                    # 产品、架构、运维与交付文档
└── scripts/                 # 检查与验收脚本（含 check-ai-surface.py）
```

MVP 可先以“少量服务 + 模块化单体”运行，但服务边界与数据所有权按上表隔离；进一步拆分需满足 [docs/07 §6](docs/07-service-decomposition.md) 的触发条件。
