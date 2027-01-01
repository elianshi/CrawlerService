// plans.go — /v1/plans/{plan_id} 路由 handler（T-P1-20）。
//
// GET /v1/plans/{plan_id}?version=latest|N：元数据 + 完整 CrawlPlan +
// dry_run 摘要 + editable_fields + revisions 摘要。
//
// 响应类型在本文件自定义（gateway.PlanDetailResponse）：Plan 用生成类型
// api.CrawlPlan、editable_fields 用 api.PlanDetailResponseEditableFields，
// 其余字段照契约手列；DryRun/Revisions 用命名类型 PlanDryRunSummary/
// PlanRevisionSummary（生成类型内嵌匿名 struct，塞不进命名类型，故不直接用
// api.PlanDetailResponse）。契约漂移由 contracts-drift 门禁 + handler 测试
// （断言响应键集与契约一致）兜住。
//
// 用例层 analysis.Service.GetPlan；handler 只做编解码与错误映射。
package gateway

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/elianshi/CrawlerService/control-api/api"
	"github.com/elianshi/CrawlerService/control-api/internal/analysis"
	"github.com/elianshi/CrawlerService/control-api/internal/analysis/dryrun"
)

// PlanDetailResponse 是 GET /v1/plans/{plan_id} 响应体（契约 PlanDetailResponse）。
//
// 键集与契约一致：plan_id/analysis_id/version/status/source/supersedes/
// created_by/approved_by/approved_at/frozen_at/created_at/plan/dry_run/
// editable_fields/revisions；Plan 为 api.CrawlPlan（生成类型）。
type PlanDetailResponse struct {
	PlanID         string                                 `json:"plan_id"`
	AnalysisID     string                                 `json:"analysis_id"`
	Version        int                                    `json:"version"`
	Status         string                                 `json:"status"`
	Source         string                                 `json:"source"`
	Supersedes     *int                                   `json:"supersedes"`
	CreatedBy      *string                                `json:"created_by,omitempty"`
	ApprovedBy     *string                                `json:"approved_by"`
	ApprovedAt     *time.Time                             `json:"approved_at"`
	FrozenAt       *time.Time                             `json:"frozen_at"`
	CreatedAt      *time.Time                             `json:"created_at"`
	Plan           api.CrawlPlan                          `json:"plan"`
	DryRun         *PlanDryRunSummary                     `json:"dry_run"`
	EditableFields []api.PlanDetailResponseEditableFields `json:"editable_fields"`
	Revisions      []PlanRevisionSummary                  `json:"revisions"`
}

// PlanDryRunCheck 干跑检查项（契约 dry_run.checks）。
type PlanDryRunCheck struct {
	CheckID *string `json:"check_id"`
	Status  *string `json:"status"`
	Detail  *string `json:"detail"`
}

// PlanDryRunSampleYield 干跑抽样产出评估项（契约 dry_run.sample_yield）。
type PlanDryRunSampleYield struct {
	URL           *string  `json:"url"`
	MarkdownChars *int     `json:"markdown_chars"`
	Quality       *float32 `json:"quality"`
}

// PlanDryRunSummary 干跑摘要（契约 dry_run；P1 无 dry_runs 行时为 null，T-P1-23 填值）。
type PlanDryRunSummary struct {
	Status                 *string                 `json:"status"`
	Checks                 []PlanDryRunCheck       `json:"checks"`
	EstimatedPages         *int                    `json:"estimated_pages"`
	EstimatedDurationSec   *int                    `json:"estimated_duration_sec"`
	EstimatedLlmCostMicros *int64                  `json:"estimated_llm_cost_micros"`
	SampleYield            []PlanDryRunSampleYield `json:"sample_yield"`
}

// PlanRevisionSummary 修订摘要项（契约 revisions）。
type PlanRevisionSummary struct {
	Version   *int       `json:"version"`
	Source    *string    `json:"source"`
	CreatedAt *time.Time `json:"created_at"`
	Note      *string    `json:"note"`
}

// PlanService 是 /v1/plans 用例层接口（analysis.Service 实现）。
type PlanService interface {
	GetPlan(ctx analysisCtx, tenantID, planID string, version *int) (*analysis.PlanDetail, *AnalysisAPIError)
}

// handleGetPlan GET /v1/plans/{plan_id}。
func handleGetPlan(svc PlanService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := chi.URLParam(r, "plan_id")
		if id == "" {
			WriteError(w, http.StatusBadRequest, ErrInvalidRequest("plan_id 非法", Detail{"field": "plan_id"}), RequestID(r.Context()))
			return
		}
		var version *int
		if v := strings.TrimSpace(r.URL.Query().Get("version")); v != "" {
			if v == "latest" {
				// 默认语义：最新（传 nil 由用例层处理）
			} else {
				n, err := strconv.Atoi(v)
				if err != nil || n < 1 {
					WriteError(w, http.StatusBadRequest, ErrInvalidRequest("version 非法（latest 或 ≥1 整数）", Detail{"field": "version", "value": v}), RequestID(r.Context()))
					return
				}
				version = &n
			}
		}
		detail, apiErr := svc.GetPlan(r.Context(), TenantID(r.Context()), id, version)
		if apiErr != nil {
			ge := asGatewayError(apiErr)
			WriteError(w, ge.Status, ge, RequestID(r.Context()))
			return
		}
		WriteJSON(w, http.StatusOK, toPlanDetailResponse(detail))
	}
}

// toPlanDetailResponse 把用例层 PlanDetail 映射为契约响应类型。
func toPlanDetailResponse(d *analysis.PlanDetail) *PlanDetailResponse {
	resp := &PlanDetailResponse{
		PlanID:         d.PlanID,
		AnalysisID:     d.AnalysisID,
		Version:        d.Version,
		Status:         d.Status,
		Source:         d.Source,
		Supersedes:     d.Supersedes,
		ApprovedBy:     d.ApprovedBy,
		ApprovedAt:     d.ApprovedAt,
		FrozenAt:       d.FrozenAt,
		CreatedAt:      &d.CreatedAt,
		DryRun:         nil,
		EditableFields: make([]api.PlanDetailResponseEditableFields, 0),
		Revisions:      make([]PlanRevisionSummary, 0),
	}
	if d.CreatedBy != "" {
		resp.CreatedBy = &d.CreatedBy
	}
	if len(d.Plan) > 0 {
		_ = json.Unmarshal(d.Plan, &resp.Plan)
	}
	// editable_fields：契约枚举（api 生成类型），白名单常量在 analysis 侧
	if len(d.EditableFields) > 0 {
		var fields []string
		if err := json.Unmarshal(d.EditableFields, &fields); err == nil {
			for _, f := range fields {
				resp.EditableFields = append(resp.EditableFields, api.PlanDetailResponseEditableFields(f))
			}
		}
	}
	if d.DryRun != nil {
		resp.DryRun = toPlanDryRunSummary(d.DryRun)
	}
	for _, r := range d.Revisions {
		created := r.CreatedAt
		resp.Revisions = append(resp.Revisions, PlanRevisionSummary{
			Version:   &r.Version,
			Source:    &r.Source,
			CreatedAt: &created,
			Note:      r.Note,
		})
	}
	return resp
}

func toPlanDryRunSummary(d *analysis.PlanDryRunSummary) *PlanDryRunSummary {
	out := &PlanDryRunSummary{
		Status:                 &d.Status,
		Checks:                 make([]PlanDryRunCheck, 0),
		EstimatedPages:         d.EstimatedPages,
		EstimatedDurationSec:   d.EstimatedDurationSec,
		EstimatedLlmCostMicros: d.EstimatedLlmCostMicros,
		SampleYield:            make([]PlanDryRunSampleYield, 0),
	}
	for _, c := range d.Checks {
		out.Checks = append(out.Checks, PlanDryRunCheck{
			CheckID: &c.CheckID,
			Status:  &c.Status,
			Detail:  c.Detail,
		})
	}
	for _, sy := range d.SampleYield {
		q := float32(sy.Quality)
		out.SampleYield = append(out.SampleYield, PlanDryRunSampleYield{
			URL:           &sy.URL,
			MarkdownChars: &sy.MarkdownChars,
			Quality:       &q,
		})
	}
	return out
}

// ── POST /v1/plans/{plan_id}/dry-run（T-P1-23）────────────────────────

// PlanDryRunService 是干跑受理用例层接口（analysis/dryrun.Service 实现）。
type PlanDryRunService interface {
	Accept(ctx analysisCtx, tenantID, planID string, baseVersion *int) (*DryRunAccept, *AnalysisAPIError)
}

// DryRunAccept 是干跑受理结果（契约 202 响应 {plan_id, version, status}）。
type DryRunAccept = dryrun.AcceptRequest

// handleDryRunPlan POST /v1/plans/{plan_id}/dry-run（202 异步受理）。
func handleDryRunPlan(svc PlanDryRunService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := chi.URLParam(r, "plan_id")
		if id == "" {
			WriteError(w, http.StatusBadRequest, ErrInvalidRequest("plan_id 非法", Detail{"field": "plan_id"}), RequestID(r.Context()))
			return
		}
		var baseVersion *int
		if r.Body != nil {
			var body struct {
				BaseVersion *int `json:"base_version"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil && strings.TrimSpace(r.Header.Get("Content-Type")) != "" {
				WriteError(w, http.StatusBadRequest, ErrInvalidRequest("请求体非法", Detail{"reason": "json"}), RequestID(r.Context()))
				return
			}
			baseVersion = body.BaseVersion
		}
		accept, apiErr := svc.Accept(r.Context(), TenantID(r.Context()), id, baseVersion)
		if apiErr != nil {
			ge := asGatewayError(apiErr)
			WriteError(w, ge.Status, ge, RequestID(r.Context()))
			return
		}
		WriteJSON(w, http.StatusAccepted, accept)
	}
}
