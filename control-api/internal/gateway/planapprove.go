// planapprove.go — POST /v1/plans/{plan_id}/approve 与 /reject
// 路由 handler（T-P1-27）。
//
// approve：批准当前版本（用例层 analysis.Service.ApprovePlan）——解码
// ApprovePlanRequest，检查 scope（契约 mcp:approve：Principal.HasScope
// 不满足 → 403 scope_denied，不调用用例层；满足 → WithScopeOK(ctx,true)
// 注入标记，用例层再兜底同门禁），注入 actor（Principal.KeyID）与
// request_id 后调用；错误映射走 asGatewayError（404 plan_not_found /
// 409 plan_not_validated / plan_validation_failed / plan_version_conflict）。
//
// reject：拒绝当前版本（用例层 analysis.Service.RejectPlan）——不要求
// scope（契约 rejectPlan 未标注；见 planapprove.go 包注释），其余同
// approve（actor/request_id 注入、错误映射同）。
//
// 用例层类型经别名复用（analysis.ApprovePlanRequest/RejectPlanRequest/
// DecisionResponse），handler 只做编解码、scope 门禁、actor 注入与错误映射。
package gateway

import (
	"encoding/json"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/elianshi/CrawlerService/control-api/internal/analysis"
)

// 用例层类型别名（analysis 包实现；避免 gateway 内重复声明）。
type (
	// ApprovePlanRequest 是批准请求（契约 approvePlan requestBody）。
	ApprovePlanRequest = analysis.ApprovePlanRequest
	// RejectPlanRequest 是拒绝请求（契约 rejectPlan requestBody）。
	RejectPlanRequest = analysis.RejectPlanRequest
	// DecisionResponse 是批准/拒绝响应（契约 {plan_id,version,status}）。
	DecisionResponse = analysis.DecisionResponse
)

// PlanApprover 是批准用例层接口（analysis.Service 实现）。
type PlanApprover interface {
	ApprovePlan(ctx analysisCtx, tenantID, planID string, req ApprovePlanRequest) (*DecisionResponse, *AnalysisAPIError)
}

// PlanRejecter 是拒绝用例层接口（analysis.Service 实现）。
type PlanRejecter interface {
	RejectPlan(ctx analysisCtx, tenantID, planID string, req RejectPlanRequest) (*DecisionResponse, *AnalysisAPIError)
}

// handleApprovePlan POST /v1/plans/{plan_id}/approve（200 批准结果；契约 approvePlan）。
//
// scope 门禁：契约标注 approve 需 mcp:approve——principal 缺该 scope 时
// 403（信封 code=forbidden，同 RequireScope 风格；details.required_scope
// 指明缺失 scope），不调用用例层；通过后 WithScopeOK(ctx,true)
// 注入标记（用例层再兜底同门禁，两路径同口径）。
//
// actor 取鉴权 Principal.KeyID（审计 actor），request_id 取中间件注入值，
// 均经 analysis.WithEditActor/WithRequestID 进用例层（与 planedit 同键）。
func handleApprovePlan(svc PlanApprover) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := chi.URLParam(r, "plan_id")
		if id == "" {
			WriteError(w, http.StatusBadRequest, ErrInvalidRequest("plan_id 非法", Detail{"field": "plan_id"}), RequestID(r.Context()))
			return
		}
		var req ApprovePlanRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			WriteError(w, http.StatusBadRequest, ErrInvalidRequest("请求体非法", Detail{"reason": "json"}), RequestID(r.Context()))
			return
		}
		ctx := r.Context()
		if p := PrincipalFrom(ctx); p != nil {
			ctx = analysis.WithEditActor(ctx, p.KeyID)
			if !p.HasScope(analysis.ApproveScope) {
				// 信封 code 用契约通用 forbidden（同 RequireScope 风格）；
				// details.required_scope 指明缺失 scope。
				WriteError(w, http.StatusForbidden, ErrForbidden("missing scope "+analysis.ApproveScope,
					Detail{"required_scope": analysis.ApproveScope}), RequestID(ctx))
				return
			}
			ctx = analysis.WithScopeOK(ctx, true)
		}
		ctx = analysis.WithRequestID(ctx, RequestID(ctx))
		out, apiErr := svc.ApprovePlan(ctx, TenantID(ctx), id, req)
		if apiErr != nil {
			ge := asGatewayError(apiErr)
			WriteError(w, ge.Status, ge, RequestID(ctx))
			return
		}
		WriteJSON(w, http.StatusOK, out)
	}
}

// handleRejectPlan POST /v1/plans/{plan_id}/reject（200 拒绝结果；契约 rejectPlan）。
//
// 不要求 scope（契约 rejectPlan 未标注 mcp:approve；见 analysis
// planapprove.go 包注释——拒绝无副作用门禁需求）；actor/request_id
// 注入与错误映射同 handleApprovePlan。
func handleRejectPlan(svc PlanRejecter) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := chi.URLParam(r, "plan_id")
		if id == "" {
			WriteError(w, http.StatusBadRequest, ErrInvalidRequest("plan_id 非法", Detail{"field": "plan_id"}), RequestID(r.Context()))
			return
		}
		var req RejectPlanRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			WriteError(w, http.StatusBadRequest, ErrInvalidRequest("请求体非法", Detail{"reason": "json"}), RequestID(r.Context()))
			return
		}
		ctx := r.Context()
		if p := PrincipalFrom(ctx); p != nil {
			ctx = analysis.WithEditActor(ctx, p.KeyID)
		}
		ctx = analysis.WithRequestID(ctx, RequestID(ctx))
		out, apiErr := svc.RejectPlan(ctx, TenantID(ctx), id, req)
		if apiErr != nil {
			ge := asGatewayError(apiErr)
			WriteError(w, ge.Status, ge, RequestID(ctx))
			return
		}
		WriteJSON(w, http.StatusOK, out)
	}
}
