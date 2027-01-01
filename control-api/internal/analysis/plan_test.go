package analysis

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ── 夹具 ─────────────────────────────────────────────────────────────

// planRow 是 crawl_plans 元数据查询的 fake row（11 列）。
type planRow struct {
	analysisID string
	version    int
	status     string
	source     string
	supersedes *int
	createdBy  string
	approvedBy *string
	approvedAt *time.Time
	frozenAt   *time.Time
	createdAt  time.Time
	planJSON   []byte
}

func (p *planRow) Scan(dest ...any) error {
	*dest[0].(*string) = p.analysisID
	*dest[1].(*int) = p.version
	*dest[2].(*string) = p.status
	*dest[3].(*string) = p.source
	if p.supersedes != nil {
		*dest[4].(**int) = p.supersedes
	} else {
		*dest[4].(**int) = nil
	}
	*dest[5].(*string) = p.createdBy
	*dest[6].(**string) = p.approvedBy
	*dest[7].(**time.Time) = p.approvedAt
	*dest[8].(**time.Time) = p.frozenAt
	*dest[9].(*time.Time) = p.createdAt
	if p.planJSON != nil {
		*dest[10].(*[]byte) = p.planJSON
	}
	return nil
}

// revisionsRows 按顺序返回 revisions 行（Query 返回的 pgx.Rows）。
type revisionsRows struct {
	items [][]any
	idx   int
}

func (r *revisionsRows) Next() bool {
	r.idx++
	return r.idx-1 < len(r.items)
}
func (r *revisionsRows) Close()                                       {}
func (r *revisionsRows) CommandTag() pgconn.CommandTag                { return pgconn.NewCommandTag("SELECT 1") }
func (r *revisionsRows) FieldDescriptions() []pgconn.FieldDescription { return nil }
func (r *revisionsRows) RawValues() [][]byte                          { return nil }
func (r *revisionsRows) Conn() *pgx.Conn                              { return nil }
func (r *revisionsRows) Values() ([]any, error)                       { return nil, nil }
func (r *revisionsRows) Err() error                                   { return nil }
func (r *revisionsRows) TypeMap() *pgtype.Map                         { return nil }
func (r *revisionsRows) Scan(dest ...any) error {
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
		}
	}
	return nil
}

// planFixturePool 组装 GetPlan 所需 fakePool：QueryRow = rowSeq[plan 行, dry_run 行]，
// Query = revisions 行集。
func planFixturePool(planRow pgx.Row, dryRunRow pgx.Row, revisions *revisionsRows) *fakePool {
	pool := &fakePool{}
	if revisions != nil {
		pool.rows = revisions
	} else {
		pool.rows = &emptyRows{}
	}
	pool.row = &rowSeq{rows: []pgx.Row{planRow, dryRunRow}}
	return pool
}

// fakePoolWithSQL 记录每次 Query/QueryRow 的 SQL（断言 latest 谓词用）。
type fakePoolWithSQL struct {
	*fakePool
	sqls []string
}

func (p *fakePoolWithSQL) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	p.sqls = append(p.sqls, sql)
	return p.fakePool.QueryRow(ctx, sql, args...)
}

func (p *fakePoolWithSQL) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	p.sqls = append(p.sqls, sql)
	return p.fakePool.Query(ctx, sql, args...)
}

var samplePlanJSON = []byte(`{
  "plan_schema_version": "1.0",
  "analysis_id": "an_x",
  "scope": {"seeds": ["https://docs.example.com/"], "allowed_hosts": ["docs.example.com"],
    "include_patterns": [{"pattern": "^/docs/", "reason": "文档"}], "exclude_patterns": [],
    "url_templates": [], "max_depth": 4, "max_pages": 500, "max_bytes": 268435456,
    "content_types": ["text/html"], "languages": [], "respect_robots": true, "include_attachments": false},
  "strategy": {"default_fetch": {"mode": "http", "browser_fallback": true},
    "per_host": {"concurrency": 1, "delay_ms": 1000, "max_rps": 1.0},
    "timeouts": {"connect_ms": 5000, "read_ms": 20000, "total_ms": 60000},
    "retries": {"max_attempts": 3, "backoff_base_ms": 500, "max_backoff_ms": 30000,
      "retry_statuses": [408, 429, 500, 502, 503, 504], "respect_retry_after": true},
    "pagination": {"enabled": false, "patterns": []},
    "extraction": {"default_engine": "trafilatura", "llm_fallback": {"enabled": false, "max_page_ratio": 0.05, "max_cost_ratio": 0.1}},
    "dedup": {"near_dup_threshold": 0.92, "simhash_bits": 64},
    "change_detection": {"etag": true, "last_modified": true, "content_hash": true, "sitemap_lastmod": true}},
  "page_archetypes": [],
  "knowledge": {"knowledge_base_id": null, "kb_connection_id": null, "document_grouping": "page",
    "chunking": {"strategy": "structure", "max_tokens": 500, "overlap_tokens": 0,
      "parent_child": true, "keep_tables_whole": true, "keep_code_whole": true},
    "contextualization": {"enabled": true, "mode": "llm", "max_prefix_tokens": 100},
    "enrichment": {"summary": false, "keywords": true, "qa": false, "entities": false},
    "metadata_map": {}},
  "budget": {"max_pages": 500, "max_bytes": 268435456, "max_duration_sec": 3600,
    "max_llm_cost_micros": 200000, "max_llm_calls": 60},
  "stopping": {"rules": [], "saturation": {"metric": "novelty", "window_pages": 30, "threshold": 0.15, "min_pages": 50}},
  "recrawl": {"enabled": false, "default_interval_hours": 168, "min_interval_hours": 24,
    "max_interval_hours": 720, "change_signals": ["etag"], "max_pages_per_round_ratio": 0.3},
  "rationale": "test",
  "confidence": 0.8,
  "evidence": [],
  "risks": [],
  "unknowns": []
}`)

// ── 测试 ─────────────────────────────────────────────────────────────

func TestGetPlan_NotFound(t *testing.T) {
	// QueryRow 第一行即 ErrNoRows（fakePool 默认）
	svc := NewService(&fakePool{}, nil)
	out, apiErr := svc.GetPlan(context.Background(), "t1", "pl_missing", nil)
	assert.Nil(t, out)
	require.NotNil(t, apiErr)
	assert.Equal(t, 404, apiErr.Status)
	assert.Equal(t, "not_found", apiErr.Code)
}

func TestGetPlan_ExplicitVersionHitsThatRow(t *testing.T) {
	createdAt := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	pool := planFixturePool(
		&planRow{
			analysisID: "an_x", version: 2, status: "validated", source: "human_edit",
			createdBy: "system", createdAt: createdAt, planJSON: samplePlanJSON,
		},
		&errRow{err: pgx.ErrNoRows}, // dry_runs 无行 → nil
		nil,
	)
	svc := NewService(pool, nil)
	ver := 2
	out, apiErr := svc.GetPlan(context.Background(), "t1", "pl_x", &ver)
	require.Nil(t, apiErr)
	require.NotNil(t, out)
	assert.Equal(t, "pl_x", out.PlanID)
	assert.Equal(t, 2, out.Version)
	assert.Equal(t, "validated", out.Status)
	assert.Equal(t, "human_edit", out.Source)
	assert.Nil(t, out.DryRun)
	// plan_json 原样透传（gateway 侧反序列化为 api.CrawlPlan）
	var m map[string]any
	require.NoError(t, json.Unmarshal(out.Plan, &m))
	assert.Equal(t, "1.0", m["plan_schema_version"])
	// editable_fields = 白名单常量（11 项）
	var fields []string
	require.NoError(t, json.Unmarshal(out.EditableFields, &fields))
	assert.Len(t, fields, 11)
	assert.Contains(t, fields, "scope.include_patterns")
}

func TestGetPlan_LatestVersion(t *testing.T) {
	// version=nil → 走最大版本行；断言 SQL 不含 version 谓词（参数仅 plan_id/tenant_id）
	pool := &fakePoolWithSQL{fakePool: planFixturePool(
		&planRow{analysisID: "an_x", version: 3, status: "draft", source: "draft",
			createdBy: "system", planJSON: samplePlanJSON},
		&errRow{err: pgx.ErrNoRows},
		nil,
	)}
	svc := NewService(pool, nil)
	out, apiErr := svc.GetPlan(context.Background(), "t1", "pl_x", nil)
	require.Nil(t, apiErr)
	require.NotNil(t, out)
	assert.Equal(t, 3, out.Version)
	// 元数据查询不带 version 谓词（latest 语义 = 最大版本行）
	require.NotEmpty(t, pool.sqls)
	assert.NotContains(t, pool.sqls[0], "p.version =")
	assert.Contains(t, pool.sqls[0], "p.tenant_id = $2")
}

func TestGetPlan_CrossTenant(t *testing.T) {
	// WHERE 带 tenant_id 谓词 + 跨租户行不存在 → 404（同 not found 路径）
	pool := planFixturePool(
		&errRow{err: pgx.ErrNoRows},
		&errRow{err: pgx.ErrNoRows},
		nil,
	)
	svc := NewService(pool, nil)
	out, apiErr := svc.GetPlan(context.Background(), "t_other", "pl_x", nil)
	assert.Nil(t, out)
	require.NotNil(t, apiErr)
	assert.Equal(t, 404, apiErr.Status)
	assert.Contains(t, pool.lastSQL, "p.tenant_id = $2")
}

func TestGetPlan_RevisionsSummary(t *testing.T) {
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	note := "人工修订"
	pool := planFixturePool(
		&planRow{analysisID: "an_x", version: 2, status: "draft", source: "draft",
			createdBy: "system", planJSON: samplePlanJSON},
		&errRow{err: pgx.ErrNoRows},
		&revisionsRows{items: [][]any{
			{2, "human_edit", now, &note},
			{1, "draft", now.Add(-time.Hour), nil},
		}},
	)
	svc := NewService(pool, nil)
	out, apiErr := svc.GetPlan(context.Background(), "t1", "pl_x", nil)
	require.Nil(t, apiErr)
	require.NotNil(t, out)
	require.Len(t, out.Revisions, 2)
	assert.Equal(t, 2, out.Revisions[0].Version)
	assert.Equal(t, "human_edit", out.Revisions[0].Source)
	require.NotNil(t, out.Revisions[0].Note)
	assert.Equal(t, "人工修订", *out.Revisions[0].Note)
	assert.Equal(t, 1, out.Revisions[1].Version)
	assert.Nil(t, out.Revisions[1].Note)
}

func TestGetPlan_InvalidVersion(t *testing.T) {
	svc := NewService(&fakePool{}, nil)
	ver := 0
	out, apiErr := svc.GetPlan(context.Background(), "t1", "pl_x", &ver)
	assert.Nil(t, out)
	require.NotNil(t, apiErr)
	assert.Equal(t, 400, apiErr.Status)
	assert.Equal(t, "invalid_request", apiErr.Code)
}

func TestGetPlan_EmptyRevisionsIsNotNil(t *testing.T) {
	pool := planFixturePool(
		&planRow{analysisID: "an_x", version: 1, status: "draft", source: "draft",
			createdBy: "system", planJSON: samplePlanJSON},
		&errRow{err: pgx.ErrNoRows},
		&revisionsRows{}, // 零行
	)
	svc := NewService(pool, nil)
	out, apiErr := svc.GetPlan(context.Background(), "t1", "pl_x", nil)
	require.Nil(t, apiErr)
	require.NotNil(t, out)
	assert.NotNil(t, out.Revisions)
	assert.Len(t, out.Revisions, 0)
}
