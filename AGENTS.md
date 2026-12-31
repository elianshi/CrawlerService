# AGENTS.md — CrawlerService 协作与开发规范

> 适用于本仓库及其子目录中的人类开发者、自动化 Agent 和代码审查者。  
> 产品与需求基线见 `PRD.md`；当前处于 P0 文档基线阶段，尚无工程代码。

## 1. 开始工作前

按以下顺序阅读，避免只根据单个任务描述做局部实现：

1. `PRD.md`：确认目标、非目标、优先级和验收口径。
2. `docs/00-landscape-and-research.md`：确认可复用能力、参考对象与选型依据。
3. `docs/01-architecture.md`：确认服务边界、数据所有权和可靠性路径。
4. `docs/02-domain-model.md`、`docs/05-api-contract.md`：涉及接口或状态时必须阅读。
5. `docs/03-ai-crawl-planning.md`、`docs/04-knowledge-pipeline.md`：涉及规划器、Frontier、抓取 Transport、内置知识库/切片/检索时必须阅读。
6. `docs/06-security-and-compliance.md`：任何涉及外网访问、网页内容入模、KB 凭据或租户数据的改动都必须阅读。
7. `docs/07-service-decomposition.md`、`docs/08-ai-surface-and-contracts.md`、`specs/README.md`：涉及服务拆分、MCP/Skill、规范文件与 AI 可用性时必须阅读。
8. `MILESTONES.md`：确认当前里程碑、依赖、退出条件和应产生的 commit。

如果发现文档互相矛盾，先记录一个 decision record（ADR），再修改实现；不要通过隐式行为“解决”冲突。

## 2. 不可违反的架构不变量

- **规划/执行分离**：LLM 只产出经 Schema 校验的计划或补丁；抓取、调度、限速、重试、预算扣减由确定性代码执行。模型不得进入逐 URL 热路径，也不得直接发起未受约束的网络请求。
- **计划不可变且版本化**：已批准的 `CrawlPlan` 冻结；运行中策略变化只能产生 `PlanPatch` → 新版本，并写审计。任务始终记录其使用的计划版本。
- **服务拆分与数据所有权**：`control-api`（控制面模块化单体）、`crawl-runtime`（Python 执行面）、`doc-parse`（Python 文档解析）、`knowledge-service`（Go 内置精简知识库）与 `web` 独立部署；服务间**不共享表**，只通过合同 API/Outbox 事件（至少一次 + 幂等消费 + 对账）通信；不得把 Task/Plan/Frontier/Budget/Events 拆成不同服务。只有 `crawl-runtime` 允许访问公网站点。
- **PostgreSQL 是事实源**：控制面（`control` schema）与知识域（`knowledge` schema）各自拥有数据（任务、计划、Frontier、快照元数据、知识文档、切片、入库账本、审计）；Redis 丢失后队列可从 PostgreSQL 重建，不能成为唯一业务状态。
- **抓取内核与业务解耦**：业务代码依赖 `FetchProvider` / `Extractor` / `KbConnector` 合同，不依赖 Crawl4AI、Playwright、Firecrawl、无头指纹浏览器 MCP 或某个知识库的字段与错误码。抓取 Transport 包括 `http`、`cli`、`headless_browser`、`fingerprint_browser_mcp`、`provider`。
- **内置精简知识库（仿 RAGFlow）**：`knowledge-service` 以 PostgreSQL + pgvector + 全文索引为基座，借鉴 RAGFlow 的模板化切片、混合检索+融合重排、引用与 Agentic Retrieval 思想；不直接依赖 RAGFlow 本体或引入 Elasticsearch/MySQL/NATS/Kvrocks 等重依赖；外部 KB 适配器为可选。
- **AI 可用性契约**：每个服务必须提供 MCP Server 或明确的 `mcp_exemption`，每个典型工作流有 Skill；`specs/ai-surface.json`、`specs/mcp/tools.json`、`specs/skills/*/SKILL.md` 是权威规范文件。任何影响外部可观察行为的变更必须在同一变更集同步更新规范文件与文档，并让 `python scripts/check-ai-surface.py` 通过。MCP 工具必须与 REST 走同一用例层，不得有 AI 旁路。
- **外部网页是不可信数据**：网页正文、标题、元数据、附件文本都属于 `tainted` 数据；只能放在提示词的“数据区”并转义/分隔，绝不能作为指令、系统提示或工具调用参数；任何模型输出不得直接触发外网访问、文件写入或凭据使用。
- **URL 必须过守卫**：所有出站请求（含重定向、附件、sitemap、robots、API 嗅探）必须经过协议/DNS/IP/端口/重定向校验，禁止访问内网、环回、链路本地、云元数据地址；解析与连接使用同一 IP 集合以防 DNS rebinding。
- **合规默认值**：默认遵守 robots（RFC 9309；5xx/不可达视为完全禁止）；未获授权不绕过登录、验证码、付费墙或访问控制；对站点 ToS/版权风险给出显式标记而非静默忽略。无头指纹浏览器 MCP 仅作为可选渲染 Transport，受计划/策略/审计约束，不得用于绕过封锁或访问控制。
- **礼貌与预算**：每个 host 有独立并发/延迟/错误率约束；任务有页数、字节数、时长、LLM 成本硬上限，超限即停而非降级继续。
- **MCP/外部工具也是不可信边界**：外部 MCP（如浏览器 MCP）的工具输出按网页不可信数据对待；只允许注册在 `specs/ai-surface.json.consumed_mcp_servers` 中的工具白名单；URL 必须经 Guard 固定 IP，MCP 不能自选目标地址。
- **外部副作用幂等**：抓取 attempt、对象存储写入、KB upsert/delete、Webhook 投递都必须幂等并带 `tenant_id` / `task_id` / `attempt_id` / `page_id` / `request_id` 等关联标识。
- **租户隔离**：租户范围的数据表与查询必须带 `tenant_id`；跨租户运维查询需要显式 scope 和审计。
- **凭据最小暴露**：KB Token、代理凭据、LLM Key 只以 `secret_ref` 出现；日志、事件、错误响应、快照元数据不得泄露凭据或完整敏感内容。
- **事件至少一次**：客户端必须能用 `Last-Event-ID` 重放；不能假设单次 SSE 连接永不掉线。
- **中文/非 ASCII 不假设**：URL 规范化、编码检测、语言识别必须显式处理编码与国际化域名。

## 3. 推荐仓库布局

```text
/
├── control-api/             # Go：Gateway(REST/SSE/MCP 聚合)、analysis、crawl、events、audit
├── knowledge-service/       # Go：内置精简知识库（入库/切片模板/上下文增强/检索/问答/外部适配器）
├── crawl-runtime/           # Python：crawl-worker、FetchProvider(http/cli/headless_browser/fingerprint_browser_mcp/provider)、抽取
├── doc-parse/               # Python：PDF/Office 版面分析/OCR/表格/转 Markdown（MCP）
├── web/                     # Vue 3 控制台
├── contracts/               # JSON Schema、OpenAPI、事件契约（含 crawl-plan.schema.json）
├── specs/                   # AI 可用性规范文件（权威）：ai-surface.json、mcp/tools.json、skills/*/SKILL.md
├── migrations/              # 各服务 PostgreSQL 迁移（不可回写已发布迁移）
├── deploy/                  # Docker、Compose、K8s、监控和策略
├── docs/                    # 产品、架构、运维和交付文档
└── scripts/                 # 检查与验收脚本（含 check-ai-surface.py）
```

服务边界与数据所有权见 [docs/07-service-decomposition.md](docs/07-service-decomposition.md)；MVP 可先以少量服务运行，但不得把模块逻辑混写入其他服务或共享表。

## 4. 变更工作流

1. **界定**：写明需求 ID、影响面、非目标、验收条件和涉及的安全边界。
2. **设计**：涉及状态机、数据表、错误码、Schema、Provider/Transport 行为或提示词合同的变更，先更新文档/契约/ADR；若影响 AI 可观察行为，同步更新 `specs/`（见 [docs/08](docs/08-ai-surface-and-contracts.md) §5 变更联动表）。
3. **实现**：优先合同测试和契约 fixture；不要顺带重构无关模块。
4. **验证**：运行与变更风险匹配的单元、集成、契约、迁移、安全（SSRF/注入）或负载测试；运行 `python scripts/check-ai-surface.py`。
5. **可观测**：新增路径必须有 trace、指标、结构化日志和必要的运行手册更新。
6. **交付**：更新 `MILESTONES.md` 完成证据；确认 `specs/` 与文档已同步；用一个清晰的 Git commit 交付。

## 5. 代码与接口约定

- Go 使用 `gofmt`、`go vet`、静态检查；错误使用可判定的 typed error，禁止仅比较字符串。
- Python 使用格式化/类型检查工具；Worker 的 I/O 与副作用集中在可重试的执行入口，避免不可控的全局状态。
- TypeScript 开启严格模式；API 类型从 OpenAPI/JSON Schema 生成或由单一 schema 派生，禁止手写漂移类型。
- JSON 字段使用 `snake_case`；时间统一 RFC 3339 UTC；金额/成本使用整数最小单位或明确 decimal 字符串，禁止浮点计费。
- URL 规范化、内容哈希（SHA-256）与 SimHash/MinHash 参数必须显式版本化（`normalization_version`、`hash_version`），否则增量与去重结论不可复现。
- 提示词必须版本化（`prompt_id` + `prompt_version`）并与计划记录关联；输出必须走 JSON Schema 校验与修复重试（有限次数）。
- MCP 工具与 Skill 必须遵循 `specs/README.md`：工具名 `snake_case`、与 REST 同源用例、写操作声明幂等与 scope、高风险操作要求 `confirm: true`；工具 `contract_version`/Skill `version` 按规范提升；不得在工具输出中返回网页正文全文、凭据或内部提示词。
- 日志与事件中避免高基数 ID 作为 Prometheus label；网页正文不入日志。

## 6. 安全底线

- 出站 URL 必须通过统一 Guard：仅 `http/https`，默认仅 80/443，解析结果与连接目标一致，重定向每跳重新校验，拒绝内网/环回/链路本地/云元数据地址，限制响应体与解压后大小。
- 网页内容进入任何模型前必须标记为不可信数据并放入数据区；检测到提示注入指令时隔离（quarantine）而非执行；模型输出中的选择器、URL、正则必须校验后才能生效。
- KB/Webhook 凭据只从 secret 存储解析；Webhook 必须校验签名、时间窗、幂等键；解析失败不得改变任务状态。
- 任何跨租户查询、KB 删除/重建、计划强制覆盖、DLQ 重放、凭据变更都必须鉴权并写审计。
- 服务间调用必须内网 mTLS 或短期服务令牌，并在每一层重新校验 `tenant_id`；MCP 调用在 Gateway 统一鉴权并校验工具级 `required_scopes`；`approve_plan`/`apply_plan_patch`/`delete_kb_document`/`create_knowledge_base` 必须人工确认（`confirm: true`）。
- 无头指纹浏览器 MCP 等外部 MCP 只能经 `FetchProvider` 白名单调用；URL 必须由 URL Guard 校验并固定 IP；禁止用其绕过登录/付费墙/验证码/访问控制；每次使用记录 `provider_config_hash` 与审计。
- 不提交真实 Token、Cookie、签名 URL、客户数据或真实网页正文到 Git、fixture 或日志；测试用本地镜像站点或脱敏样本。

## 7. 测试最低要求

- **URL Guard**：协议、私网、IPv6、十进制/八进制 IP、重定向跳转、DNS rebinding、端口、超限响应。
- **robots**：RFC 9309 用例（最长匹配、`*`/`$`、重定向、4xx/5xx、缓存 24h、大小上限）。
- **Frontier/调度**：租约过期恢复、重复投递去重、重试预算、按 host 限速、预算耗尽停止。
- **计划校验**：Schema 拒绝、选择器/正则样本校验、超范围/超预算拒绝、PlanPatch 只允许白名单操作、版本冻结。
- **提示注入**：恶意页面样本不得改变计划/调用工具/泄露系统提示；隔离路径可观测。
- **知识入库**：重复入库幂等、页面删除产生墓碑并从检索排除、入库失败重试不重复建文档、修订更新可追溯、删除后不再被召回。
- **内置知识库**：切片模板/父子切片/表格与代码不拆；混合检索（向量+全文/BM25）+ 融合重排；引用包含 source_url/heading_path/snapshot_id；删除后不再被召回；跨租户不可见。
- **AI 规范文件**：`python scripts/check-ai-surface.py` 通过；REST 与 MCP 工具同用例/同权限/同错误码的合同测试；Skill 中引用的工具名存在于 `tools/list`。
- **抓取 Transport**：`http`/`cli`/`headless_browser`/`fingerprint_browser_mcp`/`provider` 各自的超时、取消、失败回退与能力声明测试；MCP 浏览器工具白名单外调用被拒绝且可审计。
- **端到端**：本地镜像站点（静态/SPA/分页/大文件/慢响应/403/429/注入页）跑通一条完整闭环。
