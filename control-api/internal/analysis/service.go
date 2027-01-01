// Package analysis — US-1 分析用例层（T-P1-12）。
//
// POST /v1/analyses：URL 校验 + Guard 预检（代理 crawl-runtime，失败关闭）、
// 意图长度与默认意图、options 校验与默认、幂等落库（analyses.idempotency_key
// 唯一约束 (tenant_id, idempotency_key)）、分析创建（status=queued）。
// GET /v1/analyses/{id}：详情（site_profile / latest_plan 摘要 / error）。
// GET /v1/analyses：列表（limit/cursor/status）。
//
// 依赖方向：analysis → guard、platform；analysis 不 import gateway
// （错误类型 APIError/Detail 在 analysis 包内独立声明，gateway 用类型别名
// 桥接；幂等键经 IdempotencyKey 参数传入），故与 gateway 无循环导入。
//
// 错误码与 docs/05 §1.2 对齐：invalid_request / url_rejected_by_guard /
// url_blocked_private_address / url_blocked_redirect / not_found / conflict。
package analysis

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/elianshi/CrawlerService/control-api/internal/analysis/validator"
	"github.com/elianshi/CrawlerService/control-api/internal/guard"
	"github.com/elianshi/CrawlerService/control-api/internal/platform"
)

// Status 分析状态机（docs/05 §2.2）。
const (
	StatusQueued    = "queued"
	StatusAnalyzing = "analyzing"
	StatusReady     = "ready"
	StatusFailed    = "failed"
	StatusCancelled = "cancelled"
)

// DefaultIntent 是未填意图时的默认采集意图（契约：空则默认意图）。
const DefaultIntent = "采集站点全部公开页面，形成可执行采集计划"

// maxIntentLen 是 intent 长度上限（契约 maxLength 2000）。
const maxIntentLen = 2000

// maxPagesLimit / maxLLMBudget 是 options 上限（系统兜底；租户限额 T-P1-13 起）。
const (
	maxPagesLimit = 1_000_000
	maxLLMBudget  = 2_000_000_000 // $0.10 级预算上限（micros）
)

// Querier 是 store.Pool 暴露的最小接口（pgxpool.Pool 满足）。
type Querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// Service 分析用例。
type Service struct {
	pool    Querier
	guard   *guard.Client
	nowFunc func() time.Time
	// events 事件存储（T-P1-26 编辑事件；WithEvents 注入；nil = 直写 task_events）。
	events EventPlanner
	// log 日志（nil 安全；WithEditLogger 注入）。
	log *slog.Logger
	// planSv 计划 schema 复检器（T-P1-26 编辑重校验；WithPlanValidator 注入）。
	planSv *validator.SchemaValidator
}

// NewService 构造服务。
func NewService(pool Querier, gc *guard.Client) *Service {
	return &Service{pool: pool, guard: gc, nowFunc: time.Now}
}

// CreateAnalysisRequest 是 POST /v1/analyses 请求体（契约 CreateAnalysisRequest）。
type CreateAnalysisRequest struct {
	URL     string           `json:"url"`
	Intent  string           `json:"intent,omitempty"`
	Options *AnalysisOptions `json:"options,omitempty"`
}

// AnalysisOptions 是 options 对象（契约 additionalProperties false）。
type AnalysisOptions struct {
	LanguageHints    []string `json:"language_hints,omitempty"`
	MaxPages         *int64   `json:"max_pages,omitempty"`
	MaxLLMCostMicros *int64   `json:"max_llm_cost_micros,omitempty"`
	KnowledgeBaseID  string   `json:"knowledge_base_id,omitempty"`
	KBConnectionID   *string  `json:"kb_connection_id,omitempty"`
	AutoApprove      bool     `json:"auto_approve,omitempty"`
}

// AnalysisCreatedResponse 是 201 响应体（契约 AnalysisCreatedResponse）。
type AnalysisCreatedResponse struct {
	AnalysisID string    `json:"analysis_id"`
	Status     string    `json:"status"`
	CreatedAt  time.Time `json:"created_at"`
	Links      struct {
		Self   string `json:"self"`
		Events string `json:"events"`
	} `json:"links"`
}

// AnalysisDetailResponse 是 GET 响应体（契约 AnalysisDetailResponse）。
type AnalysisDetailResponse struct {
	AnalysisID  string          `json:"analysis_id"`
	Status      string          `json:"status"`
	Input       *InputSummary   `json:"input,omitempty"`
	SiteProfile json.RawMessage `json:"site_profile,omitempty"`
	LatestPlan  *PlanSummary    `json:"latest_plan,omitempty"`
	Error       json.RawMessage `json:"error,omitempty"`
	CreatedAt   time.Time       `json:"created_at"`
}

// InputSummary 详情中的 input。
type InputSummary struct {
	URL    string  `json:"url"`
	Intent *string `json:"intent"`
}

// PlanSummary 是 latest_plan 摘要（完整计划走 GET /v1/plans/{id}）。
type PlanSummary struct {
	PlanID  string `json:"plan_id"`
	Version int    `json:"version"`
	Status  string `json:"status"`
}

// ListEntry 是列表项。
type ListEntry struct {
	AnalysisID string    `json:"analysis_id"`
	Status     string    `json:"status"`
	InputURL   string    `json:"input_url"`
	Intent     *string   `json:"intent"`
	CreatedAt  time.Time `json:"created_at"`
}

// APIError 是 analysis 侧错误类型（与 gateway.APIError 结构一致，
// gateway 经类型别名复用；analysis 不 import gateway 避免循环）。
type APIError struct {
	Status  int
	Code    string
	Message string
	Details []Detail
}

func (e *APIError) Error() string { return fmt.Sprintf("%s: %s", e.Code, e.Message) }

// Detail 错误明细项。
type Detail map[string]any

// NewError 构造 APIError。
func NewError(status int, code, message string, details ...Detail) *APIError {
	return &APIError{Status: status, Code: code, Message: message, Details: details}
}

// errInvalidRequest 400。
func errInvalidRequest(message string, details ...Detail) *APIError {
	return NewError(400, "invalid_request", message, details...)
}

// errNotFound 404。
func errNotFound(message string, details ...Detail) *APIError {
	return NewError(404, "not_found", message, details...)
}

// errConflict 409。
func errConflict(code, message string, details ...Detail) *APIError {
	return NewError(409, code, message, details...)
}

// errInternal 500。
func errInternal(message string) *APIError {
	return NewError(500, "internal_error", message)
}

// Create 处理 POST /v1/analyses（幂等由中间件层 IdempotencyMiddleware 负责；
// 此处 idempotency_key 落库供跨进程重放与审计）。
// idemKey 为 Idempotency-Key 头（空则不参与唯一约束）。
func (s *Service) Create(ctx context.Context, tenantID, idemKey string, req CreateAnalysisRequest) (*AnalysisCreatedResponse, *APIError) {
	// 1) URL 语法校验（Go 侧最小校验；Guard 语义在 runtime 侧权威）
	raw := strings.TrimSpace(req.URL)
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil, errInvalidRequest("url 非法", Detail{"field": "url"})
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, errInvalidRequest("url 协议仅支持 http/https", Detail{"field": "url", "scheme": u.Scheme})
	}
	normalized := strings.TrimRight(u.String(), "/")

	// 2) Guard 预检（代理 crawl-runtime；失败关闭：网络/服务错误 → 500，
	//    拒绝按原因码映射 400）
	if s.guard != nil {
		rej, _, gerr := s.guard.Check(ctx, normalized)
		if gerr != nil {
			return nil, errInternal("guard 预检不可用")
		}
		if rej != nil {
			switch rej.Code {
			case "url_blocked_private_address", "url_blocked_redirect", "url_rejected_by_guard":
				return nil, NewError(400, rej.Code, rej.Message, Detail{"field": "url", "url": normalized})
			default:
				return nil, errInvalidRequest(rej.Message, Detail{"field": "url", "code": rej.Code})
			}
		}
	}

	// 3) 意图：长度校验 + 默认意图
	intent := strings.TrimSpace(req.Intent)
	if len(intent) > maxIntentLen {
		return nil, errInvalidRequest("intent 超长（≤2000）", Detail{"field": "intent", "max": maxIntentLen})
	}
	if intent == "" {
		intent = DefaultIntent
	}

	// 4) options 校验
	optsJSON := json.RawMessage("{}")
	if req.Options != nil {
		o := req.Options
		if o.MaxPages != nil && (*o.MaxPages < 1 || *o.MaxPages > maxPagesLimit) {
			return nil, errInvalidRequest("max_pages 超出范围（1–1000000）", Detail{"field": "options.max_pages"})
		}
		if o.MaxLLMCostMicros != nil && (*o.MaxLLMCostMicros < 0 || *o.MaxLLMCostMicros > maxLLMBudget) {
			return nil, errInvalidRequest("max_llm_cost_micros 超出范围（0–2000000000）",
				Detail{"field": "options.max_llm_cost_micros"})
		}
		b, err := json.Marshal(o)
		if err != nil {
			return nil, errInternal("options 序列化")
		}
		optsJSON = b
	}

	// 5) 落库（analyses.idempotency_key 唯一约束 (tenant_id, idempotency_key)；
	//    空串 → NULL（不参与唯一约束））
	id := platform.NewID("an")
	now := s.nowFunc()
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO control.analyses (id, tenant_id, input_url, normalized_url, intent, options, status, idempotency_key, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, NULLIF($8, ''), $9)`,
		id, tenantID, raw, normalized, intent, optsJSON, StatusQueued, idemKey, now); err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return nil, errConflict("idempotency_key_conflict", "idempotency_key 冲突", Detail{"field": "idempotency_key"})
		}
		return nil, errInternal("创建分析失败: " + err.Error())
	}

	out := &AnalysisCreatedResponse{
		AnalysisID: id,
		Status:     StatusQueued,
		CreatedAt:  now,
	}
	out.Links.Self = "/v1/analyses/" + id
	out.Links.Events = "/v1/analyses/" + id + "/events"
	return out, nil
}

// Get 处理 GET /v1/analyses/{id}（租户隔离；无行 → not_found）。
func (s *Service) Get(ctx context.Context, tenantID, analysisID string) (*AnalysisDetailResponse, *APIError) {
	var (
		status      string
		inputURL    string
		intent      *string
		errorJSON   []byte
		createdAt   time.Time
		profileJSON []byte
		planID      string
		planVersion int
		planStatus  string
	)
	row := s.pool.QueryRow(ctx, `
		SELECT a.status, a.input_url, a.intent, a.error, a.created_at,
		       sp.profile,
		       COALESCE(cp.id, ''), COALESCE(cp.version, 0), COALESCE(cp.status, '')
		FROM control.analyses a
		LEFT JOIN control.site_profiles sp ON sp.analysis_id = a.id
		LEFT JOIN LATERAL (
			SELECT id, version, status FROM control.crawl_plans
			WHERE analysis_id = a.id ORDER BY version DESC LIMIT 1
		) cp ON true
		WHERE a.id = $1 AND a.tenant_id = $2`, analysisID, tenantID)
	if err := row.Scan(&status, &inputURL, &intent, &errorJSON, &createdAt,
		&profileJSON, &planID, &planVersion, &planStatus); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, errNotFound("analysis_not_found", Detail{"analysis_id": analysisID})
		}
		return nil, errInternal("查询分析失败")
	}

	out := &AnalysisDetailResponse{
		AnalysisID: analysisID,
		Status:     status,
		Input:      &InputSummary{URL: inputURL, Intent: intent},
		CreatedAt:  createdAt,
	}
	if len(profileJSON) > 0 {
		out.SiteProfile = json.RawMessage(profileJSON)
	}
	if planID != "" {
		out.LatestPlan = &PlanSummary{PlanID: planID, Version: planVersion, Status: planStatus}
	}
	if len(errorJSON) > 0 {
		out.Error = json.RawMessage(errorJSON)
	}
	return out, nil
}

// List 处理 GET /v1/analyses（limit/cursor/status；cursor = RFC3339 created_at）。
func (s *Service) List(ctx context.Context, tenantID string, limit int, cursor, statusFilter string) ([]ListEntry, string, *APIError) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	where := []string{"a.tenant_id = $1"}
	args := []any{tenantID}
	if statusFilter != "" {
		args = append(args, statusFilter)
		where = append(where, fmt.Sprintf("a.status = $%d", len(args)))
	}
	if cursor != "" {
		args = append(args, cursor)
		where = append(where, fmt.Sprintf("a.created_at < $%d", len(args)))
	}
	args = append(args, limit+1)
	q := fmt.Sprintf(`
		SELECT a.id, a.status, a.input_url, a.intent, a.created_at
		FROM control.analyses a
		WHERE %s
		ORDER BY a.created_at DESC
		LIMIT $%d`, strings.Join(where, " AND "), len(args))

	rows, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, "", errInternal("列表查询失败")
	}
	defer rows.Close()

	var items []ListEntry
	var nextCursor string
	for rows.Next() {
		var it ListEntry
		if err := rows.Scan(&it.AnalysisID, &it.Status, &it.InputURL, &it.Intent, &it.CreatedAt); err != nil {
			return nil, "", errInternal("列表扫描失败")
		}
		items = append(items, it)
	}
	if len(items) == limit+1 {
		// 多取一行探测下一页：截断并给出 cursor
		items = items[:limit]
		nextCursor = items[limit-1].CreatedAt.Format(time.RFC3339Nano)
	}
	return items, nextCursor, nil
}
