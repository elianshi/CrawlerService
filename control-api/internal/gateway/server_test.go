package gateway

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/elianshi/CrawlerService/control-api/internal/analysis"
	"github.com/elianshi/CrawlerService/control-api/internal/platform"
	"github.com/elianshi/CrawlerService/control-api/internal/store"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func newTestDeps() Dependencies {
	return Dependencies{
		Logger:      discardLogger(),
		Metrics:     platform.NewMetrics(newTestRegistry(), "control-api", "test"),
		Keys:        newKeyStoreForTest(),
		Idempotency: store.NewMemoryIdempotencyStore(0),
		Readiness: NewAggregateChecker(
			CheckItem{Name: "postgres", Check: func(context.Context) string { return "ok" }},
			CheckItem{Name: "redis", Check: func(context.Context) string { return "ok" }},
			CheckItem{Name: "object_store", Check: func(context.Context) string { return "ok" }},
		),
		RatePerMin: 0,
	}
}

func newTestRegistry() *promRegistry {
	return prometheus.NewRegistry()
}

type promRegistry = prometheus.Registry

func newKeyStoreForTest() KeyStore {
	ks := store.NewMemoryKeyStore()
	ks.Seed("key_1", "t_local", "tok_abc", []string{"analysis:read", "analysis:write", "plan:read", "plan:write", "mcp:approve"})
	return ks
}

func TestNewRouter_HealthzNoAuth(t *testing.T) {
	r := NewRouter(newTestDeps())
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	assert.Equal(t, http.StatusOK, rec.Code)
	var body map[string]string
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "ok", body["status"])
}

func TestNewRouter_ReadyzOK(t *testing.T) {
	r := NewRouter(newTestDeps())
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	assert.Equal(t, http.StatusOK, rec.Code)
	var body struct {
		Status string            `json:"status"`
		Checks map[string]string `json:"checks"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "ok", body.Status)
	assert.Equal(t, "ok", body.Checks["postgres"])
	assert.Equal(t, "ok", body.Checks["redis"])
	assert.Equal(t, "ok", body.Checks["object_store"])
}

func TestNewRouter_ReadyzDegraded(t *testing.T) {
	deps := newTestDeps()
	deps.Readiness = NewAggregateChecker(
		CheckItem{Name: "postgres", Check: func(context.Context) string { return "ok" }},
		CheckItem{Name: "redis", Check: func(context.Context) string { return "fail" }},
		CheckItem{Name: "object_store", Check: func(context.Context) string { return "ok" }},
	)
	r := NewRouter(deps)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	var body struct {
		Status string `json:"status"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "degraded", body.Status)
}

func TestNewRouter_AuthRequiredOnV1(t *testing.T) {
	r := NewRouter(newTestDeps())
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/analyses", nil))
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Contains(t, rec.Body.String(), `"code":"unauthorized"`)
}

func TestNewRouter_NotFoundEnvelope(t *testing.T) {
	r := NewRouter(newTestDeps())
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/nope", nil))
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Contains(t, rec.Body.String(), `"code":"not_found"`)
}

func TestNewAdminRouter_Metrics(t *testing.T) {
	reg := prometheus.NewRegistry()
	platform.NewMetrics(reg, "control-api", "test")
	r := NewAdminRouter(reg)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	assert.Equal(t, http.StatusOK, rec.Code)
	// 注册表指标：build_info 应出现。
	assert.Contains(t, rec.Body.String(), "build_info")
}

func TestNewAdminRouter_MetricsDefaultRegistry(t *testing.T) {
	r := NewAdminRouter(nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "go_goroutines")
}

// ── /v1/analyses（T-P1-12）────────────────────────────────────────────

// fakeAnalysisSvc 是 AnalysisService 测试替身。
type fakeAnalysisSvc struct {
	createOut  *analysis.AnalysisCreatedResponse
	createErr  *analysis.APIError
	getOut     *analysis.AnalysisDetailResponse
	getErr     *analysis.APIError
	listOut    []analysis.ListEntry
	listCur    string
	listErr    *analysis.APIError
	lastCreate TenantID2
}

type TenantID2 = string

func (f *fakeAnalysisSvc) Create(_ context.Context, tenantID, idemKey string, _ analysis.CreateAnalysisRequest) (*analysis.AnalysisCreatedResponse, *analysis.APIError) {
	f.lastCreate = tenantID
	if f.createErr != nil {
		return nil, f.createErr
	}
	return f.createOut, nil
}

func (f *fakeAnalysisSvc) Get(_ context.Context, tenantID, id string) (*analysis.AnalysisDetailResponse, *analysis.APIError) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	return f.getOut, nil
}

func (f *fakeAnalysisSvc) List(_ context.Context, tenantID string, limit int, cursor, statusFilter string) ([]analysis.ListEntry, string, *analysis.APIError) {
	if f.listErr != nil {
		return nil, "", f.listErr
	}
	return f.listOut, f.listCur, nil
}

func TestNewRouter_Analyses_CreateGetList(t *testing.T) {
	deps := newTestDeps()
	svc := &fakeAnalysisSvc{
		createOut: &analysis.AnalysisCreatedResponse{
			AnalysisID: "an_test1",
			Status:     "queued",
			CreatedAt:  time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC),
		},
		getOut: &analysis.AnalysisDetailResponse{
			AnalysisID: "an_test1",
			Status:     "queued",
		},
		listOut: []analysis.ListEntry{
			{AnalysisID: "an_test1", Status: "queued"},
		},
	}
	deps.Analyses = svc
	r := NewRouter(deps)

	// POST /v1/analyses（带 token）
	req := httptest.NewRequest(http.MethodPost, "/v1/analyses", strings.NewReader(`{"url":"https://example.com"}`))
	req.Header.Set("Authorization", "Bearer tok_abc")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusCreated, rec.Code)
	var created analysis.AnalysisCreatedResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &created))
	assert.Equal(t, "an_test1", created.AnalysisID)
	assert.Equal(t, "queued", created.Status)

	// GET /v1/analyses/an_test1
	req = httptest.NewRequest(http.MethodGet, "/v1/analyses/an_test1", nil)
	req.Header.Set("Authorization", "Bearer tok_abc")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)
	var detail analysis.AnalysisDetailResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &detail))
	assert.Equal(t, "an_test1", detail.AnalysisID)

	// GET /v1/analyses（列表）
	req = httptest.NewRequest(http.MethodGet, "/v1/analyses", nil)
	req.Header.Set("Authorization", "Bearer tok_abc")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)
	var list map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
	assert.NotNil(t, list["items"])
}

func TestNewRouter_Analyses_NotImplemented(t *testing.T) {
	deps := newTestDeps() // Analyses 为 nil
	r := NewRouter(deps)
	req := httptest.NewRequest(http.MethodPost, "/v1/analyses", strings.NewReader(`{"url":"https://x.example.com"}`))
	req.Header.Set("Authorization", "Bearer tok_abc")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusNotImplemented, rec.Code)
}

func TestNewRouter_Analyses_AuthRequired(t *testing.T) {
	deps := newTestDeps()
	deps.Analyses = &fakeAnalysisSvc{}
	r := NewRouter(deps)
	req := httptest.NewRequest(http.MethodGet, "/v1/analyses", nil) // 无 token
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestNewRouter_Analyses_InvalidJSON(t *testing.T) {
	deps := newTestDeps()
	deps.Analyses = &fakeAnalysisSvc{}
	r := NewRouter(deps)
	req := httptest.NewRequest(http.MethodPost, "/v1/analyses", strings.NewReader(`{bad`))
	req.Header.Set("Authorization", "Bearer tok_abc")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), `"code":"invalid_request"`)
}

func TestNewRouter_RequestIDAndLogging(t *testing.T) {
	deps := newTestDeps()
	r := NewRouter(deps)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	assert.NotEmpty(t, rec.Header().Get("X-Request-Id"))
}
