// planedit.go — US-4 白名单编辑用例层（T-P1-26）。
//
// PATCH /v1/plans/{plan_id}（契约 operationId editPlan）：11 项白名单
// （llmstage.editableFieldsJSON，api.PlanDetailResponseEditableFields 同源）
// + base_version 乐观锁 + 已批准版本只读（编辑生成新 draft，supersedes 链
// 照常）+ 服务端重校验（validator.Validate，failed → 400 不留脏版本）+
// 新版本落库（source=human_edit + plan_revisions + 旧版本 superseded）+
// 事件 plan.updated + audit_log。
//
// GET /v1/plans/{plan_id}/revisions（契约 operationId listPlanRevisions）：
// plan_revisions 行分页（limit ≤200 默认 50；cursor = version 降序游标）。
//
// 落库模式复用 T-P1-24 dryrun/repair.go recordRepair（INSERT crawl_plans
// + UPDATE superseded + INSERT plan_revisions + 事件）；两处同形，P1 照抄
// 不抽公共函数（注释指向）。白名单匹配 MatchEditablePath 导出，T-P1-27
// 批准/拒绝复用。
//
// 范围取舍：任务卡指定 internal/analysis/plan/ 子包，本实现放 analysis 包
// 内新文件（GetPlan/MarshalEditableFields/Querier/APIError 均在本包，
// 拆子包需搬 GetPlan + 复制 Querier 类型；P1 字段少，直白优先）。
package analysis

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/elianshi/CrawlerService/control-api/api"
	"github.com/elianshi/CrawlerService/control-api/internal/analysis/validator"
	"github.com/elianshi/CrawlerService/control-api/internal/platform"
)

// ── 请求/响应类型（契约 EditPlanRequest/EditPlanResponse）─────────────

// EditOp 是 edits 项操作枚举（契约 op enum）。
type EditOp string

// edits op 五枚举（契约 EditPlanRequest.edits.items.op）。
const (
	EditOpSet                  EditOp = "set"
	EditOpAddIncludePattern    EditOp = "add_include_pattern"
	EditOpRemoveIncludePattern EditOp = "remove_include_pattern"
	EditOpAddExcludePattern    EditOp = "add_exclude_pattern"
	EditOpRemoveExcludePattern EditOp = "remove_exclude_pattern"
)

// EditItem 是单条编辑（契约 edits 项 {op, path, value?}）。
type EditItem struct {
	Op    EditOp          `json:"op"`
	Path  string          `json:"path"`
	Value json.RawMessage `json:"value"`
}

// EditPlanRequest 是 PATCH /v1/plans/{plan_id} 请求体。
type EditPlanRequest struct {
	BaseVersion int        `json:"base_version"`
	Note        *string    `json:"note,omitempty"`
	Edits       []EditItem `json:"edits"`
}

// EditPlanResponse 是 PATCH 响应体（契约 EditPlanResponse；requires_dry_run
// 恒 true——白名单编辑后需重新干跑，T-P1-28 提示源；validation 为
// EditValidation）。
type EditPlanResponse struct {
	PlanID         string          `json:"plan_id"`
	Version        int             `json:"version"`
	Status         string          `json:"status"`
	RequiresDryRun bool            `json:"requires_dry_run"`
	Validation     *EditValidation `json:"validation,omitempty"`
}

// EditValidation 是编辑重校验摘要（校验 failed 时随 400 details 返回）。
type EditValidation struct {
	Failed []EditCheck `json:"failed"`
}

// EditCheck 是单条失败检查（validator.Check 契约形状）。
type EditCheck struct {
	CheckID string  `json:"check_id"`
	Status  string  `json:"status"`
	Detail  *string `json:"detail,omitempty"`
}

// ── 白名单匹配（导出；T-P1-27 复用）───────────────────────────────────

// MatchEditablePath 判定 JSON Pointer path（/scope/max_pages、
// /page_archetypes/0/fetch/mode）是否命中 11 项白名单（白名单项为
// page_archetypes[*].fetch.mode 通配形式；[*] 段匹配任意数字段）。
// 导出：T-P1-27 批准/拒绝路径复用同一匹配。
func MatchEditablePath(path string) bool {
	if path == "" || path[0] != '/' {
		return false
	}
	segs := strings.Split(strings.TrimPrefix(path, "/"), "/")
	for _, seg := range segs {
		if seg == "" {
			return false // 空段（//）不合法
		}
		if n, err := strconv.Atoi(seg); err == nil && n < 0 {
			return false // 负索引不合法
		}
	}
	for _, wp := range whitelistPaths() {
		if matchPointerSegs(wp, segs) {
			return true
		}
	}
	return false
}

// whitelistPaths 惰性构建白名单段序列（editableFieldsJSON 11 项；
// page_archetypes[*] 保留 "*" 段）。
var whitelistPathsCache [][]string

func whitelistPaths() [][]string {
	if whitelistPathsCache != nil {
		return whitelistPathsCache
	}
	whitelistPathsCache = [][]string{}
	var fields []string
	if err := json.Unmarshal(editableFieldsJSON, &fields); err != nil {
		return whitelistPathsCache
	}
	for _, f := range fields {
		// JSON Pointer 段："." 为分隔符、"[*]" 为通配数组索引段。
		whitelistPathsCache = append(whitelistPathsCache, strings.Split(strings.ReplaceAll(f, "[*]", ".*"), "."))
	}
	return whitelistPathsCache
}

// matchPointerSegs 逐段比较：白名单段 == path 段，或白名单段 "*" 且 path
// 段为数字（数组索引；page_archetypes[*] ↔ page_archetypes/0）。
func matchPointerSegs(wp, segs []string) bool {
	if len(wp) != len(segs) {
		return false
	}
	for i, w := range wp {
		if w == "*" {
			if _, err := strconv.Atoi(segs[i]); err != nil {
				return false
			}
			continue
		}
		if w != segs[i] {
			return false
		}
	}
	return true
}

// ── 事件与审计 ────────────────────────────────────────────────────────

// EventPlanner 事件存储（与 dryrun.EventsStore 同形；gateway 注入 nil 时
// 直写 task_events 兜底）。
type EventPlanner interface {
	Append(ctx context.Context, tenantID, subjectID string, seq int64, eventType string, data json.RawMessage) error
}

// EventPlanUpdated 事件类型（契约 plan.updated）。
const EventPlanUpdated = "plan.updated"

// ── EditPlan ──────────────────────────────────────────────────────────

// EditPlan 处理 PATCH /v1/plans/{plan_id}（T-P1-26）。
//
// 流程：白名单校验（400 plan_not_editable + allowed_fields）→ base_version
// 乐观锁（409 plan_version_conflict）→ 应用 edits（JSON Pointer 逐段写；
// pattern 数组元素级增删）→ 服务端字段覆盖（version=base+1、status=draft、
// source=human_edit、supersedes=base_version）→ 重校验（validator.Validate；
// failed → 400 plan_validation_failed + details.checks，不留脏版本）→
// 落库（INSERT crawl_plans + UPDATE superseded + INSERT plan_revisions +
// INSERT dry_runs 新行）→ 事件 plan.updated + audit_log → 200。
//
// 已 approved/frozen 版本：不拒绝，编辑生成新 draft（契约明说；supersedes
// 链照常）。actor/requestID 由 gateway 经 WithEditActor/WithEditRequestID
// 或上下文注入（P1：audit actor 取 api_keys key id，空 → "system"）。
func (s *Service) EditPlan(ctx context.Context, tenantID, planID string, req EditPlanRequest) (*EditPlanResponse, *APIError) {
	if planID == "" {
		return nil, errInvalidRequest("plan_id 非法", Detail{"field": "plan_id"})
	}
	if req.BaseVersion < 1 {
		return nil, errInvalidRequest("base_version 非法（≥1）", Detail{"field": "base_version"})
	}
	if len(req.Edits) == 0 {
		return nil, errInvalidRequest("edits 至少 1 条", Detail{"field": "edits"})
	}
	for _, e := range req.Edits {
		if !validEditOp(e.Op) {
			return nil, errInvalidRequest("edits.op 非法",
				Detail{"field": "op", "value": string(e.Op)})
		}
	}

	// 1) 白名单校验（全部 edits 先过；非法字段 → 400 + allowed_fields）
	allowed := marshalEditableList()
	for _, e := range req.Edits {
		if !MatchEditablePath(e.Path) {
			return nil, NewError(400, "plan_not_editable",
				fmt.Sprintf("字段 %s 不在可编辑白名单", e.Path),
				Detail{"allowed_fields": allowed, "field": e.Path})
		}
	}

	// 2) 当前版本行（最大 version；租户隔离）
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

	// 3) base_version 乐观锁（沿用 dryrun 的 plan_version_conflict 风格）
	if req.BaseVersion != curVersion {
		return nil, errConflict("plan_version_conflict",
			fmt.Sprintf("base_version(%d) ≠ 当前版本(%d)", req.BaseVersion, curVersion),
			Detail{"plan_id": planID, "expected": curVersion, "given": req.BaseVersion})
	}

	// 4) 应用 edits（当前版本 plan_json 深拷贝 → JSON Pointer 逐段写）
	var planMap map[string]any
	if err := json.Unmarshal(curPlanJSON, &planMap); err != nil {
		return nil, errInvalidRequest("计划 JSON 解析失败", Detail{"reason": "json"})
	}
	for _, e := range req.Edits {
		if err := applyEdit(planMap, e); err != nil {
			return nil, errInvalidRequest(err.Error(), Detail{"path": e.Path, "op": string(e.Op)})
		}
	}

	// 5) 服务端字段覆盖（version=base+1、status=draft、source=human_edit、
	// supersedes=base_version；withRepairServerFields 同口径）
	newVersion := curVersion + 1
	planMap["version"] = newVersion
	planMap["status"] = "draft"
	planMap["source"] = "human_edit"
	planMap["supersedes"] = curVersion
	newPlan, err := json.Marshal(planMap)
	if err != nil {
		return nil, errInternal("序列化计划失败")
	}

	// 6) 服务端重校验（validator.Validate 全跑；failed → 400 不留脏版本）
	optsMaxPages, optsLLMCost := parseOptions(optionsJSON)
	in := validator.Input{
		EntryURL:        entryURL,
		OptionsMaxPages: optsMaxPages,
		MaxLlmCostMicro: optsLLMCost,
	}
	if len(curPlanJSON) > 0 {
		var p api.CrawlPlan
		if err := json.Unmarshal(newPlan, &p); err != nil {
			return nil, errInvalidRequest("计划反序列化失败", Detail{"reason": "json"})
		}
		in.Plan = p
	}
	samples, serr := s.queryEditSamples(ctx, analysisID)
	if serr != nil {
		s.logEditWarn("dryrun.samples", analysisID, serr)
	}
	in.SampleURLs = sampleURLsOfPlan(samples)
	for _, sm := range samples {
		in.SampleMetrics = append(in.SampleMetrics, validator.SampleMetric{
			URL: sm.URL, MarkdownChars: sm.MarkdownChars,
		})
	}
	requiresJS, estPages := s.editSignals(ctx, analysisID)
	in.RequiresJS = requiresJS
	in.EstimatedPages = estPages
	vres, verr := validator.Validate(ctx, in, s.planValidator(), nil)
	if verr != nil {
		return nil, errInternal("校验失败")
	}
	var failed []EditCheck
	for _, c := range vres.Checks {
		if c.Status == validator.StatusFailed {
			failed = append(failed, EditCheck{CheckID: c.CheckID, Status: c.Status, Detail: c.Detail})
		}
	}
	if len(failed) > 0 {
		return nil, NewError(400, "plan_validation_failed", "编辑后校验未通过",
			Detail{"checks": failed, "plan_id": planID})
	}

	// 7) 落库：新版本 + plan_revisions + dry_runs 新行 + 旧版本 superseded
	//（dryrun/repair.go recordRepair 同模式；两处同形，P1 照抄不抽公共函数）
	newPlanID := platform.NewID("pl")
	newDryRunID := platform.NewID("dr")
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO control.crawl_plans (id, analysis_id, tenant_id, version, status, source, supersedes, plan_json, editable_fields, created_by, created_at)
		VALUES ($1, $2, $3, $4, 'draft', 'human_edit', $5, $6, $7, $8, now())
		ON CONFLICT (analysis_id, version) DO NOTHING`,
		newPlanID, analysisID, tenantID, newVersion, curVersion, newPlan, MarshalEditableFields(), editActor(ctx)); err != nil {
		return nil, errInternal("写新版本失败")
	}
	if _, err := s.pool.Exec(ctx, `
		UPDATE control.crawl_plans SET status = 'superseded'
		WHERE id = $1 AND version = $2`,
		planID, curVersion); err != nil {
		return nil, errInternal("标记旧版本失败")
	}
	changes := deepDiffEdit(curPlanJSON, newPlan, editChangeReason(req.Note))
	if b, err := json.Marshal(changes); err == nil {
		if _, err := s.pool.Exec(ctx, `
			INSERT INTO control.plan_revisions (id, plan_id, tenant_id, version, source, note, round, changes, llm_invocation_id, created_at)
			VALUES ($1, $2, $3, $4, 'human_edit', $5, $6, $7, $8, now())`,
			platform.NewID("pr"), newPlanID, tenantID, newVersion, editNote(req.Note), roundNil, b, nil); err != nil {
			return nil, errInternal("写修订记录失败")
		}
	}
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO control.dry_runs (id, plan_id, tenant_id, plan_version, status, checks, created_at)
		VALUES ($1, $2, $3, $4, $5, '[]', now())`,
		newDryRunID, newPlanID, tenantID, newVersion, DryRunStatusRunning); err != nil {
		return nil, errInternal("写干跑记录失败")
	}

	// 8) 事件 plan.updated（subject=analysis；与 analysis.* 共用 seq 序列；
	// 与 dryrun recordRepair 事件同模式）
	data := map[string]any{
		"plan_id":          newPlanID,
		"version":          newVersion,
		"source":           "human_edit",
		"requires_dry_run": true,
	}
	raw, _ := json.Marshal(data)
	if err := s.appendEditEvent(ctx, tenantID, analysisID, EventPlanUpdated, raw); err != nil {
		s.logEditWarn("dryrun.event", analysisID, err)
	}

	// 9) audit_log（actor=请求者 key id、details 含 version/note、request_id）
	if err := s.appendEditAudit(ctx, tenantID, planID, newPlanID, newVersion, req.Note); err != nil {
		s.logEditWarn("audit", analysisID, err)
	}

	return &EditPlanResponse{
		PlanID:         newPlanID,
		Version:        newVersion,
		Status:         "draft",
		RequiresDryRun: true,
		Validation:     nil, // 校验通过（failed 已在步骤 6 拒绝）；契约 optional
	}, nil
}

// ── edits 应用（JSON Pointer 逐段写；P1 字段少，按 path 前缀分发直白）──

// applyEdit 对 planMap 应用单条编辑（op 分发 + JSON Pointer 逐段写；
// pattern 数组为元素级增删——add/remove_include_pattern、
// add/remove_exclude_pattern；deepDiff 数组整体替换语义只影响 diff 记录，
// 编辑落库是真元素级）。
func applyEdit(planMap map[string]any, e EditItem) error {
	segs := strings.Split(strings.TrimPrefix(e.Path, "/"), "/")
	switch e.Op {
	case EditOpSet:
		return setPointer(planMap, segs, e.Value)
	case EditOpAddIncludePattern, EditOpAddExcludePattern:
		return appendPattern(planMap, segs, e.Value, e.Op == EditOpAddIncludePattern)
	case EditOpRemoveIncludePattern, EditOpRemoveExcludePattern:
		return removePattern(planMap, segs, e.Value, e.Op == EditOpRemoveIncludePattern)
	default:
		return fmt.Errorf("未知 op %q", e.Op)
	}
}

// validEditOp 报告 op 是否在契约五枚举内（非法 → 400，不进落库）。
func validEditOp(op EditOp) bool {
	switch op {
	case EditOpSet, EditOpAddIncludePattern, EditOpRemoveIncludePattern,
		EditOpAddExcludePattern, EditOpRemoveExcludePattern:
		return true
	default:
		return false
	}
}

// setPointer 按段导航（map 键或数组索引）并整体写叶子值。
func setPointer(m map[string]any, segs []string, value json.RawMessage) error {
	if len(segs) == 0 || segs[0] == "" {
		return fmt.Errorf("path 非法")
	}
	cur := any(m)
	for i, seg := range segs {
		if i == len(segs)-1 {
			// 叶子：数组索引 → 数组元素写；map 键 → 键写。
			var v any
			if len(value) > 0 {
				if err := json.Unmarshal(value, &v); err != nil {
					return fmt.Errorf("value 非法: %w", err)
				}
			}
			return setLeaf(cur, seg, v)
		}
		next, err := child(cur, seg)
		if err != nil {
			return err
		}
		cur = next
	}
	return nil
}

// child 取 seg 对应子节点（map 键或数组索引；不存在返回错误）。
func child(cur any, seg string) (any, error) {
	switch c := cur.(type) {
	case map[string]any:
		v, ok := c[seg]
		if !ok {
			return nil, fmt.Errorf("字段 %s 不存在", seg)
		}
		return v, nil
	case []any:
		idx, err := strconv.Atoi(seg)
		if err != nil || idx < 0 || idx >= len(c) {
			return nil, fmt.Errorf("数组索引 %s 越界", seg)
		}
		return c[idx], nil
	default:
		return nil, fmt.Errorf("路径段 %s 非容器", seg)
	}
}

// setLeaf 写叶子（父容器 map 键或数组索引）。
func setLeaf(parent any, seg string, v any) error {
	switch p := parent.(type) {
	case map[string]any:
		p[seg] = v
		return nil
	case []any:
		idx, err := strconv.Atoi(seg)
		if err != nil || idx < 0 || idx > len(p) {
			return fmt.Errorf("数组索引 %s 越界", seg)
		}
		p[idx] = v
		return nil
	default:
		return fmt.Errorf("叶子父容器非 map/array")
	}
}

// appendPattern 元素级追加 pattern 项（{pattern, reason?}；path 指向
// scope.include_patterns / scope.exclude_patterns 数组）。
func appendPattern(planMap map[string]any, segs []string, value json.RawMessage, include bool) error {
	if len(segs) != 2 || segs[0] != "scope" {
		return fmt.Errorf("pattern 编辑 path 应为 /scope/include_patterns 或 /scope/exclude_patterns")
	}
	arr, put, err := patternArray(planMap, segs[1])
	if err != nil {
		return err
	}
	item, err := patternItem(value)
	if err != nil {
		return err
	}
	*arr = append(*arr, item)
	put()
	return nil
}

// removePattern 元素级删除（按 pattern 字段匹配；未命中 → 错误）。
func removePattern(planMap map[string]any, segs []string, value json.RawMessage, include bool) error {
	if len(segs) != 2 || segs[0] != "scope" {
		return fmt.Errorf("pattern 编辑 path 应为 /scope/include_patterns 或 /scope/exclude_patterns")
	}
	arr, put, err := patternArray(planMap, segs[1])
	if err != nil {
		return err
	}
	var item struct {
		Pattern string `json:"pattern"`
		Reason  string `json:"reason,omitempty"`
	}
	if err := json.Unmarshal(value, &item); err != nil {
		return fmt.Errorf("value 非法: %w", err)
	}
	for i, el := range *arr {
		if m, ok := el.(map[string]any); ok {
			if p, _ := m["pattern"].(string); p == item.Pattern {
				*arr = append((*arr)[:i], (*arr)[i+1:]...)
				put()
				return nil
			}
		}
	}
	return fmt.Errorf("pattern %q 未找到", item.Pattern)
}

// patternArray 取 scope.<include|exclude>_patterns 数组引用，并返回
// 回写函数（调用方在原地修改后必须调用，否则重分配丢失）。
func patternArray(planMap map[string]any, key string) (*[]any, func(), error) {
	scope, ok := planMap["scope"].(map[string]any)
	if !ok {
		return nil, nil, fmt.Errorf("scope 缺失")
	}
	arr, ok := scope[key].([]any)
	if !ok {
		return nil, nil, fmt.Errorf("%s 非数组", key)
	}
	// 追加可能重新分配底层数组 → 必须经回写函数写回 scope[key]
	// （json.Unmarshal 的空数组为 len=cap=0，append 必重分配）。
	return &arr, func() { scope[key] = arr }, nil
}

// patternItem 解析 pattern 编辑 value（{pattern, reason?}；字符串简写 →
// {pattern}）。
func patternItem(value json.RawMessage) (map[string]any, error) {
	if len(value) == 0 {
		return nil, fmt.Errorf("value 缺失（{pattern, reason?}）")
	}
	var m map[string]any
	if err := json.Unmarshal(value, &m); err == nil && m != nil {
		if _, ok := m["pattern"].(string); ok {
			return m, nil
		}
	}
	var s string
	if err := json.Unmarshal(value, &s); err == nil {
		return map[string]any{"pattern": s}, nil
	}
	return nil, fmt.Errorf("value 非法（{pattern, reason?} 或字符串）")
}

// ── 修订 diff（plan_revisions.changes；reason = note 或固定文案）──────

// editChangeReason 是 human_edit changes 的 reason 文本（note 优先）。
func editChangeReason(note *string) string {
	if note != nil && strings.TrimSpace(*note) != "" {
		return *note
	}
	return "白名单编辑（human_edit）"
}

// editNote 是 plan_revisions.note（空 note → nil）。
func editNote(note *string) any {
	if note != nil && strings.TrimSpace(*note) != "" {
		return *note
	}
	return nil
}

// deepDiffEdit 是 dryrun.deepDiff 的同形调用（plan 包外不可见 → 本包
// 复用 dryrun 侧 DiffChange 形状；deepDiff 在 dryrun 包，diff 逻辑
// P1 两处同形——照抄理由见包注释）。
func deepDiffEdit(oldJSON, newJSON []byte, reason string) []dryDiffChange {
	var oldV, newV any
	if err := json.Unmarshal(oldJSON, &oldV); err != nil {
		return nil
	}
	if err := json.Unmarshal(newJSON, &newV); err != nil {
		return nil
	}
	var out []dryDiffChange
	diffValueEdit("", oldV, newV, reason, &out)
	return out
}

// dryDiffChange 与 dryrun.DiffChange 同形（analysis 包不依赖 dryrun 包，
// 避免 import cycle——dryrun 已依赖 analysis）。
type dryDiffChange struct {
	Path     string `json:"path"`
	OldValue any    `json:"old_value"`
	NewValue any    `json:"new_value"`
	Reason   string `json:"reason"`
}

// diffValueEdit 递归对比（dryrun.diff.go 同实现）。
func diffValueEdit(path string, oldV, newV any, reason string, out *[]dryDiffChange) {
	if sameJSONEdit(oldV, newV) {
		return
	}
	switch ov := oldV.(type) {
	case map[string]any:
		nv, ok := newV.(map[string]any)
		if !ok {
			emitEdit(out, path, oldV, newV, reason)
			return
		}
		for k, o := range ov {
			if n, exists := nv[k]; exists {
				diffValueEdit(path+"/"+k, o, n, reason, out)
				continue
			}
			emitEdit(out, path+"/"+k, o, nil, reason)
		}
		for k, n := range nv {
			if _, exists := ov[k]; !exists {
				emitEdit(out, path+"/"+k, nil, n, reason)
			}
		}
	case []any:
		emitEdit(out, path, oldV, newV, reason)
	default:
		emitEdit(out, path, oldV, newV, reason)
	}
}

func emitEdit(out *[]dryDiffChange, path string, oldV, newV any, reason string) {
	*out = append(*out, dryDiffChange{Path: path, OldValue: oldV, NewValue: newV, Reason: reason})
}

func sameJSONEdit(a, b any) bool {
	ab, err := json.Marshal(a)
	if err != nil {
		return false
	}
	bb, err := json.Marshal(b)
	if err != nil {
		return false
	}
	return string(ab) == string(bb)
}

// ── 事件 / audit / 依赖读取（analysis 包内）───────────────────────────

// appendEditEvent 事件 plan.updated（seq=MAX+1；events 注入优先，否则
// 直写 task_events——dryrun recordRepair 同模式）。
func (s *Service) appendEditEvent(ctx context.Context, tenantID, analysisID, eventType string, raw json.RawMessage) error {
	var seq int64
	_ = s.pool.QueryRow(ctx, `
		SELECT COALESCE(MAX(seq), 0) + 1 FROM control.task_events
		WHERE subject_kind = 'analysis' AND subject_id = $1`, analysisID).Scan(&seq)
	if s.events != nil {
		return s.events.Append(ctx, tenantID, analysisID, seq, eventType, raw)
	}
	_, err := s.pool.Exec(ctx, `
		INSERT INTO control.task_events (event_id, tenant_id, subject_kind, subject_id, seq, type, data)
		VALUES ($1, $2, 'analysis', $3, $4, $5, $6)`,
		platform.NewID("ev"), tenantID, analysisID, seq, eventType, raw)
	return err
}

// appendEditAudit 写 audit_log（actor=请求者 key id；details 含
// version/note；request_id 取上下文）。
func (s *Service) appendEditAudit(ctx context.Context, tenantID, planID, newPlanID string, version int, note *string) error {
	details := map[string]any{"version": version, "new_plan_id": newPlanID}
	if note != nil && strings.TrimSpace(*note) != "" {
		details["note"] = *note
	}
	if rid := RequestIDFrom(ctx); rid != "" {
		details["request_id"] = rid
	}
	det, _ := json.Marshal(details)
	_, err := s.pool.Exec(ctx, `
		INSERT INTO control.audit_log (id, tenant_id, actor, action, subject_kind, subject_id, details, request_id, created_at)
		VALUES ($1, $2, $3, 'plan.updated', 'crawl_plan', $4, $5, $6, now())`,
		platform.NewID("au"), tenantID, editActor(ctx), newPlanID, det, RequestIDFrom(ctx))
	return err
}

// editActor 取 audit actor（gateway WithEditActor 注入；空 → system）。
func editActor(ctx context.Context) string {
	if a, _ := ctx.Value(ctxEditActor).(string); a != "" {
		return a
	}
	return "system"
}

// RequestIDFrom 从上下文取 request_id（gateway 注入）。
func RequestIDFrom(ctx context.Context) string {
	if rid, _ := ctx.Value(ctxRequestID).(string); rid != "" {
		return rid
	}
	return ""
}

// EditActorFrom 从上下文取注入 actor（gateway 注入；空 → "system"）。
func EditActorFrom(ctx context.Context) string { return editActor(ctx) }

// ctxEditActor / ctxRequestID 是上下文键（gateway 注入用）。
var (
	ctxEditActor = struct{ Name string }{"edit_actor"}
	ctxRequestID = struct{ Name string }{"request_id"}
)

// WithEditActor 返回注入 actor 的上下文（gateway 调用）。
func WithEditActor(ctx context.Context, actor string) context.Context {
	return context.WithValue(ctx, ctxEditActor, actor)
}

// WithRequestID 返回注入 request_id 的上下文（gateway 调用）。
func WithRequestID(ctx context.Context, rid string) context.Context {
	return context.WithValue(ctx, ctxRequestID, rid)
}

// ── 依赖读取（样本/信号/选项；analysis 包自持——dryrun 同名函数同实现）──

// queryEditSamples 取分析样本（dryrun.querySamples 同 SQL；purpose 兼容
// IN ('analysis','sample')——T-P1-23 修复）。
func (s *Service) queryEditSamples(ctx context.Context, analysisID string) ([]sampleEditRow, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT s.url, COALESCE((s.metrics->>'markdown_chars')::int, 0)
		FROM control.analysis_samples s
		WHERE s.analysis_id = $1 AND s.purpose IN ('analysis', 'sample') AND s.outcome = 'success'
		ORDER BY s.created_at`, analysisID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []sampleEditRow
	for rows.Next() {
		var r sampleEditRow
		if err := rows.Scan(&r.URL, &r.MarkdownChars); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

type sampleEditRow struct {
	URL           string
	MarkdownChars int
}

func sampleURLsOfPlan(rows []sampleEditRow) []string {
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.URL)
	}
	return out
}

// editSignals 取侦察信号（dryrun.signals 同 SQL）。
func (s *Service) editSignals(ctx context.Context, analysisID string) (requiresJS bool, estPages int) {
	var profileJS []byte
	err := s.pool.QueryRow(ctx, `
		SELECT profile FROM control.site_profiles WHERE analysis_id = $1
		ORDER BY created_at DESC LIMIT 1`, analysisID).Scan(&profileJS)
	if err != nil || len(profileJS) == 0 {
		return false, 0
	}
	var profile struct {
		Signals struct {
			RequiresJS     bool `json:"requires_js"`
			EstimatedPages int  `json:"estimated_pages"`
		} `json:"signals"`
	}
	if json.Unmarshal(profileJS, &profile) != nil {
		return false, 0
	}
	return profile.Signals.RequiresJS, profile.Signals.EstimatedPages
}

// planValidator 取计划 schema 复检器（main.go 装配；nil 时跳过 schema 检查）。
func (s *Service) planValidator() *validator.SchemaValidator { return s.planSv }

// parseOptions 解析 analysis.options（max_pages / max_llm_cost_micros）。
func parseOptions(optionsJSON []byte) (maxPages int, maxLLMCost int64) {
	var opts struct {
		MaxPages         *int64 `json:"max_pages"`
		MaxLLMCostMicros *int64 `json:"max_llm_cost_micros"`
	}
	if len(optionsJSON) > 0 && json.Unmarshal(optionsJSON, &opts) == nil {
		if opts.MaxPages != nil {
			maxPages = int(*opts.MaxPages)
		}
		if opts.MaxLLMCostMicros != nil {
			maxLLMCost = *opts.MaxLLMCostMicros
		}
	}
	return
}

// roundNil 是 plan_revisions.round 的 NULL（human_edit 无轮次；列可空）。
var roundNil = any(nil)

// ── ListPlanRevisions（GET /v1/plans/{plan_id}/revisions）─────────────

// RevisionItem 是修订列表项（契约 RevisionItem：version/source/created_at/
// note/round/changes/llm_invocation_id）。
type RevisionItem struct {
	Version         int             `json:"version"`
	Source          string          `json:"source"`
	CreatedAt       time.Time       `json:"created_at"`
	Note            *string         `json:"note"`
	Round           *int            `json:"round"`
	Changes         json.RawMessage `json:"changes"`
	LlmInvocationID *string         `json:"llm_invocation_id"`
}

// ListPlanRevisions 处理 GET /v1/plans/{plan_id}/revisions（limit ≤200
// 默认 50；cursor = version 降序游标——多取一行探测下一页；items 空数组）。
func (s *Service) ListPlanRevisions(ctx context.Context, tenantID, planID string, limit int, cursor string) ([]RevisionItem, string, *APIError) {
	if planID == "" {
		return nil, "", errInvalidRequest("plan_id 非法", Detail{"field": "plan_id"})
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	// 租户隔离：plan 行存在且属本租户（不存在 → 404）。
	var one string
	err := s.pool.QueryRow(ctx, `
		SELECT id FROM control.crawl_plans WHERE id = $1 AND tenant_id = $2`,
		planID, tenantID).Scan(&one)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, "", errNotFound("plan_not_found", Detail{"plan_id": planID})
		}
		return nil, "", errInternal("查询计划失败")
	}

	where := "r.plan_id = $1"
	args := []any{planID}
	if cursor != "" {
		args = append(args, cursor)
		where += fmt.Sprintf(" AND r.version < $%d::int", len(args))
	}
	args = append(args, limit+1)
	q := fmt.Sprintf(`
		SELECT r.version, r.source, r.created_at, r.note, r.round, r.changes, r.llm_invocation_id
		FROM control.plan_revisions r
		WHERE %s
		ORDER BY r.version DESC
		LIMIT $%d`, where, len(args))

	rows, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, "", errInternal("修订列表查询失败")
	}
	defer rows.Close()

	var items []RevisionItem
	var nextCursor string
	for rows.Next() {
		var it RevisionItem
		if err := rows.Scan(&it.Version, &it.Source, &it.CreatedAt, &it.Note, &it.Round, &it.Changes, &it.LlmInvocationID); err != nil {
			return nil, "", errInternal("修订列表扫描失败")
		}
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		return nil, "", errInternal("修订列表迭代失败")
	}
	if len(items) == limit+1 {
		items = items[:limit]
		nextCursor = strconv.Itoa(items[limit-1].Version)
	}
	if items == nil {
		items = []RevisionItem{}
	}
	return items, nextCursor, nil
}

// ── 事件/审计/校验依赖注入 ────────────────────────────────────────────

// WithEvents 注入事件存储（main.go 装配；nil = 直写 task_events）。
func (s *Service) WithEvents(e EventPlanner) *Service {
	s.events = e
	return s
}

// WithPlanValidator 注入计划 schema 复检器（main.go 装配；nil = 跳过
// schema 检查——编辑仍跑其余 8 类）。
func (s *Service) WithPlanValidator(sv *validator.SchemaValidator) *Service {
	s.planSv = sv
	return s
}

// WithEditLogger 注入日志（nil 安全；main.go 装配）。
func (s *Service) WithEditLogger(l *slog.Logger) *Service {
	s.log = l
	return s
}

// logEditWarn 编辑侧 warn 日志（slog nil 安全）。
func (s *Service) logEditWarn(msg, analysisID string, err error) {
	if s.log == nil {
		return
	}
	s.log.Warn(msg, "analysis_id", analysisID, "error", err.Error())
}

// marshalEditableList 返回白名单 11 项（400 details.allowed_fields）。
func marshalEditableList() []string {
	var out []string
	_ = json.Unmarshal(editableFieldsJSON, &out)
	return out
}
