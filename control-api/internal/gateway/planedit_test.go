package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/elianshi/CrawlerService/control-api/internal/analysis"
)

// ── 测试替身 ─────────────────────────────────────────────────────────

// fakePlanEditor 是 PlanEditor 测试替身（记录注入的 actor/request_id）。
type fakePlanEditor struct {
	out  *analysis.EditPlanResponse
	err  *analysis.APIError
	seen struct {
		tenantID  string
		planID    string
		req       analysis.EditPlanRequest
		actor     string
		requestID string
	}
}

func (f *fakePlanEditor) EditPlan(ctx context.Context, tenantID, planID string, req analysis.EditPlanRequest) (*analysis.EditPlanResponse, *analysis.APIError) {
	f.seen.tenantID = tenantID
	f.seen.planID = planID
	f.seen.req = req
	f.seen.actor = analysis.EditActorFrom(ctx)
	f.seen.requestID = analysis.RequestIDFrom(ctx)
	return f.out, f.err
}

// fakePlanRevisions 是 PlanRevisionLister 测试替身。
type fakePlanRevisions struct {
	items []analysis.RevisionItem
	next  string
	err   *analysis.APIError
	seen  struct {
		tenantID string
		planID   string
		limit    int
		cursor   string
	}
}

func (f *fakePlanRevisions) ListPlanRevisions(_ context.Context, tenantID, planID string, limit int, cursor string) ([]analysis.RevisionItem, string, *analysis.APIError) {
	f.seen.tenantID = tenantID
	f.seen.planID = planID
	f.seen.limit = limit
	f.seen.cursor = cursor
	return f.items, f.next, f.err
}

func editReqBody() string {
	return `{"base_version":1,"edits":[{"op":"set","path":"/scope/max_pages","value":200}]}`
}

// ── PATCH /v1/plans/{plan_id} ────────────────────────────────────────

func TestHandleEditPlan_OkKeysAndActor(t *testing.T) {
	svc := &fakePlanEditor{out: &analysis.EditPlanResponse{
		PlanID: "pl_new", Version: 3, Status: "draft", RequiresDryRun: true,
	}}
	deps := newTestDeps()
	deps.PlanEditor = svc
	r := NewRouter(deps)
	req := httptest.NewRequest(http.MethodPatch, "/v1/plans/pl_x", strings.NewReader(editReqBody()))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer tok_abc")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	for _, k := range []string{"plan_id", "version", "status", "requires_dry_run"} {
		assert.Contains(t, body, k, "响应缺键 %s", k)
	}
	assert.Equal(t, "pl_new", body["plan_id"])
	assert.EqualValues(t, 3, body["version"])
	assert.Equal(t, "draft", body["status"])
	assert.Equal(t, true, body["requires_dry_run"])

	// actor = 鉴权 Principal.KeyID；request_id 注入非空
	assert.Equal(t, "key_1", svc.seen.actor)
	assert.NotEmpty(t, svc.seen.requestID)
	// 租户/plan 透传；请求体解析正确
	assert.Equal(t, "t_local", svc.seen.tenantID)
	assert.Equal(t, "pl_x", svc.seen.planID)
	assert.Equal(t, 1, svc.seen.req.BaseVersion)
	require.Len(t, svc.seen.req.Edits, 1)
	assert.Equal(t, analysis.EditOpSet, svc.seen.req.Edits[0].Op)
	assert.Equal(t, "/scope/max_pages", svc.seen.req.Edits[0].Path)
	assert.JSONEq(t, `{"op":"set","path":"/scope/max_pages","value":200}`,
		string(mustJSON(t, svc.seen.req.Edits[0])))
}

func TestHandleEditPlan_BadRequestEnvelope(t *testing.T) {
	svc := &fakePlanEditor{err: analysis.NewError(400, "plan_not_editable", "字段 /budget/max_pages 不在可编辑白名单",
		analysis.Detail{"allowed_fields": []string{"scope.max_pages", "scope.exclude_patterns"}})}
	deps := newTestDeps()
	deps.PlanEditor = svc
	r := NewRouter(deps)
	req := httptest.NewRequest(http.MethodPatch, "/v1/plans/pl_x", strings.NewReader(editReqBody()))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer tok_abc")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	errObj, ok := body["error"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "plan_not_editable", errObj["code"])
}

func TestHandleEditPlan_Conflict(t *testing.T) {
	svc := &fakePlanEditor{err: analysis.NewError(409, "plan_version_conflict", "版本冲突",
		analysis.Detail{"plan_id": "pl_x", "expected": 3, "given": 2})}
	deps := newTestDeps()
	deps.PlanEditor = svc
	r := NewRouter(deps)
	req := httptest.NewRequest(http.MethodPatch, "/v1/plans/pl_x",
		strings.NewReader(`{"base_version":2,"edits":[{"op":"set","path":"/scope/max_pages","value":200}]}`))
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

func TestHandleEditPlan_NotFound(t *testing.T) {
	svc := &fakePlanEditor{err: analysis.NewError(404, "not_found", "plan_not_found",
		analysis.Detail{"plan_id": "pl_missing"})}
	deps := newTestDeps()
	deps.PlanEditor = svc
	r := NewRouter(deps)
	req := httptest.NewRequest(http.MethodPatch, "/v1/plans/pl_missing", strings.NewReader(editReqBody()))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer tok_abc")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusNotFound, rec.Code)
}

func TestHandleEditPlan_InvalidJSON(t *testing.T) {
	svc := &fakePlanEditor{out: &analysis.EditPlanResponse{}}
	deps := newTestDeps()
	deps.PlanEditor = svc
	r := NewRouter(deps)
	req := httptest.NewRequest(http.MethodPatch, "/v1/plans/pl_x", strings.NewReader(`{not json`))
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

func TestHandleEditPlan_AuthRequired(t *testing.T) {
	deps := newTestDeps()
	deps.PlanEditor = &fakePlanEditor{}
	r := NewRouter(deps)
	req := httptest.NewRequest(http.MethodPatch, "/v1/plans/pl_x", strings.NewReader(editReqBody())) // 无 token
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestHandleEditPlan_NotImplemented(t *testing.T) {
	deps := newTestDeps() // PlanEditor 为 nil
	r := NewRouter(deps)
	req := httptest.NewRequest(http.MethodPatch, "/v1/plans/pl_x", strings.NewReader(editReqBody()))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer tok_abc")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusNotImplemented, rec.Code)
}

// ── GET /v1/plans/{plan_id}/revisions ────────────────────────────────

func revisionsFixture() []analysis.RevisionItem {
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	note := "人工修订"
	return []analysis.RevisionItem{
		{Version: 3, Source: "human_edit", CreatedAt: now, Note: &note,
			Changes: json.RawMessage(`[{"path":"/scope/max_pages","old_value":500,"new_value":200,"reason":"调小"}]`)},
		{Version: 2, Source: "dry_run_fix", CreatedAt: now.Add(-time.Hour)},
		{Version: 1, Source: "draft", CreatedAt: now.Add(-2 * time.Hour)},
	}
}

func TestHandleListPlanRevisions_ItemsAndCursor(t *testing.T) {
	// 替身返回 3 条 → 断言透传与键集；截断语义在用例层测试（analysis 包）覆盖。
	svc := &fakePlanRevisions{items: revisionsFixture(), next: "2"}
	deps := newTestDeps()
	deps.PlanRevisions = svc
	r := NewRouter(deps)
	req := httptest.NewRequest(http.MethodGet, "/v1/plans/pl_x/revisions?limit=3&cursor=4", nil)
	req.Header.Set("Authorization", "Bearer tok_abc")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	items, ok := body["items"].([]any)
	require.True(t, ok)
	require.Len(t, items, 3)
	first := items[0].(map[string]any)
	assert.EqualValues(t, 3, first["version"])
	assert.Equal(t, "human_edit", first["source"])
	assert.Equal(t, "人工修订", first["note"])
	assert.Equal(t, "2", body["next_cursor"])
	// limit/cursor 透传 + 默认租户
	assert.Equal(t, 3, svc.seen.limit)
	assert.Equal(t, "4", svc.seen.cursor)
	assert.Equal(t, "t_local", svc.seen.tenantID)
	assert.Equal(t, "pl_x", svc.seen.planID)
}

func TestHandleListPlanRevisions_EmptyItemsNullCursor(t *testing.T) {
	svc := &fakePlanRevisions{} // items nil → []；next "" → null
	deps := newTestDeps()
	deps.PlanRevisions = svc
	r := NewRouter(deps)
	req := httptest.NewRequest(http.MethodGet, "/v1/plans/pl_x/revisions", nil)
	req.Header.Set("Authorization", "Bearer tok_abc")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	items, ok := body["items"].([]any)
	require.True(t, ok, "items 应为数组（非 null）")
	assert.Empty(t, items)
	assert.Nil(t, body["next_cursor"])
	// limit 缺省 → 50（用例层修正，handler 透传 50）
	assert.Equal(t, 50, svc.seen.limit)
}

func TestHandleListPlanRevisions_BadLimit(t *testing.T) {
	svc := &fakePlanRevisions{items: revisionsFixture()}
	deps := newTestDeps()
	deps.PlanRevisions = svc
	r := NewRouter(deps)
	req := httptest.NewRequest(http.MethodGet, "/v1/plans/pl_x/revisions?limit=abc", nil)
	req.Header.Set("Authorization", "Bearer tok_abc")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	errObj, ok := body["error"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "invalid_request", errObj["code"])
}

func TestHandleListPlanRevisions_NotFound(t *testing.T) {
	svc := &fakePlanRevisions{err: analysis.NewError(404, "not_found", "plan_not_found",
		analysis.Detail{"plan_id": "pl_missing"})}
	deps := newTestDeps()
	deps.PlanRevisions = svc
	r := NewRouter(deps)
	req := httptest.NewRequest(http.MethodGet, "/v1/plans/pl_missing/revisions", nil)
	req.Header.Set("Authorization", "Bearer tok_abc")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusNotFound, rec.Code)
}

func TestHandleListPlanRevisions_AuthRequired(t *testing.T) {
	deps := newTestDeps()
	deps.PlanRevisions = &fakePlanRevisions{}
	r := NewRouter(deps)
	req := httptest.NewRequest(http.MethodGet, "/v1/plans/pl_x/revisions", nil) // 无 token
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestHandleListPlanRevisions_NotImplemented(t *testing.T) {
	deps := newTestDeps() // PlanRevisions 为 nil
	r := NewRouter(deps)
	req := httptest.NewRequest(http.MethodGet, "/v1/plans/pl_x/revisions", nil)
	req.Header.Set("Authorization", "Bearer tok_abc")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusNotImplemented, rec.Code)
}

// mustJSON 序列化替身请求项（断言请求体解析）。
func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return b
}
