# MILESTONES — CrawlerService 里程碑与交付

> 每个阶段关闭都必须有可验证的完成证据并产生一个独立 Git commit（仓库初始化后）。  
> 阶段划分原则：先打通“分析 → 计划 → 执行 → 知识入库 → 检索/引用问答”的**一条真实闭环**，再逐步增加增量、自适应与规模化能力；安全底线与 AI 规范文件（`specs/`）从 P1 起强制。  
> 服务拆分见 [docs/07](docs/07-service-decomposition.md)；AI 可用性契约见 [docs/08](docs/08-ai-surface-and-contracts.md)；内置精简知识库（仿 RAGFlow）见 [docs/04](docs/04-knowledge-pipeline.md)。

## 总览

| 里程碑 | 主题 | 对应 PRD | 交付物 |
|---|---|---|---|
| P0 | 文档、契约与 AI 规范文件基线（当前） | — | 全部文档、`crawl-plan.schema.json`、`specs/`、`scripts/check-ai-surface.py` |
| P1 | 站点分析 + CrawlPlan + 干跑 + 计划审查台 + MCP 入口 | A1–A7、U1–U2、U6、U8、G1–G2、G6 | `control-api`（gateway/analysis/llm/events）、`crawl-runtime` 最小抽样执行、`web`、URL Guard/robots、`/mcp/control` 计划类工具与 `site-to-crawl-plan` Skill |
| P2 | 耐久采集执行与多 Transport（CLI/无头/指纹浏览器 MCP） | C1–C12、U3–U4、G3 | `crawl` 模块、Frontier/租约/预算、`crawl-runtime`（http/CLI/headless_browser/fingerprint_browser_mcp/provider）、快照、SSE、质量门、注入隔离 |
| P3 | 内置精简知识库 MVP（仿 RAGFlow）：入库 + 切片模板 + 混合检索 + 引用问答 | K1–K5、K11–K12、U5、G4、G7 | `knowledge-service`（ingest/retrieval/qa）、切片模板、入库账本、pgvector+全文检索、rrf/rerank、引用、`/mcp/knowledge` 与知识类 Skill |
| P4 | 变更检测、增量同步与重爬 | C15、K6、C16、G4 | 条件请求/哈希/sitemap lastmod、重爬调度、页面 diff、增量入库、重定向/删除传播、导出 |
| P5 | 运行中受限重规划与评测体系 | C13、G5、A9、K9 | 运行指标、触发器、PlanPatch 白名单/审批、黄金站点集与回归、成本计量、检索评测 |
| P6 | 文档解析、Agentic Retrieval、外部适配器与规模化 | C14、K7–K10、K13–K17、U6–U7 | `doc-parse`（PDF/Office/OCR/表格）、Agentic medium/high、切片治理/重解析、外部 KB 适配器、多知识库、MCP/Webhook、K8s/压测/运行手册 |

---

## P0 — 文档、契约与 AI 规范文件基线（当前阶段）

**目标**：对齐产品范围、架构边界、服务拆分、领域模型、AI 规划方法、知识流水线（含内置精简知识库）、接口、安全与 AI 可用性契约。

**交付物**
- [x] `README.md`、`AGENTS.md`、`PRD.md`
- [x] `docs/00-landscape-and-research.md` … `docs/06-security-and-compliance.md`
- [x] `docs/07-service-decomposition.md`（服务拆分决策）
- [x] `docs/08-ai-surface-and-contracts.md`（MCP/Skill/规范文件与变更联动）
- [x] `specs/README.md`、`specs/ai-surface.json`、`specs/mcp/tools.json`、`specs/skills/*/SKILL.md`（6 个 Skill）
- [x] `contracts/crawl-plan.schema.json`（含 `headless_browser`/`fingerprint_browser_mcp`/`cli` 模式与 `knowledge_base_id`）
- [x] `scripts/check-ai-surface.py`（运行通过）
- [x] `MILESTONES.md`

**退出条件**
- PRD 目标/非目标/指标经需求方确认。
- 三个评审决策已落文档：服务拆分（docs/07）、内置精简知识库仿 RAGFlow 自研（docs/04/07）、抓取 Transport 与 AI MCP/Skill 规范（docs/03/08/specs）。
- 剩余开放问题确认：LLM 接入（直连 vs 复用 `fzy-ai-platform` 网关）；是否需兼容客户已有 RAGFlow 数据（默认仅可选外部适配器）；运行时版本与开发方式（Docker Compose）。
- 架构/安全/AI 规范评审无阻断意见。

**证据**：文档评审记录、`python scripts/check-ai-surface.py` 输出、决策 ADR 更新。

---

## P1 — 站点分析、采集计划、干跑与 MCP 入口

**目标**：输入 URL + 意图，得到一份**可审查、经过校验与干跑**的 `CrawlPlan`；在 5 个代表性站点演示通过；AI 可经 MCP/Skill 完成“链接 → 计划”。

**范围**
- 工程骨架：`control-api`（Go 模块化单体：gateway/analysis/crawl/events/llm）、`crawl-runtime` 最小抽样执行单元（http + headless_browser + CLI 适配器骨架）、`web`（Vue 3）、PostgreSQL（`control` schema）、Redis、对象存储、Compose、CI（lint/test/build/**check-ai-surface**）。
- **URL Guard**（DNS 固定 IP、重定向逐跳、响应/解压上限）与 **robots（RFC 9309）**、按 host 限速；完整测试集。
- 确定性侦察（robots/sitemap/llms.txt/首页/headers/框架信号/URL 聚类）+ 分层抽样 + 渲染/网络嗅探（由 `crawl-runtime` 执行，受预算约束）。
- LLM 接入（结构化输出、prompt 版本、用量、注入隔离数据区、schema 修复重试）；`site_profile` / `plan_draft` / `plan_repair` prompt v1。
- Planner：计划生成、校验器（schema/正则/选择器样本/范围/抓取模式/预算/合规）、干跑（范围仿真 + 估算 + 样本抽取）、`dry-run-fix`（≤2 轮）。
- 控制台提交页 + 计划审查页（画像、范围、策略、证据、样本、估算、风险、编辑、批准）。
- 接口：`/v1/analyses`、`/v1/plans`（含干跑/批准/编辑）、分析 SSE；`/mcp/control` 暴露 `analyze_site/get_analysis/get_plan/edit_plan/dry_run_plan/approve_plan`；`specs/` 与实现合同对拍；`site-to-crawl-plan` Skill 端到端示例验证。
- 计划字段包含 `knowledge_base_id`（目标知识库）与新的 `fetch.mode` 枚举；`CrawlPlan`/`dry_run` 响应对齐 `docs/05`。

**退出条件**
- 5 个站点（至少 3 类：静态文档站、SPA/混合站、分页列表/博客）分析成功产出计划并干跑通过；其中至少 1 个真实公网站点（合规可访问前提下）。
- 计划估算与干跑抽样人工复核：核心栏目召回 ≥ 90%，明显越界 ≤ 5%。
- URL Guard、robots 安全测试全通过；注入样本不改变计划/不触发工具。
- 干跑只允许抽样与有限仿真，均走 Guard/robots/预算；不得产生越界抓取。
- 计划编辑仅白名单字段并生成新版本；未通过干跑的计划不能批准。
- `/mcp/control` 计划类工具与 REST 同权限/同错误码；`approve_plan` 需 `mcp:approve` + `confirm:true` + 审计；`check-ai-surface.py` 通过。

**证据**：端到端脚本/演示录屏、5 站计划样本与人工标注对照、安全测试报告、MCP/Skill 合同测试、`P1` commit。

---

## P2 — 耐久采集执行与多 Transport

**目标**：冻结计划后，任务可暂停/恢复/取消、崩溃可恢复、预算可控、SSE 可重放；`crawl-runtime` 可按原型路由使用 HTTP、CLI、无头浏览器、无头指纹浏览器 MCP 与 Provider；单命令完成中型站点（本地镜像约 1000 页）采集。

**范围**
- `control-api`：`crawl` 模块（Task 状态机、Budget、Frontier、租约/Janitor、重试/DLQ、指标聚合）。
- `crawl-runtime`（Python）：Redis Streams 消费 + PG 租约；`FetchProvider` 合同与 5 类 Transport 适配器：`http`、`cli`（子进程沙箱）、`headless_browser`（Playwright 池）、`fingerprint_browser_mcp`（MCP Client + 工具白名单 + `provider_config_hash` + 审计）、`provider`（Firecrawl/Crawl4AI Cloud，可选）；trafilatura 抽取与 Markdown 规范化；内容寻址快照（MinIO）。
- 原型路由与失败回退（http → headless_browser → provider）；分页（query/path/next_link/infinite_scroll）；响应体/解压上限；编码处理。
- 质量门（空内容/boilerplate/语言/近重复/注入隔离）与 `task.page_*` 事件；SSE `Last-Event-ID` 重放。
- 控制台任务监控页（进度、host 速率、告警、事件流、暂停/恢复/取消）与页面浏览器（列表/Markdown 预览/快照）。
- 任务级硬预算（页数/字节/时长/LLM）与 `stop_reason`。
- `/mcp/control` 补齐 `crawl_site/get_crawl_status/get_task_events/list_pages/get_page/crawl_action/list_plan_patches/apply_plan_patch`；`crawl-and-monitor` Skill 端到端验证。

**退出条件**
- 本地镜像站点（静态/SPA/分页/慢响应/大文件/403/429/注入页/死链/重定向）全流程通过：**有效 Markdown 达标 ≥ 90%**（合规可访问页）。
- 韧性演练：Worker 被杀/租约过期/重复投递/对象存储超时下，不重复产生页面与快照（幂等），任务可恢复至完成。
- 预算耗尽任务以 `completed + budget_exhausted` 结束且不再发起请求；取消后无新请求。
- 跨 Worker 的 host 限速与 `Retry-After` 生效；robots 拒绝项全部 `skipped(robots_disallowed)`。
- 5 类 Transport 各有能力声明与回退/超时/取消测试；`fingerprint_browser_mcp` 只允许白名单工具、URL 由 Guard 固定 IP、每次使用有审计、越权工具被拒绝。
- SSE 断线重连无事件丢失；页面正文不进入日志/事件。

**证据**：镜像站 E2E 报告、混沌演练记录、Transport 合同/安全测试、指标截图、`P2` commit。

---

## P3 — 内置精简知识库 MVP（仿 RAGFlow）：入库 + 切片模板 + 混合检索 + 引用问答

**目标**：采集结果自动入库内置知识库（`knowledge-service`），可在知识库中混合检索并带引用问答与回链来源；**不依赖 RAGFlow 本体/ES/MySQL/NATS 等**。

**范围**
- `knowledge-service`（Go）骨架与 `knowledge` schema：`knowledge_bases`、`chunk_templates`、`knowledge_documents`、`chunks`、`embeddings`、`ingestion_jobs`。
- 事件驱动入库：消费 `control-api` Outbox 事件（`page.accepted/updated/deleted`），幂等（`event_id` + `doc_key` + `revision`）；`IngestionJob` 状态机；失败重试/退避/终态错误。
- 切片模板（P0 内置 3 个：`docs_structure_parent_child`/`default_recursive`/`attach_document`）：结构感知、父子切片、表格/代码不拆、token/重叠、上下文前缀（template 默认 + llm 模式）；关键词富化（可选）。
- KnowledgeDocument/Chunk 模型、`doc_key` 稳定派生、修订（Chunk diff，仅变更切片重新 Embedding）。
- 检索：PostgreSQL pgvector（HNSW/IVFFlat）+ 全文索引（中文分词/降级方案）；RRF 融合 + 可选 Rerank（LLM Gateway）；过滤（source_url_prefix/tags）；chunk 级引用（source_url/title/heading_path/snapshot_id）。
- 问答：`kb_ask` low 模式（单轮检索生成 + 引用）；同步/异步语义；证据不足明确说明。
- 接口与 MCP：`/v1/knowledge-bases/**`、`/v1/documents/**`、`/v1/ingestion/**`、`/v1/kb-ask-jobs/**`；`/mcp/knowledge` 工具（`list_knowledge_bases/create_knowledge_base/list_chunk_templates/get_ingestion_status/list_kb_documents/get_kb_document/delete_kb_document/kb_retrieve/kb_ask/get_kb_ask_result`）与 `knowledge-ingest-and-curate`、`knowledge-retrieval-qa` Skill。
- 控制台：知识库管理/文档与切片查看/入库状态/检索验证页。
- 安全：PII 基础检测（可配置脱敏/跳过）、快照访问鉴权与审计、检索/问答 `tenant_id + knowledge_base_id` 强制过滤、问答上下文污点隔离。

**退出条件**
- 完整 E2E：URL → 分析 → 计划 → 执行 → KnowledgeDocument/切片 → 入库 → `kb_retrieve` 命中且 citation 正确 → `kb_ask(low)` 答案 100% 带引用。
- 重复执行/重复事件零重复文档；文档修订递增 `revision` 且仅变更切片重新 Embedding；删除产生墓碑并从检索排除。
- 混合检索同时命中向量与全文证据（含中文）；Rerank 失败时降级 RRF 不报错；证据不足不编造。
- 注入内容不进入入库/问答指令区；知识库/文档跨租户不可见；`check-ai-surface.py` 通过且 MCP 与 REST 合同测试通过。
- 性能基线：10k 切片、100 QPS 检索 P95 达标（本地压测初始目标，如 <300ms，按环境校准）。

**证据**：真实 E2E 录屏/截图（含引用回链）、幂等/删除/租户隔离测试报告、检索基线、`P3` commit。

---

## P4 — 变更检测、增量同步与重爬

**目标**：站点更新后只抓变更、只入库变更；删除/重定向正确传播。

**范围**
- 条件请求（ETag/Last-Modified/304）、内容哈希、sitemap lastmod；页面快照 diff（章节/Chunk 级）。
- 重爬调度：自适应间隔（min/default/max）、每轮页数比例上限、低峰窗口（可选）、`refresh` 接口与 `refresh_task` 工具。
- 增量入库：仅变更 Chunk/文档重新生成前缀/Embedding/写入；未变化不调用；`get_page_diff`/`get_ingestion_status` 联调。
- 删除确认（404/410 连续 K 次或 sitemap 移除 + 导航不可达）与重定向迁移（避免重复文档）。
- 变更风暴保护（单轮变化比例超阈值暂停自动删除并告警）；导出（Manifest/JSONL）。
- 控制台：页面 diff 视图、入库账本明细、刷新任务；`incremental-refresh` Skill 端到端验证。

**退出条件**
- 对镜像站执行“更新若干页 + 删除若干页 + 301 若干页”后：仅变更页面被重新抓取（其他页面 304/未调度）；知识库无重复文档，删除/迁移正确；未变 Chunk 未重新 Embedding（可观测）。
- 变更风暴场景：自动删除被暂停并产生告警，人工可确认。
- 重爬间隔按历史变化率收敛（演示两个周期）。

**证据**：增量演练报告（前后 diff 与知识库状态）、`P4` commit。

---

## P5 — 运行中受限重规划与评测体系

**目标**：运行反馈驱动、受预算与白名单约束的计划修订可安全生效；建立可回归的评测与成本基线（含检索质量）。

**范围**
- 运行遥测聚合（按版本×原型×host）与触发器引擎（阈值+最小样本+动作）；控制台告警与建议。
- `PlanPatch`：白名单操作、Schema、证据引用、预算/不变量校验、`patch_proposal` prompt v1、自动/人工应用、次数上限、新版本生成与审计；`apply_plan_patch` MCP 工具 + Skill 确认点。
- 典型场景：空内容→浏览器回退、JS 壳→`headless_browser`、403/429→降速/暂停、重复高→收紧、发现爆炸→排除/降优先级、新颖度衰减→停止、注入激增→告警。
- 站点评测：黄金站点集（本地镜像 + 标注）、指标（范围 P/R、产出、估算误差、计划修改率、补丁命中/副作用、注入、成本/页）、离线回放（保存信号/样本/指标 + prompt 版本）、回归脚本。
- 检索质量评测：自动生成测试问题（带 source_chunk_ids）→ `kb_retrieve` Recall@k/MRR；对比上下文前缀/父子/混合+重排的效果；结果入评测报告。
- 提示词/模型分级与成本报表（分析/计划/富化/replan/Embedding/Rerank/问答分开计量）；`A9` 画像缓存基础。

**退出条件**
- 至少 3 类触发场景在镜像站端到端演示：补丁生成→校验→（人工/自动）应用→新版本生效→产出改善可量化；非法/超预算/无证据补丁被拒绝并审计。
- 自动重规划无法突破 `max_replans`，无法扩大范围或预算（除非人工）；`apply_plan_patch` 必须 `confirm:true` + `mcp:approve`。
- 黄金站点集回归通过并生成报告；成本符合 PRD 目标量级；检索评测报告产出。
- 评测可在不实际抓站的情况下离线重跑。

**证据**：评测报告、重规划演练记录、成本基线、检索评测基线、`P5` commit。

---

## P6 — 文档解析、Agentic Retrieval、外部适配器与规模化

**目标**：从“可用闭环”到“可集成、可运维、可扩展”。

**范围**
- `doc-parse` 独立服务：PDF/Office（Docling 首选，MinerU/OCR 备选）→ Markdown/结构元数据/表格/语言/告警；MCP `parse_document`/`get_parse_status` 与 `document-parse` Skill；附件入库与限额；doc-parse 资源隔离（无公网出口）。
- 内置知识库增强：Agentic Retrieval `medium/high`（问题分解/多轮检索/证据校验/预算）；切片治理（可视化/编辑/禁用/合并、人工修订、重解析/重建索引）；摘要/QA/实体富化与可选图索引；知识编译派生视图（可选）；多知识库与切片模板版本。
- 外部 KB 适配器（可选）：RAGFlow/WeKnora/Dify/通用 Manifest/Webhook，能力声明 + 同步账本；知识库导出。
- 接入：完整 `/mcp/knowledge`（含 `kb_ask` 异步/思考级别）、`/mcp/docs`、Webhook 订阅（签名/重试/DLQ）、审计与成本视图、更多 MCP 资源（Skills 作为 MCP resources）。
- 规模化：多 Worker/浏览器池/指纹浏览器 MCP 水平扩展、`knowledge-service` 多实例、K8s 清单、压测（10k 页任务、并发任务、检索 QPS）、pgvector 不足时评估切换 Qdrant/Milvus、DLQ/重放运维、告警与运行手册、备份恢复。
- 项目级组织（多站点/多任务视图）、刷新计划与通知。

**退出条件**
- 10k 页级任务在目标站限速约束下完成（压测环境）；Worker 扩缩不影响幂等与限速；检索/入库资源隔离达标。
- 附件 PDF/Office 解析入库并在检索/问答中带引用；解析告警可见。
- `kb_ask` medium 模式有轮次/预算上限且引用可验证；切片编辑/重解析可追溯。
- MCP/Webhook 合同测试通过；签名/幂等/重放验证通过；`check-ai-surface.py` 与合同对拍常绿。
- 运行手册覆盖：部署升级、回滚、DLQ、KB 故障、审核告警、凭据轮换、备份恢复、外部 MCP 故障/封禁切换 Transport。
- 审计视图完整覆盖安全清单事件。

**证据**：压测报告、集成合同测试报告、运行手册评审、`P6` commit。

---

## 需求追踪（摘要）

| PRD 需求 | 里程碑 |
|---|---|
| A1–A7 | P1（A9 → P5） |
| C1–C12 | P2（C5 的 5 类 Transport 在 P2 全量；C13 → P5；C14 → P6；C15–C16 → P4） |
| K1–K5、K11–K12 | P3（内置精简知识库 MVP） |
| K6 | P4 |
| K7 完整富化、K8–K10、K13–K17 | P6（K9 检索评测基础在 P5） |
| 外部 KB 适配器 | P6 可选（合同中保留） |
| U1–U5 | P1/P2/P3；U6–U7 → P6 |
| U8（AI 规范文件） | P0（规范）/ P1 起每阶段实装与门禁 |
| G1–G2、G6 | P1 起持续验证（安全清单在 P1/P2/P3 门禁） |
| G3 | P2 |
| G4 | P3/P4 |
| G5 | P5 |
| G7 | P3（low 检索/问答）/ P6（medium/high、治理、解析增强） |

## 跨阶段门禁

- **每个阶段**：`gofmt`/`go vet`/静态检查、Python 格式与类型检查、TS 严格模式；迁移不可回写已发布迁移；契约变更同步 Schema/生成类型/文档；**`python scripts/check-ai-surface.py` 必须通过**。
- **每个阶段结束**：检查 `specs/` 覆盖所有新能力（工具/Skill/外部 MCP），变更是否已按 [docs/08 §5](docs/08-ai-surface-and-contracts.md) 同步；MCP 与 REST 合同对拍测试更新。
- **P1 起**：URL Guard、robots、注入隔离、预算、凭据不落地测试必须常绿。
- **P2 起**：任何新外部副作用必须幂等并有集成测试；事件必须可重放；Transport（含 MCP 浏览器）安全测试常绿。
- **P3 起**：服务间事件消费幂等/对账测试；检索/问答租户隔离与引用完整性测试；外部 KB 适配器（若启用）通过统一合同测试。
- **P5 起**：提示词/模型/触发器/抽取默认值/检索默认配置（chunk/混合/重排）变更必须跑黄金集与检索评测回归并附报告。
