// analyses.go — /v1/analyses 路由 handler（T-P1-12）。
//
// 路由挂载在 NewRouter 的 /v1 组（AuthMiddleware 之后）；
// 用例层 analysis.Service，handler 只做编解码与错误映射。
//
// 接口类型在本文件定义（analysis 包实现该接口；依赖方向 gateway→analysis，
// analysis 不 import gateway，故无循环）。analysis.APIError 与 gateway.APIError
// 结构一致（gateway 经类型别名复用）。
package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"github.com/elianshi/CrawlerService/control-api/internal/analysis"
)

// analysisCtx 是 context.Context 别名（用例层接口签名用）。
type analysisCtx = context.Context

// 用例层类型别名（analysis 包实现；避免 gateway 内重复声明）。
type (
	// AnalysisCreateRequest 是创建请求（analysis.CreateAnalysisRequest）。
	AnalysisCreateRequest = analysis.CreateAnalysisRequest
	// AnalysisCreated 是创建响应（analysis.AnalysisCreatedResponse）。
	AnalysisCreated = analysis.AnalysisCreatedResponse
	// AnalysisDetail 是详情响应（analysis.AnalysisDetailResponse）。
	AnalysisDetail = analysis.AnalysisDetailResponse
	// AnalysisItem 是列表项（analysis.ListEntry）。
	AnalysisItem = analysis.ListEntry
	// AnalysisAPIError 是用例层错误类型（与 gateway.APIError 结构一致）。
	AnalysisAPIError = analysis.APIError
)

// asGatewayError 把 analysis.APIError 转成 gateway.APIError（结构一致，字段复制）。
func asGatewayError(e *AnalysisAPIError) *APIError {
	if e == nil {
		return nil
	}
	details := make([]Detail, len(e.Details))
	for i, d := range e.Details {
		details[i] = Detail(d)
	}
	return &APIError{Status: e.Status, Code: e.Code, Message: e.Message, Details: details}
}

// AnalysisService 是 /v1/analyses 用例层接口（analysis.Service 实现）。
// tenantID 来自鉴权中间件；idemKey 为 Idempotency-Key 头（空则不参与唯一约束）。
type AnalysisService interface {
	Create(ctx analysisCtx, tenantID, idemKey string, req AnalysisCreateRequest) (*AnalysisCreated, *AnalysisAPIError)
	Get(ctx analysisCtx, tenantID, analysisID string) (*AnalysisDetail, *AnalysisAPIError)
	List(ctx analysisCtx, tenantID string, limit int, cursor, statusFilter string) ([]AnalysisItem, string, *AnalysisAPIError)
}

// handleCreateAnalysis POST /v1/analyses。
func handleCreateAnalysis(svc AnalysisService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req AnalysisCreateRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			WriteError(w, http.StatusBadRequest, ErrInvalidRequest("请求体非法", Detail{"reason": "json"}), RequestID(r.Context()))
			return
		}
		out, apiErr := svc.Create(r.Context(), TenantID(r.Context()), IdempotencyKeyFrom(r.Context()), req)
		if apiErr != nil {
			ge := asGatewayError(apiErr)
			WriteError(w, ge.Status, ge, RequestID(r.Context()))
			return
		}
		WriteJSON(w, http.StatusCreated, out)
	}
}

// handleGetAnalysis GET /v1/analyses/{analysis_id}。
func handleGetAnalysis(svc AnalysisService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := chi.URLParam(r, "analysis_id")
		out, apiErr := svc.Get(r.Context(), TenantID(r.Context()), id)
		if apiErr != nil {
			ge := asGatewayError(apiErr)
			WriteError(w, ge.Status, ge, RequestID(r.Context()))
			return
		}
		WriteJSON(w, http.StatusOK, out)
	}
}

// handleListAnalyses GET /v1/analyses。
func handleListAnalyses(svc AnalysisService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		limit := 50
		if v := r.URL.Query().Get("limit"); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 {
				WriteError(w, http.StatusBadRequest, ErrInvalidRequest("limit 非法", Detail{"field": "limit"}), RequestID(r.Context()))
				return
			}
			limit = n
		}
		items, nextCursor, apiErr := svc.List(r.Context(), TenantID(r.Context()), limit,
			r.URL.Query().Get("cursor"), r.URL.Query().Get("status"))
		if apiErr != nil {
			ge := asGatewayError(apiErr)
			WriteError(w, ge.Status, ge, RequestID(r.Context()))
			return
		}
		if items == nil {
			items = []AnalysisItem{}
		}
		var nc any
		if nextCursor != "" {
			nc = nextCursor
		}
		WriteJSON(w, http.StatusOK, map[string]any{"items": items, "next_cursor": nc})
	}
}
