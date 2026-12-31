---
name: incremental-refresh
description: 站点内容更新后，发起增量重爬（changed_only/full）、查看页面快照差异并确认知识入库状态，避免全量重抓与重复入库。
version: 1.0.0
service: control-api
risk_level: medium
tools: [get_crawl_status, refresh_task, get_page_diff, get_ingestion_status, list_pages]
---

# incremental-refresh — 增量更新与重爬

## 适用场景

- 用户说：“这个站点上周更新了，同步一下”“只抓有变化的页面”“检查哪些页面变了、知识库更新了没有”。
- 计划启用了 `recrawl`（`change_detection` 与重爬间隔）。
- **不适用**：首次采集（`crawl-and-monitor`）；修改采集范围/策略（回到 `site-to-crawl-plan` 并生成新计划版本）。

## 前置条件

- 已有一个已启动/完成的基准任务 `task_id`；token 具备 `crawl:write`、`crawl:read`、`kb:read`。
- 确认用户期望的更新模式：`changed_only`（默认，按 ETag/Last-Modified/内容哈希/sitemap lastmod 等信号）或 `full`（全量，成本更高）。

## 步骤

1. **基线核查**：`get_crawl_status(task_id)` 确认基准任务状态为 `completed`（若为 `running`/`paused` 先说明并询问是否等待或取消）；读取 `plan.recrawl` 配置与上次刷新信息。
2. **创建刷新任务**：调用 `refresh_task(task_id, mode, max_pages?, idempotency_key?)` → 返回新 `task_id`（`refresh_of` 指向基线）。
   - `changed_only`：只调度变更信号提示有变化的页面与受影响的发现入口；未变化页面可能不进入队列。
   - `full`：全量重新抓取；必须向用户确认预算影响（页数/时长/成本）。
3. **跟踪刷新**：用 `get_crawl_status(new_task_id)` 轮询至终态；关注 `stop_reason` 与 `stats`（变化/未变化 304/删除/重定向 数量）。
4. **查看变更**：`list_pages(new_task_id, state="all")` 找出状态变化页面（`removed`、`redirected`、`active` 且内容哈希变化），对关键页面调用 `get_page_diff(page_id, from_snapshot?, to_snapshot?)` 查看章节/Chunk 级变更摘要并向用户汇报。
5. **确认入库**：调用 `get_ingestion_status(task_id=new_task_id, knowledge_base_id?)`，汇报 `indexed/pending/failed` 与失败原因；对 `failed` 项说明是入库错误还是文档解析错误（保留 `error_code`）。
6. **异常处理**：
   - 若出现“变更风暴”告警（单轮变化/删除比例异常高），系统会暂停自动删除/同步；**必须向用户确认站点是否改版**，不要在未确认时放行批量删除。
   - 若站点被封锁（403/429 高），报告并建议降低频率或暂停，不建议绕过。

## 人工确认点

- `refresh_task(mode="full")` 前确认预算与必要性；默认推荐 `changed_only`。
- 页面批量删除（`state=removed`）或知识文档删除相关操作必须由用户确认；删除传播到知识库的 scope/权限要求见 `knowledge-ingest-and-curate`。
- 变更风暴/高比例删除场景必须人工确认后才能继续删除/同步。

## 输出

- 新刷新任务 `task_id` 与模式；
- 变更摘要：新增/更新/删除/重定向页面数量与示例 URL、关键 diff 摘要；
- 入库状态汇总与失败项；
- 建议的后续动作（如手动确认删除、调整重爬间隔——需改计划则回到 `site-to-crawl-plan`）。

## 失败处理

- `task_not_started`：基准任务尚未完成/未启动；先等待或改用 `crawl-and-monitor`。
- `conflict`：已存在进行中的刷新任务或重复幂等键；返回已有任务。
- `not_found`：检查 `task_id`/`page_id`。
- `forbidden`：缺少 `crawl:write` 或 `kb:read`；告知所需权限。
- `rate_limited`：退避重试（最多 3 次）。
- 增量结果与预期不符（如大量 404/变化）：停止自动删除传播，报告用户并检查站点改版/范围配置。

## 示例（概要）

1. 用户：“docs.example.com 上周更新了，同步一下。”
2. `get_crawl_status(ct_base)` → completed；`plan.recrawl.enabled=true`, `default_interval_hours=168`。
3. `refresh_task(ct_base, mode="changed_only")` → `ct_refresh`。
4. 轮询 `get_crawl_status(ct_refresh)` → completed；stats: updated 12, unchanged 398, removed 2, redirected 1。
5. `list_pages(ct_refresh, state="removed")` → 2 页；`get_page_diff` 展示 12 页的变更摘要。
6. `get_ingestion_status(task_id=ct_refresh)` → indexed 12, deleted 2, failed 0。
7. 汇报用户并可建议下一次重爬时间。

## 变更记录

- 2026-12-31 · 1.0.0 · 初始版本（对应 P0 文档基线）。
