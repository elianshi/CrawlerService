package analysis

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ── T-P1-27 批准/拒绝 单测 ────────────────────────────────────────────
//
// 夹具复用 planedit_test.go：editRow（6 列 plan 行）、oneColRow、
// recEvents、editPlanFixture、editPool（但批准查询序列不同：
// 1. plan 行 → editRow；2. dry_runs 行 → dryRow；3. 事件 seq → oneColRow）。
//
// dryRow 是 queryPlanDryRunChecks 的 2 列行（status, checks）。

// dryRow 2 列干跑行（status, checks jsonb）。
type dryRow struct {
	status string
	checks []byte
}

func (r *dryRow) Scan(dest ...any) error {
	*dest[0].(*string) = r.status
	if r.checks != nil {
		*dest[1].(*[]byte) = r.checks
	}
	return nil
}

// approvePool 组装批准流程 fakePool：QueryRow = rowSeq[plan 行, 干跑行, seq 行]。
func approvePool(plan pgx.Row, dry pgx.Row, seqRow pgx.Row) *fakePool {
	pool := &fakePool{}
	pool.row = &rowSeq{rows: []pgx.Row{plan, dry, seqRow}}
	return pool
}

// approvedChecks 通过检查 jsonb（queryPlanDryRunChecks 解析）。
var passedChecks = json.RawMessage(`[
  {"check_id":"schema","status":"passed","detail":null},
  {"check_id":"scope_sanity","status":"passed","detail":"ok"},
  {"check_id":"regex_safety","status":"passed","detail":null},
  {"check_id":"fetch_mode","status":"passed","detail":null},
  {"check_id":"yield_threshold","status":"passed","detail":null},
  {"check_id":"budget_consistency","status":"passed","detail":null},
  {"check_id":"compliance","status":"passed","detail":null}
]`)

// failedChecks 失败+待人工检查 jsonb。
var failedChecks = json.RawMessage(`[
  {"check_id":"schema","status":"passed","detail":null},
  {"check_id":"scope_sanity","status":"failed","detail":"include_patterns 不匹配任何样本 URL"},
  {"check_id":"yield_threshold","status":"requires_human","detail":"样本 <4"}
]`)

// ── ApprovePlan ───────────────────────────────────────────────────────

func TestApprovePlan_ValidatedPassedOk(t *testing.T) {
	pool := approvePool(
		&editRow{analysisID: "an_x", version: 2, status: "validated",
			planJSON: []byte(editPlanFixture), entryURL: "https://docs.example.com/"},
		&dryRow{status: "passed", checks: passedChecks},
		&oneColRow{v: int64(0)})
	events := &recEvents{}
	svc := NewService(pool, nil).WithEvents(events)
	note := "冒烟批准"
	out, apiErr := svc.ApprovePlan(WithScopeOK(WithEditActor(WithRequestID(context.Background(), "req_1"), "key_1"), true), "t1", "pl_x", ApprovePlanRequest{
		BaseVersion: 2, Note: &note,
	})
	require.Nil(t, apiErr)
	require.NotNil(t, out)
	assert.Equal(t, "pl_x", out.PlanID)
	assert.Equal(t, 2, out.Version)
	assert.Equal(t, "approved", out.Status)

	execs := pool.execRecords()
	// UPDATE crawl_plans + audit_log（事件走 recEvents 注入，不落 execs）
	require.Len(t, execs, 2)
	_ = events
	require.Contains(t, execs[0].sql, "UPDATE control.crawl_plans")
	// args: plan_id, actor, plan_json, version
	a := execs[0].args
	assert.Equal(t, "pl_x", a[0])
	assert.Equal(t, "key_1", a[1])
	var synced map[string]any
	require.NoError(t, json.Unmarshal(a[2].([]byte), &synced))
	assert.Equal(t, "approved", synced["status"]) // plan_json.status 同步
	assert.EqualValues(t, 2, a[3])                // version（参数序号 $4）
	assert.Contains(t, execs[0].sql, "approved_by")
	assert.Contains(t, execs[0].sql, "approved_at")
	// audit_log：action=plan.approved（SQL 字面量）、subject_id=pl_x、details 含 version/note
	require.Contains(t, execs[1].sql, "INSERT INTO control.audit_log")
	assert.Contains(t, execs[1].sql, "'plan.approved'")
	assert.Contains(t, execs[1].sql, "'crawl_plan'")
	assert.Equal(t, "key_1", execs[1].args[2])
	assert.Equal(t, "pl_x", execs[1].args[3])
	var det map[string]any
	require.NoError(t, json.Unmarshal(execs[1].args[4].([]byte), &det))
	assert.EqualValues(t, 2, det["version"])
	assert.Equal(t, "冒烟批准", det["note"])
	assert.Equal(t, "req_1", det["request_id"])
	assert.Equal(t, "req_1", execs[1].args[5])
	// 事件 plan.approved 契约键集
	require.Len(t, events.items, 1)
	assert.Equal(t, EventPlanApproved, events.items[0].eventType)
	assert.Equal(t, "an_x", events.items[0].subjectID)
	var ev map[string]any
	require.NoError(t, json.Unmarshal(events.items[0].data, &ev))
	assert.Equal(t, "pl_x", ev["plan_id"])
	assert.EqualValues(t, 2, ev["version"])
	assert.Equal(t, "key_1", ev["approved_by"])
	assert.Equal(t, "rest", ev["channel"])
}

func TestApprovePlan_IdempotentAlreadyApproved(t *testing.T) {
	pool := approvePool(
		&editRow{analysisID: "an_x", version: 2, status: "approved",
			planJSON: []byte(editPlanFixture), entryURL: "https://docs.example.com/"},
		&dryRow{status: "passed", checks: passedChecks},
		&oneColRow{v: int64(0)})
	events := &recEvents{}
	svc := NewService(pool, nil).WithEvents(events)
	out, apiErr := svc.ApprovePlan(WithScopeOK(context.Background(), true), "t1", "pl_x", ApprovePlanRequest{BaseVersion: 2})
	require.Nil(t, apiErr)
	require.NotNil(t, out)
	assert.Equal(t, "approved", out.Status)
	assert.Equal(t, 2, out.Version)
	// 幂等：无 UPDATE/audit/事件（审计与事件只在首次迁移写）
	assert.Empty(t, pool.execRecords())
	assert.Empty(t, events.items)
}

func TestApprovePlan_NotValidated409(t *testing.T) {
	pool := approvePool(
		&editRow{analysisID: "an_x", version: 2, status: "draft",
			planJSON: []byte(editPlanFixture), entryURL: "https://docs.example.com/"},
		&dryRow{status: "passed", checks: passedChecks},
		&oneColRow{v: int64(0)})
	svc := NewService(pool, nil)
	out, apiErr := svc.ApprovePlan(WithScopeOK(context.Background(), true), "t1", "pl_x", ApprovePlanRequest{BaseVersion: 2})
	require.NotNil(t, apiErr)
	assert.Equal(t, 409, apiErr.Status)
	assert.Equal(t, "plan_not_validated", apiErr.Code)
	assert.Nil(t, out)
	assert.Empty(t, pool.execRecords())
}

func TestApprovePlan_DryRunFailed409(t *testing.T) {
	pool := approvePool(
		&editRow{analysisID: "an_x", version: 2, status: "validated",
			planJSON: []byte(editPlanFixture), entryURL: "https://docs.example.com/"},
		&dryRow{status: "failed", checks: failedChecks},
		&oneColRow{v: int64(0)})
	svc := NewService(pool, nil)
	out, apiErr := svc.ApprovePlan(WithScopeOK(context.Background(), true), "t1", "pl_x", ApprovePlanRequest{BaseVersion: 2})
	require.NotNil(t, apiErr)
	assert.Equal(t, 409, apiErr.Status)
	assert.Equal(t, "plan_validation_failed", apiErr.Code)
	assert.Nil(t, out)
	require.Len(t, apiErr.Details, 1)
	checks, ok := apiErr.Details[0]["checks"].([]EditCheck)
	require.True(t, ok, "details.checks 应为 []EditCheck")
	// failed/requires_human 项（passed 项不列）
	require.Len(t, checks, 2)
	assert.Equal(t, "scope_sanity", checks[0].CheckID)
	assert.Equal(t, "failed", checks[0].Status)
	assert.Equal(t, "yield_threshold", checks[1].CheckID)
	assert.Equal(t, "requires_human", checks[1].Status)
	// 未落库
	assert.Empty(t, pool.execRecords())
}

func TestApprovePlan_NoDryRunRow409(t *testing.T) {
	// 无干跑行 → plan_validation_failed（checks 空）
	pool := approvePool(
		&editRow{analysisID: "an_x", version: 2, status: "validated",
			planJSON: []byte(editPlanFixture), entryURL: "https://docs.example.com/"},
		&errRow{err: pgx.ErrNoRows},
		&oneColRow{v: int64(0)})
	svc := NewService(pool, nil)
	out, apiErr := svc.ApprovePlan(WithScopeOK(context.Background(), true), "t1", "pl_x", ApprovePlanRequest{BaseVersion: 2})
	require.NotNil(t, apiErr)
	assert.Equal(t, 409, apiErr.Status)
	assert.Equal(t, "plan_validation_failed", apiErr.Code)
	assert.Nil(t, out)
}

func TestApprovePlan_VersionConflict409(t *testing.T) {
	pool := approvePool(
		&editRow{analysisID: "an_x", version: 3, status: "validated",
			planJSON: []byte(editPlanFixture), entryURL: "https://docs.example.com/"},
		&dryRow{status: "passed", checks: passedChecks},
		&oneColRow{v: int64(0)})
	svc := NewService(pool, nil)
	out, apiErr := svc.ApprovePlan(WithScopeOK(context.Background(), true), "t1", "pl_x", ApprovePlanRequest{BaseVersion: 2})
	require.NotNil(t, apiErr)
	assert.Equal(t, 409, apiErr.Status)
	assert.Equal(t, "plan_version_conflict", apiErr.Code)
	assert.Nil(t, out)
	assert.Empty(t, pool.execRecords())
}

func TestApprovePlan_PlanNotFound(t *testing.T) {
	pool := approvePool(
		&errRow{err: pgx.ErrNoRows},
		&dryRow{status: "passed", checks: passedChecks},
		&oneColRow{v: int64(0)})
	svc := NewService(pool, nil)
	out, apiErr := svc.ApprovePlan(WithScopeOK(context.Background(), true), "t1", "pl_missing", ApprovePlanRequest{BaseVersion: 2})
	require.NotNil(t, apiErr)
	assert.Equal(t, 404, apiErr.Status)
	assert.Equal(t, "not_found", apiErr.Code)
	assert.Nil(t, out)
}

func TestApprovePlan_RejectsBadBaseVersion(t *testing.T) {
	svc := NewService(&fakePool{}, nil)
	out, apiErr := svc.ApprovePlan(WithScopeOK(context.Background(), true), "t1", "pl_x", ApprovePlanRequest{BaseVersion: 0})
	require.NotNil(t, apiErr)
	assert.Equal(t, 400, apiErr.Status)
	assert.Equal(t, "invalid_request", apiErr.Code)
	assert.Nil(t, out)
}

func TestApprovePlan_ScopeDenied403(t *testing.T) {
	pool := approvePool(
		&editRow{analysisID: "an_x", version: 2, status: "validated",
			planJSON: []byte(editPlanFixture), entryURL: "https://docs.example.com/"},
		&dryRow{status: "passed", checks: passedChecks},
		&oneColRow{v: int64(0)})
	svc := NewService(pool, nil)
	// 未注入 WithScopeOK → denied
	out, apiErr := svc.ApprovePlan(context.Background(), "t1", "pl_x", ApprovePlanRequest{BaseVersion: 2})
	require.NotNil(t, apiErr)
	assert.Equal(t, 403, apiErr.Status)
	assert.Equal(t, scopeDenied, apiErr.Code)
	assert.Nil(t, out)
	// 注入 ok → 放行
	pool2 := approvePool(
		&editRow{analysisID: "an_x", version: 2, status: "validated",
			planJSON: []byte(editPlanFixture), entryURL: "https://docs.example.com/"},
		&dryRow{status: "passed", checks: passedChecks},
		&oneColRow{v: int64(0)})
	svc2 := NewService(pool2, nil)
	out, apiErr = svc2.ApprovePlan(WithScopeOK(context.Background(), true), "t1", "pl_x", ApprovePlanRequest{BaseVersion: 2})
	require.Nil(t, apiErr)
	assert.Equal(t, "approved", out.Status)
}

// ── RejectPlan ────────────────────────────────────────────────────────

func TestRejectPlan_ValidationError(t *testing.T) {
	svc := NewService(&fakePool{}, nil)
	out, apiErr := svc.RejectPlan(context.Background(), "t1", "pl_x", RejectPlanRequest{BaseVersion: 1, Reason: "  "})
	require.NotNil(t, apiErr)
	assert.Equal(t, 400, apiErr.Status)
	assert.Equal(t, "invalid_request", apiErr.Code)
	assert.Nil(t, out)
}

func TestRejectPlan_ValidationError_BadBaseVersion(t *testing.T) {
	svc := NewService(&fakePool{}, nil)
	out, apiErr := svc.RejectPlan(context.Background(), "t1", "pl_x", RejectPlanRequest{BaseVersion: 0, Reason: "x"})
	require.NotNil(t, apiErr)
	assert.Equal(t, 400, apiErr.Status)
	assert.Nil(t, out)
}

func TestRejectPlan_ValidatedOk(t *testing.T) {
	pool := approvePool(
		&editRow{analysisID: "an_x", version: 2, status: "validated",
			planJSON: []byte(editPlanFixture), entryURL: "https://docs.example.com/"},
		&dryRow{status: "passed", checks: passedChecks},
		&oneColRow{v: int64(0)})
	svc := NewService(pool, nil)
	out, apiErr := svc.RejectPlan(WithEditActor(WithRequestID(context.Background(), "req_2"), "key_1"), "t1", "pl_x", RejectPlanRequest{
		BaseVersion: 2, Reason: "预算过大，先降 max_pages 再批",
	})
	require.Nil(t, apiErr)
	require.NotNil(t, out)
	assert.Equal(t, "pl_x", out.PlanID)
	assert.Equal(t, 2, out.Version)
	assert.Equal(t, "rejected", out.Status)

	execs := pool.execRecords()
	require.Len(t, execs, 2) // UPDATE + audit（无事件）
	require.Contains(t, execs[0].sql, "UPDATE control.crawl_plans")
	var synced map[string]any
	require.NoError(t, json.Unmarshal(execs[0].args[1].([]byte), &synced))
	assert.Equal(t, "rejected", synced["status"]) // plan_json.status 同步
	assert.Contains(t, execs[0].sql, "'rejected'")
	assert.EqualValues(t, 2, execs[0].args[2]) // version（参数序号 $3）
	// audit_log：action=plan.rejected（SQL 字面量）、details 含 reason
	require.Contains(t, execs[1].sql, "INSERT INTO control.audit_log")
	assert.Contains(t, execs[1].sql, "'plan.rejected'")
	var det map[string]any
	require.NoError(t, json.Unmarshal(execs[1].args[4].([]byte), &det))
	assert.EqualValues(t, 2, det["version"])
	assert.Equal(t, "预算过大，先降 max_pages 再批", det["note"])
}

func TestRejectPlan_NotValidated409(t *testing.T) {
	pool := approvePool(
		&editRow{analysisID: "an_x", version: 2, status: "approved",
			planJSON: []byte(editPlanFixture), entryURL: "https://docs.example.com/"},
		&dryRow{status: "passed", checks: passedChecks},
		&oneColRow{v: int64(0)})
	svc := NewService(pool, nil)
	out, apiErr := svc.RejectPlan(context.Background(), "t1", "pl_x", RejectPlanRequest{BaseVersion: 2, Reason: "x"})
	require.NotNil(t, apiErr)
	assert.Equal(t, 409, apiErr.Status)
	assert.Equal(t, "plan_not_validated", apiErr.Code)
	assert.Nil(t, out)
	assert.Empty(t, pool.execRecords())
}

func TestRejectPlan_VersionConflict409(t *testing.T) {
	pool := approvePool(
		&editRow{analysisID: "an_x", version: 3, status: "validated",
			planJSON: []byte(editPlanFixture), entryURL: "https://docs.example.com/"},
		&dryRow{status: "passed", checks: passedChecks},
		&oneColRow{v: int64(0)})
	svc := NewService(pool, nil)
	out, apiErr := svc.RejectPlan(context.Background(), "t1", "pl_x", RejectPlanRequest{BaseVersion: 2, Reason: "x"})
	require.NotNil(t, apiErr)
	assert.Equal(t, 409, apiErr.Status)
	assert.Equal(t, "plan_version_conflict", apiErr.Code)
	assert.Nil(t, out)
}

func TestRejectPlan_PlanNotFound(t *testing.T) {
	pool := approvePool(
		&errRow{err: pgx.ErrNoRows},
		&dryRow{status: "passed", checks: passedChecks},
		&oneColRow{v: int64(0)})
	svc := NewService(pool, nil)
	out, apiErr := svc.RejectPlan(context.Background(), "t1", "pl_missing", RejectPlanRequest{BaseVersion: 2, Reason: "x"})
	require.NotNil(t, apiErr)
	assert.Equal(t, 404, apiErr.Status)
	assert.Equal(t, "not_found", apiErr.Code)
	assert.Nil(t, out)
}
