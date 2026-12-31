# 07 — 服务拆分分析（DevOps 评审决策）

> 依据：[PRD](../PRD.md)、[架构](01-architecture.md)、[AI 规划](03-ai-crawl-planning.md)、[知识流水线](04-knowledge-pipeline.md)、[接口合同](05-api-contract.md)、[安全合规](06-security-and-compliance.md)  
> 评审输入（2026-12-31）：知识库按 RAGFlow 思路**仿照自研精简实现**（不直接使用 RAGFlow）；爬取采用**命令行 / 无头浏览器 / 无头指纹浏览器 MCP**；各服务提供 **MCP / Skill** 供 AI 执行，并以规范文件保证业务变化与 AI 契约同步。

## 1. 结论

**应该拆分，但不是拆成微服务。** 采用“**控制面模块化单体 + 领域/执行服务独立部署**”：

| 部署单元 | 形态 | 是否拆分 | 核心职责 | 拆分理由（来自文档） |
|---|---|---|---|---|
| `control-api` | Go 模块化单体 | 内部**不拆进程** | Gateway（REST/SSE/MCP 聚合）、站点分析、CrawlPlan、任务/Frontier/租约/预算、事件/审计 | 任务状态机、计划、Frontier、预算、事件在同一事务边界内；拆开会产生大量跨服务事务与一致性成本 |
| `crawl-runtime` | Python Worker 池 + 浏览器池 | **拆分** | 抓取执行：HTTP、CLI、无头浏览器、无头指纹浏览器 MCP、Provider API；正文抽取；快照上传 | 资源模型（浏览器内存/C PU）、出口网络策略、故障爆炸半径、独立扩缩容与发布节奏 |
| `doc-parse` | Python 服务 | **拆分**（首次启用 PDF/Office 时；此前可作 crawl-runtime 内独立 worker 进程） | PDF/Office 版面分析、OCR、表格识别、文档转 Markdown（DeepDoc 类能力） | CPU/GPU 密集、解析大文件易 OOM、依赖重（Docling/MinerU/OCR）、与抓取完全不同的扩缩容曲线 |
| `knowledge-service` | Go 服务（内置精简知识库，仿 RAGFlow） | **拆分** | 知识库/数据集、切片模板、入库流水线、Embedding、混合检索 + 融合重排、引用问答/Agentic Retrieval、可选外部 KB 适配器 | 读多写少的在线检索压力、独立数据所有权（`knowledge` schema）、可独立发布与扩容；与“采集”生命周期解耦 |
| `web` | Vue 3 静态前端 | 独立构建产物 | 控制台 | 前端独立发布，不属于后端服务 |
| MCP 聚合层 | `control-api` 内的 Gateway 模块 | **暂不单独拆分** | 统一 `/mcp/*` 入口、鉴权、scope、限流，路由到各服务的 MCP 端点 | MVP 阶段无独立扩缩容需求；外部 Agent 流量显著增长或需要独立安全边界时再拆 |

**一句话**：`control-api` 保持一个进程内的清晰模块边界；`crawl-runtime`、`doc-parse`、`knowledge-service` 按“资源模型 / 数据所有权 / 安全边界 / 发布节奏”拆成独立部署单元。

## 2. 拆分后的服务视图

```mermaid
flowchart LR
    subgraph Edge[接入]
        WEB[web 控制台]
        AG[外部 Agent / MCP Client]
    end

    subgraph CP[control-api（Go 模块化单体）]
        GW[Gateway<br/>REST / SSE / MCP 聚合]
        AN[analysis<br/>侦察 / 计划 / 干跑]
        CR[crawl<br/>任务 / Frontier / 预算]
        EV[events / audit]
    end

    subgraph KR[knowledge-service（Go，内置精简知识库）]
        KI[Ingest: 入库 / 切片模板 / 上下文增强 / Embedding]
        KQ[检索：向量 + 全文/BM25 + 融合重排 + 引用]
        KA[问答 / Agentic Retrieval]
        KA_ext[可选外部 KB 适配器]
    end

    subgraph RT[crawl-runtime（Python）]
        HTTP[http]
        CLI[CLI 工具<br/>Crawl4AI CLI / trafilatura 等]
        HB[无头浏览器<br/>Playwright / CDP]
        FBM[无头指纹浏览器 MCP Client]
        EXT[Provider API<br/>Firecrawl / Crawl4AI Cloud]
        EX[正文抽取 / Markdown]
    end

    subgraph DP[doc-parse（Python）]
        PD[版面分析 / OCR / 表格<br/>DeepDoc 类能力]
    end

    subgraph Infra
        PGc[(PostgreSQL: control schema)]
        PGk[(PostgreSQL: knowledge schema<br/>pgvector + 全文索引)]
        RS[(Redis Streams)]
        OBJ[(对象存储<br/>快照 / 附件 / 导出)]
    end

    WEB --> GW
    AG --> GW
    GW --> AN --> CR --> EV
    CR --> PGc
    CR <--> RS
    RS <--> RT
    RT --> OBJ
    RT --> PGc
    RT -. MCP（受控工具） .-> FBM
    FBM -. 外部网络 .-> WebExt[目标站点]
    HTTP & CLI & HB & EXT -. 外部网络 .-> WebExt
    EV -->|领域事件 outbox| RS
    RS --> KI --> PGk
    KI --> OBJ
    KQ --> PGk
    KA --> KQ
    KG2[LLM Gateway] --- AN & KA
    DP -. MCP/HTTP .-> KI
    KI -. 附件 .-> DP
    GW -->|/mcp/knowledge| KR
    GW -->|/mcp/docs| DP
```

## 3. 数据所有权（不共享表）

| 服务 | 拥有的数据 | 只读/消费 | 说明 |
|---|---|---|---|
| `control-api` | `analyses`、`site_profiles`、`crawl_plans`、`dry_runs`、`crawl_tasks`、`frontier_entries`、`fetch_attempts`、`pages`、`page_snapshots`（元数据）、`crawl_metrics`、`task_budgets`、`dead_letters`、`task_events`、`outbox_events`、`audit_log`、`llm_invocations`（控制面调用） | 通过 API/事件读取知识入库状态 | 控制面事实源 |
| `crawl-runtime` | 无业务表；对象存储中内容寻址快照的写入方之一；本地临时浏览器 Profile/缓存 | 任务载荷、计划策略、对象存储 | 无状态执行；结果回报控制面 |
| `doc-parse` | 无业务表；解析结果对象（按 `content_hash` 缓存） | 对象存储中的附件 | 可丢弃重建 |
| `knowledge-service` | `knowledge_bases`、`chunk_templates`、`knowledge_documents`、`chunks`、`embeddings`、`ingestion_jobs`、`retrieval_logs`、`external_kb_connections`、`external_kb_sync_records` | 通过事件/API 获取采集产出的 Markdown 与元数据引用 | 知识域事实源；`docs/02-domain-model.md` 中原知识实体归属此服务 |
| `web` | 无 | REST/SSE/MCP | — |

- 服务间**不共享数据库表**；MVP 可共用同一个 PostgreSQL 实例但使用独立 schema 与独立数据库角色（`control_app`、`knowledge_app`），各自只能写自己的 schema。
- 对象存储键约定：`tenant/{tenant_id}/snapshots/…`（control 写入，knowledge 读取引用）、`tenant/{tenant_id}/exports/…`。
- 跨服务引用只存 ID 与不可变哈希（`page_id`、`snapshot_id`、`content_hash`、`doc_key`、`event_id`），不存对方的可变字段副本。

## 4. 通信与一致性

| 路径 | 方式 | 语义 |
|---|---|---|
| `control-api` → `crawl-runtime` | Redis Streams 任务 + PostgreSQL 租约（既有设计） | 至少一次投递；Worker 幂等；租约过期回收 |
| `crawl-runtime` → `control-api` | 结果回报（流/HTTP），带 `attempt_id` | 条件更新 `leased → 终态`，重复提交无副作用 |
| `control-api` → `knowledge-service` | 领域事件（Outbox → Redis Streams）：`page.accepted`、`page.updated`、`page.deleted`、`task.completed` | 至少一次；`knowledge-service` 按 `event_id` 幂等；`doc_key`/`revision` 幂等 |
| `knowledge-service` → `control-api` | 状态事件（`kb.document.indexed`、`kb.ingestion.failed`） | 控制台/SSE 汇总展示 |
| `knowledge-service` → `doc-parse` | MCP 工具（`parse_document`）或内部 HTTP；大文件走对象存储引用 | 幂等键 `content_hash` |
| API 同步调用 | Gateway 按路径路由（`/v1/...` 控制面，`/v1/knowledge-bases/...` 知识服务，`/mcp/*` 各服务 MCP） | 命令/查询；统一鉴权、scope、租户上下文 |
| 服务间鉴权 | 内网 mTLS 或短期服务令牌；携带 `tenant_id`/`request_id`/`trace_id` | 服务端重新校验租户；不信任调用方透传的权限 |

一致性策略：**不引入分布式事务**。控制面与知识域通过 Outbox 事件最终一致；每个消费者幂等；提供**对账（reconciliation）**任务：比较 `pages`/`page_snapshots` 与 `knowledge_documents` 的 `doc_key`/`revision`，修复漏消费或重复。

## 5. 资源与安全边界

| 服务 | 扩缩容对象 | 网络出口 | 资源特点 | 密钥 |
|---|---|---|---|---|
| `control-api` | 实例数（API 并发） | 仅到内网服务 / LLM Gateway；不直接访问目标站点 | CPU/内存适中；长耗时任务异步 | DB、Redis、JWT/API Key、LLM key（经 llm 模块） |
| `crawl-runtime` | Worker 数、浏览器池大小 | **唯一允许访问公网站点的执行单元**（仅 80/443 白名单路径，阻断内网/元数据） | 浏览器内存大、波动大；按 host 限速 | 代理/Provider 凭据（`secret_ref`） |
| `doc-parse` | Worker 数（CPU/GPU 节点池） | 无公网出口（只读对象存储） | CPU/GPU 密集、大文件 OOM 风险 | 无外部凭据 |
| `knowledge-service` | 实例数（检索 QPS/入库吞吐） | 到 LLM Gateway/Embedding/Rerank、可选外部 KB | 检索读多写少；入库异步 | Embedding/Rerank key、外部 KB 凭据（`secret_ref`） |
| `web` | 静态资源 CDN/边缘 | 无 | — | 无 |

- **只有 `crawl-runtime` 能访问目标站点**，且其网络策略阻断内网、链路本地与云元数据地址；`control-api`/`knowledge-service`/`doc-parse` 不能主动抓取任意 URL（分析阶段的抽样/渲染也由 `crawl-runtime` 执行，控制面只编排）。
- 无头指纹浏览器 MCP 服务作为 `crawl-runtime` 的受控 Provider 运行在独立容器/网络段；工具白名单、URL Guard、超时与结果不可信处理见 [06 安全合规](06-security-and-compliance.md)。

## 6. 备选方案与取舍

| 方案 | 优点 | 缺点 | 结论 |
|---|---|---|---|
| A. 单一模块化二进制 + Worker | 部署最简单、无跨服务一致性成本 | 浏览器/解析资源与 API 混部；知识检索流量影响控制面；安全边界差（API 所在进程也持有抓取出口） | 仅在 P1 早期过渡可行的子集；不作为目标形态 |
| B. 每模块一个微服务（analysis/crawl/plan/frontier/knowledge/gateway…） | 独立扩缩容、独立发布 | 任务/计划/Frontier/预算强事务被拆散，分布式事务与运维复杂度高；团队规模与交付速度不支持 | **拒绝** |
| C. 控制面模块化单体 + 执行/领域服务（本文推荐） | 保留强事务边界；按资源/安全/数据所有权拆 4 个部署单元；可在压测后继续按需拆 | 需要 Outbox/幂等/对账；跨服务调试依赖 trace | **采用** |

### 什么时候进一步拆分（触发条件）

| 再拆分点 | 触发条件 | 拆分方式 |
|---|---|---|
| `analysis` 从 `control-api` 拆出 | LLM 规划突发流量影响抓取调度，或独立团队负责 | 独立部署，经计划 API/事件解耦；`crawl_plans` 数据随 `analysis` 迁移 |
| MCP 聚合层独立 | 外部 Agent 调用占比高、需要独立 WAF/配额/审计边界 | 独立 `mcp-gateway`，只代理工具调用 |
| `knowledge-service` 的检索与入库拆分 | 检索 QPS 与入库吞吐互相挤占 | 拆 `knowledge-ingest` / `knowledge-query`；共享知识存储但独立角色 |
| 向量存储独立 | pgvector 数据量/延迟不达标（经验阈值：千万级切片或 P95 超目标） | 引入 Qdrant/Milvus，通过存储适配器切换 |
| 浏览器池独立 | 浏览器任务成为瓶颈或需要独立网络策略 | 独立 `browser-pool` 服务/节点池（含指纹浏览器 MCP） |

### 何时不拆

- 不要把 Task/Frontier/Budget/Plan/Events 拆成不同服务（强事务、状态机唯一写入者）。
- 不要在 MVP 引入独立消息中间件（Kafka/NATS）：Redis Streams + Outbox 足够；数据量/保留需求明确后再换。
- 不要为“未来可能”提前拆 `doc-parse`（HTML-only MVP 阶段可作为 crawl-runtime 的一个独立 worker 进程）。

## 7. 与里程碑的映射

| 里程碑 | 新增部署单元 | 说明 |
|---|---|---|
| P1 | `control-api`、`crawl-runtime`（侦察/抽样用最小执行单元）、`web` | 分析/计划/干跑；`crawl-runtime` 先只承担抽样抓取与渲染嗅探；MCP 聚合与 `crawler-control` 工具集（分析/计划） |
| P2 | `crawl-runtime` 完整化（Worker 池 + 浏览器池 + MCP Provider） | 任务执行、快照、SSE |
| P3 | `knowledge-service`（内置精简知识库 MVP） | 入库、切片模板、pgvector + 全文混合检索、引用问答；外部适配器可选 |
| P3/P6 | `doc-parse` | 首次支持 PDF/Office 时（P3 可先作为 crawl-runtime 内的独立 worker）拆为独立服务；P6 完整化 |
| P6 | 多实例/节点池/K8s | 按触发条件继续拆分（见 §6） |

## 8. 风险与缓解

| 风险 | 缓解 |
|---|---|
| 跨服务事件丢失/乱序导致知识库与控制面不一致 | Outbox + 幂等消费 + `revision` 单调 + 定期对账任务 + 死信与重放 |
| 双写/重复写入知识库 | `doc_key`/`event_id` 幂等；未知结果先查后写 |
| 分布式调试困难 | 全链路 trace（`analysis_id/task_id/page_id/doc_key/event_id`）；结构化日志 |
| 服务间契约漂移 | 合同测试（消费者驱动）；`specs/ai-surface.json` 与 `scripts/check-ai-surface.py` 门禁；API/事件 Schema 单一来源 |
| 权限与租户传播错误 | 服务间 mTLS/短期令牌；每层重新校验 `tenant_id`；跨租户查询审计 |
| 过度拆分/运维膨胀 | 只拆 4 个核心单元；`web` 与 MCP 聚合不单独成服务；按 §6 触发条件再拆 |
