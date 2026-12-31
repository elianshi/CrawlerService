# 05 — 接口合同（REST / SSE / MCP）

> 状态：草案（P0）。字段以本文与 [crawl-plan.schema.json](../contracts/crawl-plan.schema.json) 为准；OpenAPI 文档在 P1 从同一 Schema 生成。  
> 通用约定：Base `/v1`；JSON `snake_case`；时间 RFC 3339 UTC；ID 为带前缀的 ULID（如 `an_…`、`pl_…`、`ct_…`、`pg_…`、`kd_…`、`kc_…`）；认证 `Authorization: Bearer <token>`，租户从令牌解析，不接受客户端传入 `tenant_id`。

## 1. 通用约定

### 1.1 幂等

- 创建类 `POST`（`/analyses`、`/crawl-tasks`、`/kb-connections`）接受 `Idempotency-Key` 请求头；同租户同 key 24h 内返回首次结果（响应头 `Idempotent-Replay: true`）。
- 状态变更类 `POST .../actions` 天然幂等：对已是目标状态的任务返回 200 与当前状态（`applied: false`）。

### 1.2 错误格式

```json
{
  "error": {
    "code": "plan_validation_failed",
    "message": "计划未通过干跑校验：2 个选择器未命中样本",
    "details": [{"check_id": "selector_content", "archetype_id": "doc_page", "message": "selector did not match sample"}],
    "request_id": "req_01J..."
  }
}
```

常用 `code`（typed error，客户端不得比较 message）：

| 类别 | code |
|---|---|
| 通用 | `invalid_request`、`unauthorized`、`forbidden`、`not_found`、`conflict`、`rate_limited`、`internal_error` |
| 分析 | `analysis_in_progress`、`url_rejected_by_guard`、`robots_disallowed`、`site_unreachable`、`analysis_budget_exceeded`、`plan_validation_failed`、`plan_not_validated`、`plan_not_editable`、`plan_not_approved` |
| 任务 | `task_not_started`、`task_terminal`、`task_paused`、`replan_limit_reached`（预算耗尽不是错误，任务以 `completed` + `stop_reason` 结束） |
| 知识库 | `kb_connection_invalid`、`kb_auth_failed`、`kb_unsupported_capability`、`kb_sync_failed`、`secret_not_found` |
| 安全 | `url_blocked_private_address`、`url_blocked_redirect`、`injection_quarantined`、`respect_robots_override_forbidden` |

### 1.3 分页与筛选

列表接口使用 `limit`（默认 50，最大 200）+ `cursor`（不透明字符串，返回 `next_cursor`）；不使用 offset。时间筛选 `since`/`until`（RFC 3339）。

### 1.4 事件通用信封

```json
{
  "event_id": "ev_01J...",
  "seq": 42,
  "type": "task.page_accepted",
  "tenant_id": "t_...",
  "subject": {"kind": "crawl_task", "id": "ct_..."},
  "occurred_at": "2026-12-31T06:01:02Z",
  "data": { "...": "..." },
  "trace_id": "4bf92f..."
}
```

- `seq` 在 `subject` 内单调递增；SSE 的 `id:` 字段为 `seq`；客户端重连带 `Last-Event-ID: <seq>` 从中断后重放（至少一次，可能有重复，按 `event_id` 去重）。
- 事件保留期默认 7 天（可配置）；超出保留期提示客户端重新拉取资源状态。

## 2. 分析（Analyses）

### 2.1 创建分析

`POST /v1/analyses`

```json
{
  "url": "https://docs.example.com",
  "intent": "产品文档和定价页，中文优先，每周更新",
  "options": {
    "language_hints": ["zh-CN", "en"],
    "max_pages": 500,
    "max_llm_cost_micros": 200000,
    "knowledge_base_id": "kb_01J...",
    "kb_connection_id": null,
    "auto_approve": false
  }
}
```

响应 `201`：

```json
{
  "analysis_id": "an_01J...",
  "status": "queued",
  "created_at": "2026-12-31T05:00:00Z",
  "links": {"self": "/v1/analyses/an_01J...", "events": "/v1/analyses/an_01J.../events"}
}
```

校验：URL 语法 + URL Guard（预检不发起请求，但解析 DNS 并拒绝私网/元数据地址）；`options.max_pages` 等上限受租户/系统限额约束。

### 2.2 查询分析

`GET /v1/analyses/{analysis_id}`

```json
{
  "analysis_id": "an_01J...",
  "status": "ready",
  "input": {"url": "https://docs.example.com", "intent": "…"},
  "site_profile": {
    "site_type": "docs",
    "languages": ["zh-CN", "en"],
    "signals": {
      "robots_present": true,
      "robots_allows_crawl": true,
      "sitemap_urls_count": 1280,
      "llms_txt_present": true,
      "framework": "docusaurus",
      "rendering": "ssr",
      "requires_js": false,
      "estimated_pages": 1200
    },
    "sections": [
      {"name": "文档", "url_patterns": ["/docs/**"], "value": "high", "evidence": ["ev_1"]}
    ],
    "risks": [{"code": "bot_blocking", "severity": "low", "description": "…"}],
    "unknowns": [{"question": "是否存在需登录的私有文档？"}],
    "evidence": [
      {"id": "ev_1", "claim": "sitemap 声明 1280 个文档 URL", "url": "https://docs.example.com/sitemap.xml", "observed": "urlset 1280 entries, lastmod 2026-12-20", "method": "sitemap"}
    ]
  },
  "latest_plan": {"plan_id": "pl_01J...", "version": 1, "status": "validated"},
  "error": null
}
```

`status`：`queued | analyzing | ready | failed | cancelled`。失败时 `error` 填上述错误结构。

### 2.3 分析事件流

`GET /v1/analyses/{analysis_id}/events`（`Accept: text/event-stream`）

事件：`analysis.started`、`analysis.recon_completed`、`analysis.sampling_completed`、`analysis.profile_completed`、`analysis.plan_drafted`、`analysis.dry_run_completed`、`analysis.plan_repaired`、`analysis.ready`、`analysis.failed`。

## 3. 计划（Plans）

### 3.1 获取计划

`GET /v1/plans/{plan_id}?version=latest`

返回元数据 + 完整 `CrawlPlan`（schema 见 contracts/）+ `dry_run` 摘要：

```json
{
  "plan_id": "pl_01J...",
  "analysis_id": "an_01J...",
  "version": 2,
  "status": "validated",
  "source": "dry_run_fix",
  "supersedes": 1,
  "created_by": "system",
  "plan": {
    "plan_schema_version": "1.0",
    "scope": {
      "seeds": ["https://docs.example.com/"],
      "allowed_hosts": ["docs.example.com"],
      "include_patterns": [{"pattern": "^/docs/", "reason": "文档正文"}],
      "exclude_patterns": [
        {"pattern": "^/blog/", "reason": "用户意图为产品文档与定价"},
        {"pattern": "[?&](sort|filter)=", "reason": "参数化列表导致组合爆炸"}
      ],
      "url_templates": [
        {"template": "/docs/{slug}", "archetype_id": "doc_page", "estimated_count": 980, "sample_urls": ["https://docs.example.com/docs/getting-started"], "confidence": 0.9}
      ],
      "max_depth": 4, "max_pages": 500, "max_bytes": 268435456,
      "content_types": ["text/html"], "languages": ["zh-CN", "en"],
      "respect_robots": true, "include_attachments": false
    },
    "strategy": {
      "default_fetch": {"mode": "http", "browser_fallback": true},
      "per_host": {"concurrency": 1, "delay_ms": 1000, "max_rps": 1.0},
      "timeouts": {"connect_ms": 5000, "read_ms": 20000, "total_ms": 60000},
      "retries": {"max_attempts": 3, "backoff_base_ms": 500, "max_backoff_ms": 30000, "retry_statuses": [408, 429, 500, 502, 503, 504], "respect_retry_after": true},
      "pagination": {"enabled": false, "patterns": []},
      "extraction": {"default_engine": "trafilatura", "llm_fallback": {"enabled": false, "max_page_ratio": 0.05, "max_cost_ratio": 0.1}},
      "dedup": {"near_dup_threshold": 0.92, "simhash_bits": 64},
      "change_detection": {"etag": true, "last_modified": true, "content_hash": true, "sitemap_lastmod": true}
    },
    "page_archetypes": [
      {"id": "doc_page", "name": "文档正文页", "match": {"url_patterns": ["/docs/**"], "content_types": ["text/html"]}, "sample_urls": ["https://docs.example.com/docs/getting-started"], "fetch": {"mode": "http", "browser_fallback": true}, "extract": {"engine": "trafilatura", "selectors": {"content": "main article", "title": "h1"}, "remove_selectors": [".theme-doc-toc-desktop"]}, "expected_yield": {"min_chars": 300, "quality_floor": 0.6}, "priority_weight": 0.9, "confidence": 0.85}
    ],
    "knowledge": {"knowledge_base_id": "kb_01J...", "kb_connection_id": null, "document_grouping": "page", "chunking": {"strategy": "structure", "max_tokens": 500, "overlap_tokens": 0, "parent_child": true, "keep_tables_whole": true, "keep_code_whole": true}, "contextualization": {"enabled": true, "mode": "llm", "max_prefix_tokens": 100}, "enrichment": {"summary": false, "keywords": true, "qa": false, "entities": false}, "metadata_map": {}},
    "budget": {"max_pages": 500, "max_bytes": 268435456, "max_duration_sec": 3600, "max_llm_cost_micros": 200000, "max_llm_calls": 60},
    "stopping": {"rules": [{"metric": "empty_content_rate", "op": "gt", "threshold": 0.25, "min_samples": 10, "action": "pause_replan"}], "saturation": {"metric": "novelty", "window_pages": 30, "threshold": 0.15, "min_pages": 50}},
    "recrawl": {"enabled": true, "default_interval_hours": 168, "min_interval_hours": 24, "max_interval_hours": 720, "change_signals": ["etag", "last_modified", "content_hash", "sitemap_lastmod"], "max_pages_per_round_ratio": 0.3},
    "rationale": "Docusaurus 静态文档站，正文位于 main article；排除博客与排序参数页；按 host 1 rps 抓取约 420 页需 8–12 分钟。",
    "confidence": 0.86,
    "evidence": [{"claim": "正文位于 main article", "url": "https://docs.example.com/docs/getting-started", "observed": "trafilatura yield 4,120 chars; main article 命中", "method": "sample_extract"}],
    "risks": [{"code": "infinite_pagination", "severity": "low", "description": "文档侧栏无分页，风险低"}],
    "unknowns": [{"question": "版本化文档路径（/docs/v1/、/docs/v2/）是否都需要？", "suggested_probe": "检查 sitemap 中的版本前缀"}]
  },
  "dry_run": {
    "status": "passed",
    "checks": [{"check_id": "schema", "status": "passed"}, {"check_id": "selector_content", "status": "passed", "detail": "3/3 samples matched"}],
    "estimated_pages": 420,
    "estimated_duration_sec": 720,
    "estimated_llm_cost_micros": 35000,
    "sample_yield": [{"url": "https://docs.example.com/docs/getting-started", "markdown_chars": 4120, "quality": 0.82}]
  },
  "editable_fields": ["scope.max_pages", "scope.exclude_patterns", "scope.allowed_hosts", "strategy.per_host.delay_ms", "page_archetypes[*].fetch.mode", "knowledge.knowledge_base_id", "knowledge.kb_connection_id", "knowledge.chunking", "budget.max_llm_cost_micros", "recrawl.enabled"]
}
```

### 3.2 编辑计划（仅 `draft`/`validated` 未批准版本）

`PATCH /v1/plans/{plan_id}`

```json
{
  "base_version": 2,
  "edits": [
    {"op": "add_exclude_pattern", "path": "scope.exclude_patterns", "value": {"pattern": "^/docs/v1/", "reason": "只保留最新版本文档"}},
    {"op": "set", "path": "scope.max_pages", "value": 300}
  ],
  "note": "只抓最新版本"
}
```

- 仅允许 `editable_fields`；服务端校验（正则安全、选择器样本命中、范围/预算约束）；成功后生成新版本（`source=human_edit`），原版本保留；返回新 `version` 与校验摘要。需要重新干跑的可返回 `requires_dry_run: true`。

### 3.3 干跑校验

`POST /v1/plans/{plan_id}/dry-run` → `202` → 事件 `plan.dry_run_completed`；结果写入 `dry_run`。用于人工编辑后的重校验。

### 3.4 批准 / 拒绝

`POST /v1/plans/{plan_id}/approve`

```json
{"base_version": 3, "note": "确认抓取最新版本文档", "auto_approval_policy": null}
```

- 要求 `status=validated` 且干跑通过（未干跑返回 `plan_not_validated`）；成功后 `approved`；随后创建任务时可被 `frozen`。
- `POST /v1/plans/{plan_id}/reject` `{reason}` → `rejected`。

## 4. 采集任务（Crawl Tasks）

### 4.1 创建任务

`POST /v1/crawl-tasks`

```json
{
  "plan_id": "pl_01J...",
  "plan_version": 3,
  "options": {"require_approval": false, "auto_apply_replans": false}
}
```

- 校验计划已批准/可自动批准；预算与租户限额；`Idempotency-Key` 或 `(plan_id, plan_version)` 唯一约束防重。
- 响应 `201`：`{task_id, status: "queued", plan_id, plan_version, links:{self, events, pages}}`。

### 4.2 查询任务

`GET /v1/crawl-tasks/{task_id}`

```json
{
  "task_id": "ct_01J...",
  "status": "running",
  "stop_reason": null,
  "plan": {"plan_id": "pl_01J...", "version": 3},
  "budget": {"max_pages": 300, "pages_done": 128, "max_bytes": 268435456, "bytes_fetched": 82114560, "max_duration_sec": 3600, "elapsed_sec": 410, "max_llm_cost_micros": 200000, "llm_cost_micros": 18300},
  "stats": {"pages_done": 128, "pages_failed": 2, "pages_skipped": 9, "near_duplicates": 4, "chunks_created": 412, "knowledge_docs": 124},
  "queue": {"pending": 27, "leased": 1, "retry_wait": 2, "skipped": 9, "failed_permanent": 2},
  "alerts": [{"code": "empty_content_high", "archetype_id": "doc_page", "severity": "medium", "value": 0.27, "samples": 22, "action": "replan_proposed"}],
  "sync": {"state": "syncing", "documents_indexed": 96, "documents_pending": 28, "documents_failed": 0},
  "created_at": "2026-12-31T05:10:00Z",
  "started_at": "2026-12-31T05:10:05Z",
  "finished_at": null
}
```

### 4.3 任务操作

`POST /v1/crawl-tasks/{task_id}/actions`

```json
{"action": "pause", "reason": "等待确认重规划"}
```

`action ∈ pause | resume | cancel | apply_plan_patch | reject_plan_patch`；`apply_plan_patch` 需 `{patch_id}`（见 4.6）；返回 `{applied: true, status: "..."}`。非法迁移返回 `409 conflict`（`task_terminal` 等）。

### 4.4 任务事件流（SSE）

`GET /v1/crawl-tasks/{task_id}/events?since=<seq>`，`Accept: text/event-stream`，支持 `Last-Event-ID`。

主要事件类型：

| type | data 摘要 |
|---|---|
| `task.created` / `task.started` / `task.paused` / `task.resumed` / `task.completed` / `task.failed` / `task.cancelled` | `{status, stop_reason?}` |
| `task.progress` | `{stats, queue, budget_used}`（节流，如每 2s 或每 10 页） |
| `task.frontier_updated` | `{discovered, skipped_by_scope, pruned_by_dedup}` |
| `task.page_fetched` | `{page_id, url, archetype_id, http_status, fetch_mode, bytes, duration_ms}` |
| `task.page_accepted` | `{page_id, url, title, markdown_chars, quality, knowledge_document_id}` |
| `task.page_skipped` | `{url, reason}` |
| `task.page_failed` | `{url, error_code, attempt_no}` |
| `task.alert_raised` | `{code, severity, archetype_id, metrics}` |
| `task.plan_patch_proposed` / `task.plan_patch_applied` / `task.plan_patch_rejected` | `{patch_id, trigger, operations, new_plan_version?}` |
| `task.replan_limit_reached` | `{limit}` |
| `kb.sync.batch_completed` / `kb.sync.completed` / `kb.sync.failed` / `kb.doc.deleted` | `{connection_id, counts, errors?}` |

SSE 帧示例：

```text
id: 42
event: task.page_accepted
data: {"event_id":"ev_01J...","seq":42,"type":"task.page_accepted","subject":{"kind":"crawl_task","id":"ct_01J..."},"occurred_at":"2026-12-31T06:01:02Z","data":{"page_id":"pg_01J...","url":"https://docs.example.com/docs/webhooks","title":"配置 Webhook","markdown_chars":4120,"quality":0.82}}
```

### 4.5 重规划（PlanPatch）

`GET /v1/crawl-tasks/{task_id}/patches`

```json
{
  "items": [
    {
      "patch_id": "pp_01J...",
      "status": "proposed",
      "based_on_plan_version": 3,
      "trigger": "empty_content_high",
      "patch": { "patch_schema_version": "1.0", "operations": [{"op": "set_archetype_fetch_mode", "archetype_id": "doc_page", "mode": "headless_browser"}], "evidence": [{"metric": "empty_content_rate", "archetype_id": "doc_page", "value": 0.27, "samples": 22}], "rationale": "…", "estimated_impact": {"pages_affected_ratio": 0.3, "extra_cost_micros": 0} },
      "created_at": "2026-12-31T06:05:00Z"
    }
  ]
}
```

审批/拒绝通过 `actions`（`apply_plan_patch` / `reject_plan_patch`）；自动应用策略开启时仍会上报事件与审计。

### 4.6 页面与快照

- `GET /v1/crawl-tasks/{task_id}/pages?state=active&archetype_id=doc_page&limit=50&cursor=…` → 列表项含 `page_id, url, title, http_status, archetype_id, state, content_hash, markdown_chars, quality, knowledge_document_id, sync_state`。
- `GET /v1/pages/{page_id}` → 详情（含 `snapshot_id`, `etag`, `last_modified`, `first_seen_at`, `last_seen_at`, `quality`, `links_to/from` 摘要、`near_dup_of`）。
- `GET /v1/pages/{page_id}/snapshot?format=markdown|raw|text` → 内容（`text/markdown` 或 `text/html`；鉴权 + 审计；不在事件/日志中出现正文）。
- `GET /v1/pages/{page_id}/chunks` → Chunk 列表（`heading_path`, `text`, `contextual_prefix`, `kind`, `chunk_key`）。
- `GET /v1/pages/{page_id}/diff?from_snapshot=…&to_snapshot=…`（P1）→ 章节/Chunk 级 diff。

### 4.7 导出与重爬（P1）

- `POST /v1/crawl-tasks/{task_id}/export` `{format: "manifest_zip"|"jsonl"}` → `202` → 完成事件含下载链接（短期签名 URL）。
- `POST /v1/crawl-tasks/{task_id}/refresh` `{mode: "changed_only"|"full", max_pages?}` → 创建新一轮重爬（新任务关联 `refresh_of`）。

## 5. 知识库、入库与检索（`knowledge-service`，仿 RAGFlow 精简实现）

默认路径为内置精简知识库；外部 KB 适配器为可选。Gateway 将 `/v1/knowledge-bases/**`、`/v1/documents/**`、`/v1/ingestion/**`、`/v1/kb-ask-jobs/**` 与 `/mcp/knowledge` 路由到 `knowledge-service`；控制面事件（Outbox → Redis Streams）驱动自动入库（默认无需手动调用入库 API）。

### 5.1 知识库与切片模板

- `GET /v1/knowledge-bases?limit=&cursor=` → `items[{knowledge_base_id, name, description, chunk_template_id, embedding_model, rerank_model?, status, document_count}]`
- `POST /v1/knowledge-bases`

```json
{
  "name": "产品文档",
  "description": "docs.example.com 产品文档",
  "chunk_template_id": "ctpl_docs_v1",
  "embedding_model": "bge-m3",
  "rerank_model": "bge-reranker-v2-m3"
}
```

响应 `201`：`{knowledge_base_id, status, chunk_template_id, embedding_model}`。需要 `kb:admin`。
- `GET /v1/knowledge-bases/{kb_id}`、`PATCH /v1/knowledge-bases/{kb_id}`（名称/描述/rerank 模型）、`DELETE /v1/knowledge-bases/{kb_id}?confirm=true`（破坏性：级联删除文档/切片/向量；需审计与确认）。
- `GET /v1/chunk-templates`、`GET /v1/chunk-templates/{template_id}` → 模板配置（`config.strategy/max_tokens/overlap_tokens/parent_child/keep_tables_whole/keep_code_whole/contextualization/enrichment`）与版本。

### 5.2 入库（Ingestion）状态、文档与切片

- `GET /v1/knowledge-bases/{kb_id}/documents?state=&source_url_prefix=&limit=&cursor=` → `items[{document_id, title, source_url, revision, status, chunk_count, content_hash, updated_at}]`
- `GET /v1/documents/{document_id}?include_chunks=true&max_chunks=50` → KnowledgeDocument + `chunks[{chunk_key, heading_path[], contextual_prefix?, kind, token_count, parent_chunk_id?, text?}]`（`text` 省略或截断时需 `include_text=true`；内容标记 `tainted`）
- `GET /v1/ingestion/jobs?task_id=&document_ids=&doc_keys=&knowledge_base_id=` → `{summary{indexed,pending,failed,deleting}, items[{job_id, document_id, doc_key, revision, state, error_code?, attempt_count}]}`
- `POST /v1/ingestion/retry` `{job_ids?: [], document_ids?: []}` → 重试 `retry_wait`/可重试 `failed` 的入库（幂等；终态错误不自动重试）。
- `POST /v1/crawl-tasks/{task_id}/publish` `{knowledge_base_id, note?}` → 对计划未指定知识库或需改目标时触发/补登记入库；`202` → 事件 `kb.ingestion.started`。
- `DELETE /v1/documents/{document_id}` `{reason}` → `202` `{document_id, state:"deleting"}`（`kb:admin`；墓碑/移除索引；从检索排除；审计）。
- `POST /v1/documents/{document_id}/reparse` `{chunk_template_id?, force?}`（P1）→ 重解析/重建索引（新 revision/新 `chunking_version`）。
- `PATCH /v1/documents/{document_id}/chunks/{chunk_key}` `{text?, enabled?, note}`（P1 人工干预切片；生成新 revision 并重建；审计）。

### 5.3 检索与问答

- `POST /v1/knowledge-bases/{kb_id}/retrieve`

```json
{
  "query": "Webhook 签名校验失败如何处理",
  "top_k": 8,
  "mode": "hybrid",
  "rerank": true,
  "filters": {"source_url_prefix": "https://docs.example.com/docs/", "tags": ["integration"]}
}
```

响应：

```json
{
  "hits": [
    {
      "chunk_key": "sha256:ab12...",
      "document_id": "kd_01J...",
      "score": 0.87,
      "text": "…切片文本（tainted）…",
      "contextual_prefix": "本段位于《配置 Webhook》的‘验证签名’章节…",
      "citation": {
        "source_url": "https://docs.example.com/docs/webhooks",
        "canonical_url": "https://docs.example.com/docs/webhooks",
        "title": "配置 Webhook",
        "heading_path": ["文档", "集成", "Webhook", "验证签名"],
        "snapshot_id": "snap_01J...",
        "document_id": "kd_01J...",
        "chunk_key": "sha256:ab12..."
      }
    }
  ]
}
```

- `POST /v1/knowledge-bases/{kb_id}/ask`

```json
{"question": "Webhook 签名校验失败如何处理？", "thinking": "low", "top_k": 8, "filters": {}}
```

  响应（`low` 同步）：`{status:"completed", answer:"…", citations:[{chunk_key, document_id, source_url, title, heading_path, snapshot_id}], job_id:null}`；
  若 `thinking=medium|high` 或超出同步等待预算：`202` `{status:"queued", job_id:"qa_01J..."}`。
- `GET /v1/kb-ask-jobs/{job_id}` → `{job_id, status(queued|running|completed|failed), answer?, citations[], error?, llm_cost_micros}`。
- `POST /v1/knowledge-bases/{kb_id}/search/validate`（P1，检索质量评测）`{questions[] | auto:true, top_k}` → Recall@k/MRR 摘要。
- 错误码：`not_found`、`forbidden`、`rate_limited`、`kb_unsupported_capability`（未启用 rerank/思考级别）、`invalid_request`。

### 5.4 可选外部 KB 适配器（P2）

仅当计划显式指定外部目标或离线交付时使用；默认内置知识库不依赖本组接口。

- `POST /v1/kb-connections` `{name, kind(ragflow|weknora|dify|generic_webhook|manifest), base_url, credentials{api_key}, config{...}}` → 只返回 `connection_id/name/kind/base_url/capabilities/status`；`credentials` 转存 secret 存储，永不回显。`GET/PATCH/DELETE /v1/kb-connections/{id}`、`POST /v1/kb-connections/{id}/test`。
- `POST /v1/crawl-tasks/{task_id}/publish` `{kb_connection_id, note?}`；`GET /v1/crawl-tasks/{task_id}/sync?connection_id=`；`POST /v1/crawl-tasks/{task_id}/sync/retry`。
- `POST /v1/knowledge-bases/{kb_id}/export` `{format:"manifest_zip"|"jsonl"}` → 导出包（documents/chunks/manifest）。

## 6. MCP 工具与 Skill

- **权威定义**：工具位于 `specs/mcp/tools.json`；服务/Skill 清单位于 `specs/ai-surface.json`；Skill 位于 `specs/skills/*/SKILL.md`；规范与变更联动见 [docs/08](08-ai-surface-and-contracts.md) 与 [specs/README.md](../specs/README.md)；门禁 `python scripts/check-ai-surface.py`。
- **端点**：Gateway 聚合 `/mcp/control`（`crawler-control`，control-api）、`/mcp/knowledge`（`crawler-knowledge`，knowledge-service）、`/mcp/docs`（`crawler-docs`，doc-parse）；统一鉴权、租户、工具级 `required_scopes` 与限流。
- **与 REST 同源**：每个工具调用相同的用例层（权限、预算、审计一致），下表为映射摘要：

| 服务 | 代表工具 | 等价 REST |
|---|---|---|
| control-api | `analyze_site`、`get_analysis`、`get_plan`、`edit_plan`、`dry_run_plan`、`approve_plan` | §2、§3 |
| control-api | `crawl_site`、`get_crawl_status`、`get_task_events`、`list_pages`、`get_page`、`crawl_action`、`list_plan_patches`、`apply_plan_patch`、`refresh_task`、`get_page_diff` | §4 |
| knowledge-service | `list_knowledge_bases`、`create_knowledge_base`、`list_chunk_templates`、`get_ingestion_status`、`list_kb_documents`、`get_kb_document`、`delete_kb_document`、`kb_retrieve`、`kb_ask`、`get_kb_ask_result` | §5 |
| doc-parse | `parse_document`、`get_parse_status` | 内部/MCP |

- 异步工具返回 `analysis_id`/`task_id`/`job_id`，用对应 `get_*` 工具轮询；`approve_plan`/`apply_plan_patch`/`delete_kb_document`/`create_knowledge_base` 需要显式 scope + `confirm: true`（人工确认）；工具输出不返回网页正文全文、凭据或内部提示词。
- MCP 工具/Skill 的版本与变更：改字段/错误码/权限/流程时同 PR 更新 `specs/`（[docs/08 §5](08-ai-surface-and-contracts.md)）。

## 7. Webhook（P1）

- `POST /v1/webhook-subscriptions` `{url, events[], secret_ref, active}`；必须 HTTPS + URL Guard（拒绝内网，除非管理员显式白名单）。
- 投递带 `X-Crawler-Timestamp`、`X-Crawler-Signature`（HMAC-SHA256 over timestamp + body）、`X-Crawler-Event-Id`；至少一次；接收方按 `event_id` 幂等；失败按退避重试并进 DLQ。

事件清单（订阅用）：`analysis.ready`、`analysis.failed`、`task.completed`、`task.failed`、`task.alert_raised`、`task.plan_patch_applied`、`kb.ingestion.completed`、`kb.ingestion.failed`、`kb.doc.deleted`；可选外部适配器事件 `kb.sync.completed`、`kb.sync.failed`。

## 8. 健康与运维

- `GET /healthz`、`GET /readyz`（检查 PG/Redis/对象存储）、`GET /metrics`（Prometheus，仅内网）。
- 管理/运维接口（DLQ 查看/重放、跨租户查询）单独路径 `/admin/v1/…`、独立鉴权与强制审计。

## 9. 限额与配置默认值（参考）

| 项 | 默认 | 说明 |
|---|---|---|
| 分析抽样页数 | 12 | 含渲染嗅探最多 4 页浏览器采样（`headless_browser`；`fingerprint_browser_mcp` 仅显式配置） |
| 分析 LLM 成本上限 | $0.10 | 租户可设上限 |
| 计划修复轮数 | 2 | 超过则返回 `plan_validation_failed` + 失败证据 |
| 单任务 replan 次数 | 3 | 自动/手动合计；可由租户调低 |
| 单 host 并发/延迟 | 1 / 1000ms | 计划可收紧；放宽受系统上限约束 |
| 响应体上限 | 10 MiB（解压后 20 MiB） | 附件另计 |
| 单任务默认页数上限 | 10,000（租户限制） | 计划 `budget.max_pages` 不得超用户上限 |
| 事件保留 | 7 天 | SSE 重放窗口 |
| 快照保留 | 90 天（可配） | 引用/审计需要可延长 |
| 检索 `top_k` | 默认 10，最大 50 | 单查询上限；Rerank 候选 ≤ 100 |
| `kb_ask` 思考预算 | `low`：单轮同步；`medium`：≤3 轮检索；`high`：异步、轮次/成本硬上限 | `high` 默认关闭，需知识库配置显式开启 |
| 入库并发（每知识库） | 2 个文档 / 批量 Embedding ≤ 64 条或 token 上限 | 防 Embedding 服务打满 |
