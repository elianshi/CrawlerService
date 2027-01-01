// impls.go — MCP 工具实现与参数映射（T-P1-29）。
//
// 每个工具：checkScope（required_scopes 门禁）+ call（arguments → 用例层
// 请求体映射 → 调 service 方法）。用例层 = REST 同一 Service
// （analysis.Service / dryrun.Service，main.go 复用既有实例，不新建）。
//
// 参数映射（tools.json input_schema 为准，jsonschema v5 校验后映射）：
//
//	analyze_site   {url, intent?, idempotency_key?, options?} → CreateAnalysisRequest
//	               （options 键名与 REST options 一致——透传）；
//	               idempotency_key 同 REST Idempotency-Key 头语义（幂等落库）。
//	get_analysis   {analysis_id} → analysisSvc.Get
//	get_plan       {plan_id, version?} → analysisSvc.GetPlan（version: int 或
//	               "latest"/缺省 → 最大版本）
//	edit_plan      {plan_id, base_version, note?, edits[]} → EditPlanRequest
//	               （edits 项 {op,path,value?} → analysis.EditItem；value
//	               任意 JSON——json.Marshal 透传 RawMessage）
//	dry_run_plan   {plan_id, base_version?} → dryRun.Accept
//	approve_plan   {plan_id, base_version, confirm, note?} → ApprovePlan
//	               （confirm 必 true——schema const true 校验 + 兜底 403；
//	               scope mcp:approve + WithScopeOK 注入；事件 channel=mcp
//	               ——WithChannel）
//
// 审计：每个 tools/call 成功后记 audit_log（action=mcp.<tool>、
// subject_kind/subject_id 按工具、details 含 arguments 摘要 + channel=mcp
// + request_id）——MCP 面单独审计行（与用例层 plan.* 审计并存：REST 审计
// 记动作本身，MCP 审计记「哪个工具经哪个面调用」；P1 量小全记，P2 可收敛
// 为写操作）。审计行由 mcp.go handleToolsCall 经 analysis.Service 的
// WithMCPU Auditor 注入落库（见 audit.go）。
package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/elianshi/CrawlerService/control-api/internal/analysis"
	"github.com/elianshi/CrawlerService/control-api/internal/analysis/dryrun"
)

// apiError 别名（与 mcp.go 共用）。
type apiError = analysis.APIError

// impl 是单个工具的运行时形态。
type impl struct {
	// name 工具名（tools.json name）。
	name string
	// scopes 所需 scopes（tools.json required_scopes）。
	scopes []string
	// schema input_schema 原文（jsonschema v5 编译用）。
	schema json.RawMessage
	// owner 注册表（call 经 im 调 service——method 值接收）。
	owner *impls
	// call 执行工具（r 提供鉴权 ctx；返回工具 result 或错误）。
	call func(r *http.Request, args map[string]any) (any, *apiError)
	// audit 审计信息（action=mcp.<tool> 由 mcp.go auditToolCall 统一拼）。
	audit auditInfo
}

// auditInfo 是审计行构造输入。
type auditInfo struct {
	// subjectKind audit_log.subject_kind（analysis|crawl_plan）。
	subjectKind string
	// subjectID 从 arguments 提取 subject_id。
	subjectID func(args map[string]any) string
}

// impls 是 6 工具注册表（analyses/plans 共用 analysis.Service；dryRuns
// 为 dryrun.Service）。
type impls struct {
	analyses  *analysis.Service
	plans     *analysis.Service
	dryRuns   *dryrun.Service
	byNameMap map[string]*impl
}

// NewImpls 构造 6 工具注册表（三 service 非 nil；analysis.Service 同时
// 承担 analyses/plans 用例层——REST 亦如此）。
func NewImpls(analysesSvc *analysis.Service, dryRunSvc *dryrun.Service) (*impls, error) {
	tools, err := LoadTools()
	if err != nil {
		return nil, err
	}
	tm := make(map[string]Tool, len(tools.Tools))
	for _, t := range tools.Tools {
		tm[t.Name] = t
	}
	im := &impls{analyses: analysesSvc, plans: analysesSvc, dryRuns: dryRunSvc}
	defs := []struct {
		name  string
		call  func(r *http.Request, args map[string]any) (any, *apiError)
		audit auditInfo
	}{
		{"analyze_site", im.callAnalyzeSite, auditInfo{subjectKind: "analysis", subjectID: func(a map[string]any) string {
			return strArg(a, "url")
		}}},
		{"get_analysis", im.callGetAnalysis, auditInfo{subjectKind: "analysis", subjectID: func(a map[string]any) string {
			return strArg(a, "analysis_id")
		}}},
		{"get_plan", im.callGetPlan, auditInfo{subjectKind: "crawl_plan", subjectID: func(a map[string]any) string {
			return strArg(a, "plan_id")
		}}},
		{"edit_plan", im.callEditPlan, auditInfo{subjectKind: "crawl_plan", subjectID: func(a map[string]any) string {
			return strArg(a, "plan_id")
		}}},
		{"dry_run_plan", im.callDryRunPlan, auditInfo{subjectKind: "crawl_plan", subjectID: func(a map[string]any) string {
			return strArg(a, "plan_id")
		}}},
		{"approve_plan", im.callApprovePlan, auditInfo{subjectKind: "crawl_plan", subjectID: func(a map[string]any) string {
			return strArg(a, "plan_id")
		}}},
	}
	m := make(map[string]*impl, len(defs))
	for _, d := range defs {
		t, ok := tm[d.name]
		if !ok {
			return nil, fmt.Errorf("mcp: tools.json 缺工具 %s", d.name)
		}
		m[d.name] = &impl{
			name:   d.name,
			scopes: t.RequiredScopes,
			schema: t.InputSchema,
			owner:  im,
			call:   d.call,
			audit:  d.audit,
		}
	}
	im.byNameMap = m
	return im, nil
}

// byName 查工具实现。
func (im *impls) byName(name string) (*impl, bool) {
	d, ok := im.byNameMap[name]
	return d, ok
}

// RegistryNames 返回注册表工具名集合（合同对拍测试断言 tools/list ==
// tools.json == 注册表三方一致）。
func (im *impls) RegistryNames() map[string]bool {
	out := make(map[string]bool, len(im.byNameMap))
	for name := range im.byNameMap {
		out[name] = true
	}
	return out
}

// checkScope 门禁：principal 须有所需全部 scopes（缺 → 403 forbidden；
// 信封 code 同 REST RequireScope）。
func (d *impl) checkScope(ctx context.Context) *apiError {
	p := principalFrom(ctx)
	for _, sc := range d.scopes {
		if p == nil || !p.HasScope(sc) {
			return analysis.NewError(http.StatusForbidden, "forbidden",
				"missing scope "+sc, analysis.Detail{"required_scope": sc})
		}
	}
	return nil
}

// ── 工具实现 ─────────────────────────────────────────────────────────

func (im *impls) callAnalyzeSite(r *http.Request, args map[string]any) (any, *apiError) {
	req := analysis.CreateAnalysisRequest{
		URL:    strArg(args, "url"),
		Intent: strArg(args, "intent"),
	}
	if o := objArg(args, "options"); o != nil {
		b, _ := json.Marshal(o)
		var opts analysis.AnalysisOptions
		if err := json.Unmarshal(b, &opts); err != nil {
			return nil, analysis.NewError(400, "invalid_request", "options 非法", analysis.Detail{"reason": "options"})
		}
		req.Options = &opts
	}
	idem := strArg(args, "idempotency_key")
	out, apiErr := im.analyses.Create(r.Context(), tenantFrom(r.Context()), idem, req)
	if apiErr != nil {
		return nil, apiErr
	}
	return out, nil
}

func (im *impls) callGetAnalysis(r *http.Request, args map[string]any) (any, *apiError) {
	return im.analyses.Get(r.Context(), tenantFrom(r.Context()), strArg(args, "analysis_id"))
}

func (im *impls) callGetPlan(r *http.Request, args map[string]any) (any, *apiError) {
	var ver *int
	if v, ok := args["version"]; ok && v != nil {
		switch n := v.(type) {
		case float64:
			iv := int(n)
			ver = &iv
		case string:
			if n == "latest" || n == "" {
				ver = nil // 最大版本
			} else if i, err := atoi(n); err == nil {
				ver = &i
			}
		}
	}
	return im.plans.GetPlan(r.Context(), tenantFrom(r.Context()), strArg(args, "plan_id"), ver)
}

func (im *impls) callEditPlan(r *http.Request, args map[string]any) (any, *apiError) {
	req, apiErr := editRequestFrom(args)
	if apiErr != nil {
		return nil, apiErr
	}
	ctx := r.Context()
	ctx = analysis.WithEditActor(ctx, actorFrom(ctx))
	ctx = analysis.WithRequestID(ctx, requestIDFrom(ctx))
	return im.plans.EditPlan(ctx, tenantFrom(ctx), strArg(args, "plan_id"), *req)
}

// editRequestFrom 把 arguments 映射为 EditPlanRequest（edits 项
// {op,path,value?}；value 为任意 JSON——json.Marshal 透传 RawMessage）。
func editRequestFrom(args map[string]any) (*analysis.EditPlanRequest, *apiError) {
	req := &analysis.EditPlanRequest{}
	if v, ok := args["base_version"].(float64); ok {
		req.BaseVersion = int(v)
	}
	if n := strArg(args, "note"); n != "" {
		req.Note = &n
	}
	editsRaw, _ := args["edits"].([]any)
	for _, e := range editsRaw {
		em, ok := e.(map[string]any)
		if !ok {
			continue
		}
		item := analysis.EditItem{
			Op:   analysis.EditOp(strArg(em, "op")),
			Path: strArg(em, "path"),
		}
		if v, ok := em["value"]; ok {
			b, err := json.Marshal(v)
			if err != nil {
				return nil, analysis.NewError(400, "invalid_request", "edits.value 非法")
			}
			item.Value = b
		}
		req.Edits = append(req.Edits, item)
	}
	return req, nil
}

func (im *impls) callDryRunPlan(r *http.Request, args map[string]any) (any, *apiError) {
	var ver *int
	if v, ok := args["base_version"].(float64); ok {
		iv := int(v)
		ver = &iv
	}
	return im.dryRuns.Accept(r.Context(), tenantFrom(r.Context()), strArg(args, "plan_id"), ver)
}

func (im *impls) callApprovePlan(r *http.Request, args map[string]any) (any, *apiError) {
	// confirm 必 true（schema const true 校验后兜底——缺/false → 403
	// forbidden「需人工确认」，与 scope 缺失同域）。
	if c, _ := args["confirm"].(bool); !c {
		return nil, analysis.NewError(http.StatusForbidden, "forbidden",
			"approve_plan 需 confirm:true（人工确认）", analysis.Detail{"tool": "approve_plan"})
	}
	req := analysis.ApprovePlanRequest{
		BaseVersion: int(float64Arg(args, "base_version")),
	}
	if n := strArg(args, "note"); n != "" {
		req.Note = &n
	}
	ctx := r.Context()
	ctx = analysis.WithEditActor(ctx, actorFrom(ctx))
	ctx = analysis.WithRequestID(ctx, requestIDFrom(ctx))
	ctx = analysis.WithScopeOK(ctx, true)
	ctx = analysis.WithChannel(ctx, "mcp")
	return im.plans.ApprovePlan(ctx, tenantFrom(ctx), strArg(args, "plan_id"), req)
}

// ── 审计行组装 ───────────────────────────────────────────────────────

// BuildAuditArgs 组装审计 details：arguments 摘要 + channel=mcp +
// request_id（mcp.go auditToolCall 调用；analysis.MCPUauditInfo 落库）。
func BuildAuditArgs(args map[string]any, requestID string) map[string]any {
	details := AuditArgs(args)
	details["channel"] = "mcp"
	if requestID != "" {
		details["request_id"] = requestID
	}
	return details
}

// AuditArgs 审计 details 摘要：arguments 键值截断（字符串 >64 截断、
// 数组 >3 项截断、对象只留键）——防 audit_log details 膨胀。
func AuditArgs(args map[string]any) map[string]any {
	out := make(map[string]any, len(args))
	for k, v := range args {
		out[k] = summarizeArg(v)
	}
	return out
}

func summarizeArg(v any) any {
	switch x := v.(type) {
	case string:
		if len(x) > 64 {
			return x[:64] + "…"
		}
		return x
	case []any:
		if len(x) > 3 {
			return []any{x[0], x[1], x[2], fmt.Sprintf("…+%d", len(x)-3)}
		}
		return x
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		return map[string]any{"keys": keys}
	default:
		return v
	}
}

// ── 上下文注入（gateway 调用；mcp 包不 import gateway 避免循环）──────

type (
	ctxPrincipalKey struct{}
	ctxTenantKey    struct{}
	ctxRequestKey   struct{}
)

// WithPrincipal 注入 principal（tenant/key_id/scopes；scope 门禁用）。
func WithPrincipal(ctx context.Context, tenantID, keyID string, scopes []string) context.Context {
	return context.WithValue(ctx, ctxPrincipalKey{},
		&principalLike{TenantID: tenantID, KeyID: keyID, Scopes: scopes})
}

// WithTenantRequest 注入 tenant_id + request_id。
func WithTenantRequest(ctx context.Context, tenantID, requestID string) context.Context {
	ctx = context.WithValue(ctx, ctxTenantKey{}, tenantID)
	return context.WithValue(ctx, ctxRequestKey{}, requestID)
}

// principalLike 是 Principal 的 mcp 包视图（HasScope 同形）。
type principalLike struct {
	TenantID string
	KeyID    string
	Scopes   []string
}

// HasScope 报告是否有所需 scope。
func (p *principalLike) HasScope(scope string) bool {
	for _, s := range p.Scopes {
		if s == scope {
			return true
		}
	}
	return false
}

func principalFrom(ctx context.Context) *principalLike {
	if p, ok := ctx.Value(ctxPrincipalKey{}).(*principalLike); ok {
		return p
	}
	return nil
}

func tenantFrom(ctx context.Context) string {
	if t, _ := ctx.Value(ctxTenantKey{}).(string); t != "" {
		return t
	}
	return ""
}

func actorFrom(ctx context.Context) string {
	if p := principalFrom(ctx); p != nil {
		return p.KeyID
	}
	return ""
}

func requestIDFrom(ctx context.Context) string {
	if rid, _ := ctx.Value(ctxRequestKey{}).(string); rid != "" {
		return rid
	}
	return ""
}

// ── 小工具 ───────────────────────────────────────────────────────────

func strArg(args map[string]any, key string) string {
	if v, ok := args[key].(string); ok {
		return v
	}
	return ""
}

func objArg(args map[string]any, key string) map[string]any {
	if v, ok := args[key].(map[string]any); ok {
		return v
	}
	return nil
}

func float64Arg(args map[string]any, key string) float64 {
	if v, ok := args[key].(float64); ok {
		return v
	}
	return 0
}

func atoi(s string) (int, error) {
	var n int
	_, err := fmt.Sscanf(s, "%d", &n)
	return n, err
}
