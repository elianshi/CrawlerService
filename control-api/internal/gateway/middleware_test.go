package gateway

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/elianshi/CrawlerService/control-api/internal/platform"
	"github.com/elianshi/CrawlerService/control-api/internal/store"
)

// ── RequestID ────────────────────────────────────────────────────────

func TestRequestIDMiddleware_Generates(t *testing.T) {
	h := RequestIDMiddleware()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.NotEmpty(t, RequestID(r.Context()))
		w.WriteHeader(http.StatusOK)
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	assert.NotEmpty(t, rec.Header().Get("X-Request-Id"))
	assert.True(t, strings.HasPrefix(rec.Header().Get("X-Request-Id"), "req_"))
	assert.Len(t, rec.Header().Get("X-Request-Id"), 30) // req_ + 26
}

func TestRequestIDMiddleware_PassesThrough(t *testing.T) {
	h := RequestIDMiddleware()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "req_custom123", RequestID(r.Context()))
	}))
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("X-Request-Id", "req_custom123")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	assert.Equal(t, "req_custom123", rec.Header().Get("X-Request-Id"))
}

func TestRequestIDMiddleware_RejectsInvalid(t *testing.T) {
	h := RequestIDMiddleware()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.NotEqual(t, "bad id!", RequestID(r.Context()))
	}))
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("X-Request-Id", "bad id!")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	assert.True(t, strings.HasPrefix(rec.Header().Get("X-Request-Id"), "req_"))
}

// ── 错误信封 ─────────────────────────────────────────────────────────

func TestWriteError_Envelope(t *testing.T) {
	rec := httptest.NewRecorder()
	WriteError(rec, http.StatusConflict,
		ErrConflict("plan_not_validated", "计划未校验", Detail{"allowed_fields": []string{"scope.max_pages"}}),
		"req_abc")
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Equal(t, "application/json; charset=utf-8", rec.Header().Get("Content-Type"))
	body := rec.Body.String()
	assert.Contains(t, body, `"code":"plan_not_validated"`)
	assert.Contains(t, body, `"request_id":"req_abc"`)
	assert.Contains(t, body, `"details":[{"allowed_fields":["scope.max_pages"]}]`)
	assert.Contains(t, body, `"error":`)
}

func TestErrorEnvelopeMiddleware_APIError(t *testing.T) {
	mw := ErrorEnvelopeMiddleware(discardLogger())
	h := mw
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/v1/analyses/an_x", nil)
	req = req.WithContext(context.WithValue(req.Context(), CtxRequestID, "req_zzz"))
	h(rec, req, ErrNotFound("not_found"))
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Contains(t, rec.Body.String(), `"request_id":"req_zzz"`)
	assert.Contains(t, rec.Body.String(), `"code":"not_found"`)
}

func TestErrorEnvelopeMiddleware_NonAPIError(t *testing.T) {
	mw := ErrorEnvelopeMiddleware(discardLogger())
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	mw(rec, req, assertError{})
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Contains(t, rec.Body.String(), `"code":"internal_error"`)
}

type assertError struct{}

func (assertError) Error() string { return "boom" }

// ── 鉴权 ─────────────────────────────────────────────────────────────

func newKeyStore(t *testing.T) KeyStore {
	ks := store.NewMemoryKeyStore()
	ks.Seed("key_1", "t_local", "tok_abc", []string{"analysis:read", "analysis:write", "mcp:approve"})
	return ks
}

func TestAuthMiddleware_OK(t *testing.T) {
	h := AuthMiddleware(newKeyStore(t))(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := PrincipalFrom(r.Context())
		require.NotNil(t, p)
		assert.Equal(t, "t_local", TenantID(r.Context()))
		assert.True(t, p.HasScope("analysis:write"))
		assert.True(t, p.HasScope("mcp:approve"))
		assert.False(t, p.HasScope("kb:admin"))
		WriteJSON(w, http.StatusOK, map[string]string{"tenant": TenantID(r.Context())})
	}))
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Authorization", "Bearer tok_abc")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)
}

func TestAuthMiddleware_Missing(t *testing.T) {
	h := AuthMiddleware(newKeyStore(t))(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("不应到达 handler")
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Contains(t, rec.Body.String(), `"code":"unauthorized"`)
}

func TestAuthMiddleware_UnknownKey(t *testing.T) {
	h := AuthMiddleware(newKeyStore(t))(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("不应到达 handler")
	}))
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Authorization", "Bearer tok_wrong")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestAuthMiddleware_RevokedKey(t *testing.T) {
	ks := store.NewMemoryKeyStore()
	ks.Seed("key_2", "t_x", "tok_rev", []string{"analysis:read"})
	// Seed 只建 active；revoked 行为由 LookupByKey 的 Status 判断覆盖：
	// 用自定义 KeyStore 返回 revoked 记录验证 401。
	h := AuthMiddleware(revokedKeyStore{})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("不应到达 handler")
	}))
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Authorization", "Bearer tok_rev")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

type revokedKeyStore struct{}

func (revokedKeyStore) LookupByKey(context.Context, string) (*store.KeyRecord, error) {
	return &store.KeyRecord{KeyID: "k", TenantID: "t", Scopes: []string{"analysis:read"}, Status: "revoked"}, nil
}

func TestRequireScope(t *testing.T) {
	// 注意：RequireScope 在外层（先于 AuthMiddleware 执行时拿不到 principal），
	// 路由中应为 Auth → RequireScope → handler；此处按该顺序组合验证。
	authed := AuthMiddleware(newKeyStore(t))
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		WriteJSON(w, http.StatusOK, map[string]string{"ok": "true"})
	})
	h := authed(RequireScope("mcp:approve")(handler))
	req := func() *http.Request {
		r := httptest.NewRequest(http.MethodPost, "/", nil)
		r.Header.Set("Authorization", "Bearer tok_abc")
		return r
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req())
	assert.Equal(t, http.StatusOK, rec.Code)

	h2 := authed(RequireScope("kb:admin")(handler))
	rec2 := httptest.NewRecorder()
	h2.ServeHTTP(rec2, req())
	assert.Equal(t, http.StatusForbidden, rec2.Code)
	assert.Contains(t, rec2.Body.String(), `"code":"forbidden"`)
}

// ── 幂等 ─────────────────────────────────────────────────────────────

func TestIdempotencyMiddleware_Replay(t *testing.T) {
	st := store.NewMemoryIdempotencyStore(0)
	h := IdempotencyMiddleware(st, "analyses")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		WriteJSON(w, http.StatusCreated, map[string]string{"analysis_id": "an_1"})
	}))
	req := func() *http.Request {
		r := httptest.NewRequest(http.MethodPost, "/v1/analyses", nil)
		r.Header.Set("Idempotency-Key", "key-1")
		return r.WithContext(context.WithValue(r.Context(), CtxTenantID, "t_local"))
	}

	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req())
	assert.Equal(t, http.StatusCreated, rec1.Code)
	assert.Empty(t, rec1.Header().Get("Idempotent-Replay"))

	// 第二次：同 key 重放
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req())
	assert.Equal(t, http.StatusCreated, rec2.Code)
	assert.Equal(t, "true", rec2.Header().Get("Idempotent-Replay"))
	assert.Contains(t, rec2.Body.String(), `"analysis_id":"an_1"`)
}

func TestIdempotencyMiddleware_NoKeyPassesThrough(t *testing.T) {
	st := store.NewMemoryIdempotencyStore(0)
	called := false
	h := IdempotencyMiddleware(st, "analyses")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		WriteJSON(w, http.StatusOK, nil)
	}))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", nil))
	assert.True(t, called)
}

// ── 边缘限流 ─────────────────────────────────────────────────────────

func TestRateLimitMiddleware(t *testing.T) {
	h := RateLimitMiddleware(2)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		WriteJSON(w, http.StatusOK, nil)
	}))
	req := func() *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		return r.WithContext(context.WithValue(r.Context(), CtxTenantID, "t_a"))
	}
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req())
	assert.Equal(t, http.StatusOK, rec1.Code)
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req())
	assert.Equal(t, http.StatusOK, rec2.Code)
	rec3 := httptest.NewRecorder()
	h.ServeHTTP(rec3, req())
	assert.Equal(t, http.StatusTooManyRequests, rec3.Code)
	assert.Contains(t, rec3.Body.String(), `"code":"rate_limited"`)
}

func TestRateLimitMiddleware_Disabled(t *testing.T) {
	h := RateLimitMiddleware(0)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		WriteJSON(w, http.StatusOK, nil)
	}))
	for i := 0; i < 5; i++ {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
		assert.Equal(t, http.StatusOK, rec.Code)
	}
}

// ── 就绪聚合 ─────────────────────────────────────────────────────────

func TestAggregateChecker(t *testing.T) {
	c := NewAggregateChecker(
		CheckItem{Name: "postgres", Check: func(context.Context) string { return "ok" }},
		CheckItem{Name: "redis", Check: func(context.Context) string { return "" }},
		CheckItem{Name: "object_store", Check: func(context.Context) string { return "fail" }},
	)
	checks := c.Check(context.Background())
	assert.Equal(t, "ok", checks["postgres"])
	assert.Equal(t, "ok", checks["redis"])
	assert.Equal(t, "fail", checks["object_store"])
}

func TestAggregateChecker_Empty(t *testing.T) {
	c := NewAggregateChecker()
	checks := c.Check(context.Background())
	assert.Empty(t, checks)
}

var _ = platform.FieldRequestID
