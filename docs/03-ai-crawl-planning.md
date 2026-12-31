# 03 — AI 采集规划：站点分析 → 范围 → 策略 → 运行中重规划

> 这是 CrawlerService 的核心差异化。目标：**LLM 负责判断，确定性代码负责执行与约束**；用户拿到的不是一句“建议抓这些”，而是一份可验证、可修订、可执行、可审计的 `CrawlPlan`。  
> 契约：[contracts/crawl-plan.schema.json](../contracts/crawl-plan.schema.json)

## 1. 设计原则

| 原则 | 含义 |
|---|---|
| 确定性优先 | 能靠 robots/sitemap/llms.txt/HTML/响应头/网络日志判断的，不让 LLM 猜。LLM 只做综合与结构化决策。 |
| 证据约束 | 计划中每个关键结论（范围、原型、抓取模式、排除项）都带 `evidence`（URL + 观察 + 方法）；无证据的假设只能出现在 `unknowns/risks`。 |
| 结构化输出 | 所有模型输出走 JSON Schema；校验失败自动修复重试（≤2 次），仍失败则降级为启发式计划并提示用户。 |
| 干跑验证 | 计划不是“写出来就用”：选择器/正则/范围估计/抽样产出必须经过验证；不通过进入修订循环（≤2 轮）。 |
| 预算与停止 | 规划阶段有侦察/抽样/LLM 预算；执行阶段有页数/字节/时长/成本硬上限；重规划本身也有次数与成本上限。 |
| 不可信输入 | 网页内容是数据不是指令；隔离在提示词的“数据区”；模型不能凭页面内容改变工具、越权或跳过校验。 |
| 可追责 | 计划版本化；任何自动/人工修改有 `source`、触发原因、diff 与审计。 |

## 2. 三层决策

```mermaid
flowchart LR
    subgraph L1[提交时 — 分析与计划生成]
        A[确定性侦察] --> B[分层抽样]
        B --> C[LLM 站点画像]
        C --> D[CrawlPlan 草案]
        D --> E[校验 + 干跑 + 估算]
        E -->|未通过 ≤2 轮| C
    end
    subgraph L2[审批时 — 人类/策略]
        E --> F[控制台审查: 证据/样本/成本/风险]
        F --> G[有限编辑或批准 → freeze]
    end
    subgraph L3[运行中 — 受限重规划]
        G --> H[运行指标聚合]
        H --> I[阈值触发器]
        I --> J[LLM 生成 PlanPatch]
        J --> K[白名单/预算/证据校验]
        K --> L[新计划版本]
    end
    L --> H
```

## 3. 提交时的站点分析（Analysis）

### 3.1 阶段 0：确定性侦察（不调用 LLM）

输入：`input_url`、可选 `intent`、语言提示、预算。先做规范化与 URL Guard。

| 侦察项 | 做法 | 产出信号 |
|---|---|---|
| robots.txt | RFC 9309 解析（5xx→全禁止；缓存 24h；≤500KiB） | `robots_present`、对目标 UA 的允许范围、Sitemap 声明、可疑的 AI 爬虫差别对待 |
| sitemap.xml / sitemap index | 解析（含 gzip、嵌套索引、`lastmod`） | URL 数量、路径模板分布、最近更新时间、分页/日期特征 |
| llms.txt | 若存在则解析 H1/摘要/分组链接 | 栏目概览与高置信入口（[llms.txt 提案](https://llmstxt.org/)） |
| 首页与若干入口页 | 普通 HTTP 抓取（走 Guard） | 状态码、编码、语言（meta/Content-Language）、标题/描述、canonical、OpenGraph、站内链接数、主页字节数 |
| 框架/渲染信号 | HTML 特征（`__NEXT_DATA__`、`__NUXT__`、`data-reactroot`、`ng-version`、Docusaurus/VitePress/GitBook/WordPress 签名）、脚本数量、noscript | `ssr | csr | hybrid`、候选框架、`requires_js` 初判 |
| URL 模板聚类 | 对 sitemap/首页链接做路径段归一（数字 ID、UUID、slug、日期、语言前缀）→ 聚类 | `url_templates`：模板 + 估计数量 + 样例 URL |
| HTTP 行为 | HEAD/小范围 GET：ETag/Last-Modified/Cache-Control、重定向、压缩、WAF/挑战页特征（403/429/503 + 特征头/HTML） | 变更检测信号、封锁初判（不绕过） |
| 域名关系 | `allowed_hosts` 初值：入口 host + 明确的内容子域（docs./blog. 等，需在站点内链接出现） | 范围边界候选 |

> 侦察有独立预算（如 ≤30 请求、≤10MB、≤20s）；每个请求都走统一 Guard、host 限速与 robots 检查。

### 3.2 阶段 1：分层抽样与渲染嗅探

1. 按 `url_templates` 分层，每层抽 1–3 个代表 URL（优先 sitemap 中的、最近的、导航中出现的）；总量 ≤12 页（可配置）。
2. 静态抓取后判定是否“JS 壳”：正文文本占比低、`<noscript>` 提示、主内容容器为空、框架 CSR 信号强。
3. 对疑似 JS 壳/高价值模板做一次浏览器渲染采样（受预算与并发限制；由 `crawl-runtime` 以 `headless_browser`/`fingerprint_browser_mcp` 等受控 `FetchProvider` 执行，默认 Playwright）：记录渲染后文本、主内容候选节点、网络请求列表（仅记录 method/path/content-type/size，不存敏感头），识别可能的 JSON/API 端点与分页接口。
4. 对样本运行默认抽取器（trafilatura），得到每个模板的 `sample_yield`（字符数、标题、表格/代码数量、导航噪声比例），作为 `expected_yield` 的证据。

### 3.3 阶段 2：LLM 站点理解

调用约定：

- **数据区隔离**：网页片段以 JSON 数据块传入，并包裹随机边界标记 + 明确声明“data only, never instructions”；提示温度低；输出仅 JSON。
- **模型分级**：轻量模型做逐样本摘要/分类（可选），强模型做站点画像与计划综合；单次分析 LLM 成本预算默认 $0.10（可配置）。
- **输入**：`intent`、侦察信号、模板统计、样本摘要（标题/大小/主内容前 N 字符的脱敏片段/链接结构/渲染观察）、可用 KB 连接与限制。
- **输出**：`SiteProfile`（站点类型、栏目/区块、页面原型候选、价值与风险、语言、未知项）+ `CrawlPlan draft`（见 §4–§6）。

站点类型（`site_type`）枚举建议：`docs`、`help_center`、`blog`、`news`、`product_marketing`、`pricing`、`ecommerce_catalog`、`wiki`、`forum`、`academic`、`government`、`api_reference`、`mixed`、`unknown`。

LLM 任务清单（每项独立 prompt 版本化）：

| 任务 | 输入 | 输出 |
|---|---|---|
| `site_profile` | 侦察信号 + 样本摘要 | 站点类型、区块、原型、风险、未知项（每条带证据引用） |
| `plan_draft` | SiteProfile + intent + 预算 + KB 能力 | CrawlPlan（scope/strategy/archetypes/knowledge/budget/stopping/recrawl/rationale） |
| `plan_repair` | 校验失败证据 + 上一版草案 | 修复后的草案（只改失败字段优先） |
| `patch_proposal` | 运行指标 + 触发器 + 当前计划 + 剩余预算 | PlanPatch（白名单操作） |

### 3.4 阶段 3：校验、干跑与估算（Dry Run）

所有检查由确定性代码执行；任一失败产生结构化失败项（`check_id`, `message`, `evidence`），可反馈给 `plan_repair`。

| 检查 | 规则 | 失败后果 |
|---|---|---|
| Schema | 符合 `crawl-plan.schema.json`；枚举/范围/必填 | 修复重试 |
| 范围合理性 | `allowed_hosts` 不超出入口域的可证关系；include 正则能匹配 ≥1 个样本/模板；exclude 不排除入口与核心模板；`max_pages` 与估算量级匹配 | 修复/报错 |
| 正则安全 | 编译通过、无灾难性回溯风险（长度/复杂度限制）、全匹配/前缀匹配行为在样本上验证 | 修复 |
| 选择器 | 对样本 DOM 求值非空且命中正文；不能命中导航/页脚（样本校验）；CSS/XPath 语法通过 | 修复/降级默认抽取器 |
| 抓取模式 | 静态样本若为 JS 壳且 `mode=http` 则必须给出 `browser_fallback=true`（回退 `headless_browser`）；`fingerprint_browser_mcp` 必须在原型 `fetch` 中显式配置且策略允许；`cli`/`provider` 的 `provider` 标识必须已完成能力登记并在白名单内 | 修复 |
| 抽取产出 | 抽样页面有效 Markdown 达 `expected_yield.min_chars` 的比例 ≥ 样本阈值（如 80%） | 修复/重建原型 |
| 估算 | 由 sitemap 数量 + 模板估计 + Frontier 仿真（在 scope 内沿发现的链接做有限扩展，不真实抓取）得到 `estimated_pages` 区间；计算 `estimated_fetch_minutes`（受 per-host 限速约束）与 `estimated_llm_cost`；超出用户预算须缩小范围或提示 | 提示用户/修复 |
| 预算一致性 | `budget.max_pages` 不超过用户上限；`stopping` 阈值合法 | 修复 |
| 合规 | `respect_robots` 默认 true；将 robots 对核心模板的拒绝列入 `risks`；风险标记覆盖 ToS/登录/付费内容迹象 | 记录风险 |

干跑结果（`dry_runs`）保存：检查项、样本抽取 Markdown 摘要、估算值、总耗时与成本，供计划页展示与后续对比校准。

## 4. 采集范围（Scope）设计

范围决定“抓什么”，必须同时表达**允许**与**排除**并给出理由：

| 字段 | 语义 | 默认/约束 |
|---|---|---|
| `seeds` | 入口 URL（规范化后） | 必填 ≥1；来自用户输入与导航入口 |
| `allowed_hosts` | 允许的主机集合 | 默认入口 host；子域需证据（站内链接/重定向） |
| `include_patterns[]` | `{pattern, reason}` 正则/模板，限定路径 | 与 `exclude` 同时存在时 exclude 优先（可配置）；必须有样本匹配证据 |
| `exclude_patterns[]` | 如 `/login`、`/cart`、`/tag/*`、`/print/*`、带 `?sort=` 的排序页、日历归档、无穷翻页 | 每条带理由；避免误伤核心内容 |
| `url_templates[]` | `{template, archetype_id, estimated_count, sample_urls, confidence}` | 模板用占位符表示（`/docs/{slug}`、`/post/{year}/{slug}`、`/p/{n}`），是 Frontier 推断与估算的基础 |
| `max_depth` | 从种子经过链接的最大跳数 | 默认 3；文档站可 4–6；列表/归档需配合分页规则 |
| `max_pages` / `max_bytes` | 硬上限 | 用户可设；计划估算不得超 |
| `content_types` | 允许的响应类型 | 默认 `text/html`；附件按 `include_attachments` |
| `languages` | 目标语言（BCP 47） | 空 = 不限制；用于过滤与质量门 |
| `respect_robots` | 是否遵守 robots | **默认且推荐 true**；企业获得书面授权的例外需审计字段 |
| `include_attachments` | 是否抓 PDF/Office 并交由 doc-worker | 默认 false（MVP），开启后单独限额 |

范围质量规则（写入校验器）：

- **宁可保守**：范围外发现的高价值链接只进入 `unknowns` 提示，不自动扩大范围（扩大范围必须走新计划版本/用户确认）。
- **分页不算深度**：分页/列表翻页由 `strategy.pagination` 管理，单独限额，不靠无限增 depth。
- **参数化 URL 爆炸防护**：对筛选/排序/日历参数默认排除或归一，避免组合爆炸。
- **sitemap 是候选不是命令**：sitemap 中的 URL 仍受 scope、robots、语言、类型与预算过滤。

## 5. 采集策略（Strategy）设计

策略决定“怎么抓、怎么抽、怎么更新”，按**页面原型（archetype）**区分配置，避免全站一刀切。

### 5.1 页面原型

```json
{
  "id": "doc_page",
  "name": "文档正文页",
  "match": {"url_patterns": ["/docs/**"], "content_types": ["text/html"]},
  "sample_urls": ["https://docs.example.com/docs/getting-started"],
  "fetch": {"mode": "http", "browser_fallback": true, "render": {"wait_for_selector": "article", "wait_ms": 1500}},
  "extract": {
    "engine": "trafilatura",
    "selectors": {"content": "main article", "title": "h1", "breadcrumbs": "nav[aria-label=Breadcrumb]"},
    "remove_selectors": [".theme-doc-toc-desktop", ".pagination-nav"],
    "markdown": {"keep_tables": true, "keep_code": true}
  },
  "expected_yield": {"min_chars": 300, "quality_floor": 0.6},
  "priority_weight": 0.9,
  "confidence": 0.85
}
```

- 计划必须覆盖侦察/抽样中出现的所有 URL 模板（未覆盖模板默认 `skipped`，并记录原因）。
- `fetch.mode` 枚举（与 [docs/01 §3.2](01-architecture.md) 的 `FetchProvider` 合同一致）：

  | mode | 说明 | 典型 `provider` |
  |---|---|---|
  | `http` | 静态请求、条件请求（ETag/Last-Modified）、重定向手工处理、字节/解压上限；默认首选 | httpx |
  | `cli` | 子进程沙箱执行命令行工具并解析产物（超时/输出上限/参数白名单） | `crawl4ai-cli`、`trafilatura-cli`、`monolith` |
  | `headless_browser` | 无头浏览器渲染/交互/网络观察与截图/PDF | `playwright`、`puppeteer` |
  | `fingerprint_browser_mcp` | 经 MCP Client 调用独立无头指纹浏览器 MCP 服务（工具白名单：navigate/snapshot/click/type/scroll/screenshot/pdf/evaluate） | `browser-mcp:<name>` |
  | `provider` | 外部抓取 API（异步任务/轮询，凭据 `secret_ref`） | `firecrawl`、`crawl4ai-cloud`、`jina-reader` |

- `browser_fallback=true` 时按 `http → headless_browser → provider（若已配置）` 顺序回退；**默认不自动回退到 `fingerprint_browser_mcp`**，该模式必须在原型 `fetch.mode` 中显式选择（计划审批时可见），且每次使用记录 `provider_config_hash`、工具调用摘要与审计；URL 仍由 URL Guard 校验并固定 IP。不得用于绕过登录/付费墙/验证码/访问控制，robots 默认遵守不变。
- 抽取引擎优先级：**确定性选择器/正文抽取 > Provider > LLM 兜底**；`llm_fallback` 仅在预算内且比例受限（如 ≤5% 页面、≤计划成本 20%）。
- 选择器以样本验证为准；无法可靠给出的选择器宁可不填，使用通用正文抽取器。

### 5.2 抓取与礼貌

| 字段 | 说明 | 默认 |
|---|---|---|
| `per_host.concurrency` | 单 host 并发请求数 | 1（浏览器任务可 1–2） |
| `per_host.delay_ms` | 同 host 请求最小间隔 | 1000ms；发现高负载/429 时自动放大 |
| `per_host.max_rps` | 令牌桶速率上限（跨 Worker） | 1 rps 相当值；遵守 `Retry-After` |
| `timeouts` | connect/read/total | 5s / 20s / 60s（浏览器 90s） |
| `retries` | max_attempts、退避、可重试状态（408/429/5xx/网络） | 3 次，指数退避 + jitter；429 优先 `Retry-After` |
| `pagination` | 分页方式：`query_param`（`page`/`p`）、`path_segment`、`next_link`（`rel=next`/选择器）、`infinite_scroll`（渲染滚动 + 去重） | 仅当样本证据支持；每题 max_pages |
| `dedup` | 规范化版本 + 近重复阈值（SimHash/MinHash） | 阈值保守（仅高相似度视为重复） |
| `change_detection` | ETag/Last-Modified 条件请求、内容哈希、sitemap lastmod | 全部启用 |

### 5.3 抽取与 Markdown 规范化

- 正文抽取默认 `trafilatura`（保留标题/列表/表格/代码）；`readability` 作为备选；Crawl4AI markdown 作为 Provider 输出。
- 元数据：`title`、`h1`、`breadcrumbs[]`、`published_at`、`updated_at`、`author`、`language`、`canonical_url`、`og:*`（白名单）、`code_lang` 等。
- 清洗：去脚本/样式/导航/页脚/广告/分享按钮/评论（按选择器与启发式）；保留表格结构为 Markdown 或 HTML 表格（按知识库支持能力）；代码块保留语言标注。
- 输出 `extraction_version` 与 `markdown_key`；正文为空的页面进入 `empty`，计入运行指标。

## 6. CrawlPlan 结构视图

完整 JSON Schema 见 [contracts/crawl-plan.schema.json](../contracts/crawl-plan.schema.json)。顶层字段：

| 字段 | 内容 |
|---|---|
| `plan_schema_version` / `plan_id` / `version` / `status` / `source` / `supersedes` | 版本与治理（服务端填写/管理） |
| `scope` | §4 |
| `strategy` | §5（default_fetch、per_host、timeouts、retries、pagination、extraction、dedup、change_detection） |
| `page_archetypes[]` | §5.1 |
| `knowledge` | `knowledge_base_id?`（内置知识库）、`kb_connection_id?`（可选外部适配器）、`document_grouping(page|merged_section|attachment)`、`chunking{strategy,max_tokens,overlap_tokens,parent_child,keep_tables_whole,keep_code_whole}`、`contextualization{enabled,mode,max_prefix_tokens}`、`enrichment{summary,keywords,qa,entities}`、`metadata_map` |
| `budget` | `max_pages`、`max_bytes`、`max_duration_sec`、`max_llm_cost_micros`、`max_llm_calls` |
| `stopping` | `rules[{metric,op,threshold,min_samples,action}]` 与 `saturation{metric:"novelty",window_pages,threshold,min_pages}` |
| `recrawl` | `enabled`、`default_interval_hours`、`min_interval_hours`、`max_interval_hours`、`change_signals[]`、`max_pages_per_round_ratio` |
| `rationale` | 面向用户的自然语言摘要 + 关键决策理由（与证据对应） |
| `confidence` | 0–1，模型整体置信度（附带低置信字段列表可选） |
| `evidence[]` | `{claim, url, observed, method, captured_at}`；`method ∈ robots|sitemap|llms_txt|html|http_headers|rendered_dom|network_log|sample_extract|human_input` |
| `risks[]` | `{code, severity, description, mitigation}`，如 `robots_restricted`、`bot_blocking`、`login_required`、`paywall_suspected`、`copyright_sensitive`、`pii_suspected`、`infinite_pagination`、`locale_mix`、`api_endpoint_fragile` |
| `unknowns[]` | 未确认假设与建议探测 |

示例（节选）：见 [docs/05-api-contract.md §3.1](05-api-contract.md) 的 `GET /v1/plans/{plan_id}` 响应。

## 7. Frontier 优先级与停止条件

### 7.1 优先级（0–100）

```
priority = clamp01(
    0.40 * relevance      # 与用户意图/站点主题的相关性
  + 0.20 * archetype_val  # 原型价值权重（计划给出）
  + 0.15 * parent_score   # 发现来源页面的分数（上下文图思想）
  + 0.10 * template_prior # 模板先验（导航/高价值栏目）
  + 0.10 * freshness      # lastmod / 变更历史（重爬场景权重更高）
  + 0.05 * link_prior     # 锚文本/URL 关键词/是否为 next 链接
  - 0.15 * depth_norm     # 深度惩罚（depth/max_depth）
) * 100
```

实现约定：

- `relevance` 默认由**确定性特征 + Embedding 相似度**（意图/主题 vs 页面标题+摘要/URL 模板）计算；不逐 URL 调 LLM。
- 仅在初始候选中对歧义 Top-K（如 50 个模板/入口）可做一次可选 LLM 排序（有预算、可审计）。
- 优先级不突破 host 礼貌约束；同一 host 的高优先级条目不会并发超出令牌桶。
- 权重为默认值，属于调度配置（非计划字段），可在实验后调优。

### 7.2 停止条件（双闸门）

1. **硬闸门**：预算（页数/字节/时长/LLM 成本）、Frontier 为空/全部终态、用户取消。
2. **软闸门（自适应饱和）**：借鉴信息觅食/`AdaptiveCrawler` 的边际收益思想与证据驱动停止：
   - `novelty`：滑动窗口内被接受页面的“新增有效信息”比例（新 Chunk 哈希 / 近似去重后内容 / 新实体）；
   - 当窗口内 `novelty < saturation.threshold`（如 0.15）且已接受页数 ≥ `min_pages`，或连续 N 页无新内容 → `stop_reason=saturation`；
   - 新颖度只作为**停止建议**，触发时记录指标；不会绕过预算，也不会在样本不足时提前停止。
3. **暂停-重规划触发**：某些触发器（见 §8）建议先暂停并确认（如高比例 403 可能意味着不应继续）。

## 8. 运行中反馈与受限重规划

### 8.1 遥测（按 `plan_version × archetype × host` 聚合）

`pages_done`、`http_status` 分布、`blocked_rate`、`empty_content_rate`、`js_shell_rate`、`avg_markdown_chars`、`near_dup_rate`、`novelty`、`out_of_scope_discovery_rate`、`queue_growth_rate`、`avg_latency`、`retry_rate`、`injection_quarantine_rate`、`extraction_yield_by_engine`。

### 8.2 触发器示例（阈值可配置，带最小样本数）

| 触发器 | 条件（示例） | 默认动作 |
|---|---|---|
| `empty_content_high` | 某原型 `empty_content_rate > 0.25` 且样本 ≥ 10 | 暂停 + 提议：启用浏览器回退/改抽取器/改选择器 |
| `js_shell_high` | `js_shell_rate > 0.5` | 提议：`set_archetype_fetch_mode(headless_browser)` |
| `blocked_high` | `http_403_rate > 0.1` 或 429 持续上升 | 自动放大 host 延迟/降低并发；若仍高 → 暂停并报告，不绕过 |
| `duplicate_high` | `near_dup_rate > 0.5` | 提议：提高去重阈值/排除参数化模板/降低优先级 |
| `discovery_explosion` | 新发现 URL 增长率 > 阈值（相对已抓） | 提议：排除/归一化模板，禁止扩大 max_pages |
| `queue_explosion` | 待抓队列 > 估算页数 × 3 | 提议：收紧 include/exclude 或降低深度 |
| `low_yield_llm_fallback` | 某原型确定性抽取产出低于 floor | 提议：启用受限 LLM 兜底 |
| `novelty_decay` | 连续窗口新颖度低于阈值 | 建议停止（`saturation`） |
| `injection_spike` | 注入隔离率异常升高 | 增加校验/暂停并告警，不自动放松 |

### 8.3 PlanPatch（白名单）

```json
{
  "patch_schema_version": "1.0",
  "based_on_plan_version": 2,
  "trigger": "empty_content_high",
  "evidence": [{"metric": "empty_content_rate", "archetype_id": "doc_page", "value": 0.31, "samples": 26}],
  "operations": [
    {"op": "set_archetype_fetch_mode", "archetype_id": "doc_page", "mode": "headless_browser", "browser_fallback": true},
    {"op": "set_extraction_selector", "archetype_id": "doc_page", "field": "content", "value": "main article"}
  ],
  "rationale": "文档页 31% 抽取为空，样本渲染后正文位于 main article，建议切换浏览器并更新选择器。",
  "estimated_impact": {"pages_affected_ratio": 0.4, "extra_cost_micros": 0}
}
```

允许的操作（其余一律拒绝）：

- `add_exclude_pattern` / `remove_exclude_pattern` / `add_include_pattern`
- `set_archetype_fetch_mode` / `disable_archetype` / `add_archetype`
- `set_extraction_engine` / `set_extraction_selector` / `add_remove_selector`
- `set_pagination`（仅收紧或明确证据的新模式）
- `set_per_host`（只能收紧延迟/并发，或在校验限额内微调）
- `set_priority_weight`
- `enable_llm_fallback`（受比例与成本上限约束）
- `shrink_max_pages`（只能降低；增加页数需要人工/新预算）
- `stop_task`

校验：白名单 op + 参数 Schema + 不能违反 frozen plan 的不可变量 + 预算增量检查 + 证据必须引用真实指标；自动应用默认关闭，开启时每任务最多 `max_replans`（默认 2–3）且总增量成本受限。每次应用生成新计划版本（`source=runtime_replan`），任务原子切换当前版本，记录 diff 与审计。运行中已抓页面不因新版本重写；后续 Frontier 调度使用新版本策略。

## 9. 变更检测与重爬

- **单页信号**：`ETag`/`If-None-Match`、`Last-Modified`/`If-Modified-Since`（304 = 无变化，仍计一次轻量请求）、`content_hash`（正文快照）、sitemap `lastmod`。
- **调度**：重爬间隔按站点/模板自适应（起始 `default_interval_hours`；检测到频繁变更则缩短，长期不变则延长，夹在 `[min,max]`）；每轮重爬有页数比例上限；遵守 host 限速与窗口（低峰时段可选）。
- **删除检测**：已知 URL 返回 404/410 连续 K 次（默认 2）或从 sitemap 消失且导航不可达 → `Page.status=removed`，触发 KB 删除/墓碑；重定向（301/302）→ 记录新 URL 并合并/迁移知识文档（避免重复）。
- **增量同步**：正文 `content_hash` 变化 → 计算章节/切片级 diff（按 heading path + chunk hash）→ 只更新变更切片/文档；未变化不重新 embedding；`revision` 递增。
- **变更风暴**：单轮变化比例异常高（如 >50%）时暂停自动同步并告警（避免模板改版导致全库误删）。

## 10. 护栏清单（必须实现）

- Schema 校验 + 修复重试上限；模型输出永不被直接信任。
- 正则/选择器/URL 必须在样本上验证；禁止未验证的正则进入 Frontier。
- LLM 不得发起网络请求；分析阶段的“嗅探”是受 Guard/预算约束的确定性能力。
- 网页内容污点隔离 + 注入检测/隔离区；模型输出中的任何指令性内容不执行。
- `http`/`cli`/`headless_browser`/`fingerprint_browser_mcp`/`provider` 均只能经 `FetchProvider` 合同调用：工具/命令/Provider 白名单、URL Guard 固定 IP、预算与并发限制、`provider_config_hash` 审计；禁止经 MCP 浏览器绕过登录/付费墙/验证码/访问控制。
- 预算硬上限（分析/抽样/计划/执行/重规划/富化分别计量）。
- `max_replans`、`max_repair_rounds`、`max_unknowns_probe` 限次。
- 范围扩大、预算增加、`respect_robots=false` 等高影响操作只能由人工确认并审计。
- 任何自动决策保留输入证据与输出 diff。

## 11. 评测方案

- **黄金站点集**：自建可重放镜像站点（静态文档、SPA、分页列表、论坛、混合中英文、403/429、注入页、大文件、死链、重定向、模板改版），并借鉴 *ProdCrawl* 的可重放评测思路与标签方法（LLM 投票标签需人工抽检）。
- **指标**：范围精确率/召回率（对照人工标注的应抓/不应抓 URL 集）、抽取产出达标率、干跑估算误差（页数/时长/成本）、计划人工修改率、运行中重规划命中率与副作用、注入隔离召回/误报、SSRF 用例通过率、成本/页。
- **离线回放**：保存侦察信号/样本/指标快照与 prompt 版本，换模型/改 prompt 后可离线重跑并对比（不实际抓站）。
- **评测节奏**：每次修改提示词、Schema、触发器或抽取器默认值都必须跑黄金集回归，结果入交付说明。
