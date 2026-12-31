// Package gateway — 中间件：request_id、Bearer 鉴权→tenant/scopes、错误信封、
// Idempotency-Key、边缘限流（T-P1-04）。
//
// 约定（docs/05 §1.2、§1.4、release 详设 §6.1）：
//   - 每个响应带 X-Request-Id（无入站则生成 req_<ULID>）；
//   - 错误信封带 request_id；
//   - 创建类 POST 接受 Idempotency-Key（24h 重放，响应头 Idempotent-Replay: true）。
package gateway

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/elianshi/CrawlerService/control-api/internal/platform"
	"github.com/elianshi/CrawlerService/control-api/internal/store"
)

// contextKey 类型安全的上下文键。
type contextKey string

const (
	CtxRequestID contextKey = "request_id"
	CtxTenantID  contextKey = "tenant_id"
	CtxScopes    contextKey = "scopes"
	CtxPrincipal contextKey = "principal"
)

// Principal 是鉴权后的调用方（P1：静态 API Key → 租户 + scopes）。
type Principal struct {
	TenantID string
	Scopes   []string
	KeyID    string
}

// HasScope 报告 principal 是否有所需 scope。
func (p Principal) HasScope(scope string) bool {
	for _, s := range p.Scopes {
		if s == scope {
			return true
		}
	}
	return false
}

// RequestID 从上下文取 request_id。
func RequestID(ctx context.Context) string {
	v, _ := ctx.Value(CtxRequestID).(string)
	return v
}

// TenantID 从上下文取租户。
func TenantID(ctx context.Context) string {
	v, _ := ctx.Value(CtxTenantID).(string)
	return v
}

// PrincipalFrom 从上下文取 principal（未鉴权时 nil）。
func PrincipalFrom(ctx context.Context) *Principal {
	p, _ := ctx.Value(CtxPrincipal).(*Principal)
	return p
}

// ScopesFrom 从上下文取 scopes。
func ScopesFrom(ctx context.Context) []string {
	s, _ := ctx.Value(CtxScopes).([]string)
	return s
}

// RequestIDMiddleware 生成或透传 request_id，写 X-Request-Id 响应头。
// 入站头名 X-Request-Id（release 详设 §6.1）；非法/缺失则生成 req_<ULID>。
func RequestIDMiddleware() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rid := strings.TrimSpace(r.Header.Get("X-Request-Id"))
			if rid == "" || len(rid) > 128 || !validRequestID(rid) {
				rid = platform.NewID("req")
			}
			w.Header().Set("X-Request-Id", rid)
			ctx := context.WithValue(r.Context(), CtxRequestID, rid)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func validRequestID(rid string) bool {
	// req_ + 26 字符 ULID；其余前缀容忍（入站可能来自其他服务）
	if len(rid) < 8 || len(rid) > 128 {
		return false
	}
	for _, c := range rid {
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-' {
			continue
		}
		return false
	}
	return true
}

// LoggerMiddleware 请求日志（方法/路由/状态/耗时/request_id；不含 body 与敏感头）。
func LoggerMiddleware(logger *slog.Logger, metrics *platform.Metrics) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
			next.ServeHTTP(ww, r)
			dur := time.Since(start)
			route := routePattern(r)
			if metrics != nil {
				metrics.RequestsTotal.WithLabelValues(route, r.Method, statusClass(ww.Status())).Inc()
				metrics.RequestDuration.WithLabelValues(route, r.Method).Observe(dur.Seconds())
			}
			logger.Info("http.request",
				"method", r.Method,
				"route", route,
				"status", ww.Status(),
				"duration_ms", dur.Milliseconds(),
				platform.FieldRequestID, RequestID(r.Context()),
			)
		})
	}
}

func statusClass(status int) string {
	switch {
	case status >= 500:
		return "5xx"
	case status >= 400:
		return "4xx"
	case status >= 300:
		return "3xx"
	default:
		return "2xx"
	}
}

// routePattern 用 chi 的 RoutePattern（模板路径，不用原始 URL，控制 label 基数）。
func routePattern(r *http.Request) string {
	if rp := chi.RouteContext(r.Context()).RoutePattern(); rp != "" {
		return rp
	}
	return r.URL.Path
}

// RecovererMiddleware panic → 500 internal_error 信封（堆栈仅进日志）。
func RecovererMiddleware(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if rec := recover(); rec != nil {
					logger.Error("http.panic",
						"panic", rec,
						"route", routePattern(r),
						platform.FieldRequestID, RequestID(r.Context()),
					)
					if w.Header().Get("Content-Type") == "" {
						WriteError(w, http.StatusInternalServerError, ErrInternal("internal_error"), RequestID(r.Context()))
					}
				}
			}()
			next.ServeHTTP(w, r)
		})
	}
}

// ErrorEnvelopeMiddleware 把 handler 返回的 *APIError 转成信封响应。
// chi 的 http.ErrorHandler 约定：handler 返回 error 时调用。
func ErrorEnvelopeMiddleware(logger *slog.Logger) func(http.ResponseWriter, *http.Request, error) {
	return func(w http.ResponseWriter, r *http.Request, err error) {
		apiErr := AsAPIError(err)
		if apiErr == nil {
			apiErr = ErrInternal("internal_error")
		}
		if apiErr.Status >= http.StatusInternalServerError {
			logger.Error("http.error",
				"code", apiErr.Code,
				"message", apiErr.Message,
				"route", routePattern(r),
				platform.FieldRequestID, RequestID(r.Context()),
			)
		}
		WriteError(w, apiErr.Status, apiErr, RequestID(r.Context()))
	}
}

// ── 鉴权 ─────────────────────────────────────────────────────────────

// KeyStore 是 API Key 查询接口（T-P1-12 起接 store；骨架用静态/种子实现）。
type KeyStore interface {
	// LookupByKey 按 sha256(key) 查 key 记录；未找到返回 (nil, nil)。
	LookupByKey(ctx context.Context, keyHash string) (*KeyRecord, error)
}

// KeyRecord 是 api_keys 表行（P1 最小字段）。
type KeyRecord = store.KeyRecord

// KeyRecord 兼容说明：gateway 直接复用 store 包的同名类型（字段一致）。

// AuthMiddleware 解析 Authorization: Bearer <token> → principal（tenant/scopes）。
// 令牌即 sha256 hex 比对 KeyStore；scope 校验在用例层（required_scopes）。
// 公开路由（/healthz /readyz）不挂此中间件。
func AuthMiddleware(store KeyStore) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			token, ok := bearerToken(r)
			if !ok {
				writeAuthError(w, r, ErrUnauthorized("missing bearer token"))
				return
			}
			hash := sha256Hex(token)
			rec, err := store.LookupByKey(r.Context(), hash)
			if err != nil {
				writeAuthError(w, r, ErrInternal("internal_error"))
				return
			}
			if rec == nil || rec.Status != "active" {
				writeAuthError(w, r, ErrUnauthorized("unknown or revoked api key"))
				return
			}
			p := Principal{TenantID: rec.TenantID, Scopes: rec.Scopes, KeyID: rec.KeyID}
			ctx := context.WithValue(r.Context(), CtxPrincipal, &p)
			ctx = context.WithValue(ctx, CtxTenantID, rec.TenantID)
			ctx = context.WithValue(ctx, CtxScopes, rec.Scopes)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func writeAuthError(w http.ResponseWriter, r *http.Request, e *APIError) {
	WriteError(w, e.Status, e, RequestID(r.Context()))
}

func bearerToken(r *http.Request) (string, bool) {
	h := r.Header.Get("Authorization")
	if h == "" {
		return "", false
	}
	parts := strings.SplitN(h, " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return "", false
	}
	tok := strings.TrimSpace(parts[1])
	if tok == "" {
		return "", false
	}
	return tok, true
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// RequireScope 返回中间件：principal 必须有所需 scope，否则 403 forbidden。
func RequireScope(scope string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p := PrincipalFrom(r.Context())
			if p == nil || !p.HasScope(scope) {
				WriteError(w, http.StatusForbidden,
					ErrForbidden("missing scope "+scope, Detail{"required_scope": scope}),
					RequestID(r.Context()))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// ── 幂等 ─────────────────────────────────────────────────────────────

// IdempotencyStore 是幂等键存取接口（T-P1-12 接 store PG 表；骨架用内存实现）。
type IdempotencyStore interface {
	// Get 返回已存响应（code/body）；无记录或已过期返回 (nil, false)。
	Get(ctx context.Context, tenantID, scope, key string) (*IdempotentRecord, bool)
	// Put 存响应；过期时间由实现处理（24h）。
	Put(ctx context.Context, tenantID, scope, key string, rec IdempotentRecord) error
}

// IdempotentRecord 是首次响应的存档（复用 store 包类型，字段一致）。
type IdempotentRecord = store.IdempotentRecord

// CtxIdempotencyKey 是幂等键上下文键（用例层落库用，T-P1-12）。
const CtxIdempotencyKey contextKey = "idempotency_key"

// IdempotencyKeyFrom 从上下文取幂等键（无则空串）。
func IdempotencyKeyFrom(ctx context.Context) string {
	v, _ := ctx.Value(CtxIdempotencyKey).(string)
	return v
}

// IdempotencyMiddleware：POST 带 Idempotency-Key 时，同租户同 key 24h 内重放首次响应。
// 响应头 Idempotent-Replay: true。scope 由调用方注入（如 "analyses"）。
// 实现：缓冲完整响应（状态 + body），首次透传并存档；命中时重放存档。
func IdempotencyMiddleware(store IdempotencyStore, scope string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
			if key == "" || r.Method != http.MethodPost {
				next.ServeHTTP(w, r)
				return
			}
			tenantID := TenantID(r.Context())
			// 幂等键进上下文（用例层落库 analyses.idempotency_key）
			r = r.WithContext(context.WithValue(r.Context(), CtxIdempotencyKey, key))
			if rec, ok := store.Get(r.Context(), tenantID, scope, key); ok {
				h := w.Header()
				h.Set("Idempotent-Replay", "true")
				h.Set("Content-Type", "application/json; charset=utf-8")
				w.WriteHeader(rec.StatusCode)
				_, _ = w.Write(rec.Body)
				return
			}
			buf := new(bytes.Buffer)
			rw := &bufferedResponseWriter{buf: buf, status: http.StatusOK}
			next.ServeHTTP(rw, r)
			_ = store.Put(r.Context(), tenantID, scope, key, IdempotentRecord{
				StatusCode: rw.status,
				Body:       buf.Bytes(),
			})
			for k, vs := range rw.header {
				for _, v := range vs {
					w.Header().Add(k, v)
				}
			}
			w.WriteHeader(rw.status)
			_, _ = w.Write(buf.Bytes())
		})
	}
}

// bufferedResponseWriter 缓冲状态与 body，供幂等重放与透传。
type bufferedResponseWriter struct {
	header http.Header
	buf    *bytes.Buffer
	status int
}

func (rw *bufferedResponseWriter) Header() http.Header {
	if rw.header == nil {
		rw.header = make(http.Header)
	}
	return rw.header
}
func (rw *bufferedResponseWriter) WriteHeader(status int) {
	rw.status = status
}
func (rw *bufferedResponseWriter) Write(p []byte) (int, error) {
	return rw.buf.Write(p)
}

// ── 边缘限流 ─────────────────────────────────────────────────────────

// RateLimitMiddleware 按租户每分钟请求数限流（429 rate_limited）。
// ratePerMin <= 0 时关闭。P1 进程内令牌桶（多实例时换 Redis，见 queue 包）。
func RateLimitMiddleware(ratePerMin int) func(http.Handler) http.Handler {
	if ratePerMin <= 0 {
		return func(next http.Handler) http.Handler { return next }
	}
	buckets := newRateLimiter(ratePerMin)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			tenantID := TenantID(r.Context())
			if tenantID == "" {
				tenantID = "_anon"
			}
			if !buckets.Allow(tenantID) {
				WriteError(w, http.StatusTooManyRequests, ErrRateLimited("rate limit exceeded"), RequestID(r.Context()))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// tokenBucketLimiter 固定窗口计数（每窗口重置），进程内。
type tokenBucketLimiter struct {
	ratePerMin int
	mu         sync.Mutex
	counters   map[string]*windowCounter
}

type windowCounter struct {
	windowStart time.Time
	count       int
}

func newRateLimiter(ratePerMin int) *tokenBucketLimiter {
	return &tokenBucketLimiter{
		ratePerMin: ratePerMin,
		counters:   make(map[string]*windowCounter),
	}
}

func (l *tokenBucketLimiter) Allow(key string) bool {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	w, ok := l.counters[key]
	if !ok || now.Sub(w.windowStart) >= time.Minute {
		l.counters[key] = &windowCounter{windowStart: now, count: 1}
		return true
	}
	w.count++
	return w.count <= l.ratePerMin
}
