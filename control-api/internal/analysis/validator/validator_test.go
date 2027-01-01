package validator

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/elianshi/CrawlerService/control-api/api"
	"github.com/elianshi/CrawlerService/control-api/internal/llm"
)

// ── 夹具（JSON 反序列化构造，避免匿名 struct 字面量）──────────────────

// planSchemaRaw 是 embed 的 crawl-plan schema（internal/llm 复制件）。
func planSchemaRaw(t *testing.T) string {
	t.Helper()
	raw, err := llm.SchemaForTask("plan_draft")
	require.NoError(t, err)
	return raw
}

func newSchemaValidator(t *testing.T) *SchemaValidator {
	t.Helper()
	sv, err := NewSchemaValidator(planSchemaRaw(t))
	require.NoError(t, err)
	return sv
}

// basePlanJSON 是通过全部检查的最小计划（各检查失败用例按需改字段）。
func basePlanJSON() string {
	return `{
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
     "sample_urls": ["https://docs.example.com/docs/a"],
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
}

// archetypeJSON 是带选择器与 yield 阈值的页面原型（fetch/extract/yield 必填）。
func archetypeJSON(id, name, mode string, fallback bool, minChars int, sels []string) string {
	return fmt.Sprintf(`{
  "id": %q, "name": %q,
  "match": {"url_patterns": ["/docs/**"]},
  "sample_urls": ["https://docs.example.com/docs/a"],
  "fetch": {"mode": %q, "browser_fallback": %t},
  "extract": {"engine": "trafilatura", "selectors": %s, "remove_selectors": []},
  "expected_yield": {"min_chars": %d, "quality_floor": 0.6},
  "priority_weight": 0.9, "confidence": 0.85
}`, id, name, mode, fallback, selectorsJSON(sels), minChars)
}

func selectorsJSON(sels []string) string {
	if len(sels) == 0 {
		return "{}"
	}
	b, _ := json.Marshal(map[string]any{"content": sels[0]})
	return string(b)
}

// withArchetypes 把原型 JSON 注入 plan JSON 的 page_archetypes 数组。
func withArchetypes(t *testing.T, planJSON string, archetypes ...string) string {
	t.Helper()
	var m map[string]any
	require.NoError(t, json.Unmarshal([]byte(planJSON), &m))
	arch := []any{}
	for _, a := range archetypes {
		var v any
		require.NoError(t, json.Unmarshal([]byte(a), &v))
		arch = append(arch, v)
	}
	m["page_archetypes"] = arch
	out, err := json.Marshal(m)
	require.NoError(t, err)
	return string(out)
}

// mustPlan 把 plan JSON 反序列化为 api.CrawlPlan。
func mustPlan(t *testing.T, planJSON string) api.CrawlPlan {
	t.Helper()
	var p api.CrawlPlan
	require.NoError(t, json.Unmarshal([]byte(planJSON), &p))
	return p
}

func input(p api.CrawlPlan) Input {
	return Input{
		Plan:           p,
		EntryURL:       "https://docs.example.com/",
		EstimatedPages: 420,
		RequiresJS:     false,
		SampleURLs:     []string{"https://docs.example.com/docs/a", "https://docs.example.com/docs/b"}, // 完整 URL（含 host）
	}
}

// checkStatus 取指定 check_id 的状态（未出现 → 空串）。
func checkStatus(res *Result, id string) string {
	for _, c := range res.Checks {
		if c.CheckID == id {
			return c.Status
		}
	}
	return ""
}

// ── 1) schema ────────────────────────────────────────────────────────

func TestSchema_Pass(t *testing.T) {
	sv := newSchemaValidator(t)
	res, err := Validate(context.Background(), input(mustPlan(t, basePlanJSON())), sv, nil)
	require.NoError(t, err)
	assert.Equal(t, StatusPassed, checkStatus(res, "schema"))
}

func TestSchema_Fail(t *testing.T) {
	sv := newSchemaValidator(t)
	p := mustPlan(t, basePlanJSON())
	p.Budget.MaxPages = -1 // 违反 min
	res, err := Validate(context.Background(), input(p), sv, nil)
	require.NoError(t, err)
	assert.Equal(t, StatusFailed, checkStatus(res, "schema"))
}

// ── 2) scope_sanity ──────────────────────────────────────────────────

func TestScopeSanity_Pass(t *testing.T) {
	sv := newSchemaValidator(t)
	res, err := Validate(context.Background(), input(mustPlan(t, basePlanJSON())), sv, nil)
	require.NoError(t, err)
	assert.Equal(t, StatusPassed, checkStatus(res, "scope_sanity"))
}

func TestScopeSanity_HostNotProven(t *testing.T) {
	sv := newSchemaValidator(t)
	var m map[string]any
	require.NoError(t, json.Unmarshal([]byte(basePlanJSON()), &m))
	m["scope"].(map[string]any)["allowed_hosts"] = []any{"other.io"}
	out, _ := json.Marshal(m)
	res, err := Validate(context.Background(), input(mustPlan(t, string(out))), sv, nil)
	require.NoError(t, err)
	assert.Equal(t, StatusRequiresHuman, checkStatus(res, "scope_sanity"))
}

func TestScopeSanity_IncludeMatchesNoSample(t *testing.T) {
	sv := newSchemaValidator(t)
	var m map[string]any
	require.NoError(t, json.Unmarshal([]byte(basePlanJSON()), &m))
	m["scope"].(map[string]any)["include_patterns"] = []any{map[string]any{"pattern": "^/blog/", "reason": "r"}}
	out, _ := json.Marshal(m)
	res, err := Validate(context.Background(), input(mustPlan(t, string(out))), sv, nil)
	require.NoError(t, err)
	assert.Equal(t, StatusFailed, checkStatus(res, "scope_sanity"))
}

func TestScopeSanity_ExcludeExcludesEntry(t *testing.T) {
	sv := newSchemaValidator(t)
	var m map[string]any
	require.NoError(t, json.Unmarshal([]byte(basePlanJSON()), &m))
	m["scope"].(map[string]any)["exclude_patterns"] = []any{map[string]any{"pattern": "docs.example.com", "reason": "r"}}
	out, _ := json.Marshal(m)
	res, err := Validate(context.Background(), input(mustPlan(t, string(out))), sv, nil)
	require.NoError(t, err)
	assert.Equal(t, StatusFailed, checkStatus(res, "scope_sanity"))
}

func TestScopeSanity_MagnitudeDrift(t *testing.T) {
	sv := newSchemaValidator(t)
	var m map[string]any
	require.NoError(t, json.Unmarshal([]byte(basePlanJSON()), &m))
	m["budget"].(map[string]any)["max_pages"] = 50000 // 估算 420 → ~119x 偏离
	out, _ := json.Marshal(m)
	res, err := Validate(context.Background(), input(mustPlan(t, string(out))), sv, nil)
	require.NoError(t, err)
	assert.Equal(t, StatusRequiresHuman, checkStatus(res, "scope_sanity"))
}

// ── 3) regex_safety ──────────────────────────────────────────────────

func TestRegexSafety_Pass(t *testing.T) {
	sv := newSchemaValidator(t)
	res, err := Validate(context.Background(), input(mustPlan(t, basePlanJSON())), sv, nil)
	require.NoError(t, err)
	assert.Equal(t, StatusPassed, checkStatus(res, "regex_safety"))
}

func TestRegexSafety_LongPattern(t *testing.T) {
	sv := newSchemaValidator(t)
	var m map[string]any
	require.NoError(t, json.Unmarshal([]byte(basePlanJSON()), &m))
	m["scope"].(map[string]any)["include_patterns"] = []any{
		map[string]any{"pattern": "^/" + stringsRepeat("a", maxPatternLen+1), "reason": "r"}}
	out, _ := json.Marshal(m)
	res, err := Validate(context.Background(), input(mustPlan(t, string(out))), sv, nil)
	require.NoError(t, err)
	assert.Equal(t, StatusFailed, checkStatus(res, "regex_safety"))
}

func TestRegexSafety_InvalidRE(t *testing.T) {
	sv := newSchemaValidator(t)
	var m map[string]any
	require.NoError(t, json.Unmarshal([]byte(basePlanJSON()), &m))
	m["scope"].(map[string]any)["include_patterns"] = []any{map[string]any{"pattern": "^((", "reason": "r"}}
	out, _ := json.Marshal(m)
	res, err := Validate(context.Background(), input(mustPlan(t, string(out))), sv, nil)
	require.NoError(t, err)
	assert.Equal(t, StatusFailed, checkStatus(res, "regex_safety"))
}

// ── 4) selectors ─────────────────────────────────────────────────────

func TestSelectors_NoArchetypeNoCheck(t *testing.T) {
	sv := newSchemaValidator(t)
	planJSON := withArchetypes(t, basePlanJSON()) // 空数组覆盖
	res, err := Validate(context.Background(), input(mustPlan(t, planJSON)), sv,
		&stubSelector{hits: map[string]int{"main": 1}})
	require.NoError(t, err)
	assert.Equal(t, "", checkStatus(res, "selectors"))
}

func TestSelectors_Miss(t *testing.T) {
	sv := newSchemaValidator(t)
	plan := withArchetypes(t, basePlanJSON(),
		archetypeJSON("doc", "文档页", "http", true, 300, []string{"main article"}))
	res, err := Validate(context.Background(), input(mustPlan(t, plan)), sv,
		&stubSelector{hits: map[string]int{"main article": 1}})
	require.NoError(t, err)
	// content 选择器命中（hits 有值），但 stub 对 "main article" 有命中 → 应 passed？
	// 此处用 miss 场景：selectors 里 title 也验证未命中
	plan2 := withArchetypes(t, basePlanJSON(),
		archetypeJSON("doc", "文档页", "http", true, 300, []string{"main article"}))
	res2, err := Validate(context.Background(), input(mustPlan(t, plan2)), sv,
		&stubSelector{hits: map[string]int{}})
	require.NoError(t, err)
	assert.Equal(t, StatusFailed, checkStatus(res2, "selectors"))
	assert.Equal(t, StatusPassed, checkStatus(res, "selectors"))
}

// ── 5) fetch_mode ────────────────────────────────────────────────────

func TestFetchMode_Pass(t *testing.T) {
	sv := newSchemaValidator(t)
	res, err := Validate(context.Background(), input(mustPlan(t, basePlanJSON())), sv, nil)
	require.NoError(t, err)
	assert.Equal(t, StatusPassed, checkStatus(res, "fetch_mode"))
}

func TestFetchMode_JSHTTPNoFallback(t *testing.T) {
	sv := newSchemaValidator(t)
	in := input(mustPlan(t, basePlanJSON()))
	in.RequiresJS = true
	in.Plan.Strategy.DefaultFetch.BrowserFallback = false
	res, err := Validate(context.Background(), in, sv, nil)
	require.NoError(t, err)
	assert.Equal(t, StatusFailed, checkStatus(res, "fetch_mode"))
}

func TestFetchMode_FingerprintNoJS(t *testing.T) {
	sv := newSchemaValidator(t)
	plan := withArchetypes(t, basePlanJSON(),
		archetypeJSON("doc", "文档页", "fingerprint_browser_mcp", true, 300, nil))
	res, err := Validate(context.Background(), input(mustPlan(t, plan)), sv, nil)
	require.NoError(t, err)
	assert.Equal(t, StatusFailed, checkStatus(res, "fetch_mode"))
}

// ── 6) yield_threshold ───────────────────────────────────────────────

func TestYield_InsufficientSamples(t *testing.T) {
	sv := newSchemaValidator(t)
	plan := withArchetypes(t, basePlanJSON(),
		archetypeJSON("doc", "文档页", "http", true, 300, []string{"main"}))
	in := input(mustPlan(t, plan))
	in.SampleMetrics = []SampleMetric{{URL: "a", MarkdownChars: 400}, {URL: "b", MarkdownChars: 10}}
	res, err := Validate(context.Background(), in, sv, nil)
	require.NoError(t, err)
	assert.Equal(t, StatusRequiresHuman, checkStatus(res, "yield_threshold"))
}

func TestYield_Fail(t *testing.T) {
	sv := newSchemaValidator(t)
	plan := withArchetypes(t, basePlanJSON(),
		archetypeJSON("doc", "文档页", "http", true, 300, []string{"main"}))
	in := input(mustPlan(t, plan))
	in.SampleMetrics = []SampleMetric{
		{URL: "a", MarkdownChars: 400}, {URL: "b", MarkdownChars: 10},
		{URL: "c", MarkdownChars: 20}, {URL: "d", MarkdownChars: 5},
	}
	res, err := Validate(context.Background(), in, sv, nil)
	require.NoError(t, err)
	assert.Equal(t, StatusFailed, checkStatus(res, "yield_threshold"))
}

func TestYield_Pass(t *testing.T) {
	sv := newSchemaValidator(t)
	plan := withArchetypes(t, basePlanJSON(),
		archetypeJSON("doc", "文档页", "http", true, 300, []string{"main"}))
	in := input(mustPlan(t, plan))
	in.SampleMetrics = []SampleMetric{
		{URL: "a", MarkdownChars: 400}, {URL: "b", MarkdownChars: 350},
		{URL: "c", MarkdownChars: 320}, {URL: "d", MarkdownChars: 410},
	}
	res, err := Validate(context.Background(), in, sv, nil)
	require.NoError(t, err)
	assert.Equal(t, StatusPassed, checkStatus(res, "yield_threshold"))
}

func TestYield_NoArchetypeNoCheck(t *testing.T) {
	sv := newSchemaValidator(t)
	planJSON := withArchetypes(t, basePlanJSON()) // 空数组覆盖
	res, err := Validate(context.Background(), input(mustPlan(t, planJSON)), sv, nil)
	require.NoError(t, err)
	assert.Equal(t, "", checkStatus(res, "yield_threshold"))
}

// ── 7) estimate ──────────────────────────────────────────────────────

func TestEstimate(t *testing.T) {
	sv := newSchemaValidator(t)
	res, err := Validate(context.Background(), input(mustPlan(t, basePlanJSON())), sv, nil)
	require.NoError(t, err)
	assert.Greater(t, res.Estimate.Pages, 0)
	assert.Greater(t, res.Estimate.DurationSec, 0)
}

// ── 8) budget_consistency ────────────────────────────────────────────

func TestBudgetConsistency_Pass(t *testing.T) {
	sv := newSchemaValidator(t)
	res, err := Validate(context.Background(), input(mustPlan(t, basePlanJSON())), sv, nil)
	require.NoError(t, err)
	assert.Equal(t, StatusPassed, checkStatus(res, "budget_consistency"))
}

func TestBudgetConsistency_MaxPagesExceedsOptions(t *testing.T) {
	sv := newSchemaValidator(t)
	in := input(mustPlan(t, basePlanJSON()))
	in.OptionsMaxPages = 100 // budget.max_pages=500 > 100
	res, err := Validate(context.Background(), in, sv, nil)
	require.NoError(t, err)
	assert.Equal(t, StatusFailed, checkStatus(res, "budget_consistency"))
}

func TestBudgetConsistency_RecrawlIntervalBad(t *testing.T) {
	sv := newSchemaValidator(t)
	var m map[string]any
	require.NoError(t, json.Unmarshal([]byte(basePlanJSON()), &m))
	rc := m["recrawl"].(map[string]any)
	rc["min_interval_hours"] = 100
	rc["default_interval_hours"] = 50
	out, _ := json.Marshal(m)
	res, err := Validate(context.Background(), input(mustPlan(t, string(out))), sv, nil)
	require.NoError(t, err)
	assert.Equal(t, StatusFailed, checkStatus(res, "budget_consistency"))
}

// ── 9) compliance ────────────────────────────────────────────────────

func TestCompliance_Pass(t *testing.T) {
	sv := newSchemaValidator(t)
	res, err := Validate(context.Background(), input(mustPlan(t, basePlanJSON())), sv, nil)
	require.NoError(t, err)
	assert.Equal(t, StatusPassed, checkStatus(res, "compliance"))
}

func TestCompliance_OverrideNoReason(t *testing.T) {
	sv := newSchemaValidator(t)
	var m map[string]any
	require.NoError(t, json.Unmarshal([]byte(basePlanJSON()), &m))
	m["scope"].(map[string]any)["respect_robots"] = false
	m["scope"].(map[string]any)["robots_override_reason"] = nil
	out, _ := json.Marshal(m)
	res, err := Validate(context.Background(), input(mustPlan(t, string(out))), sv, nil)
	require.NoError(t, err)
	assert.Equal(t, StatusFailed, checkStatus(res, "compliance"))
}

func TestCompliance_OverrideWithReason(t *testing.T) {
	sv := newSchemaValidator(t)
	var m map[string]any
	require.NoError(t, json.Unmarshal([]byte(basePlanJSON()), &m))
	m["scope"].(map[string]any)["respect_robots"] = false
	m["scope"].(map[string]any)["robots_override_reason"] = "robots 仅挡 /private/"
	out, _ := json.Marshal(m)
	res, err := Validate(context.Background(), input(mustPlan(t, string(out))), sv, nil)
	require.NoError(t, err)
	assert.Equal(t, StatusPassed, checkStatus(res, "compliance"))
}

// ── RepairInput ──────────────────────────────────────────────────────

func TestRepairInput(t *testing.T) {
	sv := newSchemaValidator(t)
	var m map[string]any
	require.NoError(t, json.Unmarshal([]byte(basePlanJSON()), &m))
	m["scope"].(map[string]any)["respect_robots"] = false
	m["scope"].(map[string]any)["robots_override_reason"] = nil
	out, _ := json.Marshal(m)
	in := input(mustPlan(t, string(out)))
	in.SampleMetrics = passMetrics()
	res, err := Validate(context.Background(), in, sv, nil)
	require.NoError(t, err)
	ri := BuildRepairInput(res)
	assert.NotEmpty(t, ri.Prompt)
	assert.Contains(t, ri.Prompt, "compliance")
	require.Len(t, ri.Failed, 1)
	assert.Equal(t, StatusFailed, ri.Failed[0].Status)
}

func TestRepairInput_EmptyWhenAllPassed(t *testing.T) {
	sv := newSchemaValidator(t)
	in := input(mustPlan(t, basePlanJSON()))
	in.SampleMetrics = passMetrics()
	res, err := Validate(context.Background(), in, sv, nil)
	require.NoError(t, err)
	ri := BuildRepairInput(res)
	assert.Empty(t, ri.Prompt)
	assert.Empty(t, ri.Failed)
}

// passMetrics 满足 yield_threshold（≥80% 样本达 min_chars=300，样本数 ≥4）。
func passMetrics() []SampleMetric {
	return []SampleMetric{
		{URL: "a", MarkdownChars: 400}, {URL: "b", MarkdownChars: 350},
		{URL: "c", MarkdownChars: 320}, {URL: "d", MarkdownChars: 410},
	}
}

// ── 辅助 ─────────────────────────────────────────────────────────────

type stubSelector struct{ hits map[string]int }

func (s *stubSelector) ValidateSelectors(_ context.Context, _ string, selectors []string) (map[string]int, error) {
	out := map[string]int{}
	for _, sel := range selectors {
		out[sel] = s.hits[sel]
	}
	return out, nil
}

func stringsRepeat(s string, n int) string {
	out := make([]byte, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, s...)
	}
	return string(out)
}
