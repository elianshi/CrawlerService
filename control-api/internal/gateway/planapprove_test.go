package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/elianshi/CrawlerService/control-api/internal/analysis"
	"github.com/elianshi/CrawlerService/control-api/internal/analysis/dryrun"
	"github.com/elianshi/CrawlerService/control-api/internal/gateway/mcp"
	"github.com/elianshi/CrawlerService/control-api/internal/store"
)

// ── 测试替身 ─────────────────────────────────────────────────────────

// fakePlanApprover 是 PlanApprover 测试替身（记录注入的 actor/request_id）。
type fakePlanApprover struct {
	out  *analysis.DecisionResponse
	err  *analysis.APIError
	seen struct {
		tenantID  string
		planID    string
		req       analysis.ApprovePlanRequest
		actor     string
		requestID string
	}
}

func (f *fakePlanApprover) ApprovePlan(ctx context.Context, tenantID, planID string, req analysis.ApprovePlanRequest) (*analysis.DecisionResponse, *analysis.APIError) {
	f.seen.tenantID = tenantID
	f.seen.planID = planID
	f.seen.req = req
	f.seen.actor = analysis.EditActorFrom(ctx)
	f.seen.requestID = analysis.RequestIDFrom(ctx)
	return f.out, f.err
}

// fakePlanRejecter 是 PlanRejecter 测试替身（记录注入的 actor/request_id）。
type fakePlanRejecter struct {
	out  *analysis.DecisionResponse
	err  *analysis.APIError
	seen struct {
		tenantID  string
		planID    string
		req       analysis.RejectPlanRequest
		actor     string
		requestID string
	}
}

func (f *fakePlanRejecter) RejectPlan(ctx context.Context, tenantID, planID string, req analysis.RejectPlanRequest) (*analysis.DecisionResponse, *analysis.APIError) {
	f.seen.tenantID = tenantID
	f.seen.planID = planID
	f.seen.req = req
	f.seen.actor = analysis.EditActorFrom(ctx)
	f.seen.requestID = analysis.RequestIDFrom(ctx)
	return f.out, f.err
}

func approveReqBody() string {
	return `{"base_version":3,"note":"smoke 通过，批准"}`
}

func rejectReqBody() string {
	return `{"base_version":3,"reason":"budget 超了"}`
}

// ── POST /v1/plans/{plan_id}/approve ─────────────────────────────────

func TestHandleApprovePlan_OkKeysAndActor(t *testing.T) {
	svc := &fakePlanApprover{out: &analysis.DecisionResponse{
		PlanID: "pl_x", Version: 3, Status: "approved",
	}}
	deps := newTestDeps()
	deps.PlanApprovals = svc
	r := NewRouter(deps)
	req := httptest.NewRequest(http.MethodPost, "/v1/plans/pl_x/approve", strings.NewReader(approveReqBody()))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer tok_abc") // key_1 含 mcp:approve
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	// 200 键集恰为 {plan_id, version, status}（契约 approvePlan 响应）
	for _, k := range []string{"plan_id", "version", "status"} {
		assert.Contains(t, body, k, "响应缺键 %s", k)
	}
	assert.Len(t, body, 3)
	assert.Equal(t, "pl_x", body["plan_id"])
	assert.EqualValues(t, 3, body["version"])
	assert.Equal(t, "approved", body["status"])

	// actor = 鉴权 Principal.KeyID；request_id 注入非空
	assert.Equal(t, "key_1", svc.seen.actor)
	assert.NotEmpty(t, svc.seen.requestID)
	// 租户/plan 透传；请求体解析正确
	assert.Equal(t, "t_local", svc.seen.tenantID)
	assert.Equal(t, "pl_x", svc.seen.planID)
	assert.Equal(t, 3, svc.seen.req.BaseVersion)
	require.NotNil(t, svc.seen.req.Note)
	assert.Equal(t, "smoke 通过，批准", *svc.seen.req.Note)
}

func TestHandleApprovePlan_ScopeDenied(t *testing.T) {
	// key_2 无 mcp:approve → 403（信封 code=forbidden，同 RequireScope 风格），
	// 不调用用例层。
	svc := &fakePlanApprover{out: &analysis.DecisionResponse{PlanID: "pl_x", Version: 3, Status: "approved"}}
	deps := newTestDeps()
	deps.PlanApprovals = svc
	ks := store.NewMemoryKeyStore()
	ks.Seed("key_2", "t_local", "tok_noscope", []string{"analysis:read", "analysis:write", "plan:read", "plan:write"})
	deps.Keys = ks
	r := NewRouter(deps)
	req := httptest.NewRequest(http.MethodPost, "/v1/plans/pl_x/approve", strings.NewReader(approveReqBody()))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer tok_noscope")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusForbidden, rec.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	errObj, ok := body["error"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "forbidden", errObj["code"])
	details, ok := errObj["details"].([]any)
	require.True(t, ok)
	require.Len(t, details, 1)
	d0 := details[0].(map[string]any)
	assert.Equal(t, "mcp:approve", d0["required_scope"])
	assert.Empty(t, svc.seen.planID) // 门禁未过 → 未调用用例层
}

func TestHandleApprovePlan_ConflictEnvelope(t *testing.T) {
	svc := &fakePlanApprover{err: analysis.NewError(409, "plan_version_conflict", "版本冲突",
		analysis.Detail{"plan_id": "pl_x", "expected": 3, "given": 2})}
	deps := newTestDeps()
	deps.PlanApprovals = svc
	r := NewRouter(deps)
	req := httptest.NewRequest(http.MethodPost, "/v1/plans/pl_x/approve",
		strings.NewReader(`{"base_version":2}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer tok_abc")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusConflict, rec.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	errObj, ok := body["error"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "plan_version_conflict", errObj["code"])
}

func TestHandleApprovePlan_NotValidated409(t *testing.T) {
	svc := &fakePlanApprover{err: analysis.NewError(409, "plan_not_validated", "计划未校验", nil)}
	deps := newTestDeps()
	deps.PlanApprovals = svc
	r := NewRouter(deps)
	req := httptest.NewRequest(http.MethodPost, "/v1/plans/pl_x/approve", strings.NewReader(approveReqBody()))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer tok_abc")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusConflict, rec.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	errObj, ok := body["error"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "plan_not_validated", errObj["code"])
}

func TestHandleApprovePlan_NotFound(t *testing.T) {
	svc := &fakePlanApprover{err: analysis.NewError(404, "not_found", "plan_not_found",
		analysis.Detail{"plan_id": "pl_missing"})}
	deps := newTestDeps()
	deps.PlanApprovals = svc
	r := NewRouter(deps)
	req := httptest.NewRequest(http.MethodPost, "/v1/plans/pl_missing/approve", strings.NewReader(approveReqBody()))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer tok_abc")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusNotFound, rec.Code)
}

func TestHandleApprovePlan_InvalidJSON(t *testing.T) {
	svc := &fakePlanApprover{out: &analysis.DecisionResponse{}}
	deps := newTestDeps()
	deps.PlanApprovals = svc
	r := NewRouter(deps)
	req := httptest.NewRequest(http.MethodPost, "/v1/plans/pl_x/approve", strings.NewReader(`{not json`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer tok_abc")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	errObj, ok := body["error"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "invalid_request", errObj["code"])
	assert.Empty(t, svc.seen.planID) // 解码失败 → 未调用用例层
}

func TestHandleApprovePlan_AuthRequired(t *testing.T) {
	deps := newTestDeps()
	deps.PlanApprovals = &fakePlanApprover{}
	r := NewRouter(deps)
	req := httptest.NewRequest(http.MethodPost, "/v1/plans/pl_x/approve", strings.NewReader(approveReqBody())) // 无 token
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestHandleApprovePlan_NotImplemented(t *testing.T) {
	deps := newTestDeps() // PlanApprovals 为 nil
	r := NewRouter(deps)
	req := httptest.NewRequest(http.MethodPost, "/v1/plans/pl_x/approve", strings.NewReader(approveReqBody()))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer tok_abc")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusNotImplemented, rec.Code)
}

// ── POST /v1/plans/{plan_id}/reject ──────────────────────────────────

func TestHandleRejectPlan_OkKeysAndActor(t *testing.T) {
	svc := &fakePlanRejecter{out: &analysis.DecisionResponse{
		PlanID: "pl_x", Version: 3, Status: "rejected",
	}}
	deps := newTestDeps()
	deps.PlanRejecters = svc
	r := NewRouter(deps)
	req := httptest.NewRequest(http.MethodPost, "/v1/plans/pl_x/reject", strings.NewReader(rejectReqBody()))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer tok_abc")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	// 200 键集恰为 {plan_id, version, status}（契约 rejectPlan 响应）
	for _, k := range []string{"plan_id", "version", "status"} {
		assert.Contains(t, body, k, "响应缺键 %s", k)
	}
	assert.Len(t, body, 3)
	assert.Equal(t, "pl_x", body["plan_id"])
	assert.EqualValues(t, 3, body["version"])
	assert.Equal(t, "rejected", body["status"])

	// actor = 鉴权 Principal.KeyID；request_id 注入非空
	assert.Equal(t, "key_1", svc.seen.actor)
	assert.NotEmpty(t, svc.seen.requestID)
	assert.Equal(t, "t_local", svc.seen.tenantID)
	assert.Equal(t, "pl_x", svc.seen.planID)
	assert.Equal(t, 3, svc.seen.req.BaseVersion)
	assert.Equal(t, "budget 超了", svc.seen.req.Reason)
}

func TestHandleRejectPlan_NoScopeRequirement(t *testing.T) {
	// reject 不要求 scope：无 mcp:approve 的 key 也应 200（契约 rejectPlan 未标注）。
	svc := &fakePlanRejecter{out: &analysis.DecisionResponse{PlanID: "pl_x", Version: 3, Status: "rejected"}}
	deps := newTestDeps()
	deps.PlanRejecters = svc
	ks := store.NewMemoryKeyStore()
	ks.Seed("key_2", "t_local", "tok_noscope", []string{"analysis:read", "analysis:write", "plan:read", "plan:write"})
	deps.Keys = ks
	r := NewRouter(deps)
	req := httptest.NewRequest(http.MethodPost, "/v1/plans/pl_x/reject", strings.NewReader(rejectReqBody()))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer tok_noscope")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "key_2", svc.seen.actor)
}

func TestHandleRejectPlan_NotFound(t *testing.T) {
	svc := &fakePlanRejecter{err: analysis.NewError(404, "not_found", "plan_not_found",
		analysis.Detail{"plan_id": "pl_missing"})}
	deps := newTestDeps()
	deps.PlanRejecters = svc
	r := NewRouter(deps)
	req := httptest.NewRequest(http.MethodPost, "/v1/plans/pl_missing/reject", strings.NewReader(rejectReqBody()))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer tok_abc")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusNotFound, rec.Code)
}

func TestHandleRejectPlan_ConflictEnvelope(t *testing.T) {
	svc := &fakePlanRejecter{err: analysis.NewError(409, "plan_not_validated", "计划未校验", nil)}
	deps := newTestDeps()
	deps.PlanRejecters = svc
	r := NewRouter(deps)
	req := httptest.NewRequest(http.MethodPost, "/v1/plans/pl_x/reject", strings.NewReader(rejectReqBody()))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer tok_abc")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusConflict, rec.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	errObj, ok := body["error"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "plan_not_validated", errObj["code"])
}

func TestHandleRejectPlan_InvalidJSON(t *testing.T) {
	svc := &fakePlanRejecter{out: &analysis.DecisionResponse{}}
	deps := newTestDeps()
	deps.PlanRejecters = svc
	r := NewRouter(deps)
	req := httptest.NewRequest(http.MethodPost, "/v1/plans/pl_x/reject", strings.NewReader(`{not json`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer tok_abc")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	errObj, ok := body["error"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "invalid_request", errObj["code"])
	assert.Empty(t, svc.seen.planID)
}

func TestHandleRejectPlan_AuthRequired(t *testing.T) {
	deps := newTestDeps()
	deps.PlanRejecters = &fakePlanRejecter{}
	r := NewRouter(deps)
	req := httptest.NewRequest(http.MethodPost, "/v1/plans/pl_x/reject", strings.NewReader(rejectReqBody())) // 无 token
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestHandleRejectPlan_NotImplemented(t *testing.T) {
	deps := newTestDeps() // PlanRejecters 为 nil
	r := NewRouter(deps)
	req := httptest.NewRequest(http.MethodPost, "/v1/plans/pl_x/reject", strings.NewReader(rejectReqBody()))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer tok_abc")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusNotImplemented, rec.Code)
}

// ── POST /mcp/control（T-P1-29：MCP 端点路由）────────────────────────

// mcpTestServer 构造带 MCP 的测试依赖（analysis + dryrun 服务；
// fakePool 同 analysis 包测试夹具——经 gateway 测试包重声明最小集）。
func mcpTestServer(t *testing.T) Dependencies {
	t.Helper()
	deps := newTestDeps()
	analysisSvc := analysis.NewService(&mcpGatewayPool{}, nil)
	dryRunSvc := dryrun.NewService(&mcpGatewayPool{}, nil, nil, nil, nil, discardLogger())
	srv, err := mcp.NewServerDefault(analysisSvc, dryRunSvc, discardLogger())
	require.NoError(t, err)
	deps.MCP = srv
	return deps
}

// mcpGatewayPool 是 gateway 测试用 analysis.Querier 替身
// （exec 空记录 + QueryRow 恒 ErrNoRows——MCP 测试不查库内结果，
// 工具错误码经 fake 行序列覆盖；此处仅走通路由/编解码/门禁）。
type mcpGatewayPool struct{}

func (mcpGatewayPool) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, nil
}
func (mcpGatewayPool) QueryRow(context.Context, string, ...any) pgx.Row {
	return &mcpGatewayErrRow{}
}
func (mcpGatewayPool) Query(context.Context, string, ...any) (pgx.Rows, error) {
	return nil, nil
}

type mcpGatewayErrRow struct{}

func (*mcpGatewayErrRow) Scan(...any) error { return pgx.ErrNoRows }

func mcpBody(method string, params string) string {
	return `{"jsonrpc":"2.0","id":1,"method":` + strconv.Quote(method) + `,"params":` + params + `}`
}

func TestHandleMCP_AuthRequired(t *testing.T) {
	r := NewRouter(mcpTestServer(t))
	req := httptest.NewRequest(http.MethodPost, "/mcp/control",
		strings.NewReader(mcpBody("initialize", `{}`)))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestHandleMCP_NotImplemented(t *testing.T) {
	deps := newTestDeps() // MCP nil
	r := NewRouter(deps)
	req := httptest.NewRequest(http.MethodPost, "/mcp/control",
		strings.NewReader(mcpBody("initialize", `{}`)))
	req.Header.Set("Authorization", "Bearer tok_abc")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusNotImplemented, rec.Code)
}

func TestHandleMCP_InitializeAndToolsList(t *testing.T) {
	r := NewRouter(mcpTestServer(t))

	// initialize：200 键集
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/mcp/control",
		strings.NewReader(mcpBody("initialize", `{}`)))
	req.Header.Set("Authorization", "Bearer tok_abc")
	r.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	var resp struct {
		Result map[string]any `json:"result"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	for _, k := range []string{"protocolVersion", "serverInfo", "capabilities"} {
		assert.Contains(t, resp.Result, k)
	}

	// tools/list：恰好 6 个
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/mcp/control",
		strings.NewReader(mcpBody("tools/list", `{}`)))
	req.Header.Set("Authorization", "Bearer tok_abc")
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	var resp2 struct {
		Result struct {
			Tools []map[string]any `json:"tools"`
		} `json:"result"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp2))
	assert.Len(t, resp2.Result.Tools, 6)
}

func TestHandleMCP_ToolsCall_ScopeDenied(t *testing.T) {
	// key_2 无 mcp:approve → 403 forbidden（信封 code 同 REST RequireScope）。
	ks := store.NewMemoryKeyStore()
	ks.Seed("key_2", "t_local", "tok_noscope", []string{"analysis:read", "analysis:write"})
	deps := mcpTestServer(t)
	deps.Keys = ks
	r := NewRouter(deps)
	body := mcpBody("tools/call", `{"name":"approve_plan","arguments":{"plan_id":"pl_x","base_version":2,"confirm":true}}`)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/mcp/control", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer tok_noscope")
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code) // JSON-RPC 恒 200
	var resp struct {
		Error *struct {
			Code int            `json:"code"`
			Data map[string]any `json:"data"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.NotNil(t, resp.Error)
	assert.Equal(t, -32600, resp.Error.Code)
}

func TestHandleMCP_ToolsCall_PlanNotFound(t *testing.T) {
	r := NewRouter(mcpTestServer(t))
	body := mcpBody("tools/call", `{"name":"get_plan","arguments":{"plan_id":"pl_missing"}}`)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/mcp/control", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer tok_abc")
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	var resp struct {
		Error *struct {
			Code int            `json:"code"`
			Data map[string]any `json:"data"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.NotNil(t, resp.Error)
	assert.Equal(t, "not_found", resp.Error.Data["code"])
}
