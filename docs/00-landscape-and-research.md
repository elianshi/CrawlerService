# 00 — 成熟产品、开源项目与理论研究调研

> 编写日期：2026-12-31。事实性描述以文中链接为准；开源项目的版本/能力变化快，落地前需在目标版本上复核。  
> 本文回答三个问题：别人已经解决了什么？哪些直接复用？CrawlerService 的差异化在哪里？

## 1. 结论先行

| 层次 | 市场上已有 | 我们的决策 |
|---|---|---|
| 抓取/渲染/转 Markdown | Firecrawl、Crawl4AI、Crawlee、Playwright、ScrapeGraphAI、CLI 工具、无头指纹浏览器 MCP | **不自研内核**：`crawl-runtime` 以 `FetchProvider` 合同统一封装 `http` / `cli`（Crawl4AI CLI、trafilatura CLI）/ `headless_browser`（Playwright/CDP）/ `fingerprint_browser_mcp`（MCP Client）/ `provider`（Firecrawl 等） |
| 站点理解 → 采集范围/策略 | Firecrawl `/map`（相关性排序 URL）、Crawl4AI `AdaptiveCrawler`（信息觅食式停止）、ScrapeGraphAI（提示式抽取图）、Firecrawl `/agent` | **自研核心**：确定性侦察 + LLM 站点画像 + 可验证的 `CrawlPlan` + 预算/证据约束 + 人工审批 + 运行中受限重规划 |
| 调度与耐久执行 | Crawlee（队列/自动扩缩/会话）、Scrapy、Crawlab（已归档）、Temporal 类工作流 | 控制面模块化单体自研轻量 Frontier/租约/预算（PostgreSQL + Redis Streams）；执行面拆为独立 `crawl-runtime`；吸收 Crawlee/Scrapy 的工程经验 |
| 知识沉淀/切片/RAG | RAGFlow、WeKnora、Dify、FastGPT、LightRAG、GraphRAG、RAPTOR、Contextual Retrieval、Late Chunking | **仿照 RAGFlow 核心机制自研精简知识库服务（knowledge-service）**：DeepDoc 类解析 → 模板化切片 → 上下文增强 → 混合检索+融合重排 → 引用问答；**不直接使用 RAGFlow 本体**（依赖过重）；外部适配器可选 |
| 安全合规 | RFC 9309、llms.txt、2026 年关于爬虫封锁与间接提示注入的实证研究 | 默认遵守 robots、SSRF 守卫、网页内容污点隔离；无头指纹浏览器 MCP 仅作受控渲染 Transport（不绕过访问控制） |

**一句话定位**：Firecrawl/Crawl4AI 是“采集工具”，RAGFlow/WeKnora 是“知识库”，CrawlerService 是两者之间缺失的 **“AI 采集规划 + 知识沉淀控制层 + 精简内置知识库”**；并通过 MCP/Skill/规范文件让 AI 可一致地操作各服务。

---

## 2. 成熟产品

### 2.1 Firecrawl

- 定位：面向 AI Agent 的 Web 数据平台（“knowledge infrastructure”），核心 API：`/v2/scrape`（Markdown/JSON/截图）、`/v2/crawl`（整站异步任务）、`/v2/map`（站点 URL 发现并按相关性排序）、`/v2/search`（搜索并取内容）、`/v2/agent`（按自然语言+可选 Schema 自主研究）、`/v2/scrape/{id}/interact`（抓取后按提示操作页面）。
- 部署：Cloud、单二进制 `firecrawl-local`、自托管（Docker Compose：API + Redis + PostgreSQL + 浏览器服务）。主许可证 AGPL-3.0（SDK/部分 UI 为 MIT）。支持 Go/Python/Java/Node 等 SDK。
- 可借鉴：
  - **产品形态**：scrape/crawl/map/search/agent 的分层 API 与“异步任务 + 轮询/SDK 等待”的交互。
  - **`/map` 的相关性排序**：站点分析阶段不必抓全站即可得到候选 URL 排序（对应我们计划的 scope 估计与 Frontier 初始优先级）。
  - **`/agent` 的 Schema 输出**：把“用户用自然语言描述要什么”变成结构化数据，是我们 `/extract` 类能力的参照。
  - **自托管形态**：API/Redis/PG/Browser 的组合与我们 MVP 架构一致。
- 不直接依赖的原因：AGPL 对商业分发有传染性；其规划偏“用户给 prompt → 执行”，缺少**采集范围/策略的可审查计划产物**和**知识库同步账本**。

### 2.2 Crawl4AI（Apache-2.0）

- 定位：LLM 友好的开源爬虫/抓取框架（报告 v0.9.7，2026-12-24，约 89k stars；Python）。
- 关键能力：
  - Markdown 生成与内容过滤（Pruning/BM25/LLM Content Filter）；
  - 抽取：CSS/XPath Schema（`JsonCssExtractionStrategy`）、LLM 抽取（`LLMExtractionStrategy`，基于 LiteLLM）；
  - 深度爬取：BFS/DFS/best-first，`resume_state` 崩溃恢复；URL 发现：sitemap、Common Crawl、DomainMapper；
  - **`AdaptiveCrawler`**：当“已学到的内容足够回答查询”时主动停止（基于信息觅食/边际收益思想）；
  - 浏览器池、缓存、会话/Profile、代理、CDP、stealth；Docker API（`/md`、`/crawl`、`/crawl/stream` 等）与 MCP。
- 可借鉴：直接作为 crawl-worker 的抓取/抽取内核；其 deep crawl 策略、恢复状态、自适应停止思想直接进入我们的 Frontier/停止条件设计。
- 注意：它是“库/服务”，不提供跨任务的耐久控制面、计划治理、知识入库与多租户；我们的 Worker 应通过合同包装它，而不是让业务代码直接依赖其 API。

### 2.3 Crawlee（Apache-2.0，Node.js/TS + Python）

- 定位：Apify 开源的爬虫框架。持久化 URL 队列（BFS/DFS）、按系统资源自动扩缩、代理轮换 + 会话池、浏览器指纹/TLS 模拟、表格/文件存储。
- 可借鉴：RequestQueue + AutoscaledPool + SessionPool 的成熟拆分；是对自研 Worker 调度器的良好对标（我们的 lease/限速/会话设计应达到同等工程语义）。

### 2.4 ScrapeGraphAI（MIT）

- 定位：用 LLM + 图式 pipeline 从网页/本地文档抽取数据（“You Only Scrape Once”）。Pipeline：SmartScraperGraph（单页）、SearchGraph（多页/搜索）、SmartScraperMultiGraph、ScriptCreatorGraph（生成 Python 抽取脚本）。
- 可借鉴：“用提示 + Schema 描述抽取目标 → 生成可复用抽取脚本”的思路，可成为 `ExtractStrategy` 的高阶模式（LLM 只负责**生成**选择器/脚本，校验后由确定性代码执行）。
- 不直接依赖：Python 库内嵌浏览器抓取，不适合作为耐久控制面；逐页 LLM 调用成本高。

### 2.5 其他商业/开源参照

| 名称 | 类型 | 可借鉴点 | 备注 |
|---|---|---|---|
| Jina Reader (`r.jina.ai`) | 抓取转 Markdown 服务 | 极简 URL→Markdown 接口、`llms.txt` 生态 | 可作为外部 Provider 之一 |
| Apify / Bright Data / Zyte | 采集平台/代理与反爬 | 大规模代理、会话、采集任务管理 UX | 本服务**不部署反爬对抗**；如企业已有授权代理可作 Transport 扩展 |
| browser-use（MIT） | LLM 驱动浏览器 Agent（CDP + REPL） | “对需要交互的页面执行动作”（点击分页/展开） | 仅作为**受限动作**的参考；MVP 不开放任意 Agent 浏览 |
| Crawlab（BSD-3，已归档） | Go + Vue 分布式爬虫管理平台（Scrapy/Puppeteer/Selenium） | 管理台信息架构、分布式节点模型 | 已停止维护且存在未修复安全问题——只学 UX，不照搬架构 |
| Gerapy / ScrapydWeb | Scrapy 管理面板 | 任务/日志/定时器视图 | 同上 |
| Exa / Tavily | 面向 Agent 的搜索 API | “搜索发现 → 抓取”作为站点范围之外的补充入口 | P2 可接入搜索 Provider |

### 2.6 命令行、无头浏览器与无头指纹浏览器 MCP（评审补充）

用户/评审指定抓取可采用命令行、无头浏览器、无头指纹浏览器 MCP。它们统一纳入 `FetchProvider` 合同，不改变规划/审计/安全模型：

| 抓取 Transport（`fetch.mode`） | 典型实现 | 适用 | 约束（必须实现） |
|---|---|---|---|
| `http` | Go/Python HTTP 客户端（httpx） | 静态 HTML、文档站、API/JSON、sitemap/robots | 最省资源；默认首选 |
| `cli` | Crawl4AI CLI、trafilatura CLI、monolith/single-file 等 | 需要现成 CLI 的抽取/Markdown 转换；可离线验证 | 子进程沙箱、超时/输出上限、参数白名单、禁止 shell 注入；解析 stdout/文件产物；能力声明 |
| `headless_browser` | Playwright（Chromium/Firefox/WebKit）、Puppeteer、CDP | SPA/JS 壳、分页点击、滚动、需渲染后 DOM | 浏览器池隔离；资源/超时上限；渲染等待由计划指定 |
| `fingerprint_browser_mcp` | MCP Client 调用独立无头指纹浏览器 MCP 服务（如基于 Camoufox/Patchright 的浏览器或 Playwright MCP/browser-use MCP 类服务） | 需要更接近真实浏览器的渲染环境（兼容性/授权的采集场景） | 工具白名单（navigate/snapshot/click/evaluate 等）；URL 仍由 URL Guard 固定 IP；Provider 隔离容器/网络段；记录 `provider_config_hash` 与审计；**不得用于绕过登录/付费墙/验证码/访问控制**；robots 默认遵守 |
| `provider` | Firecrawl（自托管/Cloud）、Crawl4AI Cloud、Jina Reader 等 | 不想运维浏览器/需要其 Markdown/抽取能力 | 外部凭据 `secret_ref`；数据出境/隐私评估；输出仍按不可信数据处理 |

> 说明：无头指纹浏览器（anti-detect browser）常见实现有 Camoufox（Firefox 指纹定制）、Patchright（Playwright 隐形补丁）等；浏览器自动化 MCP 服务有 Playwright MCP、browser-use 以及各类指纹浏览器厂商 MCP。选型在 P1/P2 以兼容性、许可证、维护活跃度与安全审计为准，登记在 `specs/ai-surface.json.consumed_mcp_servers`。

---

## 3. 开源知识库与 RAG 框架

### 3.1 WeKnora（腾讯，MIT）

- 定位：LLM 驱动的知识平台：文档 → 可查询 RAG / 推理 Agent / 自维护 Wiki，三种模式共享同一知识库，均带引用与来源追踪。
- 架构：模块化“解析 → 向量化 → 检索 → 推理”；可替换组件；PostgreSQL、Redis、可选 Neo4j/MinIO；Docker Compose/K8s/单二进制 Lite/桌面端；Go 后端 + Vue/TS 前端 + Python 组件。
- 文档理解：10+ 格式（PDF/Word/PPT/Excel/CSV/TXT/MD/HTML/EPUB/MHTML/JSON/XMind/图片），多模态解析、OCR、目录树上传、切片编辑与修订历史、重解析与索引重建。
- 检索：关键词 + 向量混合检索、Rerank、父子切片、GraphRAG（Neo4j）、多模态/图片向量检索、多种向量后端（pgvector/ES/OpenSearch/Milvus/Weaviate/Qdrant/Doris/Tencent VectorDB）、召回评估。
- Agent：ReAct 检索/读文档/工具调用；MCP、技能、沙箱、浏览器技能、长期记忆、Wiki 生成（含知识图谱与回滚）。
- 采用方式（评审更新，2026-12-31）：**不直接依赖**。WeKnora 可保留为可选外部 KB 适配器目标（能力声明 + 同步账本）；默认知识库由 `knowledge-service` 仿 RAGFlow 精简自研，见 §3.2 与 [docs/04](04-knowledge-pipeline.md)。

### 3.2 RAGFlow（Apache-2.0）

- 定位：基于深度文档理解的 RAG 引擎（“agent-native database / context layer”）；1.0 版 DeepDoc 支持版面分析、OCR、表格识别（CPU 推理）。
- 能力：模板化、可解释切片 + 切片可视化人工干预；Knowledge Compilation（Wiki/Graph/Tree/PageIndex/Mind Map/Timeline/Skills）；Agentic RAG（Low/Medium/High/Ultra 思考模式：问题分析、分解、多轮检索、证据校验）；多路召回 + 融合重排 + 可追溯引用；网站 sitemap 方式入库与增量同步；Python SDK、MCP；Go 后端 + React 前端；依赖 Elasticsearch/Infinity、MySQL、MinIO、NATS、Kvrocks。
- 采用方式（评审决策，2026-12-31）：**参考 RAGFlow 的核心能力，自行实现精简知识库服务（knowledge-service），不直接使用 RAGFlow 本体**（其依赖 ES/Infinity、MySQL、MinIO、NATS、Kvrocks 等，过重）。借鉴点：DeepDoc 类深度文档理解（版面分析/OCR/表格，交给 doc-parse）、模板化且可解释的切片与人工干预（切片模板、可视化/修订）、混合检索（多路召回 + 融合重排）、可追溯引用（chunk 级来源）、Agentic Retrieval（问题分析/分解/多轮检索/证据校验，分思考级别）、可选 Knowledge Compilation（Wiki/树/图谱/时间线）。不复制：完整平台、工作流/Agent 市场、多租户门户、复杂集群依赖。精简基座：Go 服务 + PostgreSQL(pgvector) + 全文索引 + 对象存储；外部 RAGFlow 适配器仅作为可选导出目标。

### 3.3 其他

| 项目 | 定位 | 与本项目的关系 |
|---|---|---|
| Dify（LangGenius） | LLM 应用/工作流平台，内置知识库（数据集 API） | 可作为 KB 适配器目标（其 API 成熟） |
| FastGPT（labring） | 知识库 + 工作流编排 | 同上；国内部署常见 |
| MaxKB（1Panel） | 企业知识库问答（GPLv3） | 注意许可证 |
| AnythingLLM / QAnything | 本地知识库问答 | 可作为轻量适配器目标 |
| Haystack / LlamaIndex | RAG 编排框架 | 参考其 ingestion pipeline 与 chunker 设计；不自建问答门户 |
| LightRAG（HKUDS，MIT） | 轻量图 RAG：LLM 抽实体/关系建图 + 低层/高层双层检索 + 增量更新；arXiv:2410.05779（EMNLP 2025） | 可选图索引增强；增量更新思想适合网页持续变更场景 |
| Microsoft GraphRAG | 实体图 + Leiden 社区 + 社区摘要；局部/全局/DRIFT 查询 | 索引成本高；仅作为“全局总结型问答”的参考，不作为默认路径 |

---

## 4. 理论与标准

### 4.1 抓取规划、Frontier 与自适应停止

| 文献 | 要点 | 设计启示 |
|---|---|---|
| Chakrabarti et al., *Focused crawling: a new approach to topic-specific Web resource discovery* (1999) | 主题驱动爬取的经典定义：按与主题的相关性排序 Frontier | Frontier 优先级的第一性原则：相关性 × 价值 − 成本 |
| Diligenti et al., *Focused Crawling Using Context Graphs* (2000) | 用已访问页面的上下文图预测链接距离主题的远近 | 链接相关性可用父页面上下文/锚文本/路径模板特征近似；LLM 不必逐 URL 打分 |
| Heydon & Najork, *Mercator* (1999) | 可扩展爬虫：URL Frontier 分队列、按 host 礼貌、重复消除 | Frontier 应分“优先级队列 + host 队列”两层，礼貌约束与优先级解耦 |
| Cho & Garcia-Molina, *Effective Page Refresh Policies* / *Estimating Frequency of Change* (2000/2003) | 页面变化频率估计与重爬调度；以年龄/变化率决定刷新 | 重爬用自适应间隔（基于 ETag/Last-Modified、sitemap lastmod、历史变更频率），而非固定全量重跑 |
| *ProdCrawl: A Replayable Test Collection for Focused Crawling* (arXiv:2610.40855, 2026-10) | 621 个镜像机构站点、约 110 万页、LLM 投票产品标签的可重放基准 | 我们的采集规划/链接打分评测可建立类似的“可重放站点集” |
| *Decision Models in Web Crawling: A Case Study on Low-Resource Languages* (arXiv:2612.43458, 2026-12) | 预算受限下基于模型的链接价值判断与 BFS/自学习基线对比 | 链接价值模型需在预算约束下评估，而非只看抓取量 |
| Crawl4AI `AdaptiveCrawler`（2026） | 以“是否已学到足够回答查询”为停止条件（信息觅食/边际收益） | 停止条件 = 预算上限 + 新颖度/边际收益衰减，双闸门 |

Agentic deep research 相关工作可直接借鉴到“规划—证据—停止”的设计：

| 文献 | 要点 | 启示 |
|---|---|---|
| *Hybrid Deep Searcher* (arXiv:2508.19113) | 并行查询扩展 + 证据聚合 + 深层顺序搜索，测试时搜索扩展 | 规划阶段可并行发出多个受限“探测请求”（样本页/接口嗅探），再汇总成计划 |
| *Static-DRA: Hierarchical Tree-based Configurable Deep Research Agent* (arXiv:2512.03887) | 用可配置树工作流控制研究深度/广度 | `CrawlPlan` 的 max_depth / 模板预算就是“可配置深度与广度” |
| ADORE — *Orchestrating Specialized Agents for Trustworthy Enterprise RAG* (arXiv:2601.18267) | 专门 Agent + 记忆库 + 覆盖度引导检索循环 + **证据驱动停止** | 运行中重规划应以“证据覆盖度/产出”触发，而非模型自由发挥 |
| *Question's Gambit: The First Move Matters in Agentic Deep Search* (arXiv:2609.14412) | 预搜索模块：拆解问题为线索、发布互补搜索、候选重排 | 提交时的“意图 → 站点理解 → 范围”先做一次结构化分解，能显著影响后续质量 |

### 4.2 知识组织与检索增强

| 文献/方法 | 要点 | 在知识流水线中的用法 |
|---|---|---|
| Anthropic, *Contextual Retrieval* (2024-09) | 为每个 chunk 生成 50–100 token 的文档内上下文前缀，再做 embedding 与 BM25；top-20 失败率：仅上下文嵌入 ↓35%，+上下文 BM25 ↓49%，+重排（取150→20）↓67%；用 Prompt Caching 后约 $1.02/百万文档 token | 切片后做上下文增强，保留原始切片；知识库支持 BM25+向量混合与 rerank 时优先启用 |
| Günther et al., *Late Chunking* (arXiv:2409.04701) | 先用长上下文模型编码整篇文档，再在 pooling 前切块，块向量自带全文语境；无需训练 | 当所用 Embedding 模型支持长上下文时，作为可选切片向量化模式 |
| Sarthi et al., *RAPTOR* (arXiv:2401.18059) | 递归嵌入-聚类-摘要构建多级抽象树，跨层检索 | 站点/文档级的“章节树 + 摘要节点”知识组织；用于全局性问题 |
| Edge et al., *GraphRAG* (arXiv:2404.16130) | LLM 构建实体图 + 社区摘要，回答全局总结型问题 | 仅对高价值语料可选启用；默认成本过高 |
| Guo et al., *LightRAG* (arXiv:2410.05779) | 图 + 向量双层检索，支持增量更新 | 持续变更站点的可选图索引；与“增量同步”目标一致 |
| Chen et al., *Dense X Retrieval* (arXiv:2312.06648) | 以“命题（proposition）”为检索粒度优于句/段 | 对定义/条款类页面，允许细粒度事实单元抽取（P1） |
| *Agentic RAG survey* (arXiv:2501.09136) | Agentic RAG 的分类：路由、多跳、迭代、自适应 | 知识沉淀与检索解耦；把“多轮检索/分析”交给知识库系统 |

### 4.3 标准、协议与安全研究

| 文献/标准 | 要点 | 落地 |
|---|---|---|
| RFC 9309, *Robots Exclusion Protocol* (2022-09) | `/robots.txt` 标准：user-agent 组匹配（大小写不敏感、多个匹配组合并）、最长匹配、Allow 与 Disallow 等价时 Allow 优先、`*`/`$`、4xx 视为可访问、**5xx/不可达视为完全禁止**、重定向最多 5 跳、缓存不超过 24h、至少解析 500 KiB；**Crawl-delay 非标准** | robots 解析器严格按 RFC 实现；限速用自有 per-host 配置而非依赖 Crawl-delay |
| `llms.txt`（Jeremy Howard, 2024-09，v2.1） | 站点根目录 Markdown 概览，H1 + 摘要 + 分组链接，供 Agent 快速了解站点 | 侦察阶段优先读取，作为范围与栏目发现的高置信信号 |
| *Indirect Prompt Injection in the Wild* (arXiv:2604.27202, 2026) | 大规模实测网页中注入指令的普遍性、手法与目标（含针对爬虫与 Web Agent） | 网页内容必须污点隔离；注入检测 + 隔离区 + 不执行内容中的指令；对 LLM 输出做 Schema 与白名单校验 |
| *Beyond the Landing Page* (arXiv:2611.06197, 2026-11) | 2000 个站点上 LLM 驱动 agentic 爬虫与传统爬虫的封锁率、追踪可见性、与人类浏览对齐度对比 | 规划阶段需检测“被封锁/隐形追踪/JS 壳”；如实报告；不绕封锁 |
| *Is Misinformation More Open?* (arXiv:2510.10315) / *Broken Gates* (arXiv:2607.18659) | robots.txt 对 AI 爬虫的差别对待；机器人防御在 LLM Agent 时代的变化 | 合规与风险提示应基于实测而非假设；用户需看到“站点是否欢迎自动抓取” |
| *Permission Manifests for Web Agents* (arXiv:2601.02371) | 类 robots 的 Web Agent 行为许可清单 | 后续观察项；先遵守 robots + ToS |

---

## 5. 可复用组件清单（建议）

| 能力 | 首选 | 备选/可选 | 说明 |
|---|---|---|---|
| HTTP 抓取 | Go `net/http` + colly 风格调度（自研薄封装） | Scrapy（Python） | 静态页面默认路径，最省资源 |
| 命令行（CLI）抓取/抽取 | Crawl4AI CLI、trafilatura CLI | curl/wget（仅调试）、monolith | 子进程沙箱调用；由 `crawl-runtime` 的 `cli` Transport 封装并声明能力 |
| 浏览器渲染 | Playwright（Python `playwright`，无头） | Crawl4AI 浏览器池、chromedp | 仅对 JS 壳/交互页面启用 |
| 无头指纹浏览器 MCP | 独立无头指纹浏览器 MCP 服务（MCP Client 接入） | Playwright MCP、browser-use MCP、Camoufox/Patchright 驱动 | 受控 Transport（`fingerprint_browser_mcp`）：工具白名单、URL Guard、隔离容器、审计；不得绕过访问控制封禁 |
| 抓取+Markdown 一体化 | Crawl4AI（Python Worker） | Firecrawl（自托管/Cloud，AGPL） | Provider 合同封装 |
| 正文抽取 | trafilatura | readability-lxml、resiliparse | 默认确定性抽取；LLM 兜底受预算约束 |
| HTML→Markdown | Crawl4AI markdown 生成 / html2text 类 | markdownify | 保留标题层级、表格、代码块 |
| PDF/Office | Docling（IBM） | MinerU、Marker、Unstructured | P1 文档 Worker |
| robots | 自研 RFC 9309 解析器（或成熟库 + 合规测试） | Scrapy `RobotFileParser` 需核对 5xx/规范细节 | 合同测试覆盖 RFC 用例 |
| 中文分词/相似去重 | SimHash/MinHash（自研） + 可选 jieba | datasketch | 版本化参数 |
| Embedding/Rerank | 由 LLM Gateway 统一接入（OpenAI 兼容） | 本地 bge-m3 等 | 不绑定厂商 |
| 内置知识库 | `knowledge-service`（自研精简，仿 RAGFlow 核心机制；PostgreSQL + pgvector + 全文索引） | 外部 WeKnora/RAGFlow/Dify/FastGPT/通用 Manifest 适配器（可选） | 不直接依赖 RAGFlow 本体；切片模板/混合检索/重排/引用/Agentic Retrieval 见 [docs/04](04-knowledge-pipeline.md) |
| 图索引（可选） | LightRAG | 无 | 仅高价值语料按需启用 |
| 工作流/队列 | PostgreSQL + Redis Streams（MVP） | Temporal（任务复杂度上升后） | 与 fzy-ai-platform 的 Temporal 经验可复用 |

## 6. 明确不采用的做法

- 不做验证码破解、代理池轮换对抗与访问控制绕过；无头指纹浏览器 MCP 仅作为正常渲染兼容/授权采集的可选 Transport，不用于规避站点封锁。
- 不让 LLM 直接充当爬虫（自由浏览、任意工具调用、无预算与范围约束）；AI 必须通过受控 MCP 工具（见 [docs/08](08-ai-surface-and-contracts.md)）操作服务。
- 不把网页原文喂给“抽取/规划”模型而不做污点隔离与输出校验；外部 MCP 工具输出同样按不可信数据处理。
- 不把所有页面都交给 LLM 抽取（成本与不稳定性）；确定性抽取优先，LLM 负责规划、兜底、富化与验证。
- 不复制 RAGFlow 完整平台（工作流/Agent 市场/多租户门户/重依赖集群）；只仿照核心机制实现精简知识库（knowledge-service），外部 RAGFlow/WeKnora 仅作可选适配器。

## 7. 参考链接

- Firecrawl: <https://github.com/firecrawl/firecrawl>
- Crawl4AI: <https://github.com/unclecode/crawl4ai>
- Crawlee: <https://github.com/apify/crawlee>
- ScrapeGraphAI: <https://github.com/ScrapeGraphAI/Scrapegraph-ai>
- browser-use: <https://github.com/browser-use/browser-use>
- Playwright MCP: <https://github.com/microsoft/playwright-mcp>
- Camoufox: <https://github.com/daijro/camoufox>
- Patchright: <https://github.com/Kaliiiiiiiiii-Vinyzu/patchright>
- Crawlab: <https://github.com/crawlab-team/crawlab>
- WeKnora: <https://github.com/Tencent/WeKnora>
- RAGFlow: <https://github.com/infiniflow/ragflow>
- LightRAG: <https://github.com/HKUDS/LightRAG> · arXiv:2410.05779
- GraphRAG: arXiv:2404.16130
- RAPTOR: arXiv:2401.18059
- Late Chunking: arXiv:2409.04701
- Dense X Retrieval: arXiv:2312.06648
- Contextual Retrieval: <https://www.anthropic.com/news/contextual-retrieval>
- RFC 9309: <https://www.rfc-editor.org/rfc/rfc9309.html>
- llms.txt: <https://llmstxt.org/>
- Hybrid Deep Searcher: arXiv:2508.19113
- Static-DRA: arXiv:2512.03887
- ADORE: arXiv:2601.18267
- Question's Gambit: arXiv:2609.14412
- ProdCrawl: arXiv:2610.40855
- Decision Models in Web Crawling: arXiv:2612.43458
- Indirect Prompt Injection in the Wild: arXiv:2604.27202
- Beyond the Landing Page: arXiv:2611.06197
- Is Misinformation More Open?: arXiv:2510.10315
- Broken Gates: arXiv:2607.18659
- Permission Manifests for Web Agents: arXiv:2601.02371
