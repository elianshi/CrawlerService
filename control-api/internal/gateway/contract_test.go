package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/elianshi/CrawlerService/control-api/internal/analysis"
	"github.com/elianshi/CrawlerService/control-api/internal/analysis/dryrun"
	"github.com/elianshi/CrawlerService/control-api/internal/analysis/validator"
	"github.com/elianshi/CrawlerService/control-api/internal/gateway/mcp"
	"github.com/elianshi/CrawlerService/control-api/internal/llm"
)

// quoteJSON 把字符串转为 JSON 字面量（含引号转义）。
func quoteJSON(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// mcpRPC 经 MCP server ServeHTTP 发一次 JSON-RPC 请求并解析响应
// （同 mcp_test.go rpcCall——mcp 包内部测试替身，gateway 包重声明）。
func mcpRPC(t *testing.T, srv *mcp.Server, method, params string) mcp.RPCResponse {
	t.Helper()
	body := `{"jsonrpc":"2.0","id":1,"method":` + quoteJSON(method) + `,"params":` + params + `}`
	req := httptest.NewRequest(http.MethodPost, "/mcp/control", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	var resp mcp.RPCResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	return resp
}

// T-P1-30 合同对拍测试：
//  1. REST ↔ MCP 同参数同结果/同错误码（get_plan / edit_plan / approve_plan
//     三工具）：同库状态、同用例层（analysis.Service）、同假池，两路各自走
//     自己的编解码层，断言错误码集合一致（REST error.code == MCP error.data.code；
//     成功路径响应键集合一致）。
//  2. tools/list ↔ 注册表 ↔ tools.json 三方一致性：tools/list 输出 ==
//     impls 注册表 == tools.json 条目（inputSchema 逐字段相等）；specs 根目录
//     tools.json 与 embed 副本同源（防漂移——常驻测试）。
//  3. SKILL.md 工具引用：specs/skills/site-to-crawl-plan/SKILL.md frontmatter
//     tools 引用的工具全部在 tools/list 输出中。
//
// 注意：GetPlan 的 REST 响应（gateway.PlanDetailResponse）与 MCP result
// （analysis.PlanDetail 直出）是同义不同形（gateway 侧为契约生成类型），
// 键集对比只对两路同形的位置进行——错误码对拍全覆盖；成功键集对拍
// 取 edit_plan / approve_plan（两路共用同一响应类型）。

// ── 对拍公共 fixture ─────────────────────────────────────────────────

// contractFixture 是一条 REST + MCP 双路共享的对拍夹具：
// 同一假池 + 同一 analysis/dryrun 服务实例 + 同一 router（REST /v1 与
// MCP /mcp/control 同挂），保证两路差异只可能来自各自编解码层。
type contractFixture struct {
	router http.Handler
	pool   *contractPool
}

func newContractFixture(t *testing.T, pool *contractPool) *contractFixture {
	t.Helper()
	deps := newTestDeps()
	analysisSvc := analysis.NewService(pool, nil)
	// 计划 schema 复检器（main.go 装配同口径：embed schema 注入）——
	// EditPlan 成功路径校验必需，nil 会漏检。
	schemaRaw, serr := llm.SchemaForTask("plan_draft")
	require.NoError(t, serr)
	sv, verr := validator.NewSchemaValidator(schemaRaw)
	require.NoError(t, verr)
	analysisSvc.WithPlanValidator(sv)
	dryRunSvc := dryrun.NewService(pool, nil, nil, nil, nil, discardLogger())
	mcpServer, err := mcp.NewServerDefault(analysisSvc, dryRunSvc, discardLogger())
	require.NoError(t, err)
	deps.Analyses = analysisSvc
	deps.Plans = analysisSvc
	deps.PlanDryRuns = dryRunSvc
	deps.PlanEditor = analysisSvc
	deps.PlanRevisions = analysisSvc
	deps.PlanApprovals = analysisSvc
	deps.PlanRejecters = analysisSvc
	deps.MCP = mcpServer
	return &contractFixture{router: NewRouter(deps), pool: pool}
}

// fresh 重建同形夹具（同 pool 行序列副本）：对拍两路各自消耗行序列，
// 共享池会因 REST 先取行使 MCP 侧错位（404）——每条路径拿自己的夹具。
func (f *contractFixture) fresh(t *testing.T) *contractFixture {
	t.Helper()
	rows := make([]pgx.Row, len(f.pool.rows))
	copy(rows, f.pool.rows)
	return newContractFixture(t, &contractPool{rows: rows})
}

// rest 走 REST 路径（Bearer tok_abc = key_1，含全部 scope 与 mcp:approve）。
func (f *contractFixture) rest(t *testing.T, method, path, body string) (int, map[string]any) {
	t.Helper()
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, path, nil)
	} else {
		r = httptest.NewRequest(method, path, strings.NewReader(body))
	}
	r.Header.Set("Authorization", "Bearer tok_abc")
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	f.router.ServeHTTP(rec, r)
	var out map[string]any
	if rec.Body.Len() > 0 {
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	}
	return rec.Code, out
}

// mcpCall 走 MCP tools/call，返回 result 与 error.data（错误码载体）。
func (f *contractFixture) mcpCall(t *testing.T, tool string, args map[string]any) (map[string]any, map[string]any) {
	t.Helper()
	b, err := json.Marshal(args)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/mcp/control",
		strings.NewReader(mcpBody("tools/call", `{"name":`+quoteJSON(tool)+`,"arguments":`+string(b)+`}`)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer tok_abc")
	rec := httptest.NewRecorder()
	f.router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code) // JSON-RPC 恒 200
	var resp struct {
		Result map[string]any `json:"result"`
		Error  *struct {
			Code int            `json:"code"`
			Data map[string]any `json:"data"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	var data map[string]any
	if resp.Error != nil {
		data = resp.Error.Data
	}
	return resp.Result, data
}

// restWithPool 已并入 contractFixture.fresh（见上）——为第二条路径重建
// 同形夹具（共享行序列会因两次 QueryRow 各取一行而错位；每条路径拿
// 自己的假池副本，行序列相同）。

// ── 假池与行（gateway 测试包重声明；同 mcp_test.go 夹具形状）──────────

// contractPool 是 analysis.Querier 替身：QueryRow 按预置行序列返回，
// Query 恒空（样本/修订列表两路同走——空集不区分）。
type contractPool struct {
	rows []pgx.Row
	idx  int
}

func (p *contractPool) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, nil
}

func (p *contractPool) QueryRow(context.Context, string, ...any) pgx.Row {
	if p.idx < len(p.rows) {
		r := p.rows[p.idx]
		p.idx++
		return r
	}
	return &contractErrRow{}
}

func (p *contractPool) Query(context.Context, string, ...any) (pgx.Rows, error) {
	// 空集行（sampleEditRow 迭代恒 0 行；EditPlan 成功路径需非 nil Rows）。
	return &contractEmptyRows{}, nil
}

// contractEmptyRows 是空集 pgx.Rows（Next 恒 false；Query 恒空用）。
type contractEmptyRows struct{}

func (*contractEmptyRows) Close()                                       {}
func (*contractEmptyRows) CommandTag() pgconn.CommandTag                { return pgconn.CommandTag{} }
func (*contractEmptyRows) FieldDescriptions() []pgconn.FieldDescription { return nil }
func (*contractEmptyRows) RawValues() [][]byte                          { return nil }
func (*contractEmptyRows) Conn() *pgx.Conn                              { return nil }
func (*contractEmptyRows) Values() ([]any, error)                       { return nil, nil }
func (*contractEmptyRows) Next() bool                                   { return false }
func (*contractEmptyRows) Err() error                                   { return nil }
func (*contractEmptyRows) Scan(...any) error                            { return nil }
func (*contractEmptyRows) TypeMap() *pgtype.Map                         { return nil }

// contractErrRow 固定 ErrNoRows（行耗尽 → 404 路径）。
type contractErrRow struct{}

func (*contractErrRow) Scan(...any) error { return pgx.ErrNoRows }

// contractEditRow 是 EditPlan/ApprovePlan 步骤 2 的 6 列行。
type contractEditRow struct {
	analysisID string
	version    int
	status     string
	planJSON   []byte
	entryURL   string
	options    []byte
}

func (r *contractEditRow) Scan(dest ...any) error {
	*dest[0].(*string) = r.analysisID
	*dest[1].(*int) = r.version
	*dest[2].(*string) = r.status
	*dest[3].(*[]byte) = r.planJSON
	*dest[4].(*string) = r.entryURL
	*dest[5].(*[]byte) = r.options
	return nil
}

// contractDryRow 是 2 列干跑行（status, checks）。
type contractDryRow struct {
	status string
	checks []byte
}

func (r *contractDryRow) Scan(dest ...any) error {
	*dest[0].(*string) = r.status
	*dest[1].(*[]byte) = r.checks
	return nil
}

// contractSeq 按序返回行（mcpPool.QueryRow 同款）。
func contractSeq(rows ...pgx.Row) *contractPool {
	return &contractPool{rows: rows}
}

// ── 1. REST ↔ MCP 对拍 ───────────────────────────────────────────────

// TestContract_REST_MCP_GetPlan_NotFound 对拍 get_plan 错误路径：
// 假池无行 → REST 404 与 MCP error.data.code 同为 not_found
// （用例层 message=plan_not_found；tools.json error_codes 集合含 not_found）。
func TestContract_REST_MCP_GetPlan_NotFound(t *testing.T) {
	f := newContractFixture(t, &contractPool{})

	status, restBody := f.rest(t, http.MethodGet, "/v1/plans/pl_missing", "")
	result, data := f.fresh(t).mcpCall(t, "get_plan", map[string]any{"plan_id": "pl_missing"})

	require.Equal(t, http.StatusNotFound, status)
	require.Nil(t, result)
	require.NotNil(t, data)
	restCode := restBody["error"].(map[string]any)["code"]
	assert.Equal(t, restCode, data["code"], "错误码两路不一致")
	assert.Equal(t, "not_found", restCode)
	assert.Equal(t, "plan_not_found", restBody["error"].(map[string]any)["message"])
}

// TestContract_REST_MCP_ApprovePlan_PlanNotValidated 对拍 approve_plan
// 错误路径：计划 status=draft（非 validated）→ REST 409 与 MCP error.data.code
// 同为 plan_not_validated（同 base_version=1 两路参数）。
func TestContract_REST_MCP_ApprovePlan_PlanNotValidated(t *testing.T) {
	f := newContractFixture(t, contractSeq(
		&contractEditRow{analysisID: "an_1", version: 1, status: "draft",
			planJSON: []byte(`{}`), entryURL: "https://example.com"},
	))

	status, restBody := f.rest(t, http.MethodPost, "/v1/plans/pl_1/approve", `{"base_version":1}`)
	result, data := f.fresh(t).mcpCall(t, "approve_plan",
		map[string]any{"plan_id": "pl_1", "base_version": 1, "confirm": true})

	require.Equal(t, http.StatusConflict, status)
	require.Nil(t, result)
	require.NotNil(t, data)
	restCode := restBody["error"].(map[string]any)["code"]
	assert.Equal(t, restCode, data["code"], "错误码两路不一致")
	assert.Equal(t, "plan_not_validated", restCode)
}

// TestContract_REST_MCP_ApprovePlan_VersionConflict 对拍 approve_plan
// 乐观锁路径：base_version(9) ≠ 当前版本(1) → 两路同为 plan_version_conflict。
func TestContract_REST_MCP_ApprovePlan_VersionConflict(t *testing.T) {
	f := newContractFixture(t, contractSeq(
		&contractEditRow{analysisID: "an_1", version: 1, status: "validated",
			planJSON: []byte(`{}`), entryURL: "https://example.com"},
	))

	status, restBody := f.rest(t, http.MethodPost, "/v1/plans/pl_1/approve", `{"base_version":9}`)
	result, data := f.fresh(t).mcpCall(t, "approve_plan",
		map[string]any{"plan_id": "pl_1", "base_version": 9, "confirm": true})

	require.Equal(t, http.StatusConflict, status)
	require.Nil(t, result)
	require.NotNil(t, data)
	restCode := restBody["error"].(map[string]any)["code"]
	assert.Equal(t, restCode, data["code"], "错误码两路不一致")
	assert.Equal(t, "plan_version_conflict", restCode)
}

// TestContract_REST_MCP_ApprovePlan_Success 对拍 approve_plan 成功路径：
// validated + dry_runs passed + base_version=1 → 两路 200 且响应键集合
// 一致（{plan_id, version, status}——两路共用 DecisionResponse 类型）。
func TestContract_REST_MCP_ApprovePlan_Success(t *testing.T) {
	f := newContractFixture(t, contractSeq(
		&contractEditRow{analysisID: "an_1", version: 1, status: "validated",
			planJSON: []byte(`{}`), entryURL: "https://example.com"},
		&contractDryRow{status: "passed", checks: []byte(`[]`)},
	))

	status, restBody := f.rest(t, http.MethodPost, "/v1/plans/pl_1/approve", `{"base_version":1}`)
	result, data := f.fresh(t).mcpCall(t, "approve_plan",
		map[string]any{"plan_id": "pl_1", "base_version": 1, "confirm": true})

	require.Nil(t, data)
	require.NotNil(t, result)
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, keySet(restBody), keySet(result), "成功响应键集合两路不一致")
	assert.Len(t, restBody, 3) // 恰为 {plan_id, version, status}
	assert.EqualValues(t, 1, restBody["version"])
	assert.Equal(t, "approved", restBody["status"])
}

// editPlanJSON 是过校验的计划（plan_draft schema 全量形状；compliance 需
// respect_robots=true；page_archetypes 空 → yield_threshold 跳过；budget
// 与编辑后 5 一致通过——编辑把 max_pages 改为 5）。
const editPlanJSON = `{
  "plan_schema_version": "1.0",
  "scope": {
    "seeds": ["https://example.com/"],
    "allowed_hosts": ["example.com"],
    "include_patterns": [], "exclude_patterns": [], "url_templates": [],
    "max_depth": 4, "max_pages": 10, "max_bytes": 104857600,
    "content_types": ["text/html"], "languages": [],
    "respect_robots": true, "include_attachments": false
  },
  "strategy": {
    "default_fetch": {"mode": "http", "browser_fallback": true},
    "per_host": {"concurrency": 1, "delay_ms": 1000, "max_rps": 1.0},
    "timeouts": {"connect_ms": 5000, "read_ms": 20000, "total_ms": 60000},
    "retries": {"max_attempts": 3, "backoff_base_ms": 500, "max_backoff_ms": 30000,
      "retry_statuses": [408, 429, 500], "respect_retry_after": true},
    "pagination": {"enabled": false, "patterns": []},
    "extraction": {"default_engine": "trafilatura",
      "llm_fallback": {"enabled": false, "max_page_ratio": 0.05, "max_cost_ratio": 0.1}},
    "dedup": {"near_dup_threshold": 0.92, "simhash_bits": 64},
    "change_detection": {"etag": true, "last_modified": true, "content_hash": true, "sitemap_lastmod": true}
  },
  "page_archetypes": [
    {"id": "doc", "name": "文档页",
     "match": {"url_patterns": ["/docs/**"]},
     "sample_urls": ["https://docs.example.com/docs/a", "https://docs.example.com/docs/b"],
     "fetch": {"mode": "http", "browser_fallback": true},
     "extract": {"engine": "trafilatura", "selectors": {"content": "main article"}, "remove_selectors": []},
     "expected_yield": {"min_chars": 300, "quality_floor": 0.6},
     "priority_weight": 0.9, "confidence": 0.85}
  ],
  "knowledge": {
    "knowledge_base_id": null, "kb_connection_id": null, "document_grouping": "page",
    "chunking": {"strategy": "structure", "max_tokens": 500, "overlap_tokens": 0,
      "parent_child": true, "keep_tables_whole": true, "keep_code_whole": true},
    "contextualization": {"enabled": true, "mode": "llm", "max_prefix_tokens": 100},
    "enrichment": {"summary": false, "keywords": true, "qa": false, "entities": false},
    "metadata_map": {}
  },
  "budget": {"max_pages": 10, "max_bytes": 104857600, "max_duration_sec": 3600,
    "max_llm_cost_micros": 200000, "max_llm_calls": 60},
  "stopping": {"rules": [], "saturation": {"metric": "novelty", "window_pages": 30,
    "threshold": 0.15, "min_pages": 50}},
  "recrawl": {"enabled": false, "default_interval_hours": 168, "min_interval_hours": 24,
    "max_interval_hours": 720, "change_signals": ["etag"], "max_pages_per_round_ratio": 0.3},
  "rationale": "test rationale",
  "confidence": 0.8,
  "evidence": [], "risks": [], "unknowns": []
}`

// editFixture 构造 edit_plan 对拍夹具（同 plan 行两路共用；QueryRow 序列：
// [0] 当前版本行（两路各自第一步）[1] 编辑后 dry_runs 无行（ErrNoRows）。
func editFixture(t *testing.T) *contractFixture {
	return newContractFixture(t, contractSeq(
		&contractEditRow{analysisID: "an_1", version: 1, status: "draft",
			planJSON: []byte(editPlanJSON), entryURL: "https://example.com"},
	))
}

const editRequestBody = `{"base_version":1,"note":"收紧预算","edits":[{"op":"set","path":"/scope/max_pages","value":5}]}`

// TestContract_REST_MCP_EditPlan_Success 对拍 edit_plan 成功路径：
// 白名单编辑 + 过校验 → 两路 200 且响应键集合一致（{plan_id, version,
// status, requires_dry_run}——两路共用 EditPlanResponse 类型）。
func TestContract_REST_MCP_EditPlan_Success(t *testing.T) {
	restF := editFixture(t)
	status, restBody := restF.rest(t, http.MethodPatch, "/v1/plans/pl_1", editRequestBody)

	mcpF := editFixture(t)
	result, data := mcpF.mcpCall(t, "edit_plan", map[string]any{
		"plan_id":      "pl_1",
		"base_version": 1,
		"note":         "收紧预算",
		"edits":        []any{map[string]any{"op": "set", "path": "/scope/max_pages", "value": 5}},
	})

	require.Nil(t, data)
	require.NotNil(t, result)
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, keySet(restBody), keySet(result), "成功响应键集合两路不一致")
	assert.Len(t, restBody, 4) // 恰为 {plan_id, version, status, requires_dry_run}
	assert.Equal(t, "draft", restBody["status"])
	assert.Equal(t, true, restBody["requires_dry_run"])
	assert.EqualValues(t, 2, restBody["version"]) // base+1
}

// TestContract_REST_MCP_EditPlan_PlanNotFound 对拍 edit_plan 错误路径：
// 假池无行 → 两路同为 not_found。
func TestContract_REST_MCP_EditPlan_PlanNotFound(t *testing.T) {
	f := newContractFixture(t, &contractPool{})

	status, restBody := f.rest(t, http.MethodPatch, "/v1/plans/pl_missing", editRequestBody)
	result, data := f.fresh(t).mcpCall(t, "edit_plan", map[string]any{
		"plan_id":      "pl_missing",
		"base_version": 1,
		"edits":        []any{map[string]any{"op": "set", "path": "/scope/max_pages", "value": 5}},
	})

	require.Equal(t, http.StatusNotFound, status)
	require.Nil(t, result)
	require.NotNil(t, data)
	restCode := restBody["error"].(map[string]any)["code"]
	assert.Equal(t, restCode, data["code"], "错误码两路不一致")
	assert.Equal(t, "not_found", restCode)
}

// ── 2. 三方一致性 ─────────────────────────────────────────────────────

// TestContract_ToolsListEqualsRegistryEqualsToolsJSON：
// tools/list 输出 == impls 注册表 == tools.json 条目（inputSchema 逐字段
// 相等）；specs 根目录 tools.json 与 embed 副本字节一致（防漂移常驻）。
func TestContract_ToolsListEqualsRegistryEqualsToolsJSON(t *testing.T) {
	srv, err := mcp.NewServerDefault(analysis.NewService(&contractPool{}, nil),
		dryrun.NewService(&contractPool{}, nil, nil, nil, nil, discardLogger()), discardLogger())
	require.NoError(t, err)

	// tools/list 输出
	resp := mcpRPC(t, srv, "tools/list", `{}`)
	require.Nil(t, resp.Error)
	result, ok := resp.Result.(map[string]any)
	require.True(t, ok)
	listTools, ok := result["tools"].([]any)
	require.True(t, ok)

	// tools.json（embed 副本；测试 cwd 为 internal/gateway）
	specBytes := readToolsJSON(t, "mcp/tools.json")
	var spec struct {
		Tools []struct {
			Name        string          `json:"name"`
			InputSchema json.RawMessage `json:"input_schema"`
		} `json:"tools"`
	}
	require.NoError(t, json.Unmarshal(specBytes, &spec))

	// impls 注册表（byNameMap 导出名集合；构造失败即工具名漂移）
	impls, err := mcp.NewImpls(analysis.NewService(&contractPool{}, nil),
		dryrun.NewService(&contractPool{}, nil, nil, nil, nil, discardLogger()))
	require.NoError(t, err)
	registryNames := map[string]bool{}
	for name := range impls.RegistryNames() {
		registryNames[name] = true
	}

	// 三方数量一致：tools/list 与注册表都是 6 个已实现工具；tools.json
	// 收录 28 个工具条目（P1 6 个 + 规划其余），对拍只覆盖 6 个实现工具。
	require.Len(t, listTools, 6, "tools/list 恰好 6 个已实现工具")
	require.Len(t, registryNames, 6, "注册表恰好 6 个")
	require.GreaterOrEqual(t, len(spec.Tools), 6, "tools.json 至少收录 6 个实现工具")

	// inputSchema 逐字段相等（tools/list == tools.json），且注册表名集合
	// == tools/list 名集合（tools.json 的 6 个实现工具 ⊆ 注册表）。
	// tools/list 经 JSON 传输，inputSchema 解码为任意 JSON 值——重新
	// marshal 后与 tools.json 原文比较。
	byName := map[string]json.RawMessage{}
	for _, tl := range listTools {
		m := tl.(map[string]any)
		raw, err := json.Marshal(m["inputSchema"])
		require.NoError(t, err)
		require.NotNil(t, m["inputSchema"], "tools/list 缺 inputSchema")
		byName[m["name"].(string)] = raw
	}
	for name := range byName {
		require.True(t, registryNames[name], "工具 %q 在 tools/list 但不在注册表", name)
	}
	seen := map[string]bool{}
	for _, st := range spec.Tools {
		if !registryNames[st.Name] {
			continue // 规划中的其余工具（未实现）不参与对拍
		}
		seen[st.Name] = true
		listSchema, ok := byName[st.Name]
		require.True(t, ok, "工具 %q 在 tools.json 但不在 tools/list", st.Name)
		assert.True(t, jsonEqRaw(listSchema, st.InputSchema),
			"工具 %q inputSchema 不一致：\n tools/list: %s\n tools.json: %s", st.Name, listSchema, st.InputSchema)
	}
	assert.Len(t, seen, 6, "tools.json 收录的 6 个实现工具应全部在注册表中")

	// specs 根目录 tools.json 与 embed 副本一致（防漂移）
	repoBytes := readToolsJSON(t, "../../../specs/mcp/tools.json")
	assert.True(t, jsonEqRaw(repoBytes, specBytes), "specs/mcp/tools.json 与 embed 副本漂移")
}

// readToolsJSON 读 tools.json 原文。
func readToolsJSON(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	return b
}

// jsonEqRaw 以 JSON 语义比较（marshal 规范化后比较字符串）。
func jsonEqRaw(a, b []byte) bool {
	var av, bv any
	if err := json.Unmarshal(a, &av); err != nil {
		return false
	}
	if err := json.Unmarshal(b, &bv); err != nil {
		return false
	}
	ab, _ := json.Marshal(av)
	bb, _ := json.Marshal(bv)
	return string(ab) == string(bb)
}

// keySet 取 map 键集合（排序，用于相等断言）。
func keySet(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sortStrings(out)
	return out
}

// sortStrings 原地升序排序。
func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

// ── 3. SKILL.md 工具引用 ──────────────────────────────────────────────

// TestContract_SKILLToolRefsInToolsList：
// specs/skills/site-to-crawl-plan/SKILL.md frontmatter tools 引用的工具
// 全部出现在 tools/list 输出中（防 SKILL 引用已删/改名工具）。
func TestContract_SKILLToolRefsInToolsList(t *testing.T) {
	content, err := os.ReadFile("../../../specs/skills/site-to-crawl-plan/SKILL.md")
	require.NoError(t, err)
	re := regexp.MustCompile(`(?m)^tools:\s*\[([^\]]*)\]`)
	m := re.FindSubmatch(content)
	require.NotNil(t, m, "SKILL.md frontmatter 缺 tools: [...] 行")
	skillTools := splitToolList(string(m[1]))
	require.NotEmpty(t, skillTools)

	srv, err := mcp.NewServerDefault(analysis.NewService(&contractPool{}, nil),
		dryrun.NewService(&contractPool{}, nil, nil, nil, nil, discardLogger()), discardLogger())
	require.NoError(t, err)
	resp := mcpRPC(t, srv, "tools/list", `{}`)
	require.Nil(t, resp.Error)
	result, ok := resp.Result.(map[string]any)
	require.True(t, ok)
	listTools, ok := result["tools"].([]any)
	require.True(t, ok)
	available := map[string]bool{}
	for _, tl := range listTools {
		available[tl.(map[string]any)["name"].(string)] = true
	}
	for _, name := range skillTools {
		assert.True(t, available[name], "SKILL.md 引用工具 %q 不在 tools/list", name)
	}
}

// splitToolList 拆分逗号分隔工具名列表（去空白/空项）。
func splitToolList(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}
