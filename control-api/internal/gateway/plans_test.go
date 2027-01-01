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
	"github.com/elianshi/CrawlerService/control-api/internal/analysis/dryrun"
)

// fakePlanSvc 是 PlanService 测试替身。
type fakePlanSvc struct {
	out  *analysis.PlanDetail
	err  *analysis.APIError
	seen struct {
		tenantID string
		planID   string
		version  *int
	}
}

func (f *fakePlanSvc) GetPlan(_ context.Context, tenantID, planID string, version *int) (*analysis.PlanDetail, *analysis.APIError) {
	f.seen.tenantID = tenantID
	f.seen.planID = planID
	f.seen.version = version
	return f.out, f.err
}

func planDetailFixture() *analysis.PlanDetail {
	planJSON := []byte(`{"plan_schema_version":"1.0","scope":{"seeds":["https://docs.example.com/"],
		"allowed_hosts":["docs.example.com"],"include_patterns":[],"exclude_patterns":[],
		"url_templates":[],"max_depth":4,"max_pages":500,"max_bytes":268435456,
		"content_types":["text/html"],"languages":[],"respect_robots":true,
		"include_attachments":false},
		"strategy":{"default_fetch":{"mode":"http","browser_fallback":true},
		"per_host":{"concurrency":1,"delay_ms":1000,"max_rps":1.0},
		"timeouts":{"connect_ms":5000,"read_ms":20000,"total_ms":60000},
		"retries":{"max_attempts":3,"backoff_base_ms":500,"max_backoff_ms":30000,
		"retry_statuses":[408,429,500,502,503,504],"respect_retry_after":true},
		"pagination":{"enabled":false,"patterns":[]},
		"extraction":{"default_engine":"trafilatura","llm_fallback":{"enabled":false,
		"max_page_ratio":0.05,"max_cost_ratio":0.1}},
		"dedup":{"near_dup_threshold":0.92,"simhash_bits":64},
		"change_detection":{"etag":true,"last_modified":true,
		"content_hash":true,"sitemap_lastmod":true}},
		"page_archetypes":[],
		"knowledge":{"knowledge_base_id":null,"kb_connection_id":null,"document_grouping":"page",
		"chunking":{"strategy":"structure","max_tokens":500,"overlap_tokens":0,
		"parent_child":true,"keep_tables_whole":true,"keep_code_whole":true},
		"contextualization":{"enabled":true,"mode":"llm","max_prefix_tokens":100},
		"enrichment":{"summary":false,"keywords":true,"qa":false,"entities":false},
		"metadata_map":{}},
		"budget":{"max_pages":500,"max_bytes":268435456,"max_duration_sec":3600,
		"max_llm_cost_micros":200000,"max_llm_calls":60},
		"stopping":{"rules":[],"saturation":{"metric":"novelty","window_pages":30,
		"threshold":0.15,"min_pages":50}},
		"recrawl":{"enabled":false,"default_interval_hours":168,"min_interval_hours":24,
		"max_interval_hours":720,"change_signals":["etag"],"max_pages_per_round_ratio":0.3},
		"rationale":"test","confidence":0.8,"evidence":[],"risks":[],"unknowns":[]}`)
	createdAt := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	return &analysis.PlanDetail{
		PlanID:         "pl_x1",
		AnalysisID:     "an_x1",
		Version:        2,
		Status:         "validated",
		Source:         "human_edit",
		Supersedes:     nil,
		CreatedBy:      "system",
		ApprovedBy:     nil,
		ApprovedAt:     nil,
		FrozenAt:       nil,
		CreatedAt:      createdAt,
		Plan:           planJSON,
		DryRun:         nil,
		EditableFields: analysis.MarshalEditableFields(),
		Revisions:      []analysis.PlanRevisionSummary{},
	}
}

func TestHandleGetPlan_OkAndKeys(t *testing.T) {
	svc := &fakePlanSvc{out: planDetailFixture()}
	req := httptest.NewRequest(http.MethodGet, "/v1/plans/pl_x1", nil)
	req.Header.Set("Authorization", "Bearer tok_abc")
	deps := newTestDeps()
	deps.Plans = svc
	r := NewRouter(deps)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	// 键集与契约 PlanDetailResponse 一致（含可空键）
	for _, k := range []string{
		"plan_id", "analysis_id", "version", "status", "source",
		"supersedes", "created_by", "approved_by", "approved_at",
		"frozen_at", "created_at", "plan", "dry_run", "editable_fields", "revisions",
	} {
		assert.Contains(t, body, k, "响应缺键 %s", k)
	}
	assert.Equal(t, "pl_x1", body["plan_id"])
	assert.Equal(t, float64(2), body["version"])
	assert.Equal(t, "validated", body["status"])
	// dry_run 为 null（P1 尚无 dry_runs 行）
	assert.Nil(t, body["dry_run"])
	// editable_fields 白名单 11 项
	fields, ok := body["editable_fields"].([]any)
	require.True(t, ok)
	assert.Len(t, fields, 11)
	assert.Contains(t, fields, "scope.include_patterns")
	// revisions 空数组（非 null）
	revs, ok := body["revisions"].([]any)
	require.True(t, ok)
	assert.Empty(t, revs)
	// plan 为 CrawlPlan 结构（plan_schema_version 透传）
	plan, ok := body["plan"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "1.0", plan["plan_schema_version"])
}

func TestHandleGetPlan_NotFoundEnvelope(t *testing.T) {
	svc := &fakePlanSvc{err: analysis.NewError(404, "not_found", "plan_not_found",
		analysis.Detail{"plan_id": "pl_missing"})}
	deps := newTestDeps()
	deps.Plans = svc
	r := NewRouter(deps)
	req := httptest.NewRequest(http.MethodGet, "/v1/plans/pl_missing", nil)
	req.Header.Set("Authorization", "Bearer tok_abc")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusNotFound, rec.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	errObj, ok := body["error"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "not_found", errObj["code"])
}

func TestHandleGetPlan_AuthRequired(t *testing.T) {
	deps := newTestDeps()
	deps.Plans = &fakePlanSvc{}
	r := NewRouter(deps)
	req := httptest.NewRequest(http.MethodGet, "/v1/plans/pl_x1", nil) // 无 token
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestHandleGetPlan_NotImplemented(t *testing.T) {
	deps := newTestDeps() // Plans 为 nil
	r := NewRouter(deps)
	req := httptest.NewRequest(http.MethodGet, "/v1/plans/pl_x1", nil)
	req.Header.Set("Authorization", "Bearer tok_abc")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusNotImplemented, rec.Code)
}

func TestHandleGetPlan_VersionQuery(t *testing.T) {
	svc := &fakePlanSvc{out: planDetailFixture()}
	deps := newTestDeps()
	deps.Plans = svc
	r := NewRouter(deps)

	// latest → version=nil（用例层处理为最大版本）
	req := httptest.NewRequest(http.MethodGet, "/v1/plans/pl_x1?version=latest", nil)
	req.Header.Set("Authorization", "Bearer tok_abc")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Nil(t, svc.seen.version)

	// 显式版本
	req = httptest.NewRequest(http.MethodGet, "/v1/plans/pl_x1?version=3", nil)
	req.Header.Set("Authorization", "Bearer tok_abc")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.NotNil(t, svc.seen.version)
	assert.Equal(t, 3, *svc.seen.version)

	// 非法版本
	req = httptest.NewRequest(http.MethodGet, "/v1/plans/pl_x1?version=0", nil)
	req.Header.Set("Authorization", "Bearer tok_abc")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "invalid_request", body["error"].(map[string]any)["code"])
}

// ── POST /v1/plans/{plan_id}/dry-run（T-P1-23）────────────────────────

// fakeDryRunSvc 是 PlanDryRunService 测试替身。
type fakeDryRunSvc struct {
	out  *dryrun.AcceptRequest
	err  *analysis.APIError
	seen struct {
		tenantID    string
		planID      string
		baseVersion *int
	}
}

func (f *fakeDryRunSvc) Accept(_ context.Context, tenantID, planID string, baseVersion *int) (*dryrun.AcceptRequest, *analysis.APIError) {
	f.seen.tenantID = tenantID
	f.seen.planID = planID
	f.seen.baseVersion = baseVersion
	return f.out, f.err
}

func TestHandleDryRunPlan_OkKeys(t *testing.T) {
	svc := &fakeDryRunSvc{out: &dryrun.AcceptRequest{PlanID: "pl_x", Version: 1, Status: "running"}}
	deps := newTestDeps()
	deps.PlanDryRuns = svc
	r := NewRouter(deps)
	req := httptest.NewRequest(http.MethodPost, "/v1/plans/pl_x/dry-run", nil)
	req.Header.Set("Authorization", "Bearer tok_abc")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusAccepted, rec.Code)

	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	// 202 键集与契约一致
	for _, k := range []string{"plan_id", "version", "status"} {
		_, ok := body[k]
		assert.True(t, ok, "响应缺键 %s", k)
	}
	assert.Equal(t, "pl_x", body["plan_id"])
	assert.EqualValues(t, 1, body["version"])
	assert.Equal(t, "running", body["status"])
	// base_version 未传 → nil
	assert.Nil(t, svc.seen.baseVersion)
	assert.Equal(t, "pl_x", svc.seen.planID)
	assert.Equal(t, "t_local", svc.seen.tenantID)
}

func TestHandleDryRunPlan_BaseVersionPassed(t *testing.T) {
	svc := &fakeDryRunSvc{out: &dryrun.AcceptRequest{PlanID: "pl_x", Version: 2, Status: "running"}}
	deps := newTestDeps()
	deps.PlanDryRuns = svc
	r := NewRouter(deps)
	req := httptest.NewRequest(http.MethodPost, "/v1/plans/pl_x/dry-run",
		strings.NewReader(`{"base_version":2}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer tok_abc")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusAccepted, rec.Code)
	require.NotNil(t, svc.seen.baseVersion)
	assert.Equal(t, 2, *svc.seen.baseVersion)
}

func TestHandleDryRunPlan_NotFoundEnvelope(t *testing.T) {
	svc := &fakeDryRunSvc{err: analysis.NewError(404, "not_found", "plan_not_found",
		analysis.Detail{"plan_id": "pl_missing"})}
	deps := newTestDeps()
	deps.PlanDryRuns = svc
	r := NewRouter(deps)
	req := httptest.NewRequest(http.MethodPost, "/v1/plans/pl_missing/dry-run", nil)
	req.Header.Set("Authorization", "Bearer tok_abc")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusNotFound, rec.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	errObj, ok := body["error"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "not_found", errObj["code"])
}

func TestHandleDryRunPlan_Conflict(t *testing.T) {
	svc := &fakeDryRunSvc{err: analysis.NewError(409, "plan_version_conflict", "版本冲突",
		analysis.Detail{"plan_id": "pl_x", "expected": 3, "given": 2})}
	deps := newTestDeps()
	deps.PlanDryRuns = svc
	r := NewRouter(deps)
	req := httptest.NewRequest(http.MethodPost, "/v1/plans/pl_x/dry-run",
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

func TestHandleDryRunPlan_AuthRequired(t *testing.T) {
	deps := newTestDeps()
	deps.PlanDryRuns = &fakeDryRunSvc{}
	r := NewRouter(deps)
	req := httptest.NewRequest(http.MethodPost, "/v1/plans/pl_x/dry-run", nil) // 无 token
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestHandleDryRunPlan_NotImplemented(t *testing.T) {
	deps := newTestDeps() // PlanDryRuns 为 nil
	r := NewRouter(deps)
	req := httptest.NewRequest(http.MethodPost, "/v1/plans/pl_x/dry-run", nil)
	req.Header.Set("Authorization", "Bearer tok_abc")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusNotImplemented, rec.Code)
}
