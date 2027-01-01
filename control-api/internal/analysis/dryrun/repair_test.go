package dryrun

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/elianshi/CrawlerService/control-api/internal/llm"
)

// ── 修订测试（T-P1-24）────────────────────────────────────────────────

// repairFixtures 构造 mock 夹具：plan_repair 返回指定计划 JSON。
func repairFixtures(repaired string) map[string]string {
	return map[string]string{
		llm.TaskPlanRepair:  repaired,
		llm.TaskPlanDraft:   repaired,
		llm.TaskSiteProfile: `{"analysis_id":"an_x","site_type":"docs","languages":[],"signals":{},"sections":[],"evidence":[],"risks":[],"unknowns":[]}`,
	}
}

// repairService 组装带修订依赖的测试服务。
func repairService(fp *fakePool, events *recordingEvents, provider *llm.MockProvider) *Service {
	svc := NewService(fp, nil, events, nil, nil, nil).
		WithRepair(provider, nil, false, 0.1, 0, nil)
	return svc
}

// runAndWait 受理并等全链完成（最终事件出现 = 全部落库；修订链路事件
// plan_repaired → dry_run_completed 顺序，最后一个事件到达即结束）。
func runAndWait(t *testing.T, svc *Service, fp *fakePool, ev *recordingEvents, minEvents int) {
	t.Helper()
	_, apiErr := svc.Accept(context.Background(), "t1", "pl_x", nil)
	require.Nil(t, apiErr)
	require.Eventually(t, func() bool {
		return len(ev.recorded()) >= minEvents
	}, 3*time.Second, 10*time.Millisecond)
}

// lastCompleted 返回最后一个 plan.dry_run_completed 事件。
func lastCompleted(t *testing.T, ev *recordingEvents) *recordedEvent {
	t.Helper()
	var found *recordedEvent
	for i, e := range ev.recorded() {
		if e.eventType == EventPlanDryRunCompleted {
			found = &ev.recorded()[i]
		}
	}
	return found
}

// ── failed → 修订 1 轮 → passed ───────────────────────────────────────

// TestRepair_OneRoundPassed 坏计划（budget 超限 → budget_consistency failed）
// → mock plan_repair 返回修复版（budget.max_pages 回到 500）→ 重跑 passed：
// 新版本 crawl_plans（version=2, source=dry_run_fix, supersedes=1,
// status=validated）+ 旧版本 superseded + plan_revisions 行（changes
// 含 /budget/max_pages + llm_invocation_id）+ llm_invocations + 事件
// analysis.plan_repaired（round=1）+ 最终 plan.dry_run_completed
// （repair_round=1, dry_run_status=passed）。
func TestRepair_OneRoundPassed(t *testing.T) {
	// 坏计划：budget.max_pages=99999 > options.max_pages=1000
	badJSON := strings.Replace(planJSON, `"budget": {"max_pages": 500`, `"budget": {"max_pages": 99999`, 1)
	row := &planRow{analysisID: "an_x", version: 1, status: "draft",
		planJSON: []byte(badJSON), entryURL: "https://docs.example.com/",
		options: []byte(`{"max_pages": 1000}`)}
	// 修复版：budget.max_pages 回到 500（其余字段同原计划——重跑 passed）
	fixed := strings.Replace(planJSON, `"budget": {"max_pages": 500`, `"budget": {"max_pages": 500`, 1)
	provider := llm.NewMockProvider(repairFixtures(fixed))

	fp := newPool(row, profileSignals, &emptyRows{})
	events := &recordingEvents{}
	svc := repairService(fp, events, provider)
	runAndWait(t, svc, fp, events, 2) // plan_repaired + dry_run_completed

	// LLM 恰好调用 1 次（修复重试 0 次）
	assert.Equal(t, 1, provider.Calls())

	// 事件顺序：plan_repaired（round=1）→ plan.dry_run_completed（repair_round=1）
	evs := events.recorded()
	require.NotEmpty(t, evs)
	var repaired *recordedEvent
	for i, e := range evs {
		if e.eventType == EventPlanRepaired {
			repaired = &evs[i]
		}
	}
	require.NotNil(t, repaired)
	var rd map[string]any
	require.NoError(t, json.Unmarshal(repaired.data, &rd))
	assert.Equal(t, float64(1), rd["round"])
	assert.Equal(t, "an_x", repaired.subjectID)
	trig, _ := rd["trigger_checks"].([]any)
	assert.Contains(t, trig, "budget_consistency")

	done := lastCompleted(t, events)
	require.NotNil(t, done)
	var dd map[string]any
	require.NoError(t, json.Unmarshal(done.data, &dd))
	assert.Equal(t, "passed", dd["dry_run_status"])
	assert.Equal(t, float64(1), dd["repair_round"])

	// INSERT crawl_plans：新行 id=新 plan_id、version=2、supersedes=1
	//（INSERT 参数序：id, analysis_id, tenant_id, version, supersedes,
	// plan_json, editable_fields；status/source 为 SQL 字面量）
	planInserts := fp.execsContaining("INSERT INTO control.crawl_plans")
	require.Len(t, planInserts, 1)
	args := planInserts[0].args
	newPlanID, _ := args[0].(string)
	assert.NotEmpty(t, newPlanID)
	assert.NotEqual(t, "pl_x", newPlanID) // 新版本新 id
	assert.Equal(t, 2, args[3])           // version
	assert.Equal(t, 1, args[4])           // supersedes
	newPlanJSON, _ := args[5].([]byte)
	var serverFields struct {
		Version    int    `json:"version"`
		Status     string `json:"status"`
		Source     string `json:"source"`
		Supersedes int    `json:"supersedes"`
	}
	require.NoError(t, json.Unmarshal(newPlanJSON, &serverFields))
	assert.Equal(t, 2, serverFields.Version)
	assert.Equal(t, "draft", serverFields.Status)
	assert.Equal(t, "dry_run_fix", serverFields.Source)
	assert.Equal(t, 1, serverFields.Supersedes)

	// UPDATE 旧版本 superseded（按旧 plan_id + 旧版本定位）
	sup := fp.execsContaining("SET status = 'superseded'")
	require.Len(t, sup, 1)
	assert.Equal(t, "pl_x", sup[0].args[0]) // 旧 plan_id
	assert.Equal(t, 1, sup[0].args[1])      // version

	// plan_revisions 行：新版本新 plan_id、round=1、changes 含
	// /budget/max_pages、llm_invocation_id
	//（INSERT 参数序：id, plan_id, tenant_id, version, source 字面量,
	// note, round, changes, llm_invocation_id）
	revs := fp.execsContaining("INSERT INTO control.plan_revisions")
	require.Len(t, revs, 1)
	assert.Equal(t, newPlanID, revs[0].args[1]) // plan_id = 新版本 id
	assert.Equal(t, 2, revs[0].args[3])         // version
	assert.Equal(t, 1, revs[0].args[5])         // round
	var changes []DiffChange
	require.NoError(t, json.Unmarshal(revs[0].args[6].([]byte), &changes))
	assert.NotEmpty(t, revs[0].args[7]) // llm_invocation_id
	var foundBudget bool
	for _, c := range changes {
		if c.Path == "/budget/max_pages" {
			foundBudget = true
			assert.Equal(t, float64(99999), c.OldValue)
			assert.Equal(t, float64(500), c.NewValue)
			assert.NotEmpty(t, c.Reason)
		}
	}
	assert.True(t, foundBudget, "changes 应含 /budget/max_pages")

	// dry_runs 新行（新版本 plan_id、version=2；参数序 id, plan_id,
	// tenant_id, plan_version, status 字面量）
	dryInserts := fp.execsContaining("INSERT INTO control.dry_runs")
	require.Len(t, dryInserts, 2) // 受理 1 + 修订 1
	assert.Equal(t, newPlanID, dryInserts[1].args[1])
	assert.Equal(t, 2, dryInserts[1].args[3])

	// llm_invocations 计量行
	invs := fp.execsContaining("INSERT INTO control.llm_invocations")
	require.Len(t, invs, 1)
	assert.Equal(t, llm.TaskPlanRepair, invs[0].args[3])
	assert.Equal(t, llm.StatusOK, invs[0].args[14])

	// passed → 新版本 crawl_plans validated（按新 plan_id + version 定位）
	validated := fp.execsContaining("UPDATE control.crawl_plans SET status = 'validated'")
	require.Len(t, validated, 1)
	assert.Equal(t, newPlanID, validated[0].args[0])
	assert.Equal(t, 2, validated[0].args[1])
}

// ── 2 轮仍 failed → requires_human + repair_round=2 ───────────────────

// TestRepair_TwoRoundsStillFailed 每轮修订产物仍 failed（budget 超限不变）：
// 2 轮后 dry_runs failed + checks requires_human 标记 + 最终事件
// repair_round=2。
func TestRepair_TwoRoundsStillFailed(t *testing.T) {
	badJSON := strings.Replace(planJSON, `"budget": {"max_pages": 500`, `"budget": {"max_pages": 99999`, 1)
	row := &planRow{analysisID: "an_x", version: 1, status: "draft",
		planJSON: []byte(badJSON), entryURL: "https://docs.example.com/",
		options: []byte(`{"max_pages": 1000}`)}
	// 修复版仍超 options（99999）→ 两轮都 failed
	fixed := strings.Replace(badJSON, `"rationale": "test rationale"`, `"rationale": "修复版"`, 1)
	provider := llm.NewMockProvider(repairFixtures(fixed))

	fp := newPool(row, profileSignals, &emptyRows{})
	events := &recordingEvents{}
	svc := repairService(fp, events, provider)
	runAndWait(t, svc, fp, events, 3) // plan_repaired ×2 + dry_run_completed

	// LLM 恰好调用 2 次（2 轮，第 3 次不发）
	assert.Equal(t, 2, provider.Calls())

	// 事件：2 个 plan_repaired（round 1、2）
	var rounds []float64
	for _, e := range events.recorded() {
		if e.eventType == EventPlanRepaired {
			var d map[string]any
			require.NoError(t, json.Unmarshal(e.data, &d))
			rounds = append(rounds, d["round"].(float64))
		}
	}
	assert.Equal(t, []float64{1, 2}, rounds)

	// 最终 dry_run_completed：failed + repair_round=2
	done := lastCompleted(t, events)
	require.NotNil(t, done)
	var dd map[string]any
	require.NoError(t, json.Unmarshal(done.data, &dd))
	assert.Equal(t, "failed", dd["dry_run_status"])
	assert.Equal(t, float64(2), dd["repair_round"])

	// crawl_plans 两个新版本行（version 2、3）+ 各 1 次 superseded
	planInserts := fp.execsContaining("INSERT INTO control.crawl_plans")
	require.Len(t, planInserts, 2)
	assert.Equal(t, 2, planInserts[0].args[3]) // version
	assert.Equal(t, 3, planInserts[1].args[3])
	sup := fp.execsContaining("SET status = 'superseded'")
	require.Len(t, sup, 2)

	// plan_revisions 两行（round 1、2）
	revs := fp.execsContaining("INSERT INTO control.plan_revisions")
	require.Len(t, revs, 2)
	assert.Equal(t, 1, revs[0].args[5]) // round
	assert.Equal(t, 2, revs[1].args[5])

	// 最终 failed 行 checks 带 requires_human（dry_runs UPDATE 参数）
	var marked bool
	for _, rec := range fp.execsContaining("UPDATE control.dry_runs") {
		if b, ok := rec.args[2].([]byte); ok && len(b) > 0 {
			var checks []map[string]any
			if err := json.Unmarshal(b, &checks); err == nil {
				for _, c := range checks {
					if rh, _ := c["requires_human"].(bool); rh {
						marked = true
					}
				}
			}
		}
	}
	assert.True(t, marked, "轮数耗尽 failed checks 应带 requires_human 标记")

	// requires_human 不触发修订：LLM 恰 2 次调用（无第 3 次）
	assert.Equal(t, 2, provider.Calls())
}

// ── 轮数上限：第 3 次 LLM 调用永不发生 ────────────────────────────────

// TestRepair_RoundCap 2 轮耗尽即停（provider 只被调用 2 次）；事件
// plan_repaired 恰 2 个。
func TestRepair_RoundCap(t *testing.T) {
	badJSON := strings.Replace(planJSON, `"budget": {"max_pages": 500`, `"budget": {"max_pages": 99999`, 1)
	row := &planRow{analysisID: "an_x", version: 1, status: "draft",
		planJSON: []byte(badJSON), entryURL: "https://docs.example.com/",
		options: []byte(`{"max_pages": 1000}`)}
	fixed := strings.Replace(badJSON, `"rationale": "test rationale"`, `"rationale": "修复版"`, 1)
	provider := llm.NewMockProvider(repairFixtures(fixed))

	fp := newPool(row, profileSignals, &emptyRows{})
	events := &recordingEvents{}
	svc := repairService(fp, events, provider)
	runAndWait(t, svc, fp, events, 3)

	assert.LessOrEqual(t, provider.Calls(), 2) // 严格 ≤2 轮

	var repairedCount int
	for _, e := range events.recorded() {
		if e.eventType == EventPlanRepaired {
			repairedCount++
		}
	}
	assert.Equal(t, 2, repairedCount)
}

// ── requires_human 不触发修订 ─────────────────────────────────────────

// TestRepair_RequiresHumanNoTrigger 仅 requires_human（无 failed）→ 不修订：
// LLM 0 次调用、无 plan_repaired 事件、repair_round=nil。
func TestRepair_RequiresHumanNoTrigger(t *testing.T) {
	// scope_sanity requires_human：allowed_hosts 与入口域不可证（host 不匹配）
	row := &planRow{analysisID: "an_x", version: 1, status: "draft",
		planJSON: []byte(planJSON), entryURL: "https://other.example.com/",
		options: []byte(`{"max_pages": 1000}`)}
	provider := llm.NewMockProvider(repairFixtures(planJSON))

	fp := newPool(row, profileSignals, &emptyRows{})
	events := &recordingEvents{}
	svc := repairService(fp, events, provider)
	runOnce(t, svc, fp)

	assert.Equal(t, 0, provider.Calls())
	for _, e := range events.recorded() {
		assert.NotEqual(t, EventPlanRepaired, e.eventType)
	}
	done := lastCompleted(t, events)
	require.NotNil(t, done)
	var dd map[string]any
	require.NoError(t, json.Unmarshal(done.data, &dd))
	assert.Nil(t, dd["repair_round"])
}

// ── LLM 端点错误 → 中断（无新版本，按原 failed 收尾）──────────────────

// TestRepair_EndpointErrorStops provider 错误 → runRepair 中断 → 按原
// failed 收尾（repair_round=nil；无 plan_repaired 事件）。
func TestRepair_EndpointErrorStops(t *testing.T) {
	badJSON := strings.Replace(planJSON, `"budget": {"max_pages": 500`, `"budget": {"max_pages": 99999`, 1)
	row := &planRow{analysisID: "an_x", version: 1, status: "draft",
		planJSON: []byte(badJSON), entryURL: "https://docs.example.com/",
		options: []byte(`{"max_pages": 1000}`)}
	provider := llm.NewMockProvider(repairFixtures(planJSON))
	provider.EndpointErr = map[string]error{
		llm.TaskPlanRepair: errors.New("endpoint down"),
	}

	fp := newPool(row, profileSignals, &emptyRows{})
	events := &recordingEvents{}
	svc := repairService(fp, events, provider)
	runOnce(t, svc, fp)

	for _, e := range events.recorded() {
		assert.NotEqual(t, EventPlanRepaired, e.eventType)
	}
	done := lastCompleted(t, events)
	require.NotNil(t, done)
	var dd map[string]any
	require.NoError(t, json.Unmarshal(done.data, &dd))
	assert.Equal(t, "failed", dd["dry_run_status"])
	assert.Nil(t, dd["repair_round"])
	// llm_invocations 有 error 计量行
	invs := fp.execsContaining("INSERT INTO control.llm_invocations")
	require.Len(t, invs, 1)
	assert.Equal(t, llm.StatusError, invs[0].args[14])
}

// ── superseded 转换 ───────────────────────────────────────────────────

// TestRepair_SupersedesTransition 修订新版本 → 旧版本 status=superseded
// （UPDATE crawl_plans WHERE id=原行 AND version=旧版本）。
func TestRepair_SupersedesTransition(t *testing.T) {
	badJSON := strings.Replace(planJSON, `"budget": {"max_pages": 500`, `"budget": {"max_pages": 99999`, 1)
	row := &planRow{analysisID: "an_x", version: 1, status: "draft",
		planJSON: []byte(badJSON), entryURL: "https://docs.example.com/",
		options: []byte(`{"max_pages": 1000}`)}
	fixed := strings.Replace(planJSON, `"budget": {"max_pages": 500`, `"budget": {"max_pages": 500`, 1)
	provider := llm.NewMockProvider(repairFixtures(fixed))

	fp := newPool(row, profileSignals, &emptyRows{})
	events := &recordingEvents{}
	svc := repairService(fp, events, provider)
	runAndWait(t, svc, fp, events, 2)

	sup := fp.execsContaining("SET status = 'superseded'")
	require.Len(t, sup, 1)
	assert.Contains(t, sup[0].sql, "UPDATE control.crawl_plans")
}

// ── diff 单测 ─────────────────────────────────────────────────────────

func TestDeepDiff_BudgetMaxPages(t *testing.T) {
	oldJSON := `{"budget": {"max_pages": 500, "max_bytes": 10}, "rationale": "x"}`
	newJSON := `{"budget": {"max_pages": 999, "max_bytes": 10}, "rationale": "x"}`
	changes := deepDiff([]byte(oldJSON), []byte(newJSON), "reason")
	require.Len(t, changes, 1)
	assert.Equal(t, "/budget/max_pages", changes[0].Path)
	assert.Equal(t, float64(500), changes[0].OldValue)
	assert.Equal(t, float64(999), changes[0].NewValue)
	assert.Equal(t, "reason", changes[0].Reason)
}

func TestDeepDiff_IncludePatternsWholeReplace(t *testing.T) {
	// 数组整体替换（P1 无元素对齐）：old_value=旧数组、new_value=新数组
	oldJSON := `{"scope": {"include_patterns": [{"pattern": "/a/"}]}}`
	newJSON := `{"scope": {"include_patterns": [{"pattern": "/b/"}]}}`
	changes := deepDiff([]byte(oldJSON), []byte(newJSON), "r")
	require.Len(t, changes, 1)
	assert.Equal(t, "/scope/include_patterns", changes[0].Path)
	oldArr, ok := changes[0].OldValue.([]any)
	require.True(t, ok)
	assert.Len(t, oldArr, 1)
	newArr, ok := changes[0].NewValue.([]any)
	require.True(t, ok)
	assert.Len(t, newArr, 1)
}

func TestDeepDiff_AddDeleteKeys(t *testing.T) {
	oldJSON := `{"a": 1, "b": 2}`
	newJSON := `{"a": 1, "c": 3}`
	changes := deepDiff([]byte(oldJSON), []byte(newJSON), "r")
	paths := map[string]bool{}
	for _, c := range changes {
		paths[c.Path] = true
	}
	assert.True(t, paths["/b"], "删除键应记 path /b")
	assert.True(t, paths["/c"], "新增键应记 path /c")
}

func TestDeepDiff_NoChanges(t *testing.T) {
	j := `{"a": {"b": 1}, "c": [1, 2]}`
	changes := deepDiff([]byte(j), []byte(j), "r")
	assert.Empty(t, changes)
}

func TestDeepDiff_InvalidJSON(t *testing.T) {
	changes := deepDiff([]byte(`{`), []byte(`{"a":1}`), "r")
	assert.Empty(t, changes) // best-effort：解析失败空列表
}
