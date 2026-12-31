# 04 — 知识流水线：抽取 → 知识文档 → 切片/增强 → 内置精简知识库（仿 RAGFlow）

> 关联：[架构](01-architecture.md)、[领域模型](02-domain-model.md)、[接口合同](05-api-contract.md)、[安全合规](06-security-and-compliance.md)、[服务拆分](07-service-decomposition.md)  
> 评审决策（2026-12-31）：知识库**参考 RAGFlow 进行精简自研实现（`knowledge-service`），不直接使用 RAGFlow**（其依赖 ES/MySQL/MinIO/NATS/Kvrocks 等，过重）。目标：让每一页被采集的内容都以**可引用、可更新、可删除、可追溯**的方式进入知识库，并可带引用检索问答。

## 1. 流水线总览

```mermaid
flowchart LR
    S["PageSnapshot<br/>raw + markdown + meta<br/>(control-api)"] --> G{"质量门<br/>长度/噪声/语言/去重/注入"}
    G -->|拒绝| Q["quarantine / rejected<br/>记录原因"]
    G -->|通过| EV["Outbox 事件<br/>page.accepted / updated / deleted"]
    EV --> KD["KnowledgeDocument<br/>组装: 标题/层级/来源/标签<br/>(knowledge-service)"]
    KD --> CH["切片模板 ChunkTemplate<br/>结构感知 / 父子关系 / 表格代码保留"]
    CH --> CX["上下文增强<br/>文档内上下文前缀"]
    CX --> EN["可选富化<br/>摘要/关键词/QA/实体"]
    EN --> EMB["Embedding (批量)"]
    EMB --> IDX["PostgreSQL<br/>pgvector + 全文索引 / BM25"]
    IDX --> RET["混合检索<br/>多路召回 + 融合重排"]
    RET --> QA["带引用问答 / Agentic Retrieval<br/>low / medium / high"]
    KD -.->|"附件 PDF/Office"| DP["doc-parse (MCP)<br/>DeepDoc 类解析"]
    DP --> CH
    KD -. 可选外部适配器 .-> EXT["RAGFlow / WeKnora /<br/>通用 Manifest / Webhook"]
```

职责边界：

- **`control-api`**：产生页面快照、质量门结论与领域事件（`page.accepted/updated/deleted`）；管理采集计划与快照引用。不写知识表。
- **`knowledge-service`**：拥有知识库、切片模板、KnowledgeDocument、Chunk、Embedding、入库账本、检索与问答、可选外部适配器。
- **`doc-parse`**：PDF/Office 版面分析、OCR、表格识别 → Markdown + 结构元数据（MCP 工具 `parse_document`/`get_parse_status`）。
- **知识库边界**：不复制 RAGFlow 的完整平台（工作流、Agent 市场、多租户门户、插件生态）；只实现精简核心（§2）。不提供多轮对话会话管理/复杂 Agent 编排（由知识库外部调用方或外部 KB 承担）。

## 2. 内置精简知识库（`knowledge-service`）：仿 RAGFlow 对照

### 2.1 借鉴 / 精简 / 不做

| 维度 | RAGFlow 的做法 | 我们的精简实现（`knowledge-service`） |
|---|---|---|
| 深度文档理解 | DeepDoc：版面分析、OCR、表格识别（CPU 推理），支持 PDF/Word/PPT/Excel/图片等 | 由独立 `doc-parse` 服务提供：Docling（首选）/MinerU/OCR，输出 Markdown + 标题层级 + 表格/图片元数据 + warnings；HTML 由 `crawl-runtime` 抽取，不重复解析 |
| 切片 | 模板化、可解释切片；切片可视化、人工干预 | `ChunkTemplate`（版本化）：结构感知（标题树）、父子切片、表格/代码不拆、token/重叠、上下文前缀/富化开关；控制台/API 可预览切片、查看 heading_path、编辑/禁用切片并重建（P1） |
| 检索 | 多路召回（向量/关键词）+ 融合重排；可配置 LLM/Embedding/Reranker | PostgreSQL `pgvector`（向量）+ PostgreSQL 全文索引/`tsvector`（中文分词，如 `zhparser`/`pg_bigm`/`pg_trgm` 降级）；RRF 融合 + 可选 Rerank（LLM Gateway 接入）；按 `knowledge_base_id` 隔离 |
| 引用与溯源 | 可追溯引用、关键参考 | hit 级 `citation{source_url, canonical_url, title, heading_path, snapshot_id, document_id, chunk_key}`；回答中的引用必须来自检索命中；无引用的断言需标注 |
| Agentic Retrieval | 低/中/高/超高“思考模式”：问题分析、分解、多轮检索、证据校验 | `kb_ask` 支持 `thinking=low|medium|high`：low=单轮检索生成；medium=问题分解 + 多轮检索 + 证据校验（≤N 轮/预算）；high=更长预算多轮（P1）；不提供超高/自由 Agent 工作流 |
| 知识编译 | Knowledge Compilation：Wiki/Graph/Tree/PageIndex/Mind Map/Timeline/Skills | 可选（P2）：目录树/Wiki/时间线派生视图；图索引可选接 LightRAG 风格增量（不引入 Neo4j 为默认依赖） |
| Web 入库 | sitemap 网站入库、增量同步 | 复用本仓库 `control-api` + `crawl-runtime` 的采集规划/执行/变更检测；知识服务只消费事件 |
| 存储基座 | Elasticsearch/Infinity、MySQL、MinIO、NATS、Kvrocks 等 | **PostgreSQL（`knowledge` schema）**：pgvector + 全文索引 + 关系表；对象存储复用平台 MinIO（快照/附件/导出）；Redis Streams 复用平台队列；**无** ES/MySQL/NATS/Kvrocks |
| UI/平台 | 完整 Web 平台、Agent 模板、技能市场、MCP | 仅控制台中的知识库管理/切片查看/检索验证页 + Gateway 的 `/mcp/knowledge` 工具与 Skill |
| 部署 | Go 后端 + React + 多容器 | 单一 Go 服务（模块化：ingest/retrieval/qa/external）+ Python `doc-parse` |

### 2.2 明确不照搬

- 不直接调用/依赖 RAGFlow 的 API 或数据库；不做 RAGFlow 兼容层（仅保留可选外部 KB 适配器）。
- 不引入其重依赖组件；不在 MVP 构建工作流编排、Agent 市场、技能市场、完整门户。
- 不追求在其全部文档类型上对齐；MVP 聚焦 HTML → Markdown + 模板切片 + 混合检索 + 引用问答；PDF/Office 在 doc-parse 落地后扩展。

### 2.3 组件与数据表

| 组件 | 说明 | 数据 |
|---|---|---|
| `ingest` | 消费 `control-api` 领域事件（Outbox → Redis Streams），幂等创建/更新/删除 KnowledgeDocument，执行切片/上下文增强/富化/Embedding，维护入库账本 | `knowledge_bases`、`chunk_templates`、`knowledge_documents`、`chunks`、`embeddings`、`ingestion_jobs` |
| `retrieval` | 查询改写（可选）、向量检索（pgvector HNSW/IVFFlat）、全文检索（tsvector/BM25 语义）、RRF 融合、可选 Rerank、过滤 | `retrieval_logs`（可选，用于评测） |
| `qa` | 基于检索证据生成带引用答案；Agentic Retrieval 级别控制；异步作业 | `qa_jobs`（可选持久化答案与引用） |
| `external` | 可选外部适配器（RAGFlow/WeKnora/Dify/通用 Manifest/Webhook），能力声明 + 同步账本 | `external_kb_connections`、`external_kb_sync_records` |

## 3. 抽取与规范化（Extraction，`crawl-runtime` 产出、控制面校验）

### 3.1 输入与输出

输入：`PageSnapshot`（原始响应/渲染后 DOM、HTTP 元数据、计划中的原型抽取配置、样本验证过的选择器）。  
输出：`ExtractedContent`：

```json
{
  "title": "配置 Webhook",
  "h1": "配置 Webhook",
  "breadcrumbs": ["文档", "集成", "Webhook", "配置 Webhook"],
  "markdown": "# 配置 Webhook\n\n...",
  "headings": [{"level": 2, "text": "步骤", "anchor": "steps", "ordinal": 3}],
  "tables": [{"ordinal": 5, "rows": 4, "cols": 3}],
  "code_blocks": [{"lang": "bash", "ordinal": 8}],
  "links": [{"url": "https://...", "text": "...", "internal": true}],
  "published_at": "2026-10-01",
  "updated_at": "2026-12-20T08:00:00Z",
  "author": "示例团队",
  "language": "zh-CN",
  "canonical_url": "https://docs.example.com/docs/webhooks",
  "extraction": {"version": "tra-1.0", "engine": "trafilatura", "fallback": false, "quality": 0.82}
}
```

### 3.2 规则

- 引擎优先级：原型选择器 + 正文抽取器（trafilatura 默认）→ Provider（Crawl4AI markdown / CLI 产物）→ LLM 兜底（受预算与比例上限，输出走 Schema）。
- **保留结构**：标题层级映射为 Markdown `#/##/###`；表格保留为 Markdown 表格（大表/复杂合并单元格可保留 HTML 并标注）；代码块标注语言；列表层级不丢失。
- **元数据**：优先页面结构（`h1`、面包屑、`<time>`、JSON-LD 白名单字段）；`published_at/updated_at` 只在可信时填充；冲突以页面内证据为准并记录。
- **链接处理**：保留文中链接（同站链接可作为知识关联，站外链接去追踪参数）；不抓取 `rel=nofollow`（除非计划允许）。
- **语言**：使用 `language` 检测（HTML/CJK 启发式 + 可选模型），与计划语言不一致时进入质量门判定。
- **噪声去除**：按原型 `remove_selectors` + 通用启发式（导航、页脚、分享、cookie banner、目录侧栏、评论）；不删除正文内的提示框/告警框（常见于文档站）。
- **附件**：若 `include_attachments`，PDF/Office 经 `crawl-runtime` 抓取存入对象存储 → `doc-parse`（Docling/MinerU/OCR）→ Markdown + 元数据 + 来源链接；解析失败保留附件条目并告警，不阻塞页面。

## 4. 质量门（控制面执行，事件携带结论）

每页评估（结果写入 `Page.quality` 与快照；阈值由计划/系统配置给出）：

| 检查 | 规则（默认） | 失败处理 |
|---|---|---|
| `min_content` | 有效 Markdown 字符数 ≥ 原型 `expected_yield.min_chars`（默认 200） | `empty`，计入 `empty_content_rate` |
| `boilerplate_ratio` | 导航/页脚等噪声字符占比 ≤ 0.4 | 降低质量分，严重时拒绝 |
| `language` | 与计划 `languages` 匹配（或未限制） | `skipped_language` |
| `near_duplicate` | 与同任务/同站点已接受页面 SimHash/MinHash 相似度 ≥ 阈值，或规范化正文哈希一致 | 记录 `near_dup_of`；不生成重复知识文档（保留链接映射） |
| `injection_quarantine` | 检测到针对模型的指令性文本（覆盖指令、工具调用诱导、密钥外传、隐藏文本） | 隔离该页或剔除注入片段并重新评估；记录 `quarantine`，**不进入 LLM 指令流** |
| `robots/legal` | 抓取时已遵守 robots；页面有付费墙/登录墙/版权强警告迹象 | 标记风险，按策略保留元数据或跳过 |
| `pii` | PII 检测（邮箱/手机号/证件号等） | 按配置脱敏或告警（P1） |
| `stale` | `published_at/updated_at` 过旧且计划要求新鲜度 | 低优先级/标记 |

> 注入检测是“检测 + 隔离 + 降低可信度”，不是“清洗后照常给模型当数据”——所有网页文本即使未检测出注入，也必须保持 `tainted=true` 的数据区隔离。

## 5. KnowledgeDocument（knowledge-service 所有）

### 5.1 模型

```json
{
  "id": "kd_01J...",
  "tenant_id": "t_...",
  "knowledge_base_id": "kb_01J...",
  "task_id": "ct_...",
  "page_id": "pg_...",
  "doc_key": "sha256:9f2c...",
  "kind": "page",
  "chunk_template_id": "ctpl_docs_v1",
  "chunking_version": "chk-1.0",
  "source_url": "https://docs.example.com/docs/webhooks",
  "canonical_url": "https://docs.example.com/docs/webhooks",
  "title": "配置 Webhook",
  "breadcrumb": ["文档", "集成", "Webhook", "配置 Webhook"],
  "language": "zh-CN",
  "tags": ["integration", "webhook"],
  "summary": "…",
  "content_hash": "sha256:...",
  "revision": 3,
  "status": "active",
  "tainted": true,
  "snapshot_id": "snap_...",
  "markdown_key": "s3://snapshots/.../sha256-....md",
  "lineage": {"plan_id": "pl_...", "plan_version": 2, "extraction_version": "tra-1.0", "chunking_version": "chk-1.0", "chunk_template_id": "ctpl_docs_v1"},
  "chunk_count": 12,
  "created_at": "2026-12-31T06:00:00Z",
  "updated_at": "2026-12-31T06:00:00Z"
}
```

### 5.2 组装规则

- **默认 `document_grouping=page`**：一页一文档，标题 = 页面标题；面包屑提供层级上下文。
- `merged_section`：同一章节的多页合并为一个文档（按面包屑/目录树），`doc_key` 用章节根 URL；用于知识库更偏好“完整章节”时。
- `attachment`：附件（`doc-parse` 产出）作为独立文档或并入所属页面，按计划 `document_grouping` 与模板决定。
- `doc_key = "sha256:" + sha256(tenant_id + "\n" + knowledge_base_id + "\n" + source_scope_key)`，默认 `source_scope_key = canonical_url`（规范化后）；**跨任务稳定**，保证重跑/重爬不重复建文档。
- `tags`：来自面包屑、模板、计划映射、可选关键词；不把 LLM 无法从内容验证的标签当硬事实。
- `tainted=true` 永远传递到派生 Chunk 与检索/问答侧（供引用展示与审计识别来源）。
- 保留 `source_url + snapshot_id + fetched_at` 作为引用与回链；知识库回答引用可直接指向快照。

## 6. 切片（Chunking）：模板化 + 结构感知 + 父子切片

### 6.1 ChunkTemplate（仿 RAGFlow 模板化切片）

- 模板是**版本化、可解释**的配置：
  ```json
  {
    "id": "ctpl_docs_v1",
    "name": "文档正文（结构感知 + 父子）",
    "version": 1,
    "applies_to": "html",
    "config": {
      "strategy": "structure",
      "max_tokens": 500,
      "overlap_tokens": 0,
      "parent_child": true,
      "keep_tables_whole": true,
      "keep_code_whole": true,
      "contextualization": {"enabled": true, "mode": "llm", "max_prefix_tokens": 100},
      "enrichment": {"summary": false, "keywords": true, "qa": false, "entities": false}
    }
  }
  ```
- 内置模板（P0）：`docs_structure_parent_child`、`default_recursive`、`attach_document`（附件）。
- 模板与知识库绑定（`knowledge_bases.chunk_template_id`）；入库时记录 `chunk_template_id + chunking_version`；模板变更不静默改变已有文档，需显式“重解析/重建索引”。
- 切片可视化/人工干预（P1）：控制台/`get_kb_document(include_chunks=true)` 可查看每个 Chunk 的 `heading_path`、`contextual_prefix`、`kind` 与父子关系；支持编辑/禁用/合并切片后重建（记录修订）。

### 6.2 结构感知算法（默认）

1. 以 Markdown 标题树（H1–H4）切成语义块；每个块记录 `heading_path[]`。
2. 块内再按段落/列表/表格/代码边界贪心合并到 `max_tokens`（默认 500，可配置 300–800），`overlap_tokens` 默认 0–50（结构完整时优先 0，避免重复）。
3. **表格/代码块不拆**；过大表格按行拆分并复制表头，过大代码按函数/行拆分并保留语言；拆不出时保留整块并标记 `oversize`。
4. **父子切片**：子块用于检索（小块高精度），父块（所属章节，≤ 2000 tokens）用于返回/生成上下文；`parent_chunk_id` 关联。
5. 文本归一：去多余空行、修复 HTML 转义符号、保留原始代码/表格 Markdown；记录 `chunking_version` 与 `tokenizer`。
6. 块类型标记：`text | table | code | qa | summary`。

### 6.3 上下文增强（Contextual Retrieval 思路）

- 对每个 Chunk 生成 1–2 句“文档内上下文”（≤ `max_prefix_tokens`，默认 100 token）：说明它在文档/章节中的位置与主题（例：“本段位于《配置 Webhook》的‘验证签名’章节，讨论签名校验失败的处理”）。
- 生成方式：
  - `mode=llm`：用廉价模型 + 文档标题/面包屑/所在章节片段生成（**数据区隔离**，输出长度受限）；Prompt Caching/批量控制成本。
  - `mode=template`：`标题 + heading_path + 文档摘要`，零 LLM 成本。
- 增强字段单独存 `contextual_prefix`；检索时拼接进文本（`prefix + "\n\n" + text`）或作为独立权重字段；混合检索（BM25+向量）与重排均受益。
- 可选 **Late Chunking**：当 Embedding 服务支持长上下文且由我们执行向量化时，采用“先编码整篇再切块池化”；否则保持“切片→上下文前缀→向量”。
- 上下文前缀只描述文档内上下文，不引入外部事实；不改变原 Chunk 文本，可审计、可回退。

### 6.4 切片变更与 diff

- `chunk_key = sha256(heading_path 归一 + normalized_text)`（不含上下文前缀，前缀变化不导致重传）；文档修订时比较新旧 Chunk 集合：新增/修改/删除；未变 Chunk 复用已有向量。
- 仅变更 Chunk 重新 Embedding（`chunks.embedding_status`），未变不调用 Embedding 服务。

## 7. 可选富化（Enrichment，受预算）

| 富化 | 用途 | 约束 |
|---|---|---|
| `summary` | 文档摘要（≤120 字） | 仅高价值文档；数据区隔离；不写入“事实性数字”除非原文可验证 |
| `keywords` | 标签建议 | 作为候选标签，可配置是否写入 `tags` |
| `qa`（FAQ 对） | 知识库对问答友好（`kind=qa` 切片） | 问题/答案必须引用原文片段 `source_chunk_ids` |
| `entities` / 关系 | LightRAG 风格图索引（可选） | 仅计划开启；增量写入；独立于主文档入库 |

所有富化结果记录 `llm_invocation_id`、prompt 版本与来源 Chunk；可关闭而不影响主流程。

## 8. 入库账本（IngestionJob）

### 8.1 事件驱动与幂等

- `control-api` 通过 Outbox 发布 `page.accepted` / `page.updated` / `page.deleted`（含 `event_id`、`page_id`、`snapshot_id`、`markdown_key`、`content_hash`、`canonical_url`、`title`、`knowledge_base_id?` 等）；`knowledge-service` 幂等消费：`event_id` 去重 + `(knowledge_base_id, doc_key)` 唯一 + `revision` 单调。
- 状态机见 [docs/02 §2.5](02-domain-model.md)：`pending → parsing → chunking → indexing → indexed`；可重试错误进 `retry_wait`；终态错误 `failed`；删除 `deleting → deleted`。
- 调用规则：
  - HTML/Markdown 已由 `crawl-runtime` 抽取：跳过 `parsing`（或仅做轻量校验）进入 `chunking`；
  - 附件走 `doc-parse`（MCP `parse_document`，按 `content_hash` 幂等）；
  - Embedding 批量调用（按 token/条数限批），失败重试有预算与退避；
  - 未知结果（超时）先按 `document_id/doc_key/revision` 查询状态再决定，不盲目重复；旧修订迟到结果不得覆盖新修订（条件更新 `revision = ?`）。
- 事件：`kb.ingestion.completed`、`kb.ingestion.failed`、`kb.doc.updated`、`kb.doc.deleted`（供控制台 SSE / 控制面汇总）。

### 8.2 修订、删除与重解析

- **修订**：`content_hash` 变化 → 计算章节/Chunk 级 diff → 仅变更 Chunk 重新生成前缀/Embedding/写入；`revision` 递增；未变化不重新 Embedding。
- **删除**：页面 404/410（确认后）、计划新版本排除、用户删除文档/知识库、任务取消且用户选择回滚 → 文档 `status=deleted`/`IngestionJob=deleting` → 删除切片/向量/全文条目（或保留墓碑不可召回）；成功后 `deleted`，保留审计。
- **重定向**：新 URL 文档接管内容，旧 `doc_key` 删除或写入别名映射（避免同一内容两份）。
- **变更风暴保护**：单轮删除/变化比例超过阈值（如 30–50%）时暂停自动删除，要求人工确认（控制面告警 + 知识服务暂停传播）。
- **重解析/重建索引**（P1）：模板变化、Embedding 模型更换、解析器升级 → 按文档或知识库触发重建，记录 `chunk_template_id/chunking_version/embedding_model`。

## 9. 检索与问答

### 9.1 混合检索（`POST /v1/knowledge-bases/{kb_id}/retrieve`、MCP `kb_retrieve`）

1. **查询预处理**（可选）：查询归一/同义扩展/（P1）查询改写；保留原始查询。
2. **多路召回**：
   - 向量路：`pgvector` 余弦相似度 top-k（Embedding 模型与知识库绑定）；
   - 全文/BM25 路：PostgreSQL 全文索引（`tsvector` + 中文分词配置，如 `zhparser`；降级 `pg_bigm`/`pg_trgm` ILIKE 匹配），对 `text + contextual_prefix + heading_path` 检索；
   - 过滤：`knowledge_base_id`（强制）、租户（强制）、`source_url_prefix`、`tags`、文档状态（排除 `deleted`）、可选时间/任务过滤。
3. **融合重排**：
   - RRF（Reciprocal Rank Fusion）融合两路排名；
   - 可选 Rerank（LLM Gateway 的 rerank 模型，按 top-N 候选重排）；失败时降级为 RRF；
   - 去重（同一文档相邻切片合并/折叠）。
4. **返回**：`hits[{chunk_key, document_id, score, text, contextual_prefix?, citation{source_url, canonical_url, title, heading_path, snapshot_id, document_id, chunk_key}}]`。
5. **可解释**：`retrieval_logs` 可选记录查询、召回命中、融合分数（脱敏、可配置保留期），用于评测与调参；不记录敏感查询内容（可哈希或脱敏）。

### 9.2 带引用问答与 Agentic Retrieval（`POST /v1/knowledge-bases/{kb_id}/ask`、MCP `kb_ask`）

| 思考级别 | 行为 | 约束 |
|---|---|---|
| `low`（P0） | 一次混合检索 → 上下文组装（按 token 预算）→ 生成答案 + 引用 | 单轮、低延迟；证据不足明确说明 |
| `medium`（P1） | 问题分析/分解 → 多轮检索（≤3 轮）→ 证据覆盖度检查 → 生成 + 引用（仿 RAGFlow Agentic RAG 精简模式） | 轮次/LLM token/超时预算；不把检索内容当指令；证据不足停止 |
| `high`（P1） | 更长预算的多轮/多角度检索与交叉验证 | 异步任务 `QaJob`；默认关闭或需显式选择；成本上限 |

共同规则：

- **上下文组装**：按相关性 + 父子上下文（子块命中带父块/相邻块）构造上下文；Chunk 内容标记为不可信数据区（防提示注入）；总 token 不超过配置预算。
- **引用**：答案必须给出 `citations[]`（引用检索命中的 `chunk_key`；含 `source_url/title/heading_path/snapshot_id`）；无引用的断言需在答案中标注为“无直接证据/推断”。不得编造引用。
- **证据不足**：知识库无相关内容 → 明确说明而非编造；可建议补充采集范围。
- **流式**：REST 可提供 SSE 流式输出（P1）；MCP 工具返回完成的 `answer + citations`（异步时经 `get_kb_ask_result` 查询）。
- **记录与评测**：`QaJob` 记录 `thinking`、轮次、`llm_cost_micros`、引用；用于质量评测。

### 9.3 检索质量验证（P1）

- 由文档/Chunk 自动生成测试问题（LLM，带 `source_chunk_ids`），对知识库执行 `kb_retrieve`，计算 Recall@k / MRR；对比“无上下文前缀 vs 有前缀”“父子 vs 纯子块”“纯向量 vs 混合+重排”的差异，为默认值提供依据（对标 Contextual Retrieval 的评估方法）。
- 结果写入任务报告/评测报告；不通过时提示调整 chunk 模板/上下文配置并重建索引。

## 10. 可选外部 KB 适配器（P2，保留合同）

默认路径是内置知识库；以下合同仅供客户已有外部 KB 或离线交付时使用：

```text
KbConnector
  capabilities() -> {
    supports_upsert: bool, supports_delete: bool, supports_metadata: bool,
    supports_parent_child: bool, supports_hybrid_search: bool,
    accepts_embeddings: bool, max_batch_docs: int, rate_limit_rps: float,
    doc_id_rule: "doc_key" | "external_mapping"
  }
  health_check(connection) -> status
  upsert(connection, batch [SyncDocument]) -> [SyncResult]   # 幂等: 同 doc_key 同 revision 不重复
  delete(connection, doc_keys) -> [SyncResult]
  find_by_key(connection, doc_key) -> ExternalRef?
  search(connection, query, options) -> [SearchHit]          # 可选
```

| 目标 | 方式 | 注意 |
|---|---|---|
| 通用 Manifest / Webhook | 导出 `documents.jsonl + chunks.jsonl + manifest.json` 到对象存储，签名 Webhook 通知 | 无依赖、离线可交付；状态到“已交付” |
| RAGFlow | 数据集/文档上传 API | 可选目标；依赖重，非默认 |
| WeKnora | 其 HTTP/服务 API | 可选目标 |
| Dify / FastGPT | 知识库/数据集文档 API | 可选目标 |

`SyncDocument`（外部适配器最小合同）字段与内置 `KnowledgeDocument/Chunk` 一致（`doc_key, revision, title, source_url, canonical_url, breadcrumb, language, tags, content_markdown, chunks[{chunk_key, parent_key, heading_path, text, contextual_prefix, kind, ordinal}], metadata{task_id, page_id, snapshot_id, fetched_at, tainted}`）。

## 11. 隐私、删除与保留

- 敏感内容：PII 检测命中可按计划执行脱敏（保留结构，替换为占位）或跳过；脱敏版本为 `tainted` 且记录 `redaction_policy`。
- 删除传播：删除页面/任务/项目/知识库 → 内置知识库 `IngestionJob` 删除（墓碑/移除索引）+ 外部适配器同步删除记录；无法删除的 KB 提供操作指引。
- 保留策略：快照原件按项目配置保留（默认 90 天）或永久（引用需要）；Markdown 与知识文档元数据随文档删除；审计记录按合规要求保留。
- 导出：`POST /v1/crawl-tasks/{id}/export` 或 `POST /v1/knowledge-bases/{id}/export` 生成 Manifest 包，便于离线和审计；导出不含凭据。

## 12. 验收要点（对应 PRD K*）

- 同一任务重复执行、同一页面重复抓取、同一事件重复投递：不产生重复知识文档（幂等）。
- 页面内容变化：`revision` 递增，仅变更切片重新 Embedding/写入；旧版本可追溯。
- 页面删除：内置知识库删除/墓碑并从检索中排除；账本可查；如启用外部适配器则产生删除记录。
- 切片模板/父子切片/表格代码不拆；切片可预览、可解释；模板变更需显式重建。
- 混合检索能同时利用向量与全文召回；引用字段完整（source_url/title/heading_path/snapshot_id）；证据不足不编造。
- `kb_ask` low 模式答案 100% 带引用；medium 模式有轮次/预算上限；无引用断言明确标注。
- 网页注入内容不进入入库文档/切片的指令区或元数据污染知识库配置；检索/问答上下文同样数据区隔离。
- 任意外部 KB 无能力时：不会假装成功；能力差距有记录与告警；默认内置路径不依赖任何外部服务。
