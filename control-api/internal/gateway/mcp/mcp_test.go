package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/elianshi/CrawlerService/control-api/internal/analysis"
	"github.com/elianshi/CrawlerService/control-api/internal/analysis/dryrun"
)

// ── 测试替身（fakePool 经 analysis 包同型结构在 mcp 包内重声明——
// mcp 不 import analysis 测试文件；行类型仅本包用）──────────────────

// mcpPool 是 analysis.Querier 替身（exec 记录 + QueryRow 序列）。
type mcpPool struct {
	execErr  error
	row      pgx.Row
	rows     pgx.Rows
	executed []execRec
	lastSQL  string
}

type execRec struct {
	sql  string
	args []any
}

func (f *mcpPool) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	f.executed = append(f.executed, execRec{sql: sql, args: args})
	if f.execErr != nil {
		return pgconn.CommandTag{}, f.execErr
	}
	return pgconn.CommandTag{}, nil
}

func (f *mcpPool) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	f.lastSQL = sql
	if rs, ok := f.row.(*mcpRowSeq); ok {
		return rs.next()
	}
	if f.row != nil {
		return f.row
	}
	return &errRow{err: pgx.ErrNoRows}
}

func (f *mcpPool) Query(_ context.Context, _ string, _ ...any) (pgx.Rows, error) {
	return f.rows, nil
}

// mcpRowSeq 按序返回行（同 analysis 包 rowSeq）。
type mcpRowSeq struct {
	rows []pgx.Row
	idx  int
}

func (r *mcpRowSeq) next() pgx.Row {
	if r.idx >= len(r.rows) {
		return &errRow{err: pgx.ErrNoRows}
	}
	row := r.rows[r.idx]
	r.idx++
	return row
}

func (r *mcpRowSeq) Scan(_ ...any) error { return pgx.ErrNoRows }

// mcpEditRow 是 EditPlan 步骤 2 的 6 列行。
type mcpEditRow struct {
	analysisID string
	version    int
	status     string
	planJSON   []byte
	entryURL   string
	options    any
}

func (r *mcpEditRow) Scan(dest ...any) error {
	*dest[0].(*string) = r.analysisID
	*dest[1].(*int) = r.version
	*dest[2].(*string) = r.status
	*dest[3].(*[]byte) = r.planJSON
	*dest[4].(*string) = r.entryURL
	if r.options != nil {
		*dest[5].(*[]byte) = r.options.([]byte)
	}
	return nil
}

// mcpDryRow 是 2 列干跑行（status, checks jsonb）。
type mcpDryRow struct {
	status string
	checks []byte
}

func (r *mcpDryRow) Scan(dest ...any) error {
	*dest[0].(*string) = r.status
	if r.checks != nil {
		*dest[1].(*[]byte) = r.checks
	}
	return nil
}

// mcpOneColRow 单列行。
type mcpOneColRow struct{ v any }

func (r *mcpOneColRow) Scan(dest ...any) error {
	switch d := dest[0].(type) {
	case *string:
		if s, ok := r.v.(string); ok {
			*d = s
		}
	case *int64:
		if n, ok := r.v.(int64); ok {
			*d = n
		}
	case *int:
		if n, ok := r.v.(int); ok {
			*d = n
		}
	case *[]byte:
		if b, ok := r.v.([]byte); ok {
			*d = b
		}
	}
	return nil
}

// mcpErrRow 固定错误行。
type mcpErrRow struct{ err error }

func (e *mcpErrRow) Scan(...any) error { return e.err }

// mcpAuditRec 记录 MCPAudit 行（auditStore 替身）。
type mcpAuditRec struct {
	infos []analysis.MCPUauditInfo
}

func (a *mcpAuditRec) MCPAudit(_ context.Context, info analysis.MCPUauditInfo) error {
	a.infos = append(a.infos, info)
	return nil
}

// newMCPTestServer 构造测试 MCP 端点（audit 替身可选注入）。
func newMCPTestServer(t *testing.T, pool analysis.Querier, audit *mcpAuditRec) *Server {
	t.Helper()
	// dryrun.Service 传 nil（mcp 包测试不走 dry_run_plan 工具——
	// dry_run 工具的行为经 analysis/dryrun 包测试覆盖）。
	srv, err := NewServerDefault(analysis.NewService(pool, nil),
		dryrun.NewService(pool, nil, nil, nil, nil, nil), nil)
	require.NoError(t, err)
	if audit != nil {
		srv = srv.WithAudit(audit)
	}
	return srv
}

// rpcCall 发一次 JSON-RPC 请求并解析响应。
func rpcCall(t *testing.T, srv *Server, method string, params string) rpcResponse {
	t.Helper()
	body := `{"jsonrpc":"2.0","id":1,"method":` + jsonStr(method) +
		`,"params":` + params + `}`
	req := httptest.NewRequest(http.MethodPost, "/mcp/control", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	var resp rpcResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	return resp
}

func jsonStr(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// authedCtx 注入 principal（scope 门禁测试用）。
func authedCtx(t *testing.T, scopes ...string) context.Context {
	t.Helper()
	ctx := WithPrincipal(context.Background(), "t1", "key_1", scopes)
	ctx = WithTenantRequest(ctx, "t1", "req_1")
	return ctx
}

// callTool 经 ServeHTTP 调工具（带鉴权 ctx）。
func callTool(t *testing.T, srv *Server, ctx context.Context, name string, args string) rpcResponse {
	t.Helper()
	params := `{"name":` + jsonStr(name) + `,"arguments":` + args + `}`
	body := `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":` + params + `}`
	req := httptest.NewRequest(http.MethodPost, "/mcp/control", strings.NewReader(body)).WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	var resp rpcResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	return resp
}

// ── initialize ───────────────────────────────────────────────────────

func TestServer_Initialize(t *testing.T) {
	srv := newMCPTestServer(t, &mcpPool{}, nil)
	resp := rpcCall(t, srv, "initialize", `{}`)
	require.Nil(t, resp.Error)
	result, ok := resp.Result.(map[string]any)
	require.True(t, ok)
	for _, k := range []string{"protocolVersion", "serverInfo", "capabilities"} {
		assert.Contains(t, result, k, "initialize 响应缺键 %s", k)
	}
	assert.Equal(t, "2025-06-18", result["protocolVersion"])
	si := result["serverInfo"].(map[string]any)
	assert.Equal(t, "crawler-control", si["name"])
	caps := result["capabilities"].(map[string]any)
	assert.Contains(t, caps, "tools")
}

// ── tools/list ───────────────────────────────────────────────────────

func TestServer_ToolsList_ExactlySix(t *testing.T) {
	srv := newMCPTestServer(t, &mcpPool{}, nil)
	resp := rpcCall(t, srv, "tools/list", `{}`)
	require.Nil(t, resp.Error)
	result, ok := resp.Result.(map[string]any)
	require.True(t, ok)
	tools, ok := result["tools"].([]any)
	require.True(t, ok)
	require.Len(t, tools, 6, "恰好 6 个已实现工具")
	names := make([]string, 0, 6)
	for _, item := range tools {
		m := item.(map[string]any)
		names = append(names, m["name"].(string))
		// 键集与 tools.json 一致（inputSchema 透传）
		assert.Contains(t, m, "inputSchema")
		assert.Contains(t, m, "name")
	}
	assert.Equal(t, []string{
		"analyze_site", "get_analysis", "get_plan",
		"edit_plan", "dry_run_plan", "approve_plan",
	}, names)
}

func TestServer_ToolsList_UnimplementedSkipped(t *testing.T) {
	// crawl_site 等 23 个未实现工具不出现。
	srv := newMCPTestServer(t, &mcpPool{}, nil)
	resp := rpcCall(t, srv, "tools/list", `{}`)
	result, _ := resp.Result.(map[string]any)
	tools, _ := result["tools"].([]any)
	for _, item := range tools {
		m := item.(map[string]any)
		assert.NotEqual(t, "crawl_site", m["name"])
		assert.NotEqual(t, "kb_ask", m["name"])
	}
}

// ── tools/call：错误码与 REST 同码 ───────────────────────────────────

func TestServer_ToolCall_PlanNotFound(t *testing.T) {
	srv := newMCPTestServer(t, &mcpPool{}, nil)
	resp := callTool(t, srv, authedCtx(t, "analysis:read", "analysis:write", "mcp:approve"),
		"get_plan", `{"plan_id":"pl_missing"}`)
	require.NotNil(t, resp.Error)
	assert.Equal(t, rpcInvalidRequest, resp.Error.Code)
	data, ok := resp.Error.Data.(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "not_found", data["code"])
}

func TestServer_ToolCall_PlanNotValidated(t *testing.T) {
	// approve_plan 对 draft 计划 → plan_not_validated（与 REST 同码）。
	pool := &mcpPool{row: &mcpRowSeq{rows: []pgx.Row{
		&mcpEditRow{analysisID: "an_x", version: 2, status: "draft",
			planJSON: []byte(`{}`), entryURL: "https://x.example.com/"},
		&mcpDryRow{status: "passed", checks: []byte(`[]`)},
	}}}
	srv := newMCPTestServer(t, pool, nil)
	resp := callTool(t, srv, authedCtx(t, "mcp:approve"),
		"approve_plan", `{"plan_id":"pl_x","base_version":2,"confirm":true}`)
	require.NotNil(t, resp.Error)
	data, _ := resp.Error.Data.(map[string]any)
	assert.Equal(t, "plan_not_validated", data["code"])
}

func TestServer_ToolCall_ScopeDenied(t *testing.T) {
	srv := newMCPTestServer(t, &mcpPool{}, nil)
	// key 无 mcp:approve → 403 forbidden（信封 code 同 REST RequireScope）。
	resp := callTool(t, srv, authedCtx(t, "analysis:read", "analysis:write"),
		"approve_plan", `{"plan_id":"pl_x","base_version":2,"confirm":true}`)
	require.NotNil(t, resp.Error)
	data, _ := resp.Error.Data.(map[string]any)
	assert.Equal(t, "forbidden", data["code"])
}

func TestServer_ToolCall_ConfirmRequired(t *testing.T) {
	// confirm 缺省 → schema 校验拒（required: confirm）→ invalid_params；
	// confirm:false → 工具层兜底拒（403 forbidden，人工确认）。
	srv := newMCPTestServer(t, &mcpPool{}, nil)
	// confirm 缺省 → schema 校验拒（required: confirm）→ invalid_params。
	resp := callTool(t, srv, authedCtx(t, "mcp:approve"),
		"approve_plan", `{"plan_id":"pl_x","base_version":2}`)
	require.NotNil(t, resp.Error)
	assert.Equal(t, rpcInvalidParams, resp.Error.Code)

	// confirm:false → const:true 校验拒（同样 invalid_params——工具层
	// 兜底分支见 callApprovePlan 注释，正常路径不触达）。
	resp = callTool(t, srv, authedCtx(t, "mcp:approve"),
		"approve_plan", `{"plan_id":"pl_x","base_version":2,"confirm":false}`)
	require.NotNil(t, resp.Error)
	assert.Equal(t, rpcInvalidParams, resp.Error.Code)
}

func TestServer_ToolCall_InvalidArguments(t *testing.T) {
	// input_schema 校验失败（get_analysis 缺 analysis_id）。
	srv := newMCPTestServer(t, &mcpPool{}, nil)
	resp := callTool(t, srv, authedCtx(t, "analysis:read"), "get_analysis", `{}`)
	require.NotNil(t, resp.Error)
	assert.Equal(t, rpcInvalidParams, resp.Error.Code)
}

func TestServer_ToolCall_UnimplementedTool(t *testing.T) {
	srv := newMCPTestServer(t, &mcpPool{}, nil)
	resp := callTool(t, srv, authedCtx(t, "analysis:read"), "crawl_site", `{}`)
	require.NotNil(t, resp.Error)
	assert.Equal(t, rpcMethodNotFound, resp.Error.Code)
}

// ── tools/call：approve_plan 成功 + 审计 ─────────────────────────────

func TestServer_ToolCall_ApproveOkAndAudit(t *testing.T) {
	pool := &mcpPool{row: &mcpRowSeq{rows: []pgx.Row{
		&mcpEditRow{analysisID: "an_x", version: 2, status: "validated",
			planJSON: []byte(`{}`), entryURL: "https://x.example.com/"},
		&mcpDryRow{status: "passed", checks: []byte(`[]`)},
		&mcpOneColRow{v: int64(0)},
	}}}
	audit := &mcpAuditRec{}
	srv := newMCPTestServer(t, pool, audit)
	resp := callTool(t, srv, authedCtx(t, "mcp:approve"),
		"approve_plan", `{"plan_id":"pl_x","base_version":2,"confirm":true,"note":"mcp 冒烟"}`)
	require.Nil(t, resp.Error)
	result, ok := resp.Result.(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "pl_x", result["plan_id"])
	assert.EqualValues(t, 2, result["version"])
	assert.Equal(t, "approved", result["status"])

	// 审计行：action=mcp.approve_plan（tools/call 成功后一条）
	require.Len(t, audit.infos, 1)
	info := audit.infos[0]
	assert.Equal(t, "mcp.approve_plan", info.Action)
	assert.Equal(t, "crawl_plan", info.SubjectKind)
	assert.Equal(t, "pl_x", info.SubjectID)
	assert.Equal(t, "key_1", info.Actor)
	assert.Equal(t, "req_1", info.RequestID)
	assert.Equal(t, "mcp", info.Details["channel"])
	assert.Equal(t, "mcp 冒烟", info.Details["note"])
	// 用例层 plan.approved 审计也在（REST 审计行同表）——mcp 包 audit
	// 替身只记 MCPAudit；plan.approved 行经 fakePool 落库（见 analysis 测试）。
	var upd bool
	for _, e := range pool.executed {
		if strings.Contains(e.sql, "UPDATE control.crawl_plans") {
			upd = true
		}
	}
	assert.True(t, upd, "批准 UPDATE 应已执行")
}

// ── tools/call：analyze_site（guard 跳过 = nil client）───────────────

func TestServer_ToolCall_AnalyzeSite(t *testing.T) {
	pool := &mcpPool{}
	srv := newMCPTestServer(t, pool, nil)
	resp := callTool(t, srv, authedCtx(t, "analysis:write"),
		"analyze_site", `{"url":"https://x.example.com/","intent":"测试"}`)
	require.Nil(t, resp.Error)
	result, ok := resp.Result.(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "queued", result["status"])
	assert.NotEmpty(t, result["analysis_id"])
	// 审计：action=mcp.analyze_site + subject_kind=analysis + subject_id=url
	// （audit 未注入——此测试不查；查审计见 ApproveOkAndAudit）
	var ins bool
	for _, e := range pool.executed {
		if strings.Contains(e.sql, "INSERT INTO control.analyses") {
			ins = true
		}
	}
	assert.True(t, ins, "分析 INSERT 应已执行")
}

func TestServer_ToolCall_AnalyzeSiteInvalidURL(t *testing.T) {
	pool := &mcpPool{}
	srv := newMCPTestServer(t, pool, nil)
	// "x.example.com"（无 scheme）过 schema format:uri（RFC 3986 相对
	// 引用合法）→ 用例层 URL 校验拒（invalid_request）。
	resp := callTool(t, srv, authedCtx(t, "analysis:write"),
		"analyze_site", `{"url":"x.example.com"}`)
	require.NotNil(t, resp.Error)
	// schema 校验层拒（format: uri 要求绝对 URI；"x.example.com" 相对
	// 引用不过）→ JSON-RPC invalid_params；错误摘要带 format 信息。
	assert.Equal(t, rpcInvalidParams, resp.Error.Code)
	data, _ := resp.Error.Data.(map[string]any)
	msg, _ := data["error"].(string)
	assert.Contains(t, msg, "uri")
}

// ── tools/call：dry_run_plan（Accept 受理）────────────────────────────

func TestServer_ToolCall_DryRunPlan(t *testing.T) {
	// Accept 走 dryrun.Service：计划行查询 + INSERT dry_runs running。
	// mcpPool.QueryRow 恒 ErrNoRows → 404（dryrun 服务与 analysis 服务
	// 同 pool；此处验证 dry_run_plan 工具链通到 dryrun.Accept）。
	srv := newMCPTestServer(t, &mcpPool{}, nil)
	resp := callTool(t, srv, authedCtx(t, "analysis:write"),
		"dry_run_plan", `{"plan_id":"pl_x","base_version":2}`)
	require.NotNil(t, resp.Error)
	data, _ := resp.Error.Data.(map[string]any)
	assert.Equal(t, "not_found", data["code"])
}

// ── 协议错误 ─────────────────────────────────────────────────────────

func TestServer_MethodNotFound(t *testing.T) {
	srv := newMCPTestServer(t, &mcpPool{}, nil)
	resp := rpcCall(t, srv, "ping", `{}`)
	require.NotNil(t, resp.Error)
	assert.Equal(t, rpcMethodNotFound, resp.Error.Code)
}

func TestServer_BadEnvelope(t *testing.T) {
	srv := newMCPTestServer(t, &mcpPool{}, nil)
	req := httptest.NewRequest(http.MethodPost, "/mcp/control", strings.NewReader(`{"jsonrpc":"2.0","method":""}`))
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	var resp rpcResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.NotNil(t, resp.Error)
	assert.Equal(t, rpcInvalidRequest, resp.Error.Code)
}

func TestServer_GETOnly(t *testing.T) {
	srv := newMCPTestServer(t, &mcpPool{}, nil)
	req := httptest.NewRequest(http.MethodGet, "/mcp/control", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	var resp rpcResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.NotNil(t, resp.Error)
}

// errRow 复用（mcpErrRow 同型）。
type errRow = mcpErrRow
