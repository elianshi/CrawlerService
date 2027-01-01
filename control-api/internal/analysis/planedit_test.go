package analysis

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/elianshi/CrawlerService/control-api/internal/analysis/validator"
	"github.com/elianshi/CrawlerService/control-api/internal/llm"
)

// ── T-P1-26 白名单编辑 + 修订列表 单测 ────────────────────────────────
//
// 夹具：
//   editRow     6 列行（EditPlan 步骤 2 的 plan 行查询：
//               analysis_id, version, status, plan_json, normalized_url, options）。
//   oneColRow   单列行（ListPlanRevisions 租户检查 / 事件 seq 查询）。
//   editRevRows 7 列修订行（version/source/created_at/note/round/changes/
//               llm_invocation_id；pgx.Rows）。
//   recEvents   EventPlanner 测试替身（plan.updated 事件断言）。
//   editPlanFixture  合法计划 JSON（与 dryrun 包同源形状）。
//   editSamples     样本行（4 条 URL；include_patterns 匹配）。
//
// EditPlan 查询序列（fakePool.QueryRow → rowSeq）：
//  1. plan 行（JOIN analyses）→ editRow
//  2. queryEditSamples → pgx.Rows（样本）
//  3. editSignals → site_profiles 行（ErrNoRows → 无信号）
//  4. appendEditEvent 的 seq 查询 → oneColRow（0）

const editPlanFixture = `{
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

// editSamples 4 条样本 URL（yield 检查需 ≥4 条；include_patterns 全匹配）。
var editSamples = [][]any{
	{"https://docs.example.com/docs/a", 500},
	{"https://docs.example.com/docs/b", 600},
	{"https://docs.example.com/docs/c", 700},
	{"https://docs.example.com/docs/d", 800},
}

// ── fake rows ────────────────────────────────────────────────────────

// editRow 是 EditPlan 步骤 2 的 6 列行（plan_json 原样 []byte；
// 末列 options 可为 nil）。
type editRow struct {
	analysisID string
	version    int
	status     string
	planJSON   []byte
	entryURL   string
	options    any
}

func (r *editRow) Scan(dest ...any) error {
	*dest[0].(*string) = r.analysisID
	*dest[1].(*int) = r.version
	*dest[2].(*string) = r.status
	*dest[3].(*[]byte) = r.planJSON
	*dest[4].(*string) = r.entryURL
	if r.options != nil {
		*dest[5].(*[]byte) = r.options.([]byte)
	}
	return nil
}

// oneColRow 单列行（ListPlanRevisions 租户检查 / 事件 seq 查询）。
type oneColRow struct{ v any }

func (r *oneColRow) Scan(dest ...any) error {
	switch d := dest[0].(type) {
	case *string:
		if s, ok := r.v.(string); ok {
			*d = s
		}
	case *int64:
		if n, ok := r.v.(int64); ok {
			*d = n
		}
	case *int:
		if n, ok := r.v.(int); ok {
			*d = n
		}
	}
	return nil
}

// errOneColRow 是返回 ErrNoRows 的单列行（ListPlanRevisions 租户 404 路径）。
type errOneColRow struct{}

func (e *errOneColRow) Scan(...any) error { return pgx.ErrNoRows }

// sampleRows 样本行（queryEditSamples：url + markdown_chars）。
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
func (r *sampleRows) TypeMap() *pgtype.Map                         { return nil }
func (r *sampleRows) Scan(dest ...any) error {
	row := r.items[r.idx-1]
	*dest[0].(*string) = row[0].(string)
	if n, ok := row[1].(int); ok {
		*dest[1].(*int) = n
	}
	return nil
}

// editRevRows 是 ListPlanRevisions 的 7 列修订行集（pgx.Rows）。
type editRevRows struct {
	items [][]any
	idx   int
}

func (r *editRevRows) Next() bool {
	r.idx++
	return r.idx-1 < len(r.items)
}
func (r *editRevRows) Close()                                       {}
func (r *editRevRows) CommandTag() pgconn.CommandTag                { return pgconn.NewCommandTag("SELECT 1") }
func (r *editRevRows) FieldDescriptions() []pgconn.FieldDescription { return nil }
func (r *editRevRows) RawValues() [][]byte                          { return nil }
func (r *editRevRows) Conn() *pgx.Conn                              { return nil }
func (r *editRevRows) Values() ([]any, error)                       { return nil, nil }
func (r *editRevRows) Err() error                                   { return nil }
func (r *editRevRows) TypeMap() *pgtype.Map                         { return nil }
func (r *editRevRows) Scan(dest ...any) error {
	if r.idx-1 >= len(r.items) {
		return pgx.ErrNoRows
	}
	row := r.items[r.idx-1]
	for i, d := range dest {
		if i >= len(row) {
			break
		}
		switch dst := d.(type) {
		case *int:
			if n, ok := row[i].(int); ok {
				*dst = n
			}
		case *string:
			if s, ok := row[i].(string); ok {
				*dst = s
			}
		case *time.Time:
			if t, ok := row[i].(time.Time); ok {
				*dst = t
			}
		case **string:
			switch v := row[i].(type) {
			case nil:
				*dst = nil
			case string:
				*dst = &v
			case *string:
				*dst = v
			}
		case **int:
			switch v := row[i].(type) {
			case nil:
				*dst = nil
			case int:
				*dst = &v
			case *int:
				*dst = v
			}
		case *json.RawMessage:
			switch v := row[i].(type) {
			case nil:
				*dst = nil
			case []byte:
				*dst = append((*dst)[:0], v...)
			case json.RawMessage:
				b := append([]byte(nil), v...)
				*dst = b
			}
		}
	}
	return nil
}

// ── 事件替身 ─────────────────────────────────────────────────────────

type recEvents struct {
	items []recEvent
}

type recEvent struct {
	tenantID  string
	subjectID string
	seq       int64
	eventType string
	data      json.RawMessage
}

func (r *recEvents) Append(_ context.Context, tenantID, subjectID string, seq int64, eventType string, data json.RawMessage) error {
	r.items = append(r.items, recEvent{tenantID, subjectID, seq, eventType, data})
	return nil
}

// ── 夹具组装 ─────────────────────────────────────────────────────────

// editPool 组装 EditPlan 所需 fakePool：QueryRow = rowSeq[plan 行, 信号行, seq 行]，
// Query = 样本行。opts 为 plan 行第 6 列（options，nil → 无 options）。
func editPool(plan pgx.Row, signals pgx.Row, seqRow pgx.Row, opts any) *fakePool {
	pool := &fakePool{}
	pool.row = &rowSeq{rows: []pgx.Row{plan, signals, seqRow}}
	pool.rows = &sampleRows{items: editSamples}
	return pool
}

// editSchemaValidator 用 embed 的 crawl-plan schema 构造 schema 复检器。
func editSchemaValidator(t *testing.T) *validator.SchemaValidator {
	t.Helper()
	raw, err := llm.SchemaForTask("plan_draft")
	require.NoError(t, err)
	sv, err := validator.NewSchemaValidator(raw)
	require.NoError(t, err)
	return sv
}

// ── MatchEditablePath（白名单 ↔ JSON Pointer 双向）───────────────────

func TestMatchEditablePath_WhitelistHits(t *testing.T) {
	for _, tc := range []struct {
		name string
		path string
		ok   bool
	}{
		{"max_pages 命中", "/scope/max_pages", true},
		{"include_patterns 命中", "/scope/include_patterns", true},
		{"exclude_patterns 命中", "/scope/exclude_patterns", true},
		{"allowed_hosts 命中", "/scope/allowed_hosts", true},
		{"delay_ms 命中", "/strategy/per_host/delay_ms", true},
		{"archetype fetch.mode 命中", "/page_archetypes/0/fetch/mode", true},
		{"archetype 多位索引命中", "/page_archetypes/12/fetch/mode", true},
		{"knowledge_base_id 命中", "/knowledge/knowledge_base_id", true},
		{"kb_connection_id 命中", "/knowledge/kb_connection_id", true},
		{"chunking 命中", "/knowledge/chunking", true},
		{"budget 命中", "/budget/max_llm_cost_micros", true},
		{"recrawl.enabled 命中", "/recrawl/enabled", true},
		// 白名单外
		{"budget.max_pages 非白名单", "/budget/max_pages", false},
		{"scope.max_depth 非白名单", "/scope/max_depth", false},
		{"strategy.per_host.concurrency 非白名单", "/strategy/per_host/concurrency", false},
		{"archetype 其他字段非白名单", "/page_archetypes/0/fetch/browser_fallback", false},
		{"knowledge 其他字段非白名单", "/knowledge/document_grouping", false},
		{"recrawl 其他字段非白名单", "/recrawl/default_interval_hours", false},
		// 畸形 pointer
		{"空串", "", false},
		{"无前导斜杠", "scope/max_pages", false},
		{"空段", "/scope//max_pages", false},
		{"尾部空段", "/scope/max_pages/", false},
		{"负索引", "/page_archetypes/-1/fetch/mode", false},
		{"通配段非数字", "/page_archetypes/0/fetch/mode/x", false}, // 段数 > 白名单 → 非白名单
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.ok, MatchEditablePath(tc.path))
		})
	}
}

func TestMatchEditablePath_WildcardOnlyNumeric(t *testing.T) {
	// "*" 段只匹配数字段（数组索引）；非数字段不命中。
	assert.True(t, MatchEditablePath("/page_archetypes/0/fetch/mode"))
	assert.True(t, MatchEditablePath("/page_archetypes/9/fetch/mode"))
	// 同层非数字段 → 通配失配。
	assert.False(t, MatchEditablePath("/page_archetypes/first/fetch/mode"))
	// 通配在尾部且 path 段非数字（段数相等，仅通配失配）。
	assert.False(t, MatchEditablePath("/page_archetypes/x/fetch/mode"))
}

// ── EditPlan：请求校验（400）─────────────────────────────────────────

func TestEditPlan_RejectsEmptyPlanID(t *testing.T) {
	svc := NewService(&fakePool{}, nil)
	out, apiErr := svc.EditPlan(context.Background(), "t1", "", EditPlanRequest{
		BaseVersion: 1, Edits: []EditItem{{Op: EditOpSet, Path: "/scope/max_pages", Value: json.RawMessage("200")}},
	})
	require.NotNil(t, apiErr)
	assert.Equal(t, 400, apiErr.Status)
	assert.Equal(t, "invalid_request", apiErr.Code)
	assert.Nil(t, out)
}

func TestEditPlan_RejectsBadBaseVersion(t *testing.T) {
	svc := NewService(&fakePool{}, nil)
	out, apiErr := svc.EditPlan(context.Background(), "t1", "pl_x", EditPlanRequest{
		BaseVersion: 0, Edits: []EditItem{{Op: EditOpSet, Path: "/scope/max_pages", Value: json.RawMessage("200")}},
	})
	require.NotNil(t, apiErr)
	assert.Equal(t, 400, apiErr.Status)
	assert.Equal(t, "invalid_request", apiErr.Code)
	assert.Nil(t, out)
}

func TestEditPlan_RejectsNoEdits(t *testing.T) {
	svc := NewService(&fakePool{}, nil)
	out, apiErr := svc.EditPlan(context.Background(), "t1", "pl_x", EditPlanRequest{BaseVersion: 1})
	require.NotNil(t, apiErr)
	assert.Equal(t, 400, apiErr.Status)
	assert.Equal(t, "invalid_request", apiErr.Code)
	assert.Nil(t, out)
}

func TestEditPlan_RejectsBadOp(t *testing.T) {
	pool := editPool(&editRow{analysisID: "an_x", version: 1, status: "validated",
		planJSON: []byte(editPlanFixture), entryURL: "https://docs.example.com/"},
		&errRow{err: pgx.ErrNoRows}, &oneColRow{v: int64(0)}, nil)
	svc := NewService(pool, nil)
	out, apiErr := svc.EditPlan(context.Background(), "t1", "pl_x", EditPlanRequest{
		BaseVersion: 1,
		Edits:       []EditItem{{Op: "replace", Path: "/scope/max_pages", Value: json.RawMessage("200")}},
	})
	require.NotNil(t, apiErr)
	assert.Equal(t, 400, apiErr.Status)
	assert.Equal(t, "invalid_request", apiErr.Code)
	assert.Nil(t, out)
	// op 非法 → 未落库（无任何 exec）
	assert.Empty(t, pool.execRecords())
}

func TestEditPlan_Whitelist400WithAllowedFields(t *testing.T) {
	pool := editPool(&editRow{analysisID: "an_x", version: 1, status: "validated",
		planJSON: []byte(editPlanFixture), entryURL: "https://docs.example.com/"},
		&errRow{err: pgx.ErrNoRows}, &oneColRow{v: int64(0)}, nil)
	svc := NewService(pool, nil)
	out, apiErr := svc.EditPlan(context.Background(), "t1", "pl_x", EditPlanRequest{
		BaseVersion: 1,
		Edits: []EditItem{
			{Op: EditOpSet, Path: "/budget/max_pages", Value: json.RawMessage("300")}, // 非白名单
		},
	})
	require.NotNil(t, apiErr)
	assert.Equal(t, 400, apiErr.Status)
	assert.Equal(t, "plan_not_editable", apiErr.Code)
	assert.Nil(t, out)
	require.Len(t, apiErr.Details, 1)
	// allowed_fields = 白名单 11 项
	allowed, ok := apiErr.Details[0]["allowed_fields"].([]string)
	require.True(t, ok, "details.allowed_fields 应为 []string")
	assert.Len(t, allowed, 11)
	assert.Contains(t, allowed, "scope.include_patterns")
	assert.Contains(t, allowed, "recrawl.enabled")
	assert.NotContains(t, allowed, "budget.max_pages")
	assert.Equal(t, "/budget/max_pages", apiErr.Details[0]["field"])
	// 白名单校验在查询之前 → 无 exec
	assert.Empty(t, pool.execRecords())
}

// ── EditPlan：乐观锁（409）───────────────────────────────────────────

func TestEditPlan_VersionConflict409(t *testing.T) {
	pool := editPool(&editRow{analysisID: "an_x", version: 3, status: "validated",
		planJSON: []byte(editPlanFixture), entryURL: "https://docs.example.com/"},
		&errRow{err: pgx.ErrNoRows}, &oneColRow{v: int64(0)}, nil)
	svc := NewService(pool, nil)
	out, apiErr := svc.EditPlan(context.Background(), "t1", "pl_x", EditPlanRequest{
		BaseVersion: 2, // ≠ 当前版本 3
		Edits:       []EditItem{{Op: EditOpSet, Path: "/scope/max_pages", Value: json.RawMessage("200")}},
	})
	require.NotNil(t, apiErr)
	assert.Equal(t, 409, apiErr.Status)
	assert.Equal(t, "plan_version_conflict", apiErr.Code)
	assert.Nil(t, out)
	require.Len(t, apiErr.Details, 1)
	assert.Equal(t, 3, apiErr.Details[0]["expected"])
	assert.Equal(t, 2, apiErr.Details[0]["given"])
	assert.Empty(t, pool.execRecords())
}

func TestEditPlan_PlanNotFound(t *testing.T) {
	// QueryRow 首行 ErrNoRows（fakePool 默认）→ 404
	pool := &fakePool{}
	pool.rows = &sampleRows{items: editSamples}
	svc := NewService(pool, nil)
	out, apiErr := svc.EditPlan(context.Background(), "t1", "pl_missing", EditPlanRequest{
		BaseVersion: 1, Edits: []EditItem{{Op: EditOpSet, Path: "/scope/max_pages", Value: json.RawMessage("200")}},
	})
	require.NotNil(t, apiErr)
	assert.Equal(t, 404, apiErr.Status)
	assert.Equal(t, "not_found", apiErr.Code)
	assert.Nil(t, out)
}

// ── EditPlan：set 成功（新版本落库 + 事件 + 审计）────────────────────

func TestEditPlan_SetMaxPagesSuccess(t *testing.T) {
	pool := editPool(&editRow{analysisID: "an_x", version: 1, status: "validated",
		planJSON: []byte(editPlanFixture), entryURL: "https://docs.example.com/"},
		&errRow{err: pgx.ErrNoRows}, &oneColRow{v: int64(0)}, nil)
	events := &recEvents{}
	svc := NewService(pool, nil).WithEvents(events).WithPlanValidator(editSchemaValidator(t))
	note := "调小抓取预算"
	out, apiErr := svc.EditPlan(WithEditActor(WithRequestID(context.Background(), "req_1"), "key_1"), "t1", "pl_x", EditPlanRequest{
		BaseVersion: 1,
		Note:        &note,
		Edits: []EditItem{
			{Op: EditOpSet, Path: "/scope/max_pages", Value: json.RawMessage("200")},
		},
	})
	require.Nil(t, apiErr)
	require.NotNil(t, out)
	assert.True(t, strings.HasPrefix(out.PlanID, "pl_"))
	assert.Equal(t, 2, out.Version)
	assert.Equal(t, "draft", out.Status)
	assert.True(t, out.RequiresDryRun)

	execs := pool.execRecords()
	require.Len(t, execs, 5) // crawl_plans / superseded / plan_revisions / dry_runs / audit_log

	// 1) INSERT crawl_plans：version=2、supersedes=1、source=human_edit（SQL 字面量）、
	// plan_json 含新 max_pages 与服务端字段、editable_fields=白名单、actor=key_1
	require.Contains(t, execs[0].sql, "INSERT INTO control.crawl_plans")
	assert.Contains(t, execs[0].sql, "'human_edit'")
	a := execs[0].args
	assert.True(t, strings.HasPrefix(a[0].(string), "pl_"))
	assert.Equal(t, "an_x", a[1])
	assert.Equal(t, "t1", a[2])
	assert.Equal(t, 2, a[3])
	assert.Equal(t, 1, a[4])
	var newPlan map[string]any
	require.NoError(t, json.Unmarshal(a[5].([]byte), &newPlan))
	scope := newPlan["scope"].(map[string]any)
	assert.InDelta(t, 200.0, scope["max_pages"], 0.001)
	assert.Equal(t, float64(2), newPlan["version"])
	assert.Equal(t, "draft", newPlan["status"])
	assert.Equal(t, "human_edit", newPlan["source"])
	assert.InDelta(t, 1.0, newPlan["supersedes"], 0.001)
	var fields []string
	require.NoError(t, json.Unmarshal(a[6].(json.RawMessage), &fields))
	assert.Len(t, fields, 11)
	assert.Equal(t, "key_1", a[7])

	// 2) UPDATE superseded（旧版本）
	require.Contains(t, execs[1].sql, "UPDATE control.crawl_plans SET status = 'superseded'")
	assert.Equal(t, "pl_x", execs[1].args[0])
	assert.Equal(t, 1, execs[1].args[1])

	// 3) INSERT plan_revisions：source=human_edit、round=NULL、changes 含 diff、note 落库
	require.Contains(t, execs[2].sql, "INSERT INTO control.plan_revisions")
	assert.Contains(t, execs[2].sql, "'human_edit'")
	r := execs[2].args
	assert.True(t, strings.HasPrefix(r[0].(string), "pr_"))
	assert.Equal(t, out.PlanID, r[1])
	assert.Equal(t, 2, r[3])
	assert.Equal(t, "调小抓取预算", r[4]) // note
	assert.Nil(t, r[5])             // round NULL
	var changes []map[string]any
	require.NoError(t, json.Unmarshal(r[6].([]byte), &changes))
	require.NotEmpty(t, changes)
	var found bool
	for _, c := range changes {
		if c["path"] == "/scope/max_pages" {
			found = true
			assert.Equal(t, "调小抓取预算", c["reason"])
		}
	}
	assert.True(t, found, "changes 应含 /scope/max_pages diff")
	assert.Nil(t, r[7]) // llm_invocation_id NULL

	// 4) INSERT dry_runs：新版本 running 行
	require.Contains(t, execs[3].sql, "INSERT INTO control.dry_runs")
	d := execs[3].args
	assert.True(t, strings.HasPrefix(d[0].(string), "dr_"))
	assert.Equal(t, out.PlanID, d[1])
	assert.Equal(t, 2, d[3])
	assert.Equal(t, "running", d[4])

	// 5) 事件 plan.updated（WithEvents 注入 → 直写 task_events 不发生）
	require.Len(t, events.items, 1)
	assert.Equal(t, "plan.updated", events.items[0].eventType)
	assert.Equal(t, "an_x", events.items[0].subjectID)
	var ev map[string]any
	require.NoError(t, json.Unmarshal(events.items[0].data, &ev))
	assert.Equal(t, out.PlanID, ev["plan_id"])
	assert.InDelta(t, 2.0, ev["version"], 0.001)
	assert.Equal(t, "human_edit", ev["source"])
	assert.Equal(t, true, ev["requires_dry_run"])

	// 6) audit_log：actor=key_1、action=plan.updated、details 含 version/note/request_id
	var audit *execRec
	for i := range execs {
		if strings.Contains(execs[i].sql, "INSERT INTO control.audit_log") {
			audit = &execs[i]
		}
	}
	require.NotNil(t, audit)
	au := audit.args
	assert.True(t, strings.HasPrefix(au[0].(string), "au_"))
	assert.Equal(t, "key_1", au[2])
	assert.Equal(t, out.PlanID, au[3])
	var details map[string]any
	require.NoError(t, json.Unmarshal(au[4].([]byte), &details))
	assert.InDelta(t, 2.0, details["version"], 0.001)
	assert.Equal(t, out.PlanID, details["new_plan_id"])
	assert.Equal(t, "调小抓取预算", details["note"])
	assert.Equal(t, "req_1", details["request_id"])
	assert.Equal(t, "req_1", au[5])
}

// ── EditPlan：pattern 元素级增删 ─────────────────────────────────────

func TestEditPlan_AddExcludePattern(t *testing.T) {
	pool := editPool(&editRow{analysisID: "an_x", version: 1, status: "validated",
		planJSON: []byte(editPlanFixture), entryURL: "https://docs.example.com/"},
		&errRow{err: pgx.ErrNoRows}, &oneColRow{v: int64(0)}, nil)
	svc := NewService(pool, nil).WithPlanValidator(editSchemaValidator(t))
	out, apiErr := svc.EditPlan(context.Background(), "t1", "pl_x", EditPlanRequest{
		BaseVersion: 1,
		Edits: []EditItem{
			{Op: EditOpAddExcludePattern, Path: "/scope/exclude_patterns",
				Value: json.RawMessage(`{"pattern":"^https://docs.example.com/blog/","reason":"博客不抓"}`)},
		},
	})
	require.Nil(t, apiErr)
	require.NotNil(t, out)
	// 新计划 plan_json 的 exclude_patterns 含新元素
	var newPlan map[string]any
	for _, e := range pool.execRecords() {
		if strings.Contains(e.sql, "INSERT INTO control.crawl_plans") {
			require.NoError(t, json.Unmarshal(e.args[5].([]byte), &newPlan))
		}
	}
	require.NotNil(t, newPlan)
	scope := newPlan["scope"].(map[string]any)
	excl, ok := scope["exclude_patterns"].([]any)
	require.True(t, ok)
	require.Len(t, excl, 1)
	item := excl[0].(map[string]any)
	assert.Equal(t, "^https://docs.example.com/blog/", item["pattern"])
	assert.Equal(t, "博客不抓", item["reason"])
}

func TestEditPlan_RemoveIncludePattern(t *testing.T) {
	pool := editPool(&editRow{analysisID: "an_x", version: 1, status: "validated",
		planJSON: []byte(editPlanFixture), entryURL: "https://docs.example.com/"},
		&errRow{err: pgx.ErrNoRows}, &oneColRow{v: int64(0)}, nil)
	svc := NewService(pool, nil).WithPlanValidator(editSchemaValidator(t))
	// 先加一条 include 再删（元素级删按 pattern 匹配；未命中 → 400）
	_, apiErr := svc.EditPlan(context.Background(), "t1", "pl_x", EditPlanRequest{
		BaseVersion: 1,
		Edits: []EditItem{
			{Op: EditOpAddIncludePattern, Path: "/scope/include_patterns",
				Value: json.RawMessage(`{"pattern":"^https://docs.example.com/guide/","reason":"指南"}`)},
		},
	})
	require.Nil(t, apiErr)
	pool2 := editPool(&editRow{analysisID: "an_x", version: 1, status: "validated",
		planJSON: []byte(editPlanFixture), entryURL: "https://docs.example.com/"},
		&errRow{err: pgx.ErrNoRows}, &oneColRow{v: int64(0)}, nil)
	svc2 := NewService(pool2, nil).WithPlanValidator(editSchemaValidator(t))
	_, apiErr = svc2.EditPlan(context.Background(), "t1", "pl_x", EditPlanRequest{
		BaseVersion: 1,
		Edits: []EditItem{
			{Op: EditOpRemoveIncludePattern, Path: "/scope/include_patterns",
				Value: json.RawMessage(`{"pattern":"^https://docs.example.com/docs/"}`)},
		},
	})
	require.Nil(t, apiErr)
	var newPlan map[string]any
	for _, e := range pool2.execRecords() {
		if strings.Contains(e.sql, "INSERT INTO control.crawl_plans") {
			require.NoError(t, json.Unmarshal(e.args[5].([]byte), &newPlan))
		}
	}
	require.NotNil(t, newPlan)
	scope := newPlan["scope"].(map[string]any)
	incl, ok := scope["include_patterns"].([]any)
	require.True(t, ok)
	assert.Empty(t, incl)
}

func TestEditPlan_RemovePatternMissing400(t *testing.T) {
	pool := editPool(&editRow{analysisID: "an_x", version: 1, status: "validated",
		planJSON: []byte(editPlanFixture), entryURL: "https://docs.example.com/"},
		&errRow{err: pgx.ErrNoRows}, &oneColRow{v: int64(0)}, nil)
	svc := NewService(pool, nil).WithPlanValidator(editSchemaValidator(t))
	out, apiErr := svc.EditPlan(context.Background(), "t1", "pl_x", EditPlanRequest{
		BaseVersion: 1,
		Edits: []EditItem{
			{Op: EditOpRemoveIncludePattern, Path: "/scope/include_patterns",
				Value: json.RawMessage(`{"pattern":"^/nope/"}`)},
		},
	})
	require.NotNil(t, apiErr)
	assert.Equal(t, 400, apiErr.Status)
	assert.Equal(t, "invalid_request", apiErr.Code)
	assert.Nil(t, out)
	// 未落库
	assert.Empty(t, pool.execRecords())
}

// ── EditPlan：已批准只读（编辑 → 新 draft）──────────────────────────

func TestEditPlan_ApprovedVersionEditBecomesDraft(t *testing.T) {
	pool := editPool(&editRow{analysisID: "an_x", version: 2, status: "approved",
		planJSON: []byte(editPlanFixture), entryURL: "https://docs.example.com/"},
		&errRow{err: pgx.ErrNoRows}, &oneColRow{v: int64(0)}, nil)
	svc := NewService(pool, nil).WithPlanValidator(editSchemaValidator(t))
	out, apiErr := svc.EditPlan(context.Background(), "t1", "pl_x", EditPlanRequest{
		BaseVersion: 2,
		Edits:       []EditItem{{Op: EditOpSet, Path: "/scope/max_pages", Value: json.RawMessage("300")}},
	})
	require.Nil(t, apiErr)
	require.NotNil(t, out)
	// 已批准不拒绝：新版本仍是 draft（status 列），supersedes=2
	assert.Equal(t, "draft", out.Status)
	assert.Equal(t, 3, out.Version)
	var newPlan map[string]any
	for _, e := range pool.execRecords() {
		if strings.Contains(e.sql, "INSERT INTO control.crawl_plans") {
			require.NoError(t, json.Unmarshal(e.args[5].([]byte), &newPlan))
			assert.Equal(t, "human_edit", newPlan["source"])
			assert.InDelta(t, 2.0, newPlan["supersedes"], 0.001)
		}
	}
}

// ── EditPlan：重校验失败（400 plan_validation_failed）───────────────

func TestEditPlan_ValidationFailed400(t *testing.T) {
	pool := editPool(&editRow{analysisID: "an_x", version: 1, status: "validated",
		planJSON: []byte(editPlanFixture), entryURL: "https://docs.example.com/"},
		&errRow{err: pgx.ErrNoRows}, &oneColRow{v: int64(0)}, nil)
	svc := NewService(pool, nil).WithPlanValidator(editSchemaValidator(t))
	// exclude_patterns 排除入口 URL → scope_sanity failed
	out, apiErr := svc.EditPlan(context.Background(), "t1", "pl_x", EditPlanRequest{
		BaseVersion: 1,
		Edits: []EditItem{
			{Op: EditOpAddExcludePattern, Path: "/scope/exclude_patterns",
				Value: json.RawMessage(`{"pattern":"^https://docs\\.example\\.com/$","reason":"误排入口"}`)},
		},
	})
	require.NotNil(t, apiErr)
	assert.Equal(t, 400, apiErr.Status)
	assert.Equal(t, "plan_validation_failed", apiErr.Code)
	assert.Nil(t, out)
	require.Len(t, apiErr.Details, 1)
	checks, ok := apiErr.Details[0]["checks"].([]EditCheck)
	require.True(t, ok, "details.checks 应为 []EditCheck")
	var found bool
	for _, c := range checks {
		if c.CheckID == "scope_sanity" && c.Status == "failed" {
			found = true
		}
	}
	assert.True(t, found, "checks 应含 scope_sanity failed")
	// 校验失败 → 不留脏版本（无 exec）
	assert.Empty(t, pool.execRecords())
}

// ── ListPlanRevisions ────────────────────────────────────────────────

func TestListPlanRevisions_Items(t *testing.T) {
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	note := "人工修订"
	pool := &fakePool{}
	pool.row = &oneColRow{v: "pl_x"}
	pool.rows = &editRevRows{items: [][]any{
		{2, "human_edit", now, &note, nil, json.RawMessage(`[{"path":"/scope/max_pages","old_value":500,"new_value":200,"reason":"调小"}]`), nil},
		{1, "draft", now.Add(-time.Hour), nil, nil, json.RawMessage(`[]`), nil},
	}}
	svc := NewService(pool, nil)
	items, nextCursor, apiErr := svc.ListPlanRevisions(context.Background(), "t1", "pl_x", 50, "")
	require.Nil(t, apiErr)
	require.Len(t, items, 2)
	assert.Equal(t, 2, items[0].Version)
	assert.Equal(t, "human_edit", items[0].Source)
	require.NotNil(t, items[0].Note)
	assert.Equal(t, "人工修订", *items[0].Note)
	require.NotNil(t, items[0].Changes)
	var changes []map[string]any
	require.NoError(t, json.Unmarshal(items[0].Changes, &changes))
	assert.Len(t, changes, 1)
	assert.Equal(t, "/scope/max_pages", changes[0]["path"])
	assert.Equal(t, 1, items[1].Version)
	assert.Equal(t, "draft", items[1].Source)
	assert.Nil(t, items[1].Note)
	assert.Empty(t, nextCursor) // 2 条 ≤ limit → 无下一页
	// 查询带租户谓词 + version 降序
	assert.Contains(t, pool.lastQuery, "pl_x")
}

func TestListPlanRevisions_Cursor(t *testing.T) {
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	pool := &fakePool{}
	pool.row = &oneColRow{v: "pl_x"}
	// limit=2 → 查 3 行（limit+1 探测）；返回 3 行 → next_cursor = 第 2 条 version
	pool.rows = &editRevRows{items: [][]any{
		{4, "human_edit", now, nil, nil, json.RawMessage(`[]`), nil},
		{3, "dry_run_fix", now, nil, 1, json.RawMessage(`[]`), nil},
		{2, "human_edit", now, nil, nil, json.RawMessage(`[]`), nil},
	}}
	svc := NewService(pool, nil)
	items, nextCursor, apiErr := svc.ListPlanRevisions(context.Background(), "t1", "pl_x", 2, "")
	require.Nil(t, apiErr)
	require.Len(t, items, 2) // 截断到 limit
	assert.Equal(t, 4, items[0].Version)
	assert.Equal(t, 3, items[1].Version)
	assert.Equal(t, "3", nextCursor)
	// cursor 透传（SQL 谓词 version < $n::int）
	items2, _, apiErr := svc.ListPlanRevisions(context.Background(), "t1", "pl_x", 2, "3")
	require.Nil(t, apiErr)
	_ = items2
}

func TestListPlanRevisions_DefaultLimitOnInvalid(t *testing.T) {
	pool := &fakePool{}
	pool.row = &oneColRow{v: "pl_x"}
	pool.rows = &editRevRows{}
	svc := NewService(pool, nil)
	items, _, apiErr := svc.ListPlanRevisions(context.Background(), "t1", "pl_x", 0, "")
	require.Nil(t, apiErr)
	assert.NotNil(t, items)
	assert.Empty(t, items)
	// limit=50（默认修正）→ 参数 limit+1 = 51（lastQuery 是参数、lastSQL 是 SQL）
	assert.Contains(t, pool.lastSQL, "LIMIT")
	assert.Equal(t, 51, pool.lastQuery[len(pool.lastQuery)-1])
}

func TestListPlanRevisions_PlanNotFound(t *testing.T) {
	pool := &fakePool{}
	pool.row = &errOneColRow{}
	pool.rows = &editRevRows{}
	svc := NewService(pool, nil)
	items, _, apiErr := svc.ListPlanRevisions(context.Background(), "t1", "pl_missing", 50, "")
	require.NotNil(t, apiErr)
	assert.Equal(t, 404, apiErr.Status)
	assert.Equal(t, "not_found", apiErr.Code)
	assert.Nil(t, items)
}
