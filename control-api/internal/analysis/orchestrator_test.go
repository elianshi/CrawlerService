package analysis

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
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

type fakeRuntime struct {
	routes  map[string]runtimeRoute
	fetches []string // 请求 URL 顺序
}

func (f *fakeRuntime) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		u, _ := req["url"].(string)
		f.fetches = append(f.fetches, u)
		rt, ok := f.routes[u]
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
	for _, r := range fp.execs {
		if strings.Contains(r.sql, "status = 'ready'") {
			ready = true
		}
	}
	assert.True(t, ready, "应标记 ready")
	// 事件：started + recon + sampling + ready
	var types []string
	for _, e := range events.items {
		types = append(types, e.eventType)
	}
	assert.Equal(t, []string{EventAnalysisStarted, EventReconCompleted, EventSamplingCompleted, EventAnalysisReady}, types)
	// 样本写入
	assert.Contains(t, rt.fetches, "http://mirror.local/docs/a")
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
	for _, r := range fp.execs {
		if strings.Contains(r.sql, "status = 'failed'") {
			failed = true
		}
	}
	assert.True(t, failed)
	// 事件含 analysis.failed（partial）
	var foundFail bool
	for _, e := range events.items {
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
	for _, r := range fp.execs {
		if strings.Contains(r.sql, "status = 'failed'") {
			failed = true
		}
	}
	assert.True(t, failed)
	var foundFail bool
	for _, e := range events.items {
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
	for _, u := range rt.fetches {
		assert.NotEqual(t, "http://mirror.local/docs/a", u, "已有样本不重复抓取")
	}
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

// recordingEvents 记录 Append。
type recordingEvents struct {
	items []recordedEvent
}

type recordedEvent struct {
	tenantID  string
	subjectID string
	seq       int64
	eventType string
	data      json.RawMessage
}

func (r *recordingEvents) Append(_ context.Context, tenantID, subjectID string, seq int64, eventType string, data json.RawMessage) error {
	r.items = append(r.items, recordedEvent{tenantID, subjectID, seq, eventType, data})
	return nil
}
