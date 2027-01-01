package analysis

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ── fake runtime（fetch / render-sample）─────────────────────────────

type runtimeRoute struct {
	status  int
	body    string // 响应体 JSON
	headers map[string]string
}

// fakeRuntime 按路由回响应并记录请求 URL 顺序。阶段 1 并发抓取样本时
// handler 在 http server 的 goroutine 里跑，记录字段须加锁。
type fakeRuntime struct {
	mu      sync.Mutex
	routes  map[string]runtimeRoute
	fetches []string // 请求 URL 顺序
}

// fetchURLs 返回请求 URL 顺序副本。
func (f *fakeRuntime) fetchURLs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.fetches)
}

func (f *fakeRuntime) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		u, _ := req["url"].(string)
		f.mu.Lock()
		f.fetches = append(f.fetches, u)
		f.mu.Unlock()
		key := u
		if r.URL.Path == "/internal/v1/render-sample" {
			key = u + "|render"
		}
		rt, ok := f.routes[key]
		if !ok {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"detail":{"error":{"code":"connection_error","message":"no route"}}}`))
			return
		}
		for k, v := range rt.headers {
			w.Header().Set(k, v)
		}
		w.WriteHeader(rt.status)
		_, _ = w.Write([]byte(rt.body))
	})
}

func okFetch(body, url, outcome string, bytes int) runtimeRoute {
	b, _ := json.Marshal(map[string]any{
		"url": url, "http_status": 200, "content_type": "text/html",
		"bytes_received": bytes, "outcome": outcome, "robots_decision": "allowed",
		"body_markdown": body,
		"body_html":     body,
	})
	return runtimeRoute{status: 200, body: string(b)}
}

func TestOrchestrator_ClaimOne(t *testing.T) {
	fp := &fakePool{row: &errRow{err: pgx.ErrNoRows}}
	o := NewOrchestrator(fp, nil, nil, RunnerConfig{LeaseSec: 120})
	id, err := o.ClaimOne(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "", id)
}

func TestOrchestrator_ClaimOne_WithRow(t *testing.T) {
	fp := &fakePool{row: &oneRow{vals: []any{"an_x"}}}
	o := NewOrchestrator(fp, nil, nil, RunnerConfig{LeaseSec: 120})
	id, err := o.ClaimOne(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "an_x", id)
}

// oneRow 单列 Scan。
type oneRow struct{ vals []any }

func (r *oneRow) Scan(dest ...any) error {
	for i, d := range dest {
		if i >= len(r.vals) {
			break
		}
		switch dst := d.(type) {
		case *string:
			*dst = r.vals[i].(string)
		}
	}
	return nil
}

// ── process：端到端（fake runtime + fakePool）────────────────────────

func newOrchTest(t *testing.T) (*Orchestrator, *fakeRuntime, *fakePool, *recordingEvents) {
	t.Helper()
	fp := &fakePool{}
	rt := &fakeRuntime{routes: map[string]runtimeRoute{}}
	srv := httptest.NewServer(rt.handler())
	t.Cleanup(srv.Close)
	events := &recordingEvents{}
	o := NewOrchestrator(fp, NewRuntimeClient(RuntimeOptions{BaseURL: srv.URL, Token: "tok"}), events,
		RunnerConfig{
			Enabled: true, MaxRequests: 30, MaxBytes: 10 << 20, MaxDurationSec: 60,
			MaxLLMCostMicro: 100000, MaxLLMCalls: 10, SamplePages: 12, RenderPages: 4, LeaseSec: 120,
		})
	return o, rt, fp, events
}

func TestOrchestrator_Process_Ready(t *testing.T) {
	o, rt, fp, events := newOrchTest(t)
	origin := "http://mirror.local"
	rt.routes["http://mirror.local/"] = okFetch(
		`<html><head><title>Doc</title></head><body><h1>Docs</h1><a href="/docs/a">a</a><a href="/docs/b">b</a></body></html>`,
		origin+"/", "success", 100)
	rt.routes["http://mirror.local/robots.txt"] = okFetch(
		"User-agent: *\nAllow: /docs/\nSitemap: /sitemap.xml", origin+"/robots.txt", "success", 50)
	rt.routes["http://mirror.local/sitemap.xml"] = okFetch(
		`<?xml version="1.0"?><urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9"><url><loc>http://mirror.local/docs/a</loc><lastmod>2026-12-01</lastmod></url></urlset>`,
		origin+"/sitemap.xml", "success", 200)
	rt.routes["http://mirror.local/llms.txt"] = okFetch(
		"# Docs\n\n- [/docs/a](/docs/a)\n", origin+"/llms.txt", "success", 30)
	rt.routes["http://mirror.local/docs/a"] = okFetch("<html><body>content a</body></html>",
		origin+"/docs/a", "success", 80)

	// loadRow：QueryRow 返回行
	fp.row = &rowSeq{rows: []pgx.Row{
		&row6{vals: []any{"an_x", "t1", "http://mirror.local", nil, nil, time.Now()}},
	}}
	// sampleURLs：Query 返回空
	fp.rows = &emptyRows{}

	// emitEvent 的 EXISTS/MAX QueryRow
	require.NoError(t, o.process(context.Background(), "an_x"))

	// 断言：ready
	var ready bool
	for _, r := range fp.execRecords() {
		if strings.Contains(r.sql, "status = 'ready'") {
			ready = true
		}
	}
	assert.True(t, ready, "应标记 ready")
	// 事件：started + recon + sampling + ready
	var types []string
	for _, e := range events.recorded() {
		types = append(types, e.eventType)
	}
	assert.Equal(t, []string{EventAnalysisStarted, EventReconCompleted, EventSamplingCompleted, EventAnalysisReady}, types)
	// 样本写入
	assert.Contains(t, rt.fetchURLs(), "http://mirror.local/docs/a")
}

func TestOrchestrator_Process_BudgetExhausted(t *testing.T) {
	o, rt, fp, events := newOrchTest(t)
	origin := "http://mirror.local"
	rt.routes["http://mirror.local/"] = okFetch("<html><body>x</body></html>", origin+"/", "success", 100)
	rt.routes["http://mirror.local/robots.txt"] = okFetch("User-agent: *\n", origin+"/robots.txt", "success", 10)
	// budget 预设 max_requests=1 → 首页请求后超限
	fp.row = &rowSeq{rows: []pgx.Row{
		&row6{vals: []any{"an_x", "t1", "http://mirror.local",
			[]byte(`{"max_requests":1,"max_bytes":10485760,"max_duration_sec":60,"max_llm_cost_micros":100000,"max_llm_calls":10}`),
			nil, time.Now()}},
	}}
	fp.rows = &emptyRows{}
	require.NoError(t, o.process(context.Background(), "an_x"))

	var failed bool
	for _, r := range fp.execRecords() {
		if strings.Contains(r.sql, "status = 'failed'") {
			failed = true
		}
	}
	assert.True(t, failed)
	// 事件含 analysis.failed（partial）
	var foundFail bool
	for _, e := range events.recorded() {
		if e.eventType == EventAnalysisFailed {
			foundFail = true
			assert.Contains(t, string(e.data), "budget")
		}
	}
	assert.True(t, foundFail)
}

func TestOrchestrator_Process_SiteUnreachable(t *testing.T) {
	o, _, fp, events := newOrchTest(t)
	// 无首页路由 → connection_error → site_unreachable
	fp.row = &rowSeq{rows: []pgx.Row{
		&row6{vals: []any{"an_x", "t1", "http://mirror.local", nil, nil, time.Now()}},
	}}
	fp.rows = &emptyRows{}
	require.NoError(t, o.process(context.Background(), "an_x"))

	var failed bool
	for _, r := range fp.execRecords() {
		if strings.Contains(r.sql, "status = 'failed'") {
			failed = true
		}
	}
	assert.True(t, failed)
	var foundFail bool
	for _, e := range events.recorded() {
		if e.eventType == EventAnalysisFailed {
			foundFail = true
		}
	}
	assert.True(t, foundFail)
}

func TestOrchestrator_Process_ResumeNoDuplicateSamples(t *testing.T) {
	o, rt, fp, _ := newOrchTest(t)
	origin := "http://mirror.local"
	rt.routes["http://mirror.local/"] = okFetch(
		`<html><body><a href="/docs/a">a</a></body></html>`, origin+"/", "success", 50)
	rt.routes["http://mirror.local/robots.txt"] = okFetch("User-agent: *\nAllow: /docs/", origin+"/robots.txt", "success", 20)
	rt.routes["http://mirror.local/docs/a"] = okFetch("<html><body>content</body></html>", origin+"/docs/a", "success", 40)

	fp.row = &rowSeq{rows: []pgx.Row{
		&row6{vals: []any{"an_x", "t1", "http://mirror.local", nil, nil, time.Now()}},
	}}
	// 已有样本 /docs/a → 不重复抓
	fp.rows = &oneColRows{col: []any{"http://mirror.local/docs/a"}}

	require.NoError(t, o.process(context.Background(), "an_x"))
	for _, u := range rt.fetchURLs() {
		assert.NotEqual(t, "http://mirror.local/docs/a", u, "已有样本不重复抓取")
	}
}

func TestOrchestrator_Process_JSShellRenderSample(t *testing.T) {
	// JS 壳首页（noscript + 低文本占比）→ 渲染采样；headless 不可用
	//（422 provider_unavailable）时不 panic、整轮照常 ready。
	o, rt, fp, events := newOrchTest(t)
	origin := "http://mirror.local"
	shell := `<html><head><script id="__NEXT_DATA__" type="application/json">{"props":{"page":"/"}}` +
		`</script><script src="/assets/app.js" defer></script></head><body><noscript>Enable JS</noscript>` +
		`<nav><a href="/docs/a"></a><a href="/docs/b"></a></nav></body></html>`
	rt.routes[origin+"/"] = okFetch(shell, origin+"/", "success", 500)
	rt.routes[origin+"/robots.txt"] = okFetch("User-agent: *\nAllow: /docs/", origin+"/robots.txt", "success", 20)
	rt.routes[origin+"/docs/a"] = okFetch("<html><body>content a</body></html>", origin+"/docs/a", "success", 40)
	rt.routes[origin+"/docs/b"] = okFetch("<html><body>content b</body></html>", origin+"/docs/b", "success", 40)
	rt.routes[origin+"/sitemap.xml"] = okFetch(
		`<?xml version="1.0"?><urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9"><url><loc>http://mirror.local/docs/a</loc></url><url><loc>http://mirror.local/docs/b</loc></url></urlset>`,
		origin+"/sitemap.xml", "success", 120)
	// render-sample → 422（provider_unavailable，与 CS_HEADLESS_ENABLED=false 一致）
	rt.routes["http://mirror.local/docs/a|render"] = runtimeRoute{status: 422, body: `{"detail":{"error":{"code":"provider_unavailable","message":"headless not available"}}}`}
	rt.routes["http://mirror.local/docs/b|render"] = runtimeRoute{status: 422, body: `{"detail":{"error":{"code":"provider_unavailable","message":"headless not available"}}}`}

	fp.row = &rowSeq{rows: []pgx.Row{
		&row6{vals: []any{"an_x", "t1", "http://mirror.local", nil, nil, time.Now()}},
	}}
	fp.rows = &emptyRows{}
	require.NoError(t, o.process(context.Background(), "an_x"))
	t.Logf("fetches=%v", rt.fetchURLs())
	h := ParseHomeSignals(shell)
	t.Logf("home signals: ratio=%.4f scripts=%d noscript=%t rendering=%s requires_js=%t",
		h.TextRatio, h.ScriptCount, h.HasNoscript, h.Rendering, h.RequiresJS)
	for _, e := range events.recorded() {
		t.Logf("event %s: %s", e.eventType, string(e.data))
	}

	// 渲染采样被请求过（render 路由命中 → fetches 出现重复 URL 的 render 请求；
	// 422 降级时 renderCount 为 0，但请求已发出）
	var sawRender bool
	renderCount := map[string]int{}
	for _, u := range rt.fetchURLs() {
		renderCount[u]++
		if renderCount[u] > 1 {
			sawRender = true
		}
	}
	assert.True(t, sawRender, "JS 壳 → 应请求 render-sample（fetches 出现重复 URL）")
	// 整轮仍 ready，sampling_completed 带 js_shell_detected
	var ready bool
	var jsShell *bool
	for _, e := range events.recorded() {
		if e.eventType == EventAnalysisReady {
			ready = true
		}
		if e.eventType == EventSamplingCompleted {
			var d struct {
				JSShellDetected *bool `json:"js_shell_detected"`
			}
			_ = json.Unmarshal(e.data, &d)
			jsShell = d.JSShellDetected
		}
	}
	assert.True(t, ready)
	if jsShell != nil {
		assert.True(t, *jsShell, "js_shell_detected 应为 true")
	}
}

func TestOrchestrator_Process_RateLimitedHomeIsUnreachable(t *testing.T) {
	// runtime 限速饿死（rate_limited，等待预算耗尽）→ 站点不可达语义，
	// 不应把 retryable_error 直接当失败抛 internal_error。
	o, rt, fp, _ := newOrchTest(t)
	origin := "http://mirror.local"
	b, _ := json.Marshal(map[string]any{
		"url": origin + "/", "http_status": 0, "bytes_received": 0,
		"outcome": "retryable_error", "error_code": "rate_limited",
	})
	rt.routes[origin+"/"] = runtimeRoute{status: 200, body: string(b)}

	fp.row = &rowSeq{rows: []pgx.Row{
		&row6{vals: []any{"an_x", "t1", "http://mirror.local", nil, nil, time.Now()}},
	}}
	fp.rows = &emptyRows{}
	require.NoError(t, o.process(context.Background(), "an_x"))

	var stopReason string
	for _, r := range fp.execRecords() {
		if strings.Contains(r.sql, "status = 'failed'") {
			for i, a := range r.args {
				if s, ok := a.(string); ok && s == CodeSiteUnreachable {
					_ = i
					stopReason = s
				}
			}
		}
	}
	assert.Equal(t, CodeSiteUnreachable, stopReason, "rate_limited 首页 → site_unreachable")
}

func TestRebaseURLsToOrigin(t *testing.T) {
	in := []string{
		"https://mirror.local/docs/a", // 主机同、scheme/port 不同 → 重写
		"http://mirror.local/docs/b",  // 已一致 → 原样
		"https://other.local/x",       // 主机不同 → 原样
		"not a url",                   // 解析失败 → 原样
	}
	out := rebaseURLsToOrigin(in, "mirror.local:8081")
	assert.Equal(t, "http://mirror.local:8081/docs/a", out[0])
	assert.Equal(t, "http://mirror.local:8081/docs/b", out[1], "同主机不同端口也归一到入口")
	assert.Equal(t, "https://other.local/x", out[2])
	assert.Equal(t, "not a url", out[3])
}

// ── fakes：pgx.Row / pgx.Rows 变体 ───────────────────────────────────

// rowSeq 按顺序返回多个 row（QueryRow 每次取下一个；service_test 的 QueryRow 共享此类型）。
type rowSeq struct {
	rows []pgx.Row
	idx  int
}

func (r *rowSeq) next() pgx.Row {
	if r.idx >= len(r.rows) {
		return &errRow{err: pgx.ErrNoRows}
	}
	row := r.rows[r.idx]
	r.idx++
	return row
}

// Scan 满足 pgx.Row（rowSeq 直接作为行使用时的兜底）。
func (r *rowSeq) Scan(_ ...any) error { return pgx.ErrNoRows }

// row6 六列 Scan（loadRow / emitEvent）。
type row6 struct{ vals []any }

func (r *row6) Scan(dest ...any) error {
	for i, d := range dest {
		if i >= len(r.vals) {
			break
		}
		switch dst := d.(type) {
		case *string:
			if r.vals[i] != nil {
				*dst = r.vals[i].(string)
			}
		case **string:
			if s, ok := r.vals[i].(string); ok {
				*dst = &s
			}
		case *[]byte:
			if b, ok := r.vals[i].([]byte); ok {
				*dst = b
			}
		case *time.Time:
			if tm, ok := r.vals[i].(time.Time); ok {
				*dst = tm
			}
		case *bool:
			if b, ok := r.vals[i].(bool); ok {
				*dst = b
			}
		case *int:
			if n, ok := r.vals[i].(int); ok {
				*dst = n
			}
		}
	}
	return nil
}

// emptyRows 零行。
type emptyRows struct{}

func (e *emptyRows) Next() bool                                   { return false }
func (e *emptyRows) Close()                                       {}
func (e *emptyRows) CommandTag() pgconn.CommandTag                { return pgconn.NewCommandTag("SELECT 0") }
func (e *emptyRows) FieldDescriptions() []pgconn.FieldDescription { return nil }
func (e *emptyRows) RawValues() [][]byte                          { return nil }
func (e *emptyRows) Conn() *pgx.Conn                              { return nil }
func (e *emptyRows) Values() ([]any, error)                       { return nil, nil }
func (e *emptyRows) Err() error                                   { return nil }
func (e *emptyRows) TypeMap() *pgtype.Map                         { return nil }
func (e *emptyRows) Scan(...any) error                            { return pgx.ErrNoRows }

// oneColRows 单列行。
type oneColRows struct {
	col []any
	idx int
}

func (r *oneColRows) Next() bool {
	r.idx++
	return r.idx-1 < len(r.col)
}
func (r *oneColRows) Close()                                       {}
func (r *oneColRows) CommandTag() pgconn.CommandTag                { return pgconn.NewCommandTag("SELECT") }
func (r *oneColRows) FieldDescriptions() []pgconn.FieldDescription { return nil }
func (r *oneColRows) RawValues() [][]byte                          { return nil }
func (r *oneColRows) Conn() *pgx.Conn                              { return nil }
func (r *oneColRows) Values() ([]any, error)                       { return nil, nil }
func (r *oneColRows) Err() error                                   { return nil }
func (r *oneColRows) TypeMap() *pgtype.Map                         { return nil }
func (r *oneColRows) Scan(dest ...any) error {
	if r.idx-1 >= len(r.col) {
		return pgx.ErrNoRows
	}
	if s, ok := dest[0].(*string); ok {
		*s = r.col[r.idx-1].(string)
	}
	return nil
}

// recordingEvents 记录 Append。并发抓取样本时 Append 可能来自不同
// goroutine，mu 保护 items。
type recordingEvents struct {
	mu    sync.Mutex
	items []recordedEvent
}

// recorded 返回事件副本。
func (r *recordingEvents) recorded() []recordedEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.items)
}

type recordedEvent struct {
	tenantID  string
	subjectID string
	seq       int64
	eventType string
	data      json.RawMessage
}

func (r *recordingEvents) Append(_ context.Context, tenantID, subjectID string, seq int64, eventType string, data json.RawMessage) error {
	r.mu.Lock()
	r.items = append(r.items, recordedEvent{tenantID, subjectID, seq, eventType, data})
	r.mu.Unlock()
	return nil
}
