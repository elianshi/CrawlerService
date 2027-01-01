// plan.go — US-2 计划详情用例层（T-P1-20）。
//
// GET /v1/plans/{plan_id}?version=latest（默认 latest）：元数据 + 完整计划
// （plan_json 即契约 CrawlPlan）+ dry_run 摘要 + editable_fields + revisions 摘要。
// version=latest → 最大 version 行；显式 version → 该行；不存在或跨租户 → 404。
//
// 响应结构以契约为准（gateway 侧自定义响应类型，见 gateway/plans.go；
// 本包只出数据，api.CrawlPlan / 枚举由 gateway 映射）。
// dry_run：P1 尚无 dry_runs 行（T-P1-23 才写）→ DryRun 为 nil；
// revisions：plan_revisions 按 plan 聚合摘要（T-P1-26 才写行，空数组正常）。
package analysis

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// PlanDryRunStatus 干跑状态（dry_runs.status 枚举）。
const (
	DryRunStatusRunning = "running"
	DryRunStatusPassed  = "passed"
	DryRunStatusFailed  = "failed"
)

// PlanDryRunCheck 干跑检查项（契约 PlanDetailResponse.dry_run.checks）。
type PlanDryRunCheck struct {
	CheckID string  `json:"check_id"`
	Status  string  `json:"status"`
	Detail  *string `json:"detail"`
}

// PlanDryRunSampleYield 干跑抽样产出评估项。
type PlanDryRunSampleYield struct {
	URL           string  `json:"url"`
	MarkdownChars int     `json:"markdown_chars"`
	Quality       float64 `json:"quality"`
}

// PlanDryRunSummary 干跑摘要（契约 PlanDetailResponse.dry_run；T-P1-23 填值）。
type PlanDryRunSummary struct {
	Status                 string                  `json:"status"`
	Checks                 []PlanDryRunCheck       `json:"checks"`
	EstimatedPages         *int                    `json:"estimated_pages"`
	EstimatedDurationSec   *int                    `json:"estimated_duration_sec"`
	EstimatedLlmCostMicros *int64                  `json:"estimated_llm_cost_micros"`
	SampleYield            []PlanDryRunSampleYield `json:"sample_yield"`
}

// PlanRevisionSummary 修订摘要项（完整 diff 走 GET /v1/plans/{id}/revisions，T-P1-26）。
type PlanRevisionSummary struct {
	Version   int       `json:"version"`
	Source    string    `json:"source"`
	CreatedAt time.Time `json:"created_at"`
	Note      *string   `json:"note"`
}

// PlanDetail 是 GET /v1/plans/{plan_id} 的用例层输出（字段与契约
// PlanDetailResponse 一一对应；Status/Source 为强类型字符串）。
type PlanDetail struct {
	PlanID         string                `json:"plan_id"`
	AnalysisID     string                `json:"analysis_id"`
	Version        int                   `json:"version"`
	Status         string                `json:"status"`
	Source         string                `json:"source"`
	Supersedes     *int                  `json:"supersedes"`
	CreatedBy      string                `json:"created_by"`
	ApprovedBy     *string               `json:"approved_by"`
	ApprovedAt     *time.Time            `json:"approved_at"`
	FrozenAt       *time.Time            `json:"frozen_at"`
	CreatedAt      time.Time             `json:"created_at"`
	Plan           json.RawMessage       `json:"plan"`
	DryRun         *PlanDryRunSummary    `json:"dry_run"`
	EditableFields json.RawMessage       `json:"editable_fields"`
	Revisions      []PlanRevisionSummary `json:"revisions"`
}

// GetPlan 处理 GET /v1/plans/{plan_id}（租户隔离；version 为 nil 时取最大版本）。
// 跨租户或不存在 → 404 plan_not_found（Detail 带 plan_id）。
func (s *Service) GetPlan(ctx context.Context, tenantID, planID string, version *int) (*PlanDetail, *APIError) {
	if planID == "" {
		return nil, errInvalidRequest("plan_id 非法", Detail{"field": "plan_id"})
	}
	if version != nil && *version < 1 {
		return nil, errInvalidRequest("version 非法（≥1 或 latest）", Detail{"field": "version"})
	}

	// 1) 元数据 + plan_json
	var (
		analysisID string
		ver        int
		status     string
		source     string
		supersedes *int
		createdBy  string
		approvedBy *string
		approvedAt *time.Time
		frozenAt   *time.Time
		createdAt  time.Time
		planJSON   []byte
	)
	where := "p.id = $1 AND p.tenant_id = $2"
	args := []any{planID, tenantID}
	if version != nil {
		where += " AND p.version = $3"
		args = append(args, *version)
	}
	row := s.pool.QueryRow(ctx, `
		SELECT p.analysis_id, p.version, p.status, p.source, p.supersedes,
		       p.created_by, p.approved_by, p.approved_at, p.frozen_at, p.created_at, p.plan_json
		FROM control.crawl_plans p
		WHERE `+where, args...)
	err := row.Scan(&analysisID, &ver, &status, &source, &supersedes,
		&createdBy, &approvedBy, &approvedAt, &frozenAt, &createdAt, &planJSON)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, errNotFound("plan_not_found", Detail{"plan_id": planID})
		}
		return nil, errInternal("查询计划失败")
	}
	out := &PlanDetail{
		PlanID:         planID,
		AnalysisID:     analysisID,
		Version:        ver,
		Status:         status,
		Source:         source,
		Supersedes:     supersedes,
		CreatedBy:      createdBy,
		ApprovedBy:     approvedBy,
		ApprovedAt:     approvedAt,
		FrozenAt:       frozenAt,
		CreatedAt:      createdAt,
		Plan:           json.RawMessage(planJSON),
		EditableFields: MarshalEditableFields(),
	}

	// 2) dry_run 摘要（最新一次；无行 → nil，T-P1-23 起有值）
	dr, derr := s.queryDryRun(ctx, planID, ver)
	if derr != nil {
		return nil, derr
	}
	out.DryRun = dr

	// 3) revisions 摘要（按 version 降序；完整 diff 走 T-P1-26 接口）
	revs, rerr := s.queryPlanRevisions(ctx, planID)
	if rerr != nil {
		return nil, rerr
	}
	out.Revisions = revs
	return out, nil
}

// queryDryRun 取该 plan+version 的 dry_runs 行（最新一次；无行 → nil）。
func (s *Service) queryDryRun(ctx context.Context, planID string, ver int) (*PlanDryRunSummary, *APIError) {
	var (
		status    string
		checks    []byte
		estPages  *int
		estDur    *int
		estCost   *int64
		sampleYld []byte
	)
	row := s.pool.QueryRow(ctx, `
		SELECT status, checks, estimated_pages, estimated_duration_sec,
		       estimated_llm_cost_micros, sample_yield
		FROM control.dry_runs
		WHERE plan_id = $1 AND plan_version = $2
		ORDER BY created_at DESC
		LIMIT 1`, planID, ver)
	err := row.Scan(&status, &checks, &estPages, &estDur, &estCost, &sampleYld)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, errInternal("查询干跑失败")
	}
	summary := &PlanDryRunSummary{
		Status:                 status,
		Checks:                 []PlanDryRunCheck{},
		EstimatedPages:         estPages,
		EstimatedDurationSec:   estDur,
		EstimatedLlmCostMicros: estCost,
		SampleYield:            []PlanDryRunSampleYield{},
	}
	if len(checks) > 0 {
		if err := json.Unmarshal(checks, &summary.Checks); err != nil {
			return nil, errInternal("干跑 checks 解析")
		}
	}
	if len(sampleYld) > 0 {
		if err := json.Unmarshal(sampleYld, &summary.SampleYield); err != nil {
			return nil, errInternal("干跑 sample_yield 解析")
		}
	}
	return summary, nil
}

// queryPlanRevisions 取修订摘要（version 降序；T-P1-26 前为空）。
func (s *Service) queryPlanRevisions(ctx context.Context, planID string) ([]PlanRevisionSummary, *APIError) {
	rows, err := s.pool.Query(ctx, `
		SELECT version, source, created_at, note
		FROM control.plan_revisions
		WHERE plan_id = $1
		ORDER BY version DESC`, planID)
	if err != nil {
		return nil, errInternal("查询修订摘要失败")
	}
	defer rows.Close()

	var out []PlanRevisionSummary
	for rows.Next() {
		var r PlanRevisionSummary
		if err := rows.Scan(&r.Version, &r.Source, &r.CreatedAt, &r.Note); err != nil {
			return nil, errInternal("修订摘要扫描失败")
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, errInternal("修订摘要迭代失败")
	}
	if out == nil {
		out = []PlanRevisionSummary{}
	}
	return out, nil
}
