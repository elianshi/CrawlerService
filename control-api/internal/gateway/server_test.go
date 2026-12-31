package gateway

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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

func TestNewRouter_RequestIDAndLogging(t *testing.T) {
	deps := newTestDeps()
	r := NewRouter(deps)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	assert.NotEmpty(t, rec.Header().Get("X-Request-Id"))
}
