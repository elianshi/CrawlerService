# 01 — 架构设计

> 关联：[领域模型](02-domain-model.md)、[AI 规划](03-ai-crawl-planning.md)、[知识流水线](04-knowledge-pipeline.md)、[接口合同](05-api-contract.md)、[安全合规](06-security-and-compliance.md)、[服务拆分](07-service-decomposition.md)、[AI 可用性契约](08-ai-surface-and-contracts.md)

## 1. 架构原则

1. **控制面与执行面分离，按资源/数据/安全边界拆分部署**：`control-api`（Go 模块化单体）、`crawl-runtime`（Python 执行面）、`doc-parse`（Python 文档解析）、`knowledge-service`（Go 内置精简知识库）与 `web`（Vue）。Task/Plan/Frontier/Budget/Events 保留在一个进程内的事务边界，不拆成微服务（详见 [docs/07](07-service-decomposition.md)）。
2. **控制面模块化单体起步**：按业务模块组织代码与数据所有权，保留逐模块拆分能力；跨服务只经合同 API / Outbox 事件通信，不共享表。
3. **合同驱动**：`FetchProvider`、`Extractor`、`KbConnector`、`LlmClient` 都是可替换适配器；抓取 Transport 支持 `http`、`cli`、`headless_browser`、`fingerprint_browser_mcp`、`provider`；业务域不感知具体工具。
4. **事实源唯一（每服务自己的 schema）**：`control` 与 `knowledge` 各自由其服务写入；Redis Streams 仅用于投递与租约唤醒；对象存储内容寻址并在数据库中登记元数据。
5. **LLM 在控制环内，不在热路径**：规划、校验、重规划、富化、检索问答是少量、可审计、有预算的调用；逐页抓取/抽取默认纯确定性。
6. **脏数据流单向**：外部内容（网页、外部 MCP 工具输出）与内部指令严格分离；污点标记沿数据流传播到知识文档/切片；外部 MCP 仅作为受控 `FetchProvider` 使用。
7. **AI 可用性契约**：每个对外服务暴露 MCP Server（或明确豁免）与 Skill；`specs/` 规范文件是权威；业务变化必须同 PR 更新 MCP/Skill 与文档（[docs/08](08-ai-surface-and-contracts.md)）。
8. **只有 `crawl-runtime` 访问公网**：`control-api`、`knowledge-service`、`doc-parse` 不直接抓取任意 URL；分析阶段的抽样/渲染也由 `crawl-runtime` 执行。

## 2. 服务与容器视图

```mermaid
flowchart TB
    subgraph Clients
        WEBUI["web 控制台 (Vue 3)"]
        AGENT["外部 Agent / MCP Client"]
    end

    subgraph CP["control-api (Go 模块化单体)"]
        GW["Gateway<br/>REST / SSE / MCP 聚合 / 认证 / 租户 / 限流"]
        AN["analysis<br/>侦察编排 / 画像 / CrawlPlan / 校验 / 重规划"]
        CR["crawl<br/>任务 / Frontier / 租约 / 预算 / 重试"]
        EV["events / audit<br/>Outbox / SSE 重放"]
        LL["llm<br/>结构化输出 / 模型分级 / 用量"]
    end

    subgraph KS["knowledge-service (Go, 内置精简知识库)"]
        KI["ingest<br/>入库 / 切片模板 / 上下文增强 / Embedding"]
        KQ["retrieval<br/>向量 + 全文/BM25 + 融合重排 + 引用"]
        KA["qa / agentic retrieval<br/>low / medium / high"]
        KE["external adapters (可选)<br/>RAGFlow / WeKnora / 通用 Manifest"]
    end

    subgraph RT["crawl-runtime (Python)"]
        T1["http"]
        T2["cli<br/>Crawl4AI CLI / trafilatura CLI"]
        T3["headless_browser<br/>Playwright / CDP"]
        T4["fingerprint_browser_mcp<br/>MCP Client (白名单工具)"]
        T5["provider<br/>Firecrawl / Crawl4AI Cloud"]
        EX["抽取 / Markdown / 快照上传"]
    end

    subgraph DP["doc-parse (Python)"]
        PD["PDF/Office 版面分析 / OCR / 表格<br/>DeepDoc 类能力 · MCP"]
    end

    subgraph Infra
        PGc[("PostgreSQL · control schema")]
        PGk[("PostgreSQL · knowledge schema<br/>pgvector + 全文索引")]
        RS[("Redis Streams")]
        OBJ[("对象存储<br/>快照 / 附件 / 导出")]
    end

    subgraph External
        SITE["目标站点"]
        LLMG["LLM Gateway<br/>OpenAI 兼容"]
        BMCP["无头指纹浏览器 MCP 服务<br/>独立容器/网络段"]
        EXTKB["外部知识库 (可选)"]
    end

    WEBUI --> GW
    AGENT --> GW
    GW --> AN & CR
    GW -->|"/v1/knowledge-bases/* , /mcp/knowledge"| KS
    GW -->|"/mcp/docs"| DP
    AN --> LL
    CR --> PGc
    CR <--> RS
    CR --> OBJ
    RS <--> RT
    RT --> PGc
    RT --> OBJ
    RT --> SITE
    T4 -.->|"白名单 MCP 工具"| BMCP
    BMCP -.-> SITE
    EV --> PGc
    EV -->|"outbox → 领域事件"| RS
    RS --> KI
    KI --> PGk
    KI --> OBJ
    KQ --> PGk
    KA --> KQ
    KA --> LLMG
    LL --> LLMG
    KI -.->|"parse_document"| PD
    PD --> OBJ
    KE --> EXTKB
```

### 服务与模块职责

| 服务 | 模块 | 职责 | 拥有的数据（schema） | 不负责 |
|---|---|---|---|---|
| `control-api` | `gateway` | 认证、租户、REST/SSE、MCP 聚合与工具 scope、边缘限流、请求校验 | `api_keys`、`audit_log` | 业务规则、长耗时调用 |
| | `analysis` | 确定性侦察编排、抽样调度、站点画像、CrawlPlan 生成/校验/干跑/重规划评估 | `analyses`、`site_profiles`、`crawl_plans`、`plan_evidence`、`dry_runs` | 抓取执行、知识入库 |
| | `crawl` | CrawlTask 状态机、Frontier、租约、预算、重试/DLQ、页面与快照元数据、运行指标 | `crawl_tasks`、`frontier_entries`、`fetch_attempts`、`pages`、`page_snapshots`、`crawl_metrics`、`task_budgets`、`dead_letters` | 站点语义分析、知识入库/检索 |
| | `events` | Outbox、事件发布、SSE 回放、审计 | `outbox_events`、`task_events` | 业务状态变更 |
| | `llm` | 模型分级路由、结构化输出校验与修复、prompt 版本、用量计量（控制面） | `llm_invocations` | 知识服务自己的 LLM 调用 |
| `crawl-runtime` | providers / worker | 执行抓取/渲染/交互/抽取；Transport：`http`、`cli`、`headless_browser`、`fingerprint_browser_mcp`、`provider`；正文抽取与 Markdown；快照写入对象存储 | 无业务表（对象存储内容寻址快照写入方之一） | 业务状态、计划判断、URL 发现策略 |
| `doc-parse` | parser | PDF/Office 版面分析、OCR、表格识别、转 Markdown；MCP 工具 `parse_document`/`get_parse_status` | 无业务表（`content_hash` 解析缓存） | 抓取 URL、入库决策 |
| `knowledge-service` | `ingest` | 知识库/切片模板管理、入库流水线（解析→切片→上下文增强→Embedding）、入库账本 | `knowledge_bases`、`chunk_templates`、`knowledge_documents`、`chunks`、`embeddings`、`ingestion_jobs` | 采集调度 |
| | `retrieval` | 混合检索（向量 + 全文/BM25）、融合重排、过滤、chunk 级引用 | `retrieval_logs`（可选） | 抓取/切片模板生成 |
| | `qa` | 带引用问答、Agentic Retrieval（low/medium/high） | `qa_jobs`、`qa_answers`（可选） | 采集规划 |
| | `external` | 可选外部 KB 适配器（RAGFlow/WeKnora/通用 Manifest/Webhook）、能力声明、同步账本 | `external_kb_connections`、`external_kb_sync_records` | 内置入库路径（可选适配器，非默认） |
| `web` | — | 控制台（提交、计划审查、任务监控、页面/切片浏览、知识库管理、检索验证） | 无 | — |

> 跨服务/跨模块只调用公开用例接口或消费集成事件；不直接读写对方表。`gateway` 只做协议转换与鉴权，长耗时操作一律创建任务后异步执行。

## 3. 核心流程

### 3.1 分析与计划（提交时）

```mermaid
sequenceDiagram
    actor U as 用户 / Agent
    participant G as Gateway
    participant A as analysis (control-api)
    participant CR as crawl 调度
    participant RT as crawl-runtime
    participant L as LLM
    participant D as DryRunner
    U->>G: POST /v1/analyses 或 MCP analyze_site {url, intent?, options}
    G->>A: create Analysis(queued)
    A->>A: 确定性侦察计划（robots/sitemap/llms.txt/首页/headers/URL 聚类）
    A->>CR: 侦察/抽样抓取作业（走 Guard/robots/预算）
    CR->>RT: fetch（http / headless_browser / cli / fingerprint_browser_mcp / provider）
    RT-->>A: 样本页 + 渲染/网络请求观察
    A->>L: SiteProfile + CrawlPlan draft（结构化输出，数据区隔离）
    L-->>A: JSON（schema 校验 + 证据引用）
    A->>D: 校验选择器/正则 + 范围仿真 + 抽样抽取评估
    D-->>A: validation + estimates + yield
    alt 未通过且可修复
        A->>L: 带失败证据修订（≤2轮）
    end
    A-->>U: 事件 analysis.ready；控制台/工具展示计划草案
    U->>G: POST /v1/plans/{id}/approve（可先编辑/干跑）
    G->>A: freeze plan version
```

要点：

- 侦察、抽样、仿真都是**确定性编排**；LLM 只做综合判断与 JSON 产出。控制面只编排，实际网络请求由 `crawl-runtime` 执行，因此 Guard/robots/预算/审计只有一处实现。
- 任何“站点结论”必须带 `evidence`（URL + 观察字段 + 摘要），无证据的结论只进入 `unknowns/risks`。

### 3.2 采集执行

```mermaid
sequenceDiagram
    participant C as crawl (control-api)
    participant RS as Redis Streams
    participant W as crawl-runtime worker
    participant F as FetchProvider
    participant X as Extractor
    participant O as 对象存储
    participant K as knowledge-service
    C->>C: 初始化 Frontier（scope 内的种子 + 发现入口）
    loop 调度循环
        C->>RS: XADD fetch_ready（按 host 令牌桶允许）
        RS->>W: XREADGROUP（含 lease 续约）
        W->>F: fetch(url, mode, provider, budget)
        F-->>W: raw HTML / DOM / status / headers（经过 Guard 固定 IP）
        W->>X: extract(正文/元数据/Markdown)
        X-->>W: extracted
        W->>O: put(snapshot)（内容寻址）
        W->>C: 提交结果(attempt_id, 状态, links, metrics, provider_config_hash)
        C->>C: 质量门、去重、更新 Page/Frontier、Outbox(page.accepted)
        C-->>K: Outbox 事件（经 Streams）→ 入库
    end
```

**抓取 Transport 与 `FetchProvider` 合同**（实现在 `crawl-runtime`）：

| `fetch.mode` | 能力声明要点 | 典型实现 |
|---|---|---|
| `http` | 静态请求、条件请求（ETag/Last-Modified）、重定向手工处理、字节/解压上限 | httpx/Go 客户端（控制面工具调用时由 runtime 执行） |
| `cli` | 子进程沙箱、超时、输出上限、参数白名单、产物解析 | Crawl4AI CLI、trafilatura CLI、monolith 等 |
| `headless_browser` | JS 渲染、等待选择器/滚动、网络请求观察、截图/PDF | Playwright（Chromium/Firefox/WebKit）、CDP |
| `fingerprint_browser_mcp` | MCP Client：工具白名单 `navigate/snapshot/click/type/scroll/screenshot/pdf/evaluate`；记录 `provider_config_hash` | 独立无头指纹浏览器 MCP 服务（容器隔离/独立网络段） |
| `provider` | 外部 API、异步任务/轮询、凭据 `secret_ref` | Firecrawl（自托管/Cloud）、Crawl4AI Cloud、Jina Reader |

每个 `FetchProvider` 必须实现统一能力声明（`supports_js`、`supports_interaction`、`supports_screenshot`、`supports_conditional_request`、`max_concurrency`、`cost_model`）并受 URL Guard 约束；`FetchAttempt` 记录实际使用的 `fetch_mode`、`provider`、`provider_config_hash`。

调度语义：

- **两层队列**：逻辑优先级队列（`frontier_entries.priority`）+ 按 host 的发送队列/令牌桶（Redis）。高优先级不突破 host 礼貌限制（Mercator 原则）。
- **租约**：Worker 领取时在 PostgreSQL 写 `lease_owner, lease_expires_at`；定期续约。过期条目由 Janitor 回收并重试；超预算进 `dead_letters`。
- **幂等**：同一 `page_id` 同一 `content_hash` 不重复生成知识文档；`attempt` 提交带 `attempt_id`，重复提交被忽略（比较并设置终态）。
- **预算**：`task_budgets` 表记录 pages/bytes/duration/llm_cost 的已消耗与上限；每次调度/LLM 调用前原子预留，失败回滚；耗尽时任务转入 `completed` 并标记 `budget_exhausted`（不是 `failed`）。
- **暂停/取消**：控制面置状态；Worker 在每次 fetch 前后检查，已发出的请求允许完成并记录；取消后不再调度新 URL。

### 3.3 知识入库与检索（`knowledge-service`，仿 RAGFlow 精简实现）

```mermaid
sequenceDiagram
    participant C as control-api (Outbox)
    participant RS as Redis Streams
    participant KS as knowledge-service
    participant DP as doc-parse
    participant O as 对象存储
    participant L as LLM/Embedding/Rerank
    participant U as 用户 / Agent
    C->>RS: page.accepted / page.updated / page.deleted 事件
    RS->>KS: 幂等消费（event_id + doc_key）
    KS->>KS: 组装 KnowledgeDocument；选择切片模板
    opt 附件/PDF/Office
        KS->>DP: parse_document(object_key, content_type)（MCP/HTTP）
        DP-->>KS: markdown_key + 结构元数据 + warnings
    end
    KS->>KS: 结构感知/模板化切片 → 上下文前缀 → 富化(可选)
    KS->>L: Embedding（批量）+ 可选 Rerank 模型注册
    KS->>KS: 写入 knowledge_documents / chunks / embeddings，更新 ingestion_jobs
    KS-->>U: kb.ingestion.completed 事件 / 状态查询
    U->>KS: POST /v1/knowledge-bases/{id}/retrieve 或 MCP kb_retrieve / kb_ask
    KS->>KS: 向量 + 全文/BM25 多路召回 → 融合重排 → 过滤
    KS-->>U: hits + chunk 级 citations（source_url/heading_path/snapshot_id）
```

- 内置知识库借鉴 RAGFlow：DeepDoc 类解析（`doc-parse`）、模板化且可解释切片、入口可预览/修订、混合检索 + 融合重排、可追溯引用、Agentic Retrieval 思考级别；**不引入** RAGFlow 本体及 ES/MySQL/NATS/Kvrocks 等重依赖。
- 数据基座：PostgreSQL + `pgvector`（向量）+ 全文索引（`tsvector`/中文分词，或 `pg_trgm`/`pg_bigm` 作为降级）+ 可选 Rerank（LLM Gateway）。千万级切片或 P95 不达标时切换 Qdrant/Milvus（见 [docs/07 §6](07-service-decomposition.md)）。
- 详见 [docs/04-knowledge-pipeline.md](04-knowledge-pipeline.md)。

### 3.4 运行反馈 → 受限重规划

- Worker/控制面按 `plan_version × archetype` 聚合 `crawl_metrics`。
- 规则检测器产生触发器（如 `empty_content_rate > 0.25`、`js_shell_rate > 0.5`、`http_403_rate > 0.1`、`duplicate_rate > 0.5`、`novelty_decay`、`queue_explosion`）。
- 控制器调用 LLM 生成 `PlanPatch`（只允许白名单操作，见 [03 §8](03-ai-crawl-planning.md)）；校验器+预算检查通过后生成新 `crawl_plans` 版本；默认要求审批（控制台或 MCP `apply_plan_patch` 且 `confirm: true`），可按任务开启自动应用但仍有次数上限。

### 3.5 AI 经 MCP / Skill 执行

- Gateway 聚合 `/mcp/control`、`/mcp/knowledge`、`/mcp/docs`（统一鉴权、租户、工具级 scope、限流）。
- 工具定义权威源为 `specs/mcp/tools.json`；Skill 为 `specs/skills/*/SKILL.md`；`python scripts/check-ai-surface.py` 门禁（[docs/08](08-ai-surface-and-contracts.md)）。
- `crawl-runtime` 作为 MCP Client 消费外部无头指纹浏览器 MCP（仅白名单工具、URL Guard、审计）。

## 4. 技术选型

| 层 | 选型 | 理由 | 备选 |
|---|---|---|---|
| `control-api` | Go（模块化单体），`net/http`/chi 或 gin，pgx | 与工作区既有项目一致；并发与资源效率好；易做 SSRF/限速等基础设施 | Java/Spring（团队若不熟 Go） |
| `crawl-runtime` | Python 3.12+：httpx、Playwright、Crawl4AI、trafilatura；CLI 子进程沙箱；MCP Client | 生态最成熟；隔离于控制面；浏览器/CLI 资源独立扩缩容 | 纯 Go（chromedp + go-readability） |
| `doc-parse` | Python：Docling（首选）/MinerU（OCR/复杂 PDF），独立进程/容器 | 版面分析/表格/OCR 能力；CPU/GPU 密集、易 OOM，需独立资源边界 | 作为 crawl-runtime 内 worker 进程（仅早期过渡） |
| `knowledge-service` | Go；PostgreSQL + pgvector + 全文索引；LLM Gateway（Embedding/Rerank） | 仿 RAGFlow 核心机制但不引入其重依赖；与团队栈一致；检索读多写少可独立扩容 | 切 Qdrant/Milvus；外部 KB 适配器（可选） |
| 状态存储 | PostgreSQL 16+（`control` / `knowledge` 独立 schema 与角色） | 事实源、事务、JSONB、pgvector、RLS/tenant_id | MySQL（工作区其他项目使用；但 JSONB/向量/队列语义略弱）、独立实例 |
| 队列 | Redis Streams（consumer group）+ PG lease | 简单、可重放、可重建；避免 MVP 引入 Temporal 的运维成本 | Temporal（任务编排复杂化后）、NATS JetStream |
| 对象存储 | S3 兼容（MinIO 自托管 / 云 OSS） | 内容寻址快照、附件、导出包 | 本地磁盘（仅开发） |
| 控制台 | Vue 3 + TypeScript + Vite | 与工作区一致 | React |
| LLM 接入 | OpenAI 兼容接口，经统一调用层；模型分级（small/strong/embedding/rerank） | 不绑定厂商；可对接工作区 `fzy-ai-platform` 网关 | 直连各家 SDK |
| 可观测 | OpenTelemetry（trace/metrics/log）+ Prometheus + 结构化日志 | 跨 Go/Python 一致 | — |
| 部署 | Docker Compose（开发/交付）；K8s（规模化） | 与工作区一致 | — |

### 关键 ADR 摘要

- **ADR-001 控制面 Go + 执行面/领域服务按需拆分**：抓取/解析生态集中在 Python；控制面用 Go 保持与团队一致并简化并发/安全基础设施。两者以任务与合同解耦，不共享进程内存。详见 [docs/07](07-service-decomposition.md)。
- **ADR-002 不用 Temporal 作为起点**：MVP 的任务语义（队列 + 租约 + 重试 + 预算）可由 PG + Redis Streams 清晰表达；引入 Temporal 会增加部署与调试成本。当任务出现复杂长事务编排（多阶段审批/补偿/定时依赖）再评估。
- **ADR-003 计划 JSON Schema 单一来源**：`contracts/crawl-plan.schema.json` 生成 Go 类型与前端类型；不在三处手写。
- **ADR-004 默认关闭逐页 LLM**：抽取失败/低产出时允许预算内兜底；规划、干跑修订、富化、重规划是 LLM 的主要位置。
- **ADR-005 知识入库以“账本 + 幂等事件”实现**：内置 `knowledge-service` 的入库账本；外部 KB 适配器可选，同样走能力声明与同步账本。
- **ADR-006 内置精简知识库（仿 RAGFlow，不直接使用）**：借鉴 DeepDoc 类解析、模板化切片、混合检索+融合重排、引用、Agentic Retrieval；基座 PG+pgvector+全文索引；不引入 RAGFlow 本体与重依赖。知识服务独立部署、独立数据所有权。
- **ADR-007 服务拆分边界**：`control-api`、`crawl-runtime`、`doc-parse`、`knowledge-service` 四个部署单元 + `web`；MCP 聚合暂留 `control-api`；按 [docs/07 §6](07-service-decomposition.md) 的触发条件再拆。
- **ADR-008 AI 可用性契约单一来源**：`specs/ai-surface.json` + `specs/mcp/tools.json` + `specs/skills/*/SKILL.md`；与业务变更同 PR 同步；`scripts/check-ai-surface.py` 门禁；工具与 REST 同用例层。
- **ADR-009 抓取 Transport 可插拔**：`http`/`cli`/`headless_browser`/`fingerprint_browser_mcp`/`provider` 统一 `FetchProvider` 合同；指纹浏览器 MCP 仅作为受控渲染 Transport，不绕过访问控制。

## 5. 非功能设计

### 5.1 可靠性

- 所有状态迁移通过领域方法并写入 `task_events`/`outbox_events` 同事务，保证至少一次发布；知识服务消费幂等（`event_id`/`doc_key`/`revision`）。
- Worker 崩溃：租约过期回收；对象存储写入内容寻址可重试；已提交的 attempt 结果不重算。
- 知识入库：账本状态机 + 退避重试 + 终态错误告警；对“超时但实际成功”的调用，先按幂等键查询再决定重试。
- 计划冻结：`crawl_plans` 版本只增不改；任务记录 `plan_id/plan_version`。
- 对账任务：比较 `control.pages/page_snapshots` 与 `knowledge.knowledge_documents` 的 `doc_key`/`revision`，修复漏消费/重复。

### 5.2 扩展性

- `crawl-runtime` Worker 无状态、可水平扩展；按 host 令牌桶在 Redis 中实现全局（跨 Worker）礼貌约束。
- 任务分片：大任务按 host/原型拆分到 `frontier_entries`，Worker 通过 stream 竞争消费；慢 host 不阻塞其他 host。
- `knowledge-service` 检索与入库分队列/分池（同一服务内独立并发与限流）；pgvector 不足时按 [docs/07 §6](07-service-decomposition.md) 切换向量存储。
- LLM 调用异步化（分析/重规划/富化/问答为独立步骤或作业），不占用抓取吞吐。

### 5.3 可观测性

- Trace：`analysis_id`、`task_id`、`attempt_id`、`page_id`、`doc_key`、`event_id`、`llm_invocation_id` 贯穿；外部调用注入 W3C traceparent。
- 指标：每 host 请求速率/状态分布、各 Transport 使用量与失败率、队列深度、租约回收数、抽取空内容率、markdown 字符数、重复率、新颖度、LLM token/成本、入库延迟与失败率、检索 QPS/P95/召回评测、注入隔离数、SSRF 拒绝数。
- 日志：结构化 JSON，禁止网页正文、凭据、Cookie；调试采样需显式开关并脱敏。
- 审计：计划批准/编辑/重规划应用、KB 连接变更、文档/知识库删除、DLQ 重放、MCP 高风险工具调用（`approve_plan`/`apply_plan_patch`/`delete_kb_document`/`create_knowledge_base`）、指纹浏览器 MCP 使用、跨租户查询。

### 5.4 部署形态（MVP）

```text
docker compose:
  control-api         (Go: gateway + analysis + crawl + events 单二进制)
  crawl-runtime       (Python) × N，独立出口网络（仅公网 80/443）
  browser-mcp         (外部/自托管无头指纹浏览器 MCP 服务，独立容器/网络段)
  doc-parse           (Python；PDF/Office 解析，无公网出口)
  knowledge-service   (Go: 内置精简知识库 + 可选外部适配器)
  postgres            (control / knowledge 独立 schema 与角色)
  redis
  minio
  web                 (Vue 静态资源)
```

- 部署形态细节与各服务网络出口/资源/密钥边界见 [docs/07 §5](07-service-decomposition.md)。
- 配置：所有限额（页数、并发、token、成本、注入阈值、检索 top_k、思考级别预算）走配置且有安全默认值；AI 可观察的默认值变化需同步 `specs/`（[docs/08 §5](08-ai-surface-and-contracts.md)）。

## 6. 与工作区其他系统的关系

- **LLM**：优先通过 OpenAI 兼容协议对接 `fzy-ai-platform`（模型网关/路由/计量）或直接配置厂商；本仓库不复制其 Provider 路由逻辑。
- **知识库**：默认使用内置精简知识库（`knowledge-service`）；若客户已有 RAGFlow/WeKnora/Dify/FastGPT，通过可选外部适配器导出/同步（合同见 [docs/04](04-knowledge-pipeline.md)）。
- **前端**：Vue 3 控制台独立构建；未来可嵌入公司平台门户。
- **身份**：MVP 用 API Key/租户上下文；服务间 mTLS/短期令牌；如需企业内部 SSO 后续接入（不在本期）。
- **AI Agent / MCP Client**：经 Gateway `/mcp/*` 接入；规范见 [docs/08](08-ai-surface-and-contracts.md) 与 `specs/`。
