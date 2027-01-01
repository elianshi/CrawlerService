// planapprove.go — US-4 批准/拒绝用例层（T-P1-27）。
//
// POST /v1/plans/{plan_id}/approve（契约 operationId approvePlan）：
// 当前版本 status=validated 且该版本 dry_runs.status=passed → 批准
// （UPDATE crawl_plans 当前行：status/approved_by/approved_at +
// plan_json.status 同步——状态迁移不是新版本）+ audit_log
// （action=plan.approved）+ 事件 plan.approved（data {plan_id, version,
// approved_by, channel:"rest"}）。非 validated → 409 plan_not_validated；
// validated 但 dry_run 非 passed → 409 plan_validation_failed
// （details.checks 取该版本最新 dry_runs.checks 的 failed/requires_human
// 项）；base_version 冲突 → 409 plan_version_conflict（planedit 同风格）。
// 重复批准幂等：当前版本已 approved → 200 直接返回（不重复写审计/事件）。
//
// POST /v1/plans/{plan_id}/reject（契约 operationId rejectPlan）：必填
// {base_version, reason(minLength 1)} → status=rejected（同样状态迁移
// 非新版本）+ audit_log（action=plan.rejected、details 含 reason）。
// 契约事件 schema 无 plan.rejected（只有 plan_updated/plan_approved）→
// reject 不发事件。
//
// 状态迁移而非新版本：approved/rejected 是对当前版本的决定，
// plan_revisions/supersedes 链不动（编辑才生成新版本）。
package analysis

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/elianshi/CrawlerService/control-api/internal/platform"
)

// ── 请求/响应类型（契约 approvePlan/rejectPlan）────────────────────────

// ApprovePlanRequest 是批准请求体（契约 approvePlan requestBody）。
type ApprovePlanRequest struct {
	BaseVersion int     `json:"base_version"`
	Note        *string `json:"note,omitempty"`
}

// RejectPlanRequest 是拒绝请求体（契约 rejectPlan requestBody；
// reason minLength 1）。
type RejectPlanRequest struct {
	BaseVersion int    `json:"base_version"`
	Reason      string `json:"reason"`
}

// DecisionResponse 是批准/拒绝响应体（契约 {plan_id, version, status}；
// status 为 const approved|rejected）。
type DecisionResponse struct {
	PlanID  string `json:"plan_id"`
	Version int    `json:"version"`
	Status  string `json:"status"`
}

// EventPlanApproved 事件类型（契约 plan.approved）。
const EventPlanApproved = "plan.approved"

// ApproveScope 是 approve 所需 scope（契约 mcp:approve——REST 面沿用同名；
// reject 不要求 scope，见 RejectPlan 注释）。gateway handler 检查
// Principal.HasScope 后引用同一常量。
const ApproveScope = "mcp:approve"

// approveScope 是 ApproveScope 的包内别名（用例层门禁用）。
const approveScope = ApproveScope

// scopeDenied 是 scope 缺失错误码（信封 code；status 403）。
const scopeDenied = "scope_denied"

// ── ApprovePlan ───────────────────────────────────────────────────────

// ApprovePlan 处理 POST /v1/plans/{plan_id}/approve（T-P1-27）。
//
// 流程：当前版本行（同 EditPlan 步骤 2 SQL）→ 重复批准幂等（已 approved
// → 200 直接返回）→ base_version 乐观锁 → status 门禁（validated 才可
// 批准；approved/rejected/draft 等 → 409 plan_not_validated）→ 该版本
// dry_runs 门禁（非 passed → 409 plan_validation_failed + checks；无
// dry_runs 行同 409——checks 为空）→ 落库（UPDATE 当前行
// status/approved_by/approved_at + plan_json.status 同步 approved）→
// 事件 plan.approved → audit_log。
//
// actor/requestID 由 gateway 经 WithEditActor/WithRequestID 注入
// （与 EditPlan 同键）。scope 检查在 gateway handler（Principal.HasScope
// "mcp:approve"）：handler 以 WithScopeOK(ctx, true) 注入通过标记，
// 用例层缺标记 → 403 scope_denied（gateway 直调路径也走同门禁）。
func (s *Service) ApprovePlan(ctx context.Context, tenantID, planID string, req ApprovePlanRequest) (*DecisionResponse, *APIError) {
	return s.approveWithScope(ctx, tenantID, planID, req)
}

// approveWithScope 公共实现（scope 门禁：缺 WithScopeOK 标记 → 403）。
func (s *Service) approveWithScope(ctx context.Context, tenantID, planID string, req ApprovePlanRequest) (*DecisionResponse, *APIError) {
	if planID == "" {
		return nil, errInvalidRequest("plan_id 非法", Detail{"field": "plan_id"})
	}
	if req.BaseVersion < 1 {
		return nil, errInvalidRequest("base_version 非法（≥1）", Detail{"field": "base_version"})
	}
	// scope 门禁（mcp:approve；gateway 检查后注入）
	if scopeApproved(ctx) != "ok" {
		return nil, NewError(403, scopeDenied, "缺少 scope mcp:approve",
			Detail{"scope": approveScope})
	}

	// 1) 当前版本行（EditPlan 步骤 2 同 SQL；租户隔离）
	var (
		analysisID  string
		curVersion  int
		curStatus   string
		curPlanJSON []byte
		entryURL    string
		optionsJSON []byte
	)
	row := s.pool.QueryRow(ctx, `
		SELECT p.analysis_id, p.version, p.status, p.plan_json,
		       a.normalized_url, a.options
		FROM control.crawl_plans p
		JOIN control.analyses a ON a.id = p.analysis_id
		WHERE p.id = $1 AND p.tenant_id = $2 AND p.version = (
			SELECT MAX(version) FROM control.crawl_plans WHERE analysis_id = p.analysis_id)`,
		planID, tenantID)
	err := row.Scan(&analysisID, &curVersion, &curStatus, &curPlanJSON, &entryURL, &optionsJSON)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, errNotFound("plan_not_found", Detail{"plan_id": planID})
		}
		return nil, errInternal("查询计划失败")
	}

	// 2) 重复批准幂等：已 approved → 200 直接返回（不重复写审计/事件——
	// 审计与事件只在首次迁移写；注释为契约「重复批准幂等（当前状态返回）」）
	if curStatus == "approved" {
		return &DecisionResponse{PlanID: planID, Version: curVersion, Status: "approved"}, nil
	}

	// 3) base_version 乐观锁
	if req.BaseVersion != curVersion {
		return nil, errConflict("plan_version_conflict",
			fmt.Sprintf("base_version(%d) ≠ 当前版本(%d)", req.BaseVersion, curVersion),
			Detail{"plan_id": planID, "expected": curVersion, "given": req.BaseVersion})
	}

	// 4) 状态门禁：仅 validated 可批准
	if curStatus != "validated" {
		return nil, errConflict("plan_not_validated",
			fmt.Sprintf("计划当前状态 %s（非 validated 不可批准）", curStatus),
			Detail{"plan_id": planID, "version": curVersion, "status": curStatus})
	}

	// 5) dry_runs 门禁：该版本最新 dry_runs 必须 passed
	dryStatus, dryChecks, derr := s.queryPlanDryRunChecks(ctx, planID, curVersion)
	if derr != nil {
		return nil, derr
	}
	if dryStatus != DryRunStatusPassed {
		return nil, errConflict("plan_validation_failed",
			fmt.Sprintf("干跑未通过（status=%s）", dryStatus),
			Detail{"plan_id": planID, "version": curVersion, "checks": dryChecks})
	}

	// 6) 落库：UPDATE 当前行（status=approved + approved_by + approved_at +
	// plan_json.status 同步——GET 响应一致性；状态迁移非新版本）
	planMap, jerr := planJSONToMap(curPlanJSON)
	if jerr != nil {
		return nil, jerr
	}
	planMap["status"] = "approved"
	synced, merr := json.Marshal(planMap)
	if merr != nil {
		return nil, errInternal("序列化计划失败")
	}
	actor := editActor(ctx)
	if _, err := s.pool.Exec(ctx, `
		UPDATE control.crawl_plans
		SET status = 'approved', approved_by = $2, approved_at = now(), plan_json = $3
		WHERE id = $1 AND version = $4`,
		planID, actor, synced, curVersion); err != nil {
		return nil, errInternal("批准落库失败")
	}

	// 7) 事件 plan.approved（subject=analysis；channel=调用面——REST=rest、
	// MCP=mcp（T-P1-29 ctxChannel 注入；缺省 rest——REST 直调路径不变）
	data := map[string]any{
		"plan_id":     planID,
		"version":     curVersion,
		"approved_by": actor,
		"channel":     channelOf(ctx),
	}
	raw, _ := json.Marshal(data)
	if err := s.appendEditEvent(ctx, tenantID, analysisID, EventPlanApproved, raw); err != nil {
		s.logEditWarn("dryrun.event", analysisID, err)
	}

	// 8) audit_log（actor=请求者 key id；details 含 version/note?）
	if err := s.appendDecisionAudit(ctx, tenantID, planID, "plan.approved", curVersion, req.Note); err != nil {
		s.logEditWarn("audit", analysisID, err)
	}

	return &DecisionResponse{PlanID: planID, Version: curVersion, Status: "approved"}, nil
}

// ── RejectPlan ────────────────────────────────────────────────────────

// RejectPlan 处理 POST /v1/plans/{plan_id}/reject（T-P1-27）。
//
// 必填 {base_version, reason(minLength 1)} → status=rejected（UPDATE
// 当前行 + plan_json.status 同步；状态迁移非新版本）+ audit_log
// （action=plan.rejected、details 含 reason）。404/409 同 ApprovePlan
// （plan_not_validated 门禁一致——validated 才可拒绝）。
//
// 契约事件 schema 只有 plan_updated/plan_approved 两种（无 plan.rejected）
// → reject 不发事件。scope 不要求（契约仅 approve 标注 mcp:approve；
// reject 无 scope 说明，视为 plan:write 语义的写操作——gateway 不检查）。
func (s *Service) RejectPlan(ctx context.Context, tenantID, planID string, req RejectPlanRequest) (*DecisionResponse, *APIError) {
	if planID == "" {
		return nil, errInvalidRequest("plan_id 非法", Detail{"field": "plan_id"})
	}
	if req.BaseVersion < 1 {
		return nil, errInvalidRequest("base_version 非法（≥1）", Detail{"field": "base_version"})
	}
	if strings.TrimSpace(req.Reason) == "" {
		return nil, errInvalidRequest("reason 必填（minLength 1）", Detail{"field": "reason"})
	}

	// 1) 当前版本行
	var (
		analysisID  string
		curVersion  int
		curStatus   string
		curPlanJSON []byte
		entryURL    string
		optionsJSON []byte
	)
	row := s.pool.QueryRow(ctx, `
		SELECT p.analysis_id, p.version, p.status, p.plan_json,
		       a.normalized_url, a.options
		FROM control.crawl_plans p
		JOIN control.analyses a ON a.id = p.analysis_id
		WHERE p.id = $1 AND p.tenant_id = $2 AND p.version = (
			SELECT MAX(version) FROM control.crawl_plans WHERE analysis_id = p.analysis_id)`,
		planID, tenantID)
	err := row.Scan(&analysisID, &curVersion, &curStatus, &curPlanJSON, &entryURL, &optionsJSON)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, errNotFound("plan_not_found", Detail{"plan_id": planID})
		}
		return nil, errInternal("查询计划失败")
	}

	// 2) base_version 乐观锁
	if req.BaseVersion != curVersion {
		return nil, errConflict("plan_version_conflict",
			fmt.Sprintf("base_version(%d) ≠ 当前版本(%d)", req.BaseVersion, curVersion),
			Detail{"plan_id": planID, "expected": curVersion, "given": req.BaseVersion})
	}

	// 3) 状态门禁（同 approve：仅 validated 可拒绝）
	if curStatus != "validated" {
		return nil, errConflict("plan_not_validated",
			fmt.Sprintf("计划当前状态 %s（非 validated 不可拒绝）", curStatus),
			Detail{"plan_id": planID, "version": curVersion, "status": curStatus})
	}

	// 4) 落库：UPDATE 当前行（status=rejected + plan_json.status 同步）
	planMap, jerr := planJSONToMap(curPlanJSON)
	if jerr != nil {
		return nil, jerr
	}
	planMap["status"] = "rejected"
	synced, merr := json.Marshal(planMap)
	if merr != nil {
		return nil, errInternal("序列化计划失败")
	}
	if _, err := s.pool.Exec(ctx, `
		UPDATE control.crawl_plans
		SET status = 'rejected', plan_json = $2
		WHERE id = $1 AND version = $3`,
		planID, synced, curVersion); err != nil {
		return nil, errInternal("拒绝落库失败")
	}

	// 5) audit_log（action=plan.rejected；details 含 reason——不发事件，
	// 契约事件 schema 无 plan.rejected）
	reason := req.Reason
	if err := s.appendDecisionAudit(ctx, tenantID, planID, "plan.rejected", curVersion, &reason); err != nil {
		s.logEditWarn("audit", analysisID, err)
	}

	return &DecisionResponse{PlanID: planID, Version: curVersion, Status: "rejected"}, nil
}

// ── 辅助 ──────────────────────────────────────────────────────────────

// queryPlanDryRunChecks 取该 plan+version 最新 dry_runs 行
// （plan.queryDryRun 同 SQL 前三列；无行 → ErrNoRows 由调用方处理）。
// 返回 (status, failed/requires_human 检查项)。
func (s *Service) queryPlanDryRunChecks(ctx context.Context, planID string, ver int) (string, []EditCheck, *APIError) {
	var status string
	var checks []byte
	row := s.pool.QueryRow(ctx, `
		SELECT status, checks FROM control.dry_runs
		WHERE plan_id = $1 AND plan_version = $2
		ORDER BY created_at DESC LIMIT 1`, planID, ver)
	if err := row.Scan(&status, &checks); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			// 无干跑行 → 视为未通过（checks 空）
			return "", []EditCheck{}, nil
		}
		return "", nil, errInternal("查询干跑失败")
	}
	out := []EditCheck{}
	if len(checks) > 0 {
		var cs []PlanDryRunCheck
		if err := json.Unmarshal(checks, &cs); err != nil {
			return "", nil, errInternal("干跑 checks 解析")
		}
		for _, c := range cs {
			if c.Status == "failed" || c.Status == "requires_human" {
				d := c.Detail
				out = append(out, EditCheck{CheckID: c.CheckID, Status: c.Status, Detail: d})
			}
		}
	}
	return status, out, nil
}

// appendDecisionAudit 写 audit_log（action=plan.approved|plan.rejected；
// details 含 version + note/reason?；request_id 取上下文）。
// 与 planedit.appendEditAudit 同形（subject_kind=crawl_plan、
// subject_id=plan_id——批准/拒绝的 subject 是当前 plan 行本身）。
func (s *Service) appendDecisionAudit(ctx context.Context, tenantID, planID, action string, version int, note *string) error {
	details := map[string]any{"version": version}
	if note != nil && strings.TrimSpace(*note) != "" {
		details["note"] = *note
	}
	if rid := RequestIDFrom(ctx); rid != "" {
		details["request_id"] = rid
	}
	det, _ := json.Marshal(details)
	// action/subject_kind 为 SQL 字面量（plan.updated 同款——参数序：
	// id, tenant, actor, subject_id, details, request_id）
	_, err := s.pool.Exec(ctx, fmt.Sprintf(`
		INSERT INTO control.audit_log (id, tenant_id, actor, action, subject_kind, subject_id, details, request_id, created_at)
		VALUES ($1, $2, $3, '%s', 'crawl_plan', $4, $5, $6, now())`, action),
		platform.NewID("au"), tenantID, editActor(ctx), planID, det, RequestIDFrom(ctx))
	return err
}

// planJSONToMap 反序列化 plan_json 为可写 map（失败 → 400）。
func planJSONToMap(b []byte) (map[string]any, *APIError) {
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, errInvalidRequest("计划 JSON 解析失败", Detail{"reason": "json"})
	}
	return m, nil
}

// ── scope 注入（gateway handler 检查 Principal.HasScope 后注入）────────

var ctxScopeOK = struct{ Name string }{"approve_scope_ok"}

// WithScopeOK 返回注入「scope 已通过」标记的上下文（gateway 调用；
// ApprovePlan 据此放行/403）。
func WithScopeOK(ctx context.Context, ok bool) context.Context {
	if !ok {
		return ctx
	}
	return context.WithValue(ctx, ctxScopeOK, true)
}

// scopeApproved 报告 ctx 内 scope 检查是否通过（默认 false——未注入
// WithScopeOK 的直调路径 403；gateway 路径必须经 WithScopeOK）。
func scopeApproved(ctx context.Context) string {
	if ok, _ := ctx.Value(ctxScopeOK).(bool); ok {
		return "ok"
	}
	return "denied"
}

// ── channel 注入（事件 channel 字段：REST=rest 缺省；MCP=mcp——T-P1-29）─

var ctxChannel = struct{ Name string }{"decision_channel"}

// WithChannel 返回注入事件 channel 的上下文（gateway MCP handler 调用
// WithChannel(ctx, "mcp")；REST 路径不注入 → 缺省 rest）。
func WithChannel(ctx context.Context, channel string) context.Context {
	if channel == "" {
		return ctx
	}
	return context.WithValue(ctx, ctxChannel, channel)
}

// channelOf 取事件 channel（缺省 "rest"——契约 events plan_approved channel
// 枚举 web|rest|mcp）。
func channelOf(ctx context.Context) string {
	if ch, _ := ctx.Value(ctxChannel).(string); ch != "" {
		return ch
	}
	return "rest"
}

// ── MCP 审计（T-P1-29：mcp.<tool> 行；gateway mcp 包经接口调用）──────

// MCPUauditInfo 是 mcp.<tool> 审计行输入（mcp 包组装，MCPAudit 落库）。
type MCPUauditInfo struct {
	TenantID    string
	Actor       string
	Action      string // mcp.<tool>
	SubjectKind string // analysis|crawl_plan
	SubjectID   string
	Details     map[string]any
	RequestID   string
}

// MCPAudit 写 audit_log（action=mcp.<tool>；subject_kind/subject_id 按
// 工具；details 由调用方组装——mcp 包 AuditArgs 摘要）。失败返回 error
// （mcp 包 warn 不阻塞响应）。
func (s *Service) MCPAudit(ctx context.Context, info MCPUauditInfo) error {
	det, _ := json.Marshal(info.Details)
	if det == nil {
		det = []byte("{}")
	}
	_, err := s.pool.Exec(ctx, `
		INSERT INTO control.audit_log (id, tenant_id, actor, action, subject_kind, subject_id, details, request_id, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, now())`,
		platform.NewID("au"), info.TenantID, info.Actor, info.Action,
		info.SubjectKind, info.SubjectID, det, info.RequestID)
	return err
}
