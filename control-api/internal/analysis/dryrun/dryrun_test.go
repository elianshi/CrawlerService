package dryrun

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/elianshi/CrawlerService/control-api/api"
	"github.com/elianshi/CrawlerService/control-api/internal/analysis"
	"github.com/elianshi/CrawlerService/control-api/internal/analysis/validator"
	"github.com/elianshi/CrawlerService/control-api/internal/guard"
	"github.com/elianshi/CrawlerService/control-api/internal/llm"
)

// ── fake pool（SQL 分发；同 analysis 包 fakePool 先例）────────────────

type fakePool struct {
	mu    sync.Mutex
	execs []execRec
	// QueryRow 按 SQL 内容分发。
	planRow pgx.Row // FROM control.crawl_plans
	sigRow  pgx.Row // FROM control.site_profiles
	seqRow  pgx.Row // SELECT COALESCE(MAX(seq), 0) + 1 FROM control.task_events
	// Query → analysis_samples 结果。
	samples  pgx.Rows
	queryErr error
	execErr  error
}

type execRec struct {
	sql  string
	args []any
}

func (f *fakePool) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	f.mu.Lock()
	f.execs = append(f.execs, execRec{sql: sql, args: args})
	f.mu.Unlock()
	if f.execErr != nil {
		return pgconn.CommandTag{}, f.execErr
	}
	return pgconn.NewCommandTag("UPDATE 1"), nil
}

func (f *fakePool) QueryRow(_ context.Context, sql string, _ ...any) pgx.Row {
	switch {
	case strings.Contains(sql, "crawl_plans"):
		if f.planRow != nil {
			return f.planRow
		}
	case strings.Contains(sql, "site_profiles"):
		if f.sigRow != nil {
			return f.sigRow
		}
	case strings.Contains(sql, "task_events"):
		if f.seqRow != nil {
			return f.seqRow
		}
	case strings.Contains(sql, "FROM control.dry_runs"):
		// 修订重跑：recordRepair 刚 INSERT 的新行 → 按 execs 记录里最近
		// 的 dry_runs INSERT id（fake 无真实表；INSERT 参数顺序
		// id, plan_id, tenant_id, plan_version, status）。
		if id := f.lastDryRunInsertID(); id != "" {
			return &stringRow{val: id}
		}
	}
	return &errRow{err: pgx.ErrNoRows}
}

// lastDryRunInsertID 返回最近一次 INSERT dry_runs 的 id 参数。
func (f *fakePool) lastDryRunInsertID() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.execs) - 1; i >= 0; i-- {
		if strings.Contains(f.execs[i].sql, "INSERT INTO control.dry_runs") {
			if id, ok := f.execs[i].args[0].(string); ok {
				return id
			}
		}
	}
	return ""
}

// stringRow 单列 string。
type stringRow struct{ val string }

func (s *stringRow) Scan(dest ...any) error {
	*dest[0].(*string) = s.val
	return nil
}

func (f *fakePool) Query(_ context.Context, _ string, _ ...any) (pgx.Rows, error) {
	if f.queryErr != nil {
		return nil, f.queryErr
	}
	if f.samples != nil {
		return f.samples, nil
	}
	return &emptyRows{}, nil
}

func (f *fakePool) execsContaining(substr string) []execRec {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []execRec
	for _, r := range f.execs {
		if strings.Contains(r.sql, substr) {
			out = append(out, r)
		}
	}
	return out
}

type errRow struct{ err error }

func (e *errRow) Scan(...any) error { return e.err }

// planRow 是 crawl_plans JOIN analyses 查询的 fake row（6 列）。
type planRow struct {
	analysisID string
	version    int
	status     string
	planJSON   []byte
	entryURL   string
	options    []byte
}

func (p *planRow) Scan(dest ...any) error {
	*dest[0].(*string) = p.analysisID
	*dest[1].(*int) = p.version
	*dest[2].(*string) = p.status
	if p.planJSON != nil {
		*dest[3].(*[]byte) = p.planJSON
	}
	*dest[4].(*string) = p.entryURL
	if p.options != nil {
		*dest[5].(*[]byte) = p.options
	}
	return nil
}

// sampleRows 是 analysis_samples 查询的 fake rows（url + markdown_chars）。
type sampleRows struct {
	items [][]any
	idx   int
}

func (r *sampleRows) Next() bool {
	r.idx++
	return r.idx-1 < len(r.items)
}
func (r *sampleRows) Close()                                       {}
func (r *sampleRows) CommandTag() pgconn.CommandTag                { return pgconn.NewCommandTag("SELECT 1") }
func (r *sampleRows) FieldDescriptions() []pgconn.FieldDescription { return nil }
func (r *sampleRows) RawValues() [][]byte                          { return nil }
func (r *sampleRows) Conn() *pgx.Conn                              { return nil }
func (r *sampleRows) Values() ([]any, error)                       { return nil, nil }
func (r *sampleRows) Err() error                                   { return nil }

func (r *sampleRows) Scan(dest ...any) error {
	row := r.items[r.idx-1]
	for i, d := range dest {
		if i >= len(row) {
			break
		}
		switch dst := d.(type) {
		case *string:
			if s, ok := row[i].(string); ok {
				*dst = s
			}
		case *int:
			if n, ok := row[i].(int); ok {
				*dst = n
			}
		}
	}
	return nil
}

func (r *sampleRows) TypeMap() *pgtype.Map { return nil }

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
func (e *emptyRows) Scan(...any) error                            { return pgx.ErrNoRows }
func (e *emptyRows) TypeMap() *pgtype.Map                         { return nil }

// byteRow 单列 []byte（site_profiles.profile）。
type byteRow struct{ val []byte }

func (b *byteRow) Scan(dest ...any) error {
	*dest[0].(*[]byte) = b.val
	return nil
}

// seqRow 返回递增 seq（task_events 序列）。
type seqRow struct{ n int }

func (s *seqRow) Scan(dest ...any) error {
	s.n++
	*dest[0].(*int64) = int64(s.n)
	return nil
}

// ── recordingEvents ───────────────────────────────────────────────────

type recordingEvents struct {
	mu    sync.Mutex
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
	r.mu.Lock()
	r.items = append(r.items, recordedEvent{tenantID, subjectID, seq, eventType, data})
	r.mu.Unlock()
	return nil
}

func (r *recordingEvents) recorded() []recordedEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]recordedEvent(nil), r.items...)
}

// ── fake runtime（httptest 服务端；记请求 URL 断言越界不发请求）────────

type fakeRTServer struct {
	srv     *httptest.Server
	mu      sync.Mutex
	fetches []string
}

// start 起 httptest 服务端：fetch 返回固定 512 字节，记请求 URL。
func (f *fakeRTServer) start(t *testing.T) *analysis.RuntimeClient {
	t.Helper()
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			URL string `json:"url"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.fetches = append(f.fetches, body.URL)
		f.mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"url":"http://x/","http_status":200,"bytes_received":512,"outcome":"success","robots_decision":"allowed"}`))
	}))
	t.Cleanup(f.srv.Close)
	return analysis.NewRuntimeClient(analysis.RuntimeOptions{BaseURL: f.srv.URL, Token: "tok"})
}

func (f *fakeRTServer) fetched() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.fetches...)
}

// newGuardClient 起 httptest guard 服务端：allowed_hosts 之外 → 400 拒绝信封。
func newGuardClient(t *testing.T) *guard.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			URL string `json:"url"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		host := "unknown"
		if u, err := url.Parse(body.URL); err == nil {
			host = u.Hostname()
		}
		if host != "docs.example.com" && host != "example.com" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"detail":{"error":{"code":"url_blocked_private_address","message":"private"}}}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"allowed":true,"ips":["93.184.216.34"],"host":"` + host + `","port":443}`))
	}))
	t.Cleanup(srv.Close)
	return guard.NewClient(guard.Options{BaseURL: srv.URL})
}

// newPool 组装测试池。
func newPool(plan *planRow, signals string, samples pgx.Rows) *fakePool {
	p := &fakePool{seqRow: &seqRow{}}
	if plan != nil {
		p.planRow = plan
	}
	if signals != "" {
		p.sigRow = &byteRow{val: []byte(signals)}
	}
	p.samples = samples
	return p
}

// ── 计划 JSON（validator 同源最小通过计划）────────────────────────────

const planJSON = `{
  "plan_schema_version": "1.0",
  "scope": {
    "seeds": ["https://docs.example.com/"],
    "allowed_hosts": ["docs.example.com"],
    "include_patterns": [{"pattern": "^https://docs.example.com/docs/", "reason": "文档正文"}],
    "exclude_patterns": [],
    "url_templates": [],
    "max_depth": 4, "max_pages": 500, "max_bytes": 104857600,
    "content_types": ["text/html"], "languages": [],
    "respect_robots": true, "include_attachments": false
  },
  "strategy": {
    "default_fetch": {"mode": "http", "browser_fallback": true},
    "per_host": {"concurrency": 1, "delay_ms": 1000, "max_rps": 1.0},
    "timeouts": {"connect_ms": 5000, "read_ms": 20000, "total_ms": 60000},
    "retries": {"max_attempts": 3, "backoff_base_ms": 500, "max_backoff_ms": 30000,
      "retry_statuses": [408, 429, 500], "respect_retry_after": true},
    "pagination": {"enabled": false, "patterns": []},
    "extraction": {"default_engine": "trafilatura",
      "llm_fallback": {"enabled": false, "max_page_ratio": 0.05, "max_cost_ratio": 0.1}},
    "dedup": {"near_dup_threshold": 0.92, "simhash_bits": 64},
    "change_detection": {"etag": true, "last_modified": true, "content_hash": true, "sitemap_lastmod": true}
  },
  "page_archetypes": [
    {"id": "doc", "name": "文档页",
     "match": {"url_patterns": ["/docs/**"]},
     "sample_urls": ["https://docs.example.com/docs/a", "https://docs.example.com/docs/b"],
     "fetch": {"mode": "http", "browser_fallback": true},
     "extract": {"engine": "trafilatura", "selectors": {"content": "main article"}, "remove_selectors": []},
     "expected_yield": {"min_chars": 300, "quality_floor": 0.6},
     "priority_weight": 0.9, "confidence": 0.85}
  ],
  "knowledge": {
    "knowledge_base_id": null, "kb_connection_id": null, "document_grouping": "page",
    "chunking": {"strategy": "structure", "max_tokens": 500, "overlap_tokens": 0,
      "parent_child": true, "keep_tables_whole": true, "keep_code_whole": true},
    "contextualization": {"enabled": true, "mode": "llm", "max_prefix_tokens": 100},
    "enrichment": {"summary": false, "keywords": true, "qa": false, "entities": false},
    "metadata_map": {}
  },
  "budget": {"max_pages": 500, "max_bytes": 104857600, "max_duration_sec": 3600,
    "max_llm_cost_micros": 200000, "max_llm_calls": 60},
  "stopping": {"rules": [], "saturation": {"metric": "novelty", "window_pages": 30,
    "threshold": 0.15, "min_pages": 50}},
  "recrawl": {"enabled": false, "default_interval_hours": 168, "min_interval_hours": 24,
    "max_interval_hours": 720, "change_signals": ["etag"], "max_pages_per_round_ratio": 0.3},
  "rationale": "test rationale",
  "confidence": 0.8,
  "evidence": [], "risks": [], "unknowns": []
}`

const profileSignals = `{"signals":{"requires_js":false,"estimated_pages":420}}`

// planOf 反序列化计划 JSON（测试夹具用）。
func planOf(t *testing.T, s string) api.CrawlPlan {
	t.Helper()
	var p api.CrawlPlan
	require.NoError(t, json.Unmarshal([]byte(s), &p))
	return p
}

// ── 受理测试 ──────────────────────────────────────────────────────────

func TestAccept_NotFound(t *testing.T) {
	fp := newPool(nil, "", nil)
	svc := NewService(fp, nil, &recordingEvents{}, nil, nil, nil)
	out, apiErr := svc.Accept(context.Background(), "t1", "pl_missing", nil)
	assert.Nil(t, out)
	require.NotNil(t, apiErr)
	assert.Equal(t, 404, apiErr.Status)
	assert.Equal(t, "not_found", apiErr.Code)
}

func TestAccept_BaseVersionConflict(t *testing.T) {
	row := &planRow{analysisID: "an_x", version: 3, status: "draft",
		planJSON: []byte(planJSON), entryURL: "https://docs.example.com/"}
	fp := newPool(row, "", nil)
	svc := NewService(fp, nil, &recordingEvents{}, nil, nil, nil)
	v := 2
	out, apiErr := svc.Accept(context.Background(), "t1", "pl_x", &v)
	assert.Nil(t, out)
	require.NotNil(t, apiErr)
	assert.Equal(t, 409, apiErr.Status)
	assert.Equal(t, "plan_version_conflict", apiErr.Code)
}

func TestAccept_OkWritesDryRunRow(t *testing.T) {
	row := &planRow{analysisID: "an_x", version: 1, status: "draft",
		planJSON: []byte(planJSON), entryURL: "https://docs.example.com/",
		options: []byte(`{"max_pages":1000}`)}
	fp := newPool(row, profileSignals, &emptyRows{})
	svc := NewService(fp, nil, &recordingEvents{}, nil, nil, nil)
	out, apiErr := svc.Accept(context.Background(), "t1", "pl_x", nil)
	require.Nil(t, apiErr)
	require.NotNil(t, out)
	assert.Equal(t, "pl_x", out.PlanID)
	assert.Equal(t, 1, out.Version)
	assert.Equal(t, DryRunStatusRunning, out.Status)
	inserts := fp.execsContaining("INSERT INTO control.dry_runs")
	require.Len(t, inserts, 1)
}

// ── 执行测试（goroutine 结果经 finish 断言）───────────────────────────

// runOnce 受理并等待 goroutine 落 dry_runs UPDATE。
func runOnce(t *testing.T, svc *Service, fp *fakePool) *AcceptRequest {
	t.Helper()
	out, apiErr := svc.Accept(context.Background(), "t1", "pl_x", nil)
	require.Nil(t, apiErr)
	require.NotNil(t, out)
	require.Eventually(t, func() bool {
		return len(fp.execsContaining("UPDATE control.dry_runs")) >= 1
	}, 2*time.Second, 10*time.Millisecond)
	return out
}

func TestRun_PassedUpdatesPlanAndEvent(t *testing.T) {
	// 4 个样本全过 min_chars=300 → yield_threshold passed；无 failed → passed
	row := &planRow{analysisID: "an_x", version: 1, status: "draft",
		planJSON: []byte(planJSON), entryURL: "https://docs.example.com/",
		options: []byte(`{"max_pages":1000}`)}
	samples := &sampleRows{items: [][]any{
		{"https://docs.example.com/docs/a", 400},
		{"https://docs.example.com/docs/b", 350},
		{"https://docs.example.com/docs/c", 320},
		{"https://docs.example.com/docs/d", 410},
	}}
	fp := newPool(row, profileSignals, samples)
	events := &recordingEvents{}
	svc := NewService(fp, nil, events, nil, nil, nil)
	runOnce(t, svc, fp)

	// passed → crawl_plans.status=validated
	require.Len(t, fp.execsContaining("UPDATE control.crawl_plans"), 1)

	// 事件 plan.dry_run_completed（subject=analysis）
	evs := events.recorded()
	require.NotEmpty(t, evs)
	var found *recordedEvent
	for i, e := range evs {
		if e.eventType == EventPlanDryRunCompleted {
			found = &evs[i]
		}
	}
	require.NotNil(t, found)
	assert.Equal(t, "an_x", found.subjectID)
	var data map[string]any
	require.NoError(t, json.Unmarshal(found.data, &data))
	assert.Equal(t, "pl_x", data["plan_id"])
	assert.Equal(t, "passed", data["dry_run_status"])
	assert.Contains(t, data, "repair_round")

	// dry_runs UPDATE 参数：status=passed + estPages=中值(420+500)/2=460
	recs := fp.execsContaining("UPDATE control.dry_runs")
	require.NotEmpty(t, recs)
	upd := recs[0]
	assert.Equal(t, DryRunStatusPassed, upd.args[1])
	if estPages, ok := upd.args[3].(*int); ok {
		assert.Equal(t, 460, *estPages)
	}
}

func TestRun_FailedStaysDraft(t *testing.T) {
	// 坏计划：budget.max_pages 超 options.max_pages → budget_consistency failed
	// （首个 "max_pages": 500 是 scope.max_pages，需精确匹配 budget 段）
	badJSON := strings.Replace(planJSON, `"budget": {"max_pages": 500`, `"budget": {"max_pages": 99999`, 1)
	row := &planRow{analysisID: "an_x", version: 1, status: "draft",
		planJSON: []byte(badJSON), entryURL: "https://docs.example.com/",
		options: []byte(`{"max_pages": 1000}`)}
	samples := &sampleRows{items: [][]any{
		{"https://docs.example.com/docs/a", 400},
	}}
	fp := newPool(row, profileSignals, samples)
	events := &recordingEvents{}
	svc := NewService(fp, nil, events, nil, nil, nil)
	runOnce(t, svc, fp)

	// failed → 不更新 crawl_plans
	assert.Empty(t, fp.execsContaining("UPDATE control.crawl_plans"))

	// 事件 dry_run_status=failed
	evs := events.recorded()
	require.NotEmpty(t, evs)
	var data map[string]any
	for _, e := range evs {
		require.NoError(t, json.Unmarshal(e.data, &data))
	}
	assert.Equal(t, "failed", data["dry_run_status"])
	assert.Eventually(t, func() bool {
		return len(fp.execsContaining("UPDATE control.crawl_plans")) == 0
	}, time.Second, 10*time.Millisecond)
}

func TestRun_RepeatAcceptNewDryRunRow(t *testing.T) {
	// 同版本重复受理：新 dry_runs 行 + 新事件（留痕）
	row := &planRow{analysisID: "an_x", version: 1, status: "draft",
		planJSON: []byte(planJSON), entryURL: "https://docs.example.com/"}
	fp := newPool(row, profileSignals, &emptyRows{})
	events := &recordingEvents{}
	svc := NewService(fp, nil, events, nil, nil, nil)

	runOnce(t, svc, fp)
	// 等第一个 goroutine 全链完成（finish 顺序：UPDATE dry_runs → UPDATE crawl_plans
	// → seq QueryRow → events.Append；Append 出现即全部落库）
	require.Eventually(t, func() bool {
		return len(events.recorded()) >= 1
	}, 2*time.Second, 10*time.Millisecond)

	// 第二次受理 + 等第二个 goroutine 完成
	_, apiErr := svc.Accept(context.Background(), "t1", "pl_x", nil)
	require.Nil(t, apiErr)
	require.Eventually(t, func() bool {
		return len(events.recorded()) >= 2
	}, 2*time.Second, 10*time.Millisecond)

	assert.Len(t, fp.execsContaining("INSERT INTO control.dry_runs"), 2)
	assert.Len(t, fp.execsContaining("UPDATE control.dry_runs"), 2)
	var evCount int
	for _, e := range events.recorded() {
		if e.eventType == EventPlanDryRunCompleted {
			evCount++
		}
	}
	assert.Equal(t, 2, evCount)
}

// ── 补样测试（越界不发请求；补样 URL 经 runtime）──────────────────────

func TestSupplementSamples_OutOfScopeSkipped(t *testing.T) {
	// guard 注入：越界 URL 在 guard 层被拒 → inURLAllowed false → 不发 fetch
	fs := &fakeRTServer{}
	rt := fs.start(t)
	gc := newGuardClient(t)

	plan := planOf(t, planJSON)
	plan.PageArchetypes[0].SampleUrls = []string{
		"https://other.example.com/docs/c", // 越界（非 allowed_hosts + guard 拒）
		"https://docs.example.com/docs/d",  // 允许
	}
	svc := &Service{rt: rt, guard: gc, log: slog.Default()}
	out, _ := svc.supplementSamples(context.Background(), plan, nil)
	require.Len(t, out, 1)
	assert.Equal(t, "https://docs.example.com/docs/d", out[0].URL)
	assert.Equal(t, []string{"https://docs.example.com/docs/d"}, fs.fetched())
}

func TestSupplementSamples_AllOutOfScope(t *testing.T) {
	fs := &fakeRTServer{}
	rt := fs.start(t)
	gc := newGuardClient(t)

	plan := planOf(t, planJSON)
	plan.PageArchetypes[0].SampleUrls = []string{
		"https://other.example.com/docs/c",
		"https://blog.example.org/post/1", // 两个都越界
	}
	svc := &Service{rt: rt, guard: gc, log: slog.Default()}
	out, total := svc.supplementSamples(context.Background(), plan, nil)
	assert.Empty(t, out)
	assert.Equal(t, 0, total)
	assert.Empty(t, fs.fetched()) // 越界 URL 一个都不发
}

// ── 单元：simulate / checksContract / hasFailed ───────────────────────

func TestSimulate_IntervalMedian(t *testing.T) {
	// estPages=420（下界）、budget.max_pages=500（上界）→ 中值 460
	plan := planOf(t, planJSON)
	svc := &Service{prices: llm.Pricing{}}
	res := &validator.Result{
		Estimate: validator.Estimate{Pages: 500},
		Checks: []validator.Check{
			{CheckID: "estimate", Status: validator.StatusPassed},
		},
	}
	est := svc.simulate(dryRunCtx{}, plan, res, 420)
	assert.Equal(t, 460, est.Pages)                             // simulate 返回中值
	assert.GreaterOrEqual(t, est.LLMCostMicros, int64(460_000)) // 占位 1000 micros/页
	// 时长 = 460 页 / 1 rps = 460s
	assert.Equal(t, 460, est.DurationSec)
	// 区间写进 estimate check detail
	var estCheck *validator.Check
	for i, c := range res.Checks {
		if c.CheckID == "estimate" {
			estCheck = &res.Checks[i]
		}
	}
	require.NotNil(t, estCheck)
	require.NotNil(t, estCheck.Detail)
	assert.Contains(t, *estCheck.Detail, "估算页数区间")
}

func TestSimulate_NoSignalsUsesBudget(t *testing.T) {
	// estPages=0 → 下界取 budget.max_pages；upper=500 → 中值 500
	plan := planOf(t, planJSON)
	svc := &Service{prices: llm.Pricing{}}
	est := svc.simulate(dryRunCtx{}, plan, &validator.Result{}, 0)
	assert.Equal(t, 500, est.Pages)
}

func TestChecksContract(t *testing.T) {
	detail := "x"
	checks := []validator.Check{
		{CheckID: "schema", Status: validator.StatusPassed},
		{CheckID: "compliance", Status: validator.StatusFailed, Detail: &detail},
	}
	out := checksContract(checks)
	require.Len(t, out, 2)
	assert.Equal(t, "schema", out[0]["check_id"])
	assert.Equal(t, "passed", out[0]["status"])
	_, hasDetail := out[0]["detail"]
	assert.False(t, hasDetail)
	assert.Equal(t, "compliance", out[1]["check_id"])
	assert.Equal(t, "failed", out[1]["status"])
	assert.Equal(t, "x", out[1]["detail"])
}

func TestHasFailed(t *testing.T) {
	assert.False(t, hasFailed([]validator.Check{
		{CheckID: "schema", Status: validator.StatusPassed},
		{CheckID: "scope_sanity", Status: validator.StatusRequiresHuman},
	}))
	assert.True(t, hasFailed([]validator.Check{
		{CheckID: "compliance", Status: validator.StatusFailed},
	}))
}
