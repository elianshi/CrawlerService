# 02 — 领域模型

> 与 [接口合同](05-api-contract.md) 共享字段命名：`snake_case`，时间 RFC 3339 UTC，ID 为 UUID/ULID。  
> 所有租户范围实体都带 `tenant_id`。

## 1. 限界上下文与聚合

```mermaid
flowchart LR
    subgraph AnalysisContext[分析上下文]
        A[Analysis]
        SP[SiteProfile]
        P[CrawlPlan + Version]
    end
    subgraph CrawlContext[采集上下文]
        T[CrawlTask]
        FE[FrontierEntry]
        FA[FetchAttempt]
        PG[Page + SnapshotMeta]
        B[TaskBudget]
    end
    subgraph KnowledgeContext[知识上下文 knowledge-service]
        KB[KnowledgeBase]
        CT[ChunkTemplate]
        KD[KnowledgeDocument]
        CH[Chunk]
        IJ[IngestionJob]
        KC[ExternalKbConnection 可选]
        SY[KbSyncRecord 可选]
    end
    A --> SP
    A --> P
    P --> T
    T --> FE --> FA --> PG
    PG -->|"事件 page.accepted/updated/deleted"| KD --> CH
    CT --> KB --> KD
    KD --> IJ
    KD -.->|"外部适配器（可选）"| SY --> KC
```

| 聚合根 | 归属模块 | 说明 |
|---|---|---|
| `Analysis` | analysis | 一次“链接 → 分析”会话；持有 SiteProfile、计划草案与干跑结果 |
| `CrawlPlan`（版本化） | analysis（由 crawl 引用） | 不可变计划产物；`draft → validated → approved → frozen`；新版本通过 `supersedes` 关联 |
| `CrawlTask` | crawl | 一次执行；绑定一个 frozen plan 版本（运行中可切换到新版本） |
| `FrontierEntry` | crawl | URL 待抓取项（状态 + 优先级 + 深度 + 原型 + 重试信息） |
| `FetchAttempt` | crawl | 单次抓取尝试记录（不改写历史） |
| `Page` | crawl | 规范化 URL 的当前页状态 + 最新快照引用；历史快照在 `page_snapshots` |
| `KnowledgeBase` | knowledge-service | 内置知识库（数据集）：名称、切片模板、嵌入/重排模型、状态（仿 RAGFlow 的 knowledge base/dataset） |
| `ChunkTemplate` | knowledge-service | 切片模板：结构策略、token/重叠、父子、表格/代码保留、上下文前缀、版本 |
| `KnowledgeDocument` | knowledge-service | 面向知识库的文档单元（一份页面/合并章节/附件）；由 `control-api` 的领域事件驱动生成 |
| `Chunk` | knowledge-service | 切片（含 `chunk_key`、父子关系、heading_path、上下文前缀、哈希） |
| `IngestionJob` | knowledge-service | 一个文档修订版本的入库账本（解析/切片/索引/删除） |
| `QaJob` | knowledge-service | 异步问答/Agentic Retrieval 任务（思考级别、答案、引用、成本） |
| `ExternalKbConnection`（原 `KbConnection`） | knowledge-service | 可选外部知识库目标（凭据只存 `secret_ref`，能力声明） |
| `KbSyncRecord` | knowledge-service | 可选外部适配器的同步账本（内置知识库默认走 `IngestionJob`） |

> 数据所有权：`Analysis`/`CrawlPlan`/`CrawlTask`/`FrontierEntry`/`FetchAttempt`/`Page`/`PageSnapshot` 属于 `control-api`（`control` schema）；`KnowledgeBase`/`ChunkTemplate`/`KnowledgeDocument`/`Chunk`/`IngestionJob`/`QaJob`/`ExternalKbConnection`/`KbSyncRecord` 属于 `knowledge-service`（`knowledge` schema）。跨服务只引用 ID 与不可变哈希。

## 2. 状态机

### 2.1 Analysis

```mermaid
stateDiagram-v2
    [*] --> queued
    queued --> analyzing
    analyzing --> ready
    analyzing --> failed
    analyzing --> cancelled
    ready --> [*]
```

- 失败保留已收集的 `site_profile` 与 `partial_plan`，可重试（新 Analysis 关联 `retry_of`）。

### 2.2 CrawlPlan 状态

```mermaid
stateDiagram-v2
    [*] --> draft
    draft --> validated: 干跑通过
    draft --> rejected: 校验失败且不可修复
    validated --> approved: 用户批准/自动批准策略
    approved --> frozen: 任务启动时
    frozen --> superseded: 运行中 PlanPatch 生成新版本
    validated --> draft: 编辑
```

- `draft` 可以编辑；`validated` 后只能通过“重新校验”进入下一轮；`frozen` 不可修改。
- 版本键：`(analysis_id, version)`；`CrawlPlan` 内容整体存 JSONB（schema 版本化），常用过滤字段冗余列。
- 新版本必须记录触发原因：`human_edit | dry_run_fix | runtime_replan`。

### 2.3 CrawlTask

```mermaid
stateDiagram-v2
    [*] --> draft
    draft --> awaiting_approval: 需要审批
    draft --> queued: 计划已批准/自动
    awaiting_approval --> queued: approve
    awaiting_approval --> cancelled: reject/cancel
    queued --> running
    running --> paused: pause
    paused --> running: resume
    running --> completed: scope 完成/预算耗尽/自适应停止
    running --> failed: 不可恢复错误
    running --> cancelled: cancel
    paused --> cancelled: cancel
```

- 终态：`completed | failed | cancelled`。`completed` 带 `stop_reason`：`scope_exhausted | budget_pages | budget_bytes | budget_cost | budget_duration | saturation | no_new_content`。
- 每次迁移写 `task_events`（同步写 Outbox）。

### 2.4 FrontierEntry

```mermaid
stateDiagram-v2
    [*] --> pending
    pending --> leased: 投递并被领取
    leased --> done: 成功（含内容未变 304）
    leased --> retry_wait: 可重试错误/租约过期
    retry_wait --> pending: 退避到期
    pending --> skipped: robots/范围外/去重/超预算
    leased --> failed_permanent: 不可重试错误
    done --> [*]
    skipped --> [*]
    failed_permanent --> [*]
```

- `skipped`/`failed_permanent` 记录原因码（`robots_disallowed`、`out_of_scope`、`duplicate_canonical`、`too_large`、`http_404`、`blocked`、`budget_exhausted` 等）。
- 重爬场景下，已 `done` 的条目可因变更调度被重新置为 `pending`（视为新 `refresh_round`），不复用旧 attempt。

### 2.5 IngestionJob（内置知识库入库账本）

```mermaid
stateDiagram-v2
    [*] --> pending
    pending --> parsing: HTML/Markdown 或附件
    parsing --> chunking: 解析/抽取完成
    chunking --> indexing: 切片 + 上下文前缀 + 可选富化完成
    indexing --> indexed: Embedding 写入成功
    parsing --> retry_wait: 可重试错误
    chunking --> retry_wait
    indexing --> retry_wait
    retry_wait --> parsing: 退避到期
    parsing --> failed: 终态错误/重试耗尽
    chunking --> failed
    indexing --> failed
    indexed --> indexing: 文档修订（新 revision，仅变更切片）
    indexed --> deleting: 页面删除/合并/文档删除
    deleting --> deleted: 成功
    deleting --> failed: 删除失败
```

- `state` 与 `knowledge_documents.state`（`active|superseded|deleted`）区分：账本记录处理过程，文档记录当前可见状态。
- 同一 `(tenant_id, doc_key)` 仅有一个活跃修订；`revision` 单调递增；旧修订的迟到结果不得覆盖新修订（条件更新 `revision = ?`）。
- 幂等消费 `control-api` 事件：以 `event_id` + `doc_key` + `revision` 去重。

### 2.6 KbSyncRecord（可选外部 KB 适配器）

```mermaid
stateDiagram-v2
    [*] --> pending
    pending --> uploading
    uploading --> indexed: 成功
    uploading --> retry_wait: 可重试错误
    retry_wait --> uploading: 退避到期
    uploading --> failed: 终态错误/重试耗尽
    indexed --> uploading: 文档修订
    indexed --> deleting: 页面删除/合并
    deleting --> deleted: 成功
    deleting --> failed: 删除失败
```

- 同一 `(tenant_id, kb_connection_id, doc_key)` 在任一时刻只有一个活跃记录；历史修订保留 `revision`。仅在计划指定外部 KB 适配器/导出目标时使用。

## 3. 关键实体字段（摘要）

### Analysis
```
id, tenant_id, project_id, input_url, intent, options{language_hints, budget, knowledge_base_id?, kb_connection_id?}
status, error_code?, created_at, started_at, finished_at
```

### SiteProfile（SiteProfile 与 CrawlPlan 分开，便于缓存复用）
```
id, analysis_id, base_url, site_type(enum), languages[]
signals {robots_present, sitemap_urls_count, llms_txt_present, framework, ssr|csr|hybrid,
         has_api_endpoints, requires_js, estimated_pages, navigation_depth, ...}
sections[{name, url_patterns[], value, evidence[]}]
archetypes_ref (见 CrawlPlan), risks[], unknowns[], evidence[]
profile_version, hypothesis_only: true
```

### CrawlPlan（版本化 JSON）
字段详见 [03-ai-crawl-planning.md §6](03-ai-crawl-planning.md) 与 `contracts/crawl-plan.schema.json`：
```
plan_id, analysis_id, version, status, source(draft|dry_run_fix|human_edit|runtime_replan),
supersedes?, created_by, approved_by?, approved_at?, frozen_at?
scope{ seeds, allowed_hosts, include_patterns, exclude_patterns, url_templates,
       max_depth, max_pages, max_bytes, content_types, languages, respect_robots, include_attachments }
strategy{ default_fetch, per_host{concurrency, delay_ms, max_rps}, timeouts,
           retries, pagination, extraction, dedup, change_detection }
recrawl{ enabled, default_interval_hours, min_interval_hours, max_interval_hours, change_signals[], max_pages_per_round_ratio }
page_archetypes[{id, name, match, sample_urls, fetch, extract, expected_yield, priority_weight}]
knowledge{ kb_connection_id?, document_grouping, chunking{...}, contextualization, enrichment, metadata_map }
budget{ max_pages, max_bytes, max_duration_sec, max_llm_cost_micros, max_llm_calls }
stopping{ rules[], saturation{...} }
rationale, confidence, low_confidence_fields[], evidence[], risks[], unknowns[]
```

### CrawlTask
```
id, tenant_id, project_id, analysis_id, plan_id, plan_version
status, stop_reason?, idempotency_key?
stats{pages_done, pages_failed, pages_skipped, bytes_fetched, llm_cost_micros, chunks_created}
created_at, started_at, finished_at, error_code?
```

### FrontierEntry
```
id, task_id, page_key, url, normalized_url, host, depth, archetype_id?
priority (float), refresh_round, state, next_eligible_at, last_error_code?
lease_owner?, lease_expires_at?, attempt_count
discovered_from_page_id?, link_context{anchor_text?, section?}
```

### FetchAttempt
```
id, task_id, frontier_entry_id, page_id, attempt_no, plan_version
fetch_mode(http|headless_browser|fingerprint_browser_mcp|cli|provider), provider?, provider_config_hash?
provider_job_id?
http_status?, content_type?, bytes_received, encoding?, duration_ms
outcome(success|not_modified|retryable_error|permanent_error|skipped)
error_code?, blocked_signal?, robots_decision?
started_at, finished_at, trace_id, request_id
```
> `provider_config_hash` 记录 Transport 配置（浏览器类型/渲染参数/MCP 工具白名单版本/代理 secret_ref 的不可逆摘要，不含凭据明文），用于审计与复现；`fetch_mode` 与 [CrawlPlan 字段](03-ai-crawl-planning.md) 保持一致。

### Page / PageSnapshot
```
Page: id, task_id, page_key, url, canonical_url, host, archetype_id, status(active|removed|redirected),
      latest_snapshot_id, content_hash, etag?, last_modified?, title?, language?,
      quality{score, empty?, boilerplate_ratio, near_dup_of?}, first_seen_at, last_seen_at
PageSnapshot: id, page_id, content_hash, raw_key, rendered_key?, markdown_key, http_status,
              etag?, last_modified?, fetched_at, extraction_version, header_meta(JSONB, 脱敏)
```

### KnowledgeBase / ChunkTemplate（knowledge-service）
```
KnowledgeBase: id, tenant_id, name, description?, chunk_template_id, embedding_model,
    rerank_model?, config(JSONB), status(active|creating|disabled|error),
    document_count, created_at, updated_at
ChunkTemplate: id, tenant_id?, name, version, built_in: bool, applies_to(html|attachment|all),
    config{strategy, max_tokens, overlap_tokens, parent_child, keep_tables_whole, keep_code_whole,
           contextualization{mode, max_prefix_tokens}, enrich{summary,keywords,qa,entities}},
    description?, created_at
```

### KnowledgeDocument / Chunk / IngestionJob / QaJob
```
KnowledgeDocument: id, tenant_id, knowledge_base_id, task_id?, page_id?, doc_key,
    kind(page|merged_section|attachment), chunk_template_id, chunking_version,
    source_url, canonical_url, title, breadcrumb[], language, tags[], summary?,
    markdown_key, content_hash, revision, status(active|superseded|deleted),
    tainted: true, created_at, updated_at
Chunk: id, document_id, knowledge_base_id, chunk_key, ordinal, parent_chunk_id?, heading_path[],
       text, contextual_prefix?, token_count, content_hash, kind(text|table|code|qa|summary),
       embedding_model?, embedding_status(pending|indexed|failed)
IngestionJob: id, tenant_id, event_id?, doc_key, revision, knowledge_base_id, document_id,
    state(pending|parsing|chunking|indexing|indexed|retry_wait|failed|deleting|deleted),
    parser(html|doc-parse), parse_job_id?, attempt_count, error_code?, created_at, updated_at
QaJob: id, tenant_id, knowledge_base_id, question, thinking(low|medium|high),
    state(queued|running|completed|failed), answer?, citations[{chunk_key,document_id,source_url,title,heading_path,snapshot_id}],
    llm_cost_micros, created_at, finished_at, error_code?
```

### ExternalKbConnection / KbSyncRecord（可选外部适配器）
```
ExternalKbConnection: id, tenant_id, name,
    kind(ragflow|weknora|dify|generic_webhook|manifest),
    base_url, secret_ref, capabilities{...}, config(JSONB), status(active|disabled|error)
KbSyncRecord: id, tenant_id, kb_connection_id, document_id, doc_key, revision,
    state, external_doc_id?, external_revision?, last_error_code?, attempt_count,
    synced_at?, last_attempt_at
```

## 4. 不变量

1. 一个 Task 在任一时刻只绑定一个 frozen `plan_version`；切换必须原子写入新版本并记录原因。
2. 每个 `Page` 的 `page_key = sha256(normalized_url)`；同一任务内同一 `page_key` 不产生第二个活跃 Page。
3. `PageSnapshot` 以 `content_hash` 内容寻址，同一 `(page_id, content_hash)` 不重复存对象。
4. 一个 `KnowledgeDocument` 的 `doc_key` 由 `(tenant_id, knowledge_base_id, source_scope_key)` 稳定派生（默认 `sha256(canonical_url)`，合并章节时为 `sha256(section_root_url)`），保证重跑与多任务不重复建文档；同一源可入不同知识库但共享内容快照。
5. `Chunk.content_hash` 未变化且 embedding 模型/切片模板未变时，不重新调用 Embedding（由 `IngestionJob` 与 chunk diff 保证）；`chunk_key` 由 `heading_path + normalized_text` 派生。
6. `ChunkTemplate` 版本化：入库时把 `chunk_template_id + chunking_version` 写入文档与切片；模板变化不会静默改变已有文档，需显式重解析/重建。
7. 预算只能减少不能事后增加；增加预算必须生成新的 `TaskBudget` 版本并审计（P1）。
8. `tainted=true` 的内容不得出现在系统提示、指令区或未经校验的工具参数中。
9. 删除页面的 `Page.status` 变为 `removed` 时，所有活跃 `KnowledgeDocument` 必须进入删除流程：内置知识库 `IngestionJob` 进入 `deleting`（墓碑/删除并从检索中排除）；外部适配器生成 `KbSyncRecord` 删除记录。

## 5. 幂等键与版本化

| 对象 | 幂等键 | 说明 |
|---|---|---|
| Analysis 创建 | `Idempotency-Key` 请求头 + tenant | 重复提交返回同一 Analysis |
| CrawlTask 创建 | `Idempotency-Key`（或 `analysis_id + plan_version` 唯一约束） | 防双击/重试产生重复任务 |
| Frontier 发现 | `(task_id, page_key)` 唯一 | URL 去重 |
| Fetch 提交 | `attempt_id` 条件更新 `leased → 终态` | 重复提交无副作用 |
| 快照写入 | `sha256(bytes)` 对象键 | 内容寻址 |
| 知识文档/入库 | `(tenant_id, knowledge_base_id, doc_key, revision)` + `event_id` | `IngestionJob` 幂等消费事件；修订 upsert |
| 检索/问答 | `job_id`（`QaJob`） | `kb_ask` 异步结果查询幂等 |
| 外部 KB upsert | `doc_key`（适配器映射到外部 ID/标签） | 可选外部适配器；超时重试前先查后写 |
| 事件 | `event_id` + `(task_id, seq)` | SSE `Last-Event-ID` 重放 |

**版本化常量**（变更需 bump，否则增量/去重不可复现）：
- `normalization_version`（URL 规范化规则）
- `hash_version`（内容哈希/SimHash 参数）
- `extraction_version`（抽取器与后处理）
- `chunking_version`（切片规则与 token 计数）
- `prompt_id + prompt_version`（每个 LLM 任务）
- `plan_schema_version`、`crawl_plan_schema`

## 6. URL 规范化（`normalization_version=1`）

按序执行，并保留原始 `url` 与规范化 `normalized_url`：

1. 解析为绝对 URL；仅 `http/https`；默认端口（:80/:443）剥离；host 小写、IDN→punycode；路径大小写保留。
2. 去除 fragment（除非计划显式使用 hash 路由，如 `#/docs/x` 的 SPA）。
3. 查询参数：移除已知追踪参数（`utm_*`、`gclid`、`fbclid`、`spm`、`_ga` 等）；其余参数按 key 排序；分页参数（`page`、`p`、`offset` 等）不剥离但按模板归一（见计划 `pagination`）。
4. 路径归一：折叠 `//`、解析 `.`/`..`、末尾斜杠策略按站点探测结果统一（默认保留原样，但去重键同时记录 `trailing_slash_variant`）。
5. 去掉默认文档名（`/index.html` 视为 `/`）前先确认服务器行为（仅在同内容验证后合并，避免误合并）。
6. 结果：`normalized_url` + `page_key = sha256(normalized_url)`；`canonical_url` 来自页面 `<link rel=canonical>`，若与 scope 冲突需记录偏离。

> 规范化规则必须可单元测试；任何“激进合并”都必须由样本验证支撑，宁可漏合并也不要误合并导致漏抓。
