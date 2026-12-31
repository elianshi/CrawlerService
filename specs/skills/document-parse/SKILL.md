---
name: document-parse
description: 对对象存储中的 PDF/Office 等附件执行版面分析、OCR、表格识别并转换为 Markdown 与结构元数据（DeepDoc 类能力），并查询解析结果。
version: 1.0.0
service: doc-parse
risk_level: low
tools: [parse_document, get_parse_status]
---

# document-parse — 附件/文档解析（PDF/Office → Markdown）

## 适用场景

- 用户或入库流水线需要把 PDF、DOCX、PPTX、XLSX 等附件转成可检索的 Markdown/结构化内容（扫描件、复杂版面、表格、双栏文档）。
- 采集计划开启 `include_attachments=true` 后，附件由 `crawl-runtime` 抓取并存入对象存储，再由本服务解析。
- **不适用**：抓取网页正文（HTML → Markdown 由 `crawl-runtime` 确定性抽取完成）；从任意 URL 下载文件（必须先经 `crawl-runtime` + URL Guard）。

## 前置条件

- 已有对象存储键 `object_key`（租户命名空间内，如 `tenant/{tenant_id}/attachments/...`）与正确的 `content_type`。
- token 具备 `docs:parse`。

## 步骤

1. **确认输入**：核对 `object_key` 属于当前租户、`content_type` 与实际格式一致（如 `application/pdf`、`application/vnd.openxmlformats-officedocument.wordprocessingml.document`）。**不要接受用户直接给的任意 URL**；若用户只有 URL，请先走采集计划（附件抓取由 crawl-runtime 执行并受 Guard/robots 约束）。
2. **发起解析**：调用 `parse_document(object_key, content_type, document_id?, idempotency_key?)` → `job_id`。同一 `content_hash`/`idempotency_key` 重试返回同一任务或缓存结果。
3. **等待结果**：轮询 `get_parse_status(job_id)`（退避 2s→5s→10s；大文件/OCR 可适当放宽），直到 `completed` 或 `failed`。
4. **解读结果**：完成时读取 `result`：`markdown_key`（对象存储中解析后的 Markdown）、`title`、`pages`、`tables`、`language`、`warnings[]`。向用户汇报页数/表格数/告警（如“第 3 页扫描件 OCR 置信度低”）。
5. **交接入库**：解析结果用于后续切片/入库时，告知调用方使用 `result.markdown_key` 与元数据（由 knowledge-service 的入库流水线消费）并在入库状态中确认。

## 人工确认点

- 本 Skill 工具无破坏性副作用（仅读取对象存储、写入解析缓存/结果对象），不需要审批。
- 若附件涉及隐私/版权敏感内容或用户要求解析来路不明文件，提示遵循 `docs/06-security-and-compliance.md` 的合规要求。

## 输出

- `job_id` 与最终状态；
- 结果摘要：`markdown_key`、页数、表格数、语言、warnings；
- 失败时 `error`（如加密 PDF、损坏文件、超限、格式不支持）。

## 失败处理

- `not_found`：对象不存在或非本租户键；不要猜测其他键。
- `invalid_request`：`content_type` 与文件不匹配/格式不支持；告知支持的格式范围。
- `rate_limited`：退避重试最多 3 次。
- `failed`：读取 `error`；加密/损坏/超大文件属于终态错误，向用户说明并建议转换或拆分后再试；不要循环重试。
- 解析结果质量告警（OCR 低置信度、页面缺失）：原样汇报，不要假设内容正确。

## 示例（概要）

1. 采集任务抓取了 `https://docs.example.com/manual.pdf`，存入对象 `tenant/t_.../attachments/sha256/ab12...`。
2. `parse_document(object_key="tenant/t_.../attachments/sha256/ab12...", content_type="application/pdf", document_id="doc_...")` → `job_...`。
3. `get_parse_status(job_id)` → completed；`result={markdown_key:"tenant/t_.../parsed/sha256/ab12....md", pages:42, tables:7, language:"zh-CN", warnings:["page 12 OCR low confidence"]}`。
4. 汇报并把 `markdown_key` 交给入库流水线；在 `get_ingestion_status` 中确认文档最终 `indexed`。

## 变更记录

- 2026-12-31 · 1.0.0 · 初始版本（对应 P0 文档基线）。
