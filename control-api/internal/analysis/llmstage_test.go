package analysis

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/elianshi/CrawlerService/control-api/internal/llm"
	"github.com/elianshi/CrawlerService/control-api/internal/platform"
)

// newLLMTestOrch 组装带 mock LLM 的编排器测试夹具（复用 orchestrator_test
// 的 newOrchTest：fakePool/fakeRuntime/recordingEvents + 默认路由）。
func newLLMTestOrch(t *testing.T, maxLLMCalls int) (*Orchestrator, *fakePool, *recordingEvents, *llm.MockProvider) {
	t.Helper()
	o, rt, fp, events := newOrchTest(t)
	origin := "http://mirror.local"
	rt.routes[origin+"/"] = okFetch(
		`<html><head><title>Doc</title></head><body><h1>Docs</h1><a href="/docs/a">a</a><a href="/docs/b">b</a></body></html>`,
		origin+"/", "success", 100)
	rt.routes[origin+"/robots.txt"] = okFetch(
		"User-agent: *\nAllow: /docs/\nSitemap: /sitemap.xml", origin+"/robots.txt", "success", 50)
	rt.routes[origin+"/sitemap.xml"] = okFetch(
		`<?xml version="1.0"?><urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9"><url><loc>http://mirror.local/docs/a</loc></url></urlset>`,
		origin+"/sitemap.xml", "success", 100)
	rt.routes[origin+"/docs/a"] = okFetch("<html><body>content a</body></html>", origin+"/docs/a", "success", 80)

	provider := llm.NewMockProvider(nil)
	stage, err := NewLLMStage(LLMStageConfig{
		Provider:     provider,
		MaxTokens:    4096,
		ModelForTier: func(string) string { return "qwen4-35b-a3b" },
	}, nil, llm.Pricing{InputPerMillion: 3, OutputPerMillion: 15}, nil)
	require.NoError(t, err)
	_ = maxLLMCalls
	o = o.WithLLM(stage)
	return o, fp, events, provider
}

func TestLLMStage_ProfileAndPlanInserts(t *testing.T) {
	o, fp, events, provider := newLLMTestOrch(t, 10)
	fp.row = &rowSeq{rows: []pgx.Row{
		&row6{vals: []any{"an_x", "t1", "http://mirror.local", nil, nil, time.Now()}},
		// buildPlanDraftData 的 site_profiles 查询：无画像（best-effort）
		&errRow{err: pgx.ErrNoRows},
	}}
	fp.rows = &emptyRows{}
	require.NoError(t, o.process(context.Background(), "an_x"))

	var profileInsert, planInsert, invInsert int
	var profileArgs, planArgs, invArgs []any
	for _, r := range fp.execRecords() {
		switch {
		case strings.Contains(r.sql, "INSERT INTO control.site_profiles"):
			profileInsert++
			profileArgs = r.args
		case strings.Contains(r.sql, "INSERT INTO control.crawl_plans"):
			planInsert++
			planArgs = r.args
		case strings.Contains(r.sql, "INSERT INTO control.llm_invocations"):
			invInsert++
			invArgs = r.args
		}
	}
	assert.Equal(t, 1, profileInsert, "site_profiles 应插入 1 行")
	assert.Equal(t, 1, planInsert, "crawl_plans 应插入 1 行")
	assert.Equal(t, 2, invInsert, "llm_invocations 应插入 2 行（site_profile + plan_draft）")
	assert.Equal(t, 2, provider.Calls())

	// 事件：profile_completed + plan_drafted
	var types []string
	var profileDone, planDrafted *recordedEvent
	for _, e := range events.recorded() {
		types = append(types, e.eventType)
		if e.eventType == EventProfileCompleted {
			profileDone = &e
		}
		if e.eventType == EventPlanDrafted {
			planDrafted = &e
		}
	}
	assert.Contains(t, types, EventProfileCompleted, "应发 analysis.profile_completed")
	assert.Contains(t, types, EventPlanDrafted, "应发 analysis.plan_drafted")
	assert.True(t, types[len(types)-1] == EventAnalysisReady, "LLM 阶段后应 ready")
	assert.Greater(t, len(types), 4, "事件序列应含 started/recon/sampling/profile/plan/ready")
	require.NotNil(t, profileDone)
	var pd struct {
		SiteType      string `json:"site_type"`
		EvidenceCount int    `json:"evidence_count"`
	}
	require.NoError(t, json.Unmarshal(profileDone.data, &pd))
	assert.Equal(t, "docs", pd.SiteType)
	assert.Equal(t, 1, pd.EvidenceCount)
	require.NotNil(t, planDrafted)
	var pl struct {
		PlanID  string `json:"plan_id"`
		Version int    `json:"version"`
	}
	require.NoError(t, json.Unmarshal(planDrafted.data, &pl))
	assert.Regexp(t, `^pl_[0-9A-Za-z]+$`, pl.PlanID, "plan_id 应满足事件模式")
	assert.Equal(t, 1, pl.Version)

	// 落库内容
	var profileV map[string]any
	require.NoError(t, json.Unmarshal(profileArgs[2].(json.RawMessage), &profileV))
	assert.Equal(t, "docs", profileV["site_type"])
	assert.Equal(t, "an_x", profileArgs[1].(string))
	assert.Equal(t, "an_x", planArgs[1].(string))
	planJSON, ok := planArgs[3].(json.RawMessage)
	require.True(t, ok)
	var planV map[string]any
	require.NoError(t, json.Unmarshal(planJSON, &planV))
	assert.Equal(t, "1.0", planV["plan_schema_version"], "服务端字段 plan_schema_version 应填")
	assert.Equal(t, "draft", planV["status"], "服务端字段 status 应填")
	assert.Regexp(t, `^pl_[0-9A-Za-z]+$`, planV["plan_id"], "plan_id 应满足 schema 模式")
	assert.Regexp(t, `^sp_[0-9A-Za-z]+$`, profileArgs[0].(string), "site_profiles.id 前缀 sp_")
	assert.Regexp(t, `^inv_[0-9A-Za-z]+$`, invArgs[0].(string), "llm_invocations.id 前缀 inv_")
}

// mock 无 usage → tokens 按字符/4 估算、成本 0（任务卡 DoD）。
func TestLLMStage_MockTokensAndCost(t *testing.T) {
	o, fp, _, _ := newLLMTestOrch(t, 10)
	fp.row = &rowSeq{rows: []pgx.Row{
		&row6{vals: []any{"an_x", "t1", "http://mirror.local", nil, nil, time.Now()}},
		&errRow{err: pgx.ErrNoRows},
	}}
	fp.rows = &emptyRows{}
	require.NoError(t, o.process(context.Background(), "an_x"))

	for _, r := range fp.execRecords() {
		if !strings.Contains(r.sql, "INSERT INTO control.llm_invocations") {
			continue
		}
		// 参数序：id, tenant, analysis, task_kind, prompt_id, prompt_version,
		// prompt_sha256, model, model_tier, attempt_no, input_tokens,
		// output_tokens, cost_micros, latency_ms, status, error_code, response_key
		assert.Equal(t, "qwen4-35b-a3b", r.args[7], "model 应为配置值")
		assert.Equal(t, llm.TierStrong, r.args[8], "tier 应为 strong")
		assert.Equal(t, 1, r.args[9], "attempt_no")
		assert.Greater(t, r.args[10].(int), 0, "input_tokens 应估算")
		assert.Greater(t, r.args[11].(int), 0, "output_tokens 应估算")
		assert.Equal(t, int64(0), r.args[12], "mock 成本应为 0")
		assert.Equal(t, llm.StatusOK, r.args[14], "status 应为 ok")
	}
}

// 预算不足（行内 usage.llm_calls 已达 max_llm_calls）→ 阶段 1 后
// BudgetExhausted 判 budget_llm_calls（partial），LLM 阶段整体跳过：
// 无 LLM 落库/调用/事件。
func TestLLMStage_BudgetSkip(t *testing.T) {
	o, fp, events, provider := newLLMTestOrch(t, 0)
	fp.row = &rowSeq{rows: []pgx.Row{
		&row6{vals: []any{"an_x", "t1", "http://mirror.local",
			[]byte(`{"max_requests":30,"max_bytes":10485760,"max_duration_sec":60,"max_llm_cost_micros":100000,"max_llm_calls":2}`),
			[]byte(`{"requests":3,"bytes":200,"duration_sec":1,"llm_cost_micros":0,"llm_calls":2}`),
			time.Now()}},
		&errRow{err: pgx.ErrNoRows},
	}}
	fp.rows = &emptyRows{}
	require.NoError(t, o.process(context.Background(), "an_x"))

	var llmInserts int
	for _, r := range fp.execRecords() {
		if strings.Contains(r.sql, "INSERT INTO control.llm_invocations") {
			llmInserts++
		}
	}
	assert.Equal(t, 0, llmInserts, "预算不足 → 无 LLM 落库")
	assert.Equal(t, 0, provider.Calls(), "预算不足 → 无 LLM 调用")
	// 失败为预算耗尽（partial），stop_reason = budget_llm_calls
	var foundFail bool
	for _, e := range events.recorded() {
		if e.eventType == EventAnalysisFailed {
			foundFail = true
			var d struct {
				Error struct {
					Code string `json:"code"`
				} `json:"error"`
				Partial bool `json:"partial"`
			}
			require.NoError(t, json.Unmarshal(e.data, &d))
			assert.Equal(t, CodeAnalysisBudgetExceeded, d.Error.Code)
			assert.True(t, d.Partial)
		}
	}
	assert.True(t, foundFail, "预算耗尽应 failed（partial）")
	for _, e := range events.recorded() {
		assert.NotEqual(t, EventProfileCompleted, e.eventType, "预算跳过时无 profile_completed")
		assert.NotEqual(t, EventPlanDrafted, e.eventType, "预算跳过时无 plan_drafted")
	}
}

// 修复重试耗尽 → invalid 状态落库、不落 profile/plan、不阻塞 ready。
// plan_draft 端点错误（超时/连接失败）→ 记 error 行 + ready 不阻塞（部分产出
// 语义：site_profile 已完成，plan 可后补）。
func TestLLMStage_PlanDraftErrorDoesNotFail(t *testing.T) {
	o, rt, fp, _ := newOrchTest(t)
	origin := "http://mirror.local"
	rt.routes[origin+"/"] = okFetch(`<html><body><a href="/docs/a">a</a></body></html>`, origin+"/", "success", 50)
	rt.routes[origin+"/robots.txt"] = okFetch("User-agent: *\n", origin+"/robots.txt", "success", 20)
	rt.routes[origin+"/docs/a"] = okFetch("<html><body>content</body></html>", origin+"/docs/a", "success", 40)

	// plan_draft 调用即超时（endpointErr 按 task 回放）。
	provider := llm.NewMockProvider(nil)
	provider.EndpointErr = map[string]error{
		llm.TaskPlanDraft: &llm.APIError{Code: "timeout", Message: "context deadline exceeded"},
	}
	stage, err := NewLLMStage(LLMStageConfig{Provider: provider, ModelForTier: func(string) string { return "m" }},
		nil, llm.Pricing{}, nil)
	require.NoError(t, err)
	o = o.WithLLM(stage)

	fp.row = &rowSeq{rows: []pgx.Row{
		&row6{vals: []any{"an_x", "t1", "http://mirror.local", nil, nil, time.Now()}},
		&errRow{err: pgx.ErrNoRows},
	}}
	fp.rows = &emptyRows{}
	require.NoError(t, o.process(context.Background(), "an_x"))

	var profileInserts, planInserts, errInv int
	var ready bool
	for _, r := range fp.execRecords() {
		switch {
		case strings.Contains(r.sql, "INSERT INTO control.llm_invocations"):
			if strings.Contains(r.args[15].(string), "timeout") {
				errInv++
			}
		case strings.Contains(r.sql, "INSERT INTO control.site_profiles"):
			profileInserts++
		case strings.Contains(r.sql, "INSERT INTO control.crawl_plans"):
			planInserts++
		case strings.Contains(r.sql, "status = 'ready'"):
			ready = true
		}
	}
	assert.Equal(t, 1, profileInserts, "site_profile 应正常落库")
	assert.Equal(t, 0, planInserts, "plan_draft 超时 → 不落 crawl_plans")
	assert.Equal(t, 1, errInv, "plan_draft 应记 error 行")
	assert.True(t, ready, "plan_draft 错误不阻塞 ready")
}

func TestLLMStage_InvalidOutput(t *testing.T) {
	o, rt, fp, _ := newOrchTest(t)
	origin := "http://mirror.local"
	rt.routes[origin+"/"] = okFetch(`<html><body><a href="/docs/a">a</a></body></html>`, origin+"/", "success", 50)
	rt.routes[origin+"/robots.txt"] = okFetch("User-agent: *\n", origin+"/robots.txt", "success", 20)
	rt.routes[origin+"/docs/a"] = okFetch("<html><body>content</body></html>", origin+"/docs/a", "success", 40)

	provider := llm.NewMockProvider(nil)
	provider.InvalidSchemaCalls = 100 // 全部非法
	stage, err := NewLLMStage(LLMStageConfig{Provider: provider, ModelForTier: func(string) string { return "m" }},
		nil, llm.Pricing{}, nil)
	require.NoError(t, err)
	o = o.WithLLM(stage)

	fp.row = &rowSeq{rows: []pgx.Row{
		&row6{vals: []any{"an_x", "t1", "http://mirror.local", nil, nil, time.Now()}},
		&errRow{err: pgx.ErrNoRows},
	}}
	fp.rows = &emptyRows{}
	require.NoError(t, o.process(context.Background(), "an_x"))

	var invInserts, profileInserts, planInserts int
	for _, r := range fp.execRecords() {
		switch {
		case strings.Contains(r.sql, "INSERT INTO control.llm_invocations"):
			invInserts++
			// 状态参数（第 15 个）应为 invalid
			require.Len(t, r.args, 17)
			assert.Equal(t, llm.StatusInvalid, r.args[14], "status 应为 invalid")
		case strings.Contains(r.sql, "INSERT INTO control.site_profiles"):
			profileInserts++
		case strings.Contains(r.sql, "INSERT INTO control.crawl_plans"):
			planInserts++
		}
	}
	assert.Equal(t, 2, invInserts, "两个任务都应记 invalid 行")
	assert.Equal(t, 0, profileInserts, "invalid → 不落 site_profiles")
	assert.Equal(t, 0, planInserts, "invalid → 不落 crawl_plans")
	var ready bool
	for _, r := range fp.execRecords() {
		if strings.Contains(r.sql, "status = 'ready'") {
			ready = true
		}
	}
	assert.True(t, ready, "invalid 不阻塞 ready")
}

// ── 单元：服务端字段填充 ─────────────────────────────────────────────

func TestWithServerFields(t *testing.T) {
	row := &analysisRow{id: "an_x", tenantID: "t1", normalized: "http://mirror.local"}
	out := withServerFields(json.RawMessage(`{"scope":{}}`), row, platform.NewID("pl"))
	var v map[string]any
	require.NoError(t, json.Unmarshal(out, &v))
	assert.Equal(t, "1.0", v["plan_schema_version"])
	assert.Equal(t, "an_x", v["analysis_id"])
	assert.Equal(t, float64(1), v["version"])
	assert.Equal(t, "draft", v["status"])
	assert.Equal(t, "draft", v["source"])
	assert.Regexp(t, `^pl_[0-9A-Za-z]+$`, v["plan_id"].(string))

	// LLM 给的 plan_id 被服务端覆盖（服务端字段优先；与 crawl_plans.id 同值）
	out2 := withServerFields(json.RawMessage(`{"plan_id":"pl_given","scope":{}}`), row, "pl_server")
	assert.NotContains(t, string(out2), "pl_given")
	assert.Contains(t, string(out2), `"plan_id":"pl_server"`)
}

func TestWithAnalysisID(t *testing.T) {
	out := withAnalysisID(json.RawMessage(`{"site_type":"docs"}`), "an_x")
	var v map[string]any
	require.NoError(t, json.Unmarshal(out, &v))
	assert.Equal(t, "an_x", v["analysis_id"])
}

// plan_id 与 crawl_plans.id 同值（T-P1-20 按 plan_id 查行）。
func TestPlanInsert_IDMatchesPlanJSON(t *testing.T) {
	o, rt, fp, _ := newOrchTest(t)
	origin := "http://mirror.local"
	rt.routes[origin+"/"] = okFetch(`<html><body><a href="/docs/a">a</a></body></html>`, origin+"/", "success", 50)
	rt.routes[origin+"/robots.txt"] = okFetch("User-agent: *\n", origin+"/robots.txt", "success", 20)
	rt.routes[origin+"/docs/a"] = okFetch("<html><body>content</body></html>", origin+"/docs/a", "success", 40)
	stage, err := NewLLMStage(LLMStageConfig{Provider: llm.NewMockProvider(nil), ModelForTier: func(string) string { return "m" }},
		nil, llm.Pricing{}, nil)
	require.NoError(t, err)
	o = o.WithLLM(stage)
	fp.row = &rowSeq{rows: []pgx.Row{
		&row6{vals: []any{"an_x", "t1", "http://mirror.local", nil, nil, time.Now()}},
		&errRow{err: pgx.ErrNoRows},
	}}
	fp.rows = &emptyRows{}
	require.NoError(t, o.process(context.Background(), "an_x"))

	for _, r := range fp.execRecords() {
		if !strings.Contains(r.sql, "INSERT INTO control.crawl_plans") {
			continue
		}
		rowID := r.args[0].(string)
		planJSON := r.args[3].(json.RawMessage)
		var v map[string]any
		require.NoError(t, json.Unmarshal(planJSON, &v))
		assert.Equal(t, rowID, v["plan_id"], "crawl_plans.id 与 plan_json.plan_id 应同值")
		// 白名单 11 项（不是空数组 '[]'）
		ef, ok := r.args[4].(json.RawMessage)
		require.True(t, ok, "editable_fields 应为 json.RawMessage")
		var fields []string
		require.NoError(t, json.Unmarshal(ef, &fields))
		assert.Len(t, fields, 11, "editable_fields 应为 11 项白名单")
		assert.Contains(t, fields, "scope.include_patterns")
	}
}

func TestMarshalEditableFields(t *testing.T) {
	raw := MarshalEditableFields()
	var fields []string
	require.NoError(t, json.Unmarshal(raw, &fields))
	assert.Len(t, fields, 11, "P1 冻结白名单 11 项")
	assert.Contains(t, fields, "scope.include_patterns")
	assert.Contains(t, fields, "recrawl.enabled")
}

func TestResponseKey(t *testing.T) {
	assert.Equal(t, "llm://an_x/site_profile/1", responseKey("an_x", "site_profile", 1))
}

func TestTierForTask(t *testing.T) {
	assert.Equal(t, llm.TierStrong, tierForTask(llm.TaskSiteProfile))
	assert.Equal(t, llm.TierStrong, tierForTask(llm.TaskPlanDraft))
	assert.Equal(t, llm.TierStrong, tierForTask(llm.TaskPlanRepair))
	assert.Equal(t, llm.TierSmall, tierForTask("other"))
}

// ── 单元：数据区构造 ─────────────────────────────────────────────────

func TestBuildSiteProfileData(t *testing.T) {
	recon := &ReconOutput{
		EntryURL:       "http://mirror.local",
		HomeSignals:    HomeSignals{Framework: "docusaurus", Rendering: "ssg", RequiresJS: false},
		EstimatedPages: 2,
		Templates:      []URLTemplate{{Template: "/docs/{slug}"}},
	}
	row := &analysisRow{id: "an_x"}
	out := buildSiteProfileData(row, recon)
	assert.Contains(t, out, `"analysis_id":"an_x"`)
	assert.Contains(t, out, `"framework":"docusaurus"`)
	assert.Contains(t, out, "/docs/{slug}")
}

func TestBuildPlanDraftData(t *testing.T) {
	recon := &ReconOutput{
		EntryURL:    "http://mirror.local",
		HomeSignals: HomeSignals{Framework: "docusaurus"},
	}
	row := &analysisRow{id: "an_x", tenantID: "t1", normalized: "http://mirror.local",
		budget: &Budget{MaxRequests: 30, MaxBytes: 10 << 20, MaxLLMCostMicro: 100000, MaxLLMCalls: 10}}
	out := buildPlanDraftData(context.Background(), &fakePool{}, row, recon)
	assert.Contains(t, out, `"analysis_id":"an_x"`)
	assert.Contains(t, out, `"max_pages":30`)
}

// ── 单元：NewLLMStage / WithLLM ──────────────────────────────────────

func TestNewLLMStage_Defaults(t *testing.T) {
	stage, err := NewLLMStage(LLMStageConfig{Provider: llm.NewMockProvider(nil)}, nil, llm.Pricing{}, nil)
	require.NoError(t, err)
	assert.InDelta(t, 0.1, stage.cfg.Temperature, 1e-9, "Temperature 缺省 0.1")
	_, ok := stage.Prompts().GetLatest(llm.TaskSiteProfile)
	assert.True(t, ok, "prompts 应自动加载 embed 注册表")

	_, err = NewLLMStage(LLMStageConfig{}, nil, llm.Pricing{}, nil)
	require.Error(t, err, "provider nil 应报错")
}

func TestWithLLM(t *testing.T) {
	o, _, _, _ := newOrchTest(t)
	assert.Nil(t, o.llm)
	o2 := o.WithLLM(nil)
	assert.Nil(t, o2.llm, "nil stage 不注入")
	stage, err := NewLLMStage(LLMStageConfig{Provider: llm.NewMockProvider(nil)}, nil, llm.Pricing{}, nil)
	require.NoError(t, err)
	o3 := o.WithLLM(stage)
	assert.NotNil(t, o3.llm)
	assert.Equal(t, llm.Pricing{}, o3.prices)
}

// ── 单元：platform.Env LLMModelForTier 接线 ──────────────────────────

func TestEnvModelForTier_Wired(t *testing.T) {
	env := &platform.Env{LLMModelStrong: "strong-m", LLMModelSmall: "small-m"}
	assert.Equal(t, "strong-m", env.LLMModelForTier(llm.TierStrong))
}

// ── T-P1-19：证据引用校验 + 无证据项兜底 ─────────────────────────────

func TestValidateProfileRefs(t *testing.T) {
	// 命中
	v := map[string]any{
		"evidence": []any{map[string]any{"id": "ev_1"}},
		"sections": []any{map[string]any{"evidence_ids": []any{"ev_1"}}},
	}
	assert.NoError(t, validateProfileRefs(v))

	// 未命中
	v2 := map[string]any{
		"evidence": []any{map[string]any{"id": "ev_1"}},
		"sections": []any{map[string]any{"evidence_ids": []any{"ev_missing"}}},
	}
	err := validateProfileRefs(v2)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ev_missing")

	// 空引用
	v3 := map[string]any{
		"evidence": []any{map[string]any{"id": "ev_1"}},
		"sections": []any{map[string]any{"evidence_ids": []any{}}},
	}
	err = validateProfileRefs(v3)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "为空")

	// 非对象 → 放行（Schema 拦）
	assert.NoError(t, validateProfileRefs([]any{1, 2}))
}

// 集成：site_profile 修复重试通道（ValidateExtra 失败 → invalid）。
func TestLLMStage_ProfileRefsInvalid(t *testing.T) {
	provider := llm.NewMockProvider(map[string]string{
		llm.TaskSiteProfile: `{"analysis_id":"an_x","site_type":"docs","languages":["en"],` +
			`"signals":{"robots_present":true,"sitemap_urls_count":0,"llms_txt_present":false,"framework":"docusaurus","rendering":"ssg","requires_js":false},` +
			`"sections":[{"name":"docs","url_patterns":["/docs/"],"value":"high","evidence_ids":["ev_missing"]}],` +
			`"evidence":[{"id":"ev_1","claim":"c","observed":"o","method":"html"}],` +
			`"risks":[],"unknowns":[],"hypothesis_only":true}`,
		llm.TaskPlanDraft: defaultPlanFixture(),
	})
	o, rt, fp, _ := newOrchTest(t)
	origin := "http://mirror.local"
	rt.routes[origin+"/"] = okFetch(`<html><body><a href="/docs/a">a</a></body></html>`, origin+"/", "success", 50)
	rt.routes[origin+"/robots.txt"] = okFetch("User-agent: *\n", origin+"/robots.txt", "success", 20)
	rt.routes[origin+"/docs/a"] = okFetch("<html><body>content</body></html>", origin+"/docs/a", "success", 40)
	stage, err := NewLLMStage(LLMStageConfig{Provider: provider, ModelForTier: func(string) string { return "m" }},
		nil, llm.Pricing{}, nil)
	require.NoError(t, err)
	o = o.WithLLM(stage)
	fp.row = &rowSeq{rows: []pgx.Row{
		&row6{vals: []any{"an_x", "t1", "http://mirror.local", nil, nil, time.Now()}},
		&errRow{err: pgx.ErrNoRows},
	}}
	fp.rows = &emptyRows{}
	require.NoError(t, o.process(context.Background(), "an_x"))

	var invalidCount, profileInserts int
	for _, r := range fp.execRecords() {
		if strings.Contains(r.sql, "INSERT INTO control.llm_invocations") {
			require.Len(t, r.args, 17)
			if r.args[14] == llm.StatusInvalid {
				invalidCount++
			}
		}
		if strings.Contains(r.sql, "INSERT INTO control.site_profiles") {
			profileInserts++
		}
	}
	assert.Equal(t, 1, invalidCount, "引用校验失败耗尽应记 invalid")
	assert.Equal(t, 0, profileInserts, "invalid → 不落 site_profiles")
}

func TestWithUnknownsFallback(t *testing.T) {
	raw := json.RawMessage(`{"evidence":[{"claim":"c","observed":"o","method":"html"}],"risks":[],"unknowns":[]}`)
	out := withUnknownsFallback(raw)
	var v map[string]any
	require.NoError(t, json.Unmarshal(out, &v))

	// evidence 无 id → 回填确定性 id
	evs := v["evidence"].([]any)
	ev0 := evs[0].(map[string]any)
	id, ok := ev0["id"].(string)
	require.True(t, ok, "evidence 应回填 id")
	assert.Regexp(t, `^ev_[0-9a-f]{8}$`, id)

	// 空 risks → risks 兜底一条（code=other/severity=low 合法枚举）+ unknowns 兜底
	risks := v["risks"].([]any)
	assert.Len(t, risks, 1, "空 risks → risks 兜底一条")
	r0 := risks[0].(map[string]any)
	assert.Equal(t, "other", r0["code"])
	assert.Equal(t, "low", r0["severity"])
	unk := v["unknowns"].([]any)
	assert.Len(t, unk, 1, "空 risks → unknowns 兜底一条")
	q := unk[0].(map[string]any)["question"].(string)
	assert.Contains(t, q, "兜底")

	// 确定性：同输入同输出
	out2 := withUnknownsFallback(raw)
	assert.Equal(t, string(out), string(out2), "兜底 id 确定性（sha256 前缀）")

	// 已有 risks → 不兜底
	raw2 := json.RawMessage(`{"evidence":[{"id":"ev_1","claim":"c","observed":"o","method":"html"}],"risks":[{"code":"other","severity":"low","description":"d"}],"unknowns":[]}`)
	out2v := withUnknownsFallback(raw2)
	var v2 map[string]any
	require.NoError(t, json.Unmarshal(out2v, &v2))
	assert.Len(t, v2["unknowns"], 0)
}

func TestSha256Short(t *testing.T) {
	a := sha256Short("abc")
	b := sha256Short("abc")
	assert.Equal(t, a, b)
	assert.Len(t, a, 8)
	assert.NotEqual(t, a, sha256Short("abd"))
}

// defaultPlanFixture 是合法 plan_draft 输出（含 evidence/risks/unknowns 全空数组）。
func defaultPlanFixture() string {
	return `{
  "plan_schema_version": "1.0",
  "scope": {"seeds":["http://m/"],"allowed_hosts":["m"],"include_patterns":[{"pattern":"/d/","reason":"r"}],"exclude_patterns":[],"url_templates":[],"max_depth":2,"max_pages":10,"max_bytes":1048576,"content_types":["text/html"],"languages":["en"],"respect_robots":true,"include_attachments":false},
  "strategy": {"default_fetch":{"mode":"http","browser_fallback":false},"per_host":{"concurrency":1,"delay_ms":100,"max_rps":1},"timeouts":{"connect_ms":1000,"read_ms":1000,"total_ms":1000},"retries":{"max_attempts":1,"backoff_base_ms":100,"max_backoff_ms":100,"retry_statuses":[429],"respect_retry_after":true},"pagination":{"enabled":false,"patterns":[]},"extraction":{"default_engine":"trafilatura","llm_fallback":{"enabled":false,"max_page_ratio":0.1,"max_cost_ratio":0.1}},"dedup":{"near_dup_threshold":0.8,"simhash_bits":64},"change_detection":{"etag":true,"last_modified":true,"content_hash":true,"sitemap_lastmod":true}},
  "page_archetypes": [{"id":"doc_page","name":"文档页","match":{"url_patterns":["/d/"]},"sample_urls":["http://m/d/a"],"fetch":{"mode":"http","browser_fallback":false},"extract":{"engine":"trafilatura","selectors":{"content":null,"title":null,"breadcrumbs":null,"date":null,"author":null},"remove_selectors":[]},"expected_yield":{"min_chars":200,"quality_floor":0.6},"priority_weight":1,"confidence":0.9}],
  "knowledge": {"document_grouping":"page","chunking":{"strategy":"structure","max_tokens":500,"overlap_tokens":50,"parent_child":false,"keep_tables_whole":true,"keep_code_whole":true},"contextualization":{"enabled":false,"mode":"template","max_prefix_tokens":100},"enrichment":{"summary":false,"keywords":false,"qa":false,"entities":false}},
  "budget": {"max_pages":10,"max_bytes":1048576,"max_duration_sec":60,"max_llm_cost_micros":100000,"max_llm_calls":5},
  "stopping": {"rules":[],"saturation":{"metric":"novelty","window_pages":10,"threshold":0.05,"min_pages":5}},
  "recrawl": {"enabled":false,"default_interval_hours":168,"min_interval_hours":24,"max_interval_hours":720,"change_signals":["etag"],"max_pages_per_round_ratio":0.2},
  "rationale": "r",
  "confidence": 0.9,
  "evidence": [],
  "risks": [],
  "unknowns": []
}`
}
