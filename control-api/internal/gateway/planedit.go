// planedit.go — PATCH /v1/plans/{plan_id} 与 GET /v1/plans/{plan_id}/revisions
// 路由 handler（T-P1-26）。
//
// PATCH：白名单编辑（用例层 analysis.Service.EditPlan）——解码 EditPlanRequest，
// 注入 actor（Principal.KeyID）与 request_id 后调用；错误映射走 asGatewayError
// （400 plan_not_editable / plan_validation_failed，409 plan_version_conflict）。
//
// GET revisions：修订列表（limit ≤200 默认 50；cursor = version 降序游标；
// 响应 {items, next_cursor|null}，next_cursor 为空时显式 null）。
//
// 用例层类型经别名复用（analysis.EditPlanRequest/EditPlanResponse/
// RevisionItem），handler 只做编解码、actor 注入与错误映射。
package gateway

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"github.com/elianshi/CrawlerService/control-api/internal/analysis"
)

// 用例层类型别名（analysis 包实现；避免 gateway 内重复声明）。
type (
	// EditPlanRequest 是编辑请求（契约 EditPlanRequest）。
	EditPlanRequest = analysis.EditPlanRequest
	// EditPlanResponse 是编辑响应（契约 EditPlanResponse）。
	EditPlanResponse = analysis.EditPlanResponse
	// RevisionItem 是修订列表项（契约 RevisionItem）。
	RevisionItem = analysis.RevisionItem
)

// PlanEditor 是白名单编辑用例层接口（analysis.Service 实现）。
type PlanEditor interface {
	EditPlan(ctx analysisCtx, tenantID, planID string, req EditPlanRequest) (*EditPlanResponse, *AnalysisAPIError)
}

// PlanRevisionLister 是修订列表用例层接口（analysis.Service 实现）。
type PlanRevisionLister interface {
	ListPlanRevisions(ctx analysisCtx, tenantID, planID string, limit int, cursor string) ([]RevisionItem, string, *AnalysisAPIError)
}

// handleEditPlan PATCH /v1/plans/{plan_id}（200 新版本；契约 editPlan）。
//
// actor 取鉴权 Principal.KeyID（审计 actor），request_id 取中间件注入值，
// 均经 analysis.WithEditActor/WithRequestID 进用例层（用例层写 audit_log 用）。
func handleEditPlan(svc PlanEditor) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := chi.URLParam(r, "plan_id")
		if id == "" {
			WriteError(w, http.StatusBadRequest, ErrInvalidRequest("plan_id 非法", Detail{"field": "plan_id"}), RequestID(r.Context()))
			return
		}
		var req EditPlanRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			WriteError(w, http.StatusBadRequest, ErrInvalidRequest("请求体非法", Detail{"reason": "json"}), RequestID(r.Context()))
			return
		}
		ctx := r.Context()
		if p := PrincipalFrom(ctx); p != nil {
			ctx = analysis.WithEditActor(ctx, p.KeyID)
		}
		ctx = analysis.WithRequestID(ctx, RequestID(ctx))
		out, apiErr := svc.EditPlan(ctx, TenantID(ctx), id, req)
		if apiErr != nil {
			ge := asGatewayError(apiErr)
			WriteError(w, ge.Status, ge, RequestID(ctx))
			return
		}
		WriteJSON(w, http.StatusOK, out)
	}
}

// handleListPlanRevisions GET /v1/plans/{plan_id}/revisions（200 修订列表）。
func handleListPlanRevisions(svc PlanRevisionLister) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := chi.URLParam(r, "plan_id")
		if id == "" {
			WriteError(w, http.StatusBadRequest, ErrInvalidRequest("plan_id 非法", Detail{"field": "plan_id"}), RequestID(r.Context()))
			return
		}
		limit := 50
		if v := r.URL.Query().Get("limit"); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 {
				WriteError(w, http.StatusBadRequest, ErrInvalidRequest("limit 非法", Detail{"field": "limit"}), RequestID(r.Context()))
				return
			}
			limit = n
		}
		items, nextCursor, apiErr := svc.ListPlanRevisions(r.Context(), TenantID(r.Context()), id, limit,
			r.URL.Query().Get("cursor"))
		if apiErr != nil {
			ge := asGatewayError(apiErr)
			WriteError(w, ge.Status, ge, RequestID(r.Context()))
			return
		}
		if items == nil {
			items = []RevisionItem{}
		}
		var nc any
		if nextCursor != "" {
			nc = nextCursor
		}
		WriteJSON(w, http.StatusOK, map[string]any{"items": items, "next_cursor": nc})
	}
}
