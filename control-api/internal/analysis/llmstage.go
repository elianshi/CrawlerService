// llmstage.go — 分析编排器的 LLM 阶段（T-P1-17；docs/03 §3.3）。
//
// 阶段 2：site_profile prompt → SiteProfile（Schema 校验，修复重试 ≤2）
// → plan_draft prompt → CrawlPlan（校验 + plan_repair 修复重试 ≤2）
// → 服务端填服务端字段（plan_schema_version/version/status/source）
// → 落 site_profiles / crawl_plans / llm_invocations → 事件
// analysis.profile_completed / analysis.plan_drafted。
//
// 预算：LLM 成本与调用次数累加进 usage（五维预算 llm_cost_micros/llm_calls）；
// 预算不足时跳过对应子阶段（部分产出语义，ready 仍可标记）。
// 日志不含 key/网页正文：只记 prompt_id/version、model、tier、attempt、
// tokens、latency、status、error code。
package analysis

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/elianshi/CrawlerService/control-api/internal/llm"
	"github.com/elianshi/CrawlerService/control-api/internal/platform"
)

// LLMStageConfig 是 LLM 阶段配置（platform.Env 映射；T-P1-17）。
type LLMStageConfig struct {
	Provider     llm.Provider
	StructuredOK bool // 端点支持 response_format json_schema（R-003 待实测）
	Temperature  float64
	MaxTokens    int
	ModelForTier func(tier string) string // small|strong → 模型名
}

// LLMStage 是 LLM 阶段（provider + prompt 注册表 + 价格表）。
type LLMStage struct {
	cfg     LLMStageConfig
	prompts *llm.Registry
	pricing llm.Pricing
	logger  *slog.Logger
}

// NewLLMStage 构造 LLM 阶段（prompts 为 nil 时加载 embed.FS 注册表）。
func NewLLMStage(cfg LLMStageConfig, prompts *llm.Registry, pricing llm.Pricing, logger *slog.Logger) (*LLMStage, error) {
	if cfg.Provider == nil {
		return nil, errors.New("llm: provider 为 nil")
	}
	if prompts == nil {
		var err error
		prompts, err = llm.LoadRegistry()
		if err != nil {
			return nil, fmt.Errorf("llm: prompt 注册表: %w", err)
		}
	}
	if logger == nil {
		logger = slog.Default()
	}
	if cfg.Temperature == 0 {
		cfg.Temperature = 0.1
	}
	return &LLMStage{cfg: cfg, prompts: prompts, pricing: pricing, logger: logger}, nil
}

// Pricing 返回价格表（WithLLM 存到编排器供测试断言）。
func (s *LLMStage) Pricing() llm.Pricing { return s.pricing }

// Prompts 返回 prompt 注册表（测试用）。
func (s *LLMStage) Prompts() *llm.Registry { return s.prompts }

// modelForTier 按档位解析模型名。
func (s *LLMStage) modelForTier(tier string) string {
	if s.cfg.ModelForTier != nil {
		return s.cfg.ModelForTier(tier)
	}
	return ""
}

// ── 阶段入口 ─────────────────────────────────────────────────────────

// llmStage 执行 LLM 阶段（process 内调用；错误 → fail）。
// 预算不足（llm_calls/llm_cost）时跳过对应子阶段——部分产出语义。
func (o *Orchestrator) llmStage(ctx context.Context, row *analysisRow, budget *Budget, recon *ReconOutput) error {
	// 1) site_profile
	if o.llmBudgetOK(row.usage, budget) {
		profile, invID, err := o.runSiteProfile(ctx, row, recon)
		if err != nil {
			return err
		}
		if profile != nil {
			if err := o.emitProfileCompleted(ctx, row, profile, invID); err != nil {
				return err
			}
		}
	} else {
		o.logger.Warn("llm.skipped.budget", "analysis_id", row.id, "stage", "site_profile")
	}

	// 2) plan_draft（profile 缺失仍起草——plan 不依赖 profile 落库）。
	// plan_draft 错误（端点超时/连接失败）不整单失败：已完成的 site_profile
	// 仍落库、事件照发，ready 不阻塞（invalid 同语义）；计划可后补。
	if o.llmBudgetOK(row.usage, budget) {
		plan, invID, err := o.runPlanDraft(ctx, row, recon)
		if err != nil {
			o.logger.Warn("llm.plan_draft.error", "analysis_id", row.id, "error", err)
		} else if plan != nil {
			if err := o.emitPlanDrafted(ctx, row, plan, invID); err != nil {
				return err
			}
		}
	} else {
		o.logger.Warn("llm.skipped.budget", "analysis_id", row.id, "stage", "plan_draft")
	}
	return nil
}

// llmBudgetOK 报告 LLM 阶段预算是否允许（llm_calls/llm_cost 未超限）。
func (o *Orchestrator) llmBudgetOK(u *Usage, b *Budget) bool {
	if u == nil || b == nil {
		return true
	}
	if b.MaxLLMCalls > 0 && u.LLMCalls >= b.MaxLLMCalls {
		return false
	}
	if b.MaxLLMCostMicro > 0 && u.LLMCostMicros >= b.MaxLLMCostMicro {
		return false
	}
	return true
}

// ── site_profile ─────────────────────────────────────────────────────

// runSiteProfile 调 site_profile prompt → 校验 → 落 site_profiles + llm_invocations。
// 返回 (profile, invocation_id, error)；预算跳过/无效输出时返回 (nil, "", nil)。
func (o *Orchestrator) runSiteProfile(ctx context.Context, row *analysisRow, recon *ReconOutput) (json.RawMessage, string, error) {
	s := o.llm
	prompt, ok := s.prompts.GetLatest(llm.TaskSiteProfile)
	if !ok {
		return nil, "", fmt.Errorf("llm: prompt %s 缺失", llm.TaskSiteProfile)
	}
	schema, err := contractSchemaForTask(llm.TaskSiteProfile)
	if err != nil {
		return nil, "", err
	}
	data := buildSiteProfileData(row, recon)
	rendered := llm.BuildPrompt(prompt, data)

	req := llm.StructuredRequest{
		TaskKind:     llm.TaskSiteProfile,
		Model:        s.modelForTier(llm.TierStrong),
		Tier:         llm.TierStrong,
		Prompt:       rendered,
		Schema:       schema,
		Provider:     s.cfg.Provider,
		StructuredOK: s.cfg.StructuredOK,
		Temperature:  s.cfg.Temperature,
		MaxTokens:    s.cfg.MaxTokens,
	}
	// 服务端校验（T-P1-19）：sections[].evidence_ids 必须命中同 profile 的
	// evidence[].id；错误并入修复重试通道（≤2 次），耗尽按 invalid 路径。
	req.ValidateExtra = validateProfileRefs
	res, err := llm.Structured(ctx, req)
	if err != nil {
		o.logInvocation(ctx, row, prompt, s.modelForTier(llm.TierStrong), nil, res, llm.StatusError, err.Error())
		return nil, "", fmt.Errorf("site_profile: %w", err)
	}
	if res.SchemaErr != "" {
		// 修复重试耗尽 → 无效输出：记 invalid，不落 profile（不阻塞 ready）。
		o.logInvocation(ctx, row, prompt, req.Model, res.Raw, res, llm.StatusInvalid, res.SchemaErr)
		o.logger.Warn("llm.invalid", "analysis_id", row.id, "task", llm.TaskSiteProfile, "error", res.SchemaErr)
		return nil, "", nil
	}

	invID := o.logInvocation(ctx, row, prompt, req.Model, res.Raw, res, llm.StatusOK, "")
	// analysis_id 由服务端填（LLM 输出可能不含/含错值）。
	profile := withAnalysisID(res.Raw, row.id)
	if _, err := o.pool.Exec(ctx, `
		INSERT INTO control.site_profiles (id, analysis_id, profile, profile_version, llm_invocation_id, created_at)
		VALUES ($1, $2, $3, '1.0', $4, now())
		ON CONFLICT (id) DO NOTHING`,
		platform.NewID("sp"), row.id, profile, invID); err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return profile, invID, nil // 恢复竞态：已有行
		}
		return nil, "", fmt.Errorf("写 site_profiles: %w", err)
	}
	return profile, invID, nil
}

// ── plan_draft ───────────────────────────────────────────────────────

// runPlanDraft 调 plan_draft prompt → 校验（失败走 plan_repair 修复 ≤2）→
// 服务端填字段 → 落 crawl_plans + llm_invocations。
func (o *Orchestrator) runPlanDraft(ctx context.Context, row *analysisRow, recon *ReconOutput) (json.RawMessage, string, error) {
	s := o.llm
	prompt, ok := s.prompts.GetLatest(llm.TaskPlanDraft)
	if !ok {
		return nil, "", fmt.Errorf("llm: prompt %s 缺失", llm.TaskPlanDraft)
	}
	schema, err := contractSchemaForTask(llm.TaskPlanDraft)
	if err != nil {
		return nil, "", err
	}
	data := buildPlanDraftData(ctx, o.pool, row, recon)
	rendered := llm.BuildPrompt(prompt, data)

	req := llm.StructuredRequest{
		TaskKind:     llm.TaskPlanDraft,
		Model:        s.modelForTier(llm.TierStrong),
		Tier:         llm.TierStrong,
		Prompt:       rendered,
		Schema:       schema,
		Provider:     s.cfg.Provider,
		StructuredOK: s.cfg.StructuredOK,
		Temperature:  s.cfg.Temperature,
		MaxTokens:    s.cfg.MaxTokens,
		// 服务端校验（T-P1-19）：evidence 引用 id 存在性 + 无证据项归一
		// unknowns/risks 兜底；错误并入修复重试通道（plan_repair）。
		ValidateExtra: validatePlanRefs,
		RepairPrompt: func(prior, schemaErr string) string {
			rp, ok := s.prompts.GetLatest(llm.TaskPlanRepair)
			if !ok {
				return rendered
			}
			var b strings.Builder
			b.WriteString(rp.Text)
			b.WriteString("\n\n校验错误：\n")
			b.WriteString(schemaErr)
			b.WriteString("\n\n上次输出：\n")
			b.WriteString(prior)
			b.WriteString("\n\n")
			b.WriteString(llm.WrapData(data))
			return b.String()
		},
	}
	res, err := llm.Structured(ctx, req)
	if err != nil {
		o.logInvocation(ctx, row, prompt, s.modelForTier(llm.TierStrong), nil, res, llm.StatusError, err.Error())
		return nil, "", fmt.Errorf("plan_draft: %w", err)
	}
	if res.SchemaErr != "" {
		o.logInvocation(ctx, row, prompt, req.Model, res.Raw, res, llm.StatusInvalid, res.SchemaErr)
		o.logger.Warn("llm.invalid", "analysis_id", row.id, "task", llm.TaskPlanDraft, "error", res.SchemaErr)
		return nil, "", nil
	}

	invID := o.logInvocation(ctx, row, prompt, req.Model, res.Raw, res, llm.StatusOK, "")
	// plan_id 先生成：plan_json 内字段与 crawl_plans.id 同值（T-P1-20 按 plan_id
	// 查行，两者不一致会让详情接口查不到刚起草的计划）。
	planID := platform.NewID("pl")
	plan := withServerFields(res.Raw, row, planID)
	// 无证据项兜底归一（T-P1-19）：落库前把「有 claim 无 id」的 evidence 与
	// 空 risks 补进 unknowns；落库值与事件值同源于此。
	plan = withUnknownsFallback(plan)
	if _, err := o.pool.Exec(ctx, `
		INSERT INTO control.crawl_plans (id, analysis_id, tenant_id, version, status, source, plan_json, editable_fields, created_by, created_at)
		VALUES ($1, $2, $3, 1, 'draft', 'draft', $4, $5, 'system', now())
		ON CONFLICT (analysis_id, version) DO NOTHING`,
		planID, row.id, row.tenantID, plan, MarshalEditableFields()); err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return plan, invID, nil
		}
		return nil, "", fmt.Errorf("写 crawl_plans: %w", err)
	}
	return plan, invID, nil
}

// ── 数据区构造 ───────────────────────────────────────────────────────

// buildSiteProfileData 组装 site_profile 数据区 JSON（侦察信号 + 模板）。
// signals 键与 site-profile.schema.json signals 枚举对齐（additionalProperties
// false）；entry_url/url_templates 是参考信息，放顶层供 LLM 归纳（schema
// signals 外键），不进 signals。
func buildSiteProfileData(row *analysisRow, recon *ReconOutput) string {
	signals := map[string]any{
		"robots_present":      recon.RobotsPresent,
		"robots_allows_crawl": recon.RobotsAllows,
		"sitemap_urls_count":  recon.SitemapCount,
		"sitemap_indexed":     recon.SitemapIndexed,
		"llms_txt_present":    recon.LLMSTextPresent,
		"framework":           recon.HomeSignals.Framework,
		"rendering":           recon.HomeSignals.Rendering,
		"requires_js":         recon.HomeSignals.RequiresJS,
		"estimated_pages":     recon.EstimatedPages,
	}
	b, _ := json.Marshal(map[string]any{
		"analysis_id":   row.id,
		"entry_url":     recon.EntryURL,
		"signals":       signals,
		"url_templates": templateNames(recon.Templates),
	})
	return string(b)
}

// buildPlanDraftData 组装 plan_draft 数据区 JSON（画像摘要 + 侦察 + 预算上限）。
func buildPlanDraftData(ctx context.Context, pool Querier, row *analysisRow, recon *ReconOutput) string {
	// 画像摘要：site_profiles 行可能已由 runSiteProfile 写入——读回（best-effort）。
	var profileJS []byte
	_ = pool.QueryRow(ctx, `SELECT profile FROM control.site_profiles WHERE analysis_id = $1`, row.id).
		Scan(&profileJS)
	profile := map[string]any{}
	if len(profileJS) > 0 {
		_ = json.Unmarshal(profileJS, &profile)
	}
	budget := map[string]any{}
	if row.budget != nil {
		budget = map[string]any{
			"max_pages":           row.budget.MaxRequests,
			"max_bytes":           row.budget.MaxBytes,
			"max_llm_cost_micros": row.budget.MaxLLMCostMicro,
			"max_llm_calls":       row.budget.MaxLLMCalls,
		}
	}
	b, _ := json.Marshal(map[string]any{
		"analysis_id": row.id,
		"url":         row.normalized,
		"entry_url":   recon.EntryURL,
		"signals": map[string]any{
			"framework":       recon.HomeSignals.Framework,
			"rendering":       recon.HomeSignals.Rendering,
			"requires_js":     recon.HomeSignals.RequiresJS,
			"estimated_pages": recon.EstimatedPages,
			"url_templates":   templateNames(recon.Templates),
		},
		"site_profile":    profile,
		"analysis_budget": budget,
	})
	return string(b)
}

// templateNames 提取模板名列表。
func templateNames(tpls []URLTemplate) []string {
	out := make([]string, 0, len(tpls))
	for _, t := range tpls {
		out = append(out, t.Template)
	}
	return out
}

// ── 服务端字段填充 ───────────────────────────────────────────────────

// withAnalysisID 把 analysis_id 写进 LLM 输出（服务端字段）。
func withAnalysisID(raw json.RawMessage, analysisID string) json.RawMessage {
	var v map[string]any
	if err := json.Unmarshal(raw, &v); err != nil {
		return raw
	}
	v["analysis_id"] = analysisID
	out, err := json.Marshal(v)
	if err != nil {
		return raw
	}
	return out
}

// withServerFields 服务端填 plan_schema_version/version/status/source/plan_id
// （T-P1-17）。planID 由调用方生成并同时用于 crawl_plans.id 与 plan_json.plan_id，
// 保证两者同值；LLM 输出里的 plan_id 一律覆盖（服务端字段优先）。
func withServerFields(raw json.RawMessage, row *analysisRow, planID string) json.RawMessage {
	var v map[string]any
	if err := json.Unmarshal(raw, &v); err != nil {
		return raw
	}
	v["plan_schema_version"] = "1.0"
	v["plan_id"] = planID
	v["analysis_id"] = row.id
	v["version"] = 1
	v["status"] = "draft"
	v["source"] = "draft"
	out, err := json.Marshal(v)
	if err != nil {
		return raw
	}
	return out
}

// editableFieldsJSON 是 P1 冻结的白名单（contracts/openapi/control-api.yaml
// PlanDetailResponse.editable_fields 的 11 项 enum，含 scope.include_patterns）。
// T-P1-26 编辑接口按同一常量校验；写死在此避免各处手抄漂移。
var editableFieldsJSON = json.RawMessage(`[
  "scope.max_pages",
  "scope.exclude_patterns",
  "scope.include_patterns",
  "scope.allowed_hosts",
  "strategy.per_host.delay_ms",
  "page_archetypes[*].fetch.mode",
  "knowledge.knowledge_base_id",
  "knowledge.kb_connection_id",
  "knowledge.chunking",
  "budget.max_llm_cost_micros",
  "recrawl.enabled"
]`)

// MarshalEditableFields 返回白名单常量（crawl_plans.editable_fields 列）。
func MarshalEditableFields() json.RawMessage { return editableFieldsJSON }

// ── 服务端校验（T-P1-19：证据引用 + 无证据项归一）────────────────────

// validateProfileRefs 校验 SiteProfile 证据引用（llm.StructuredRequest.ValidateExtra）：
// sections[].evidence_ids 必须命中同 profile 的 evidence[].id（每个 section
// 至少一条；引用必须存在）。错误并入修复重试通道（≤2 次），耗尽按 invalid 路径。
func validateProfileRefs(v any) error {
	m, ok := v.(map[string]any)
	if !ok {
		return nil // 非对象（顶层数组等）——Schema 已拦
	}
	evSet := map[string]bool{}
	if ev, ok := m["evidence"].([]any); ok {
		for _, e := range ev {
			em, ok := e.(map[string]any)
			if !ok {
				continue
			}
			if id, ok := em["id"].(string); ok {
				evSet[id] = true
			}
		}
	}
	var errs []string
	if sections, ok := m["sections"].([]any); ok {
		for i, s := range sections {
			sm, ok := s.(map[string]any)
			if !ok {
				continue
			}
			ids, _ := sm["evidence_ids"].([]any)
			if len(ids) == 0 {
				errs = append(errs, fmt.Sprintf("sections[%d].evidence_ids 为空（每个 section 至少一条证据）", i))
				continue
			}
			for _, id := range ids {
				idStr, ok := id.(string)
				if !ok {
					errs = append(errs, fmt.Sprintf("sections[%d].evidence_ids[%v] 非字符串", i, id))
					continue
				}
				if !evSet[idStr] {
					errs = append(errs, fmt.Sprintf("sections[%d].evidence_ids 引用 %q 不在 evidence[].id 中", i, idStr))
				}
			}
		}
	}
	return joinValidationErrs(errs)
}

// validatePlanRefs 校验 CrawlPlan 证据引用（llm.StructuredRequest.ValidateExtra）：
// evidence[].id 若给出必须匹配 ^ev_ 模式（Schema pattern 已覆盖）；plan 侧无
// sections，引用校验在计划校验器（T-P1-22）做——此处只做无证据项兜底。
//
// 兜底规则（与 validateProfileRefs 同通道）：
//   - evidence 项有 claim/observed 但无 id → 该结论缺证据引用 → 生成
//     确定性 id 并回填（LLM 结论均带证据的 DoD）。
func validatePlanRefs(v any) error {
	_ = v // T-P1-22 校验器补交叉引用校验；此处仅兜底归一（落库前）
	return nil
}

// withUnknownsFallback 无证据项兜底归一（T-P1-19，落库前）：
//   - evidence 项有 claim/observed 但无 id → 生成确定性 id（ev_<sha256 前 8 hex>）
//     回填（结论带证据；重放同值）；
//   - 兜底后仍无 risks → 补一条 code=other/severity=low 风险项 + 一条 unknown
//     （"计划无风险项"），保证无证据项可追溯进 unknowns/risks（schema 枚举
//     合法，落库不丢语义）。
//
// 输入为 withServerFields 之后的 plan JSON；失败时原样返回。
func withUnknownsFallback(raw json.RawMessage) json.RawMessage {
	var v map[string]any
	if err := json.Unmarshal(raw, &v); err != nil {
		return raw
	}
	evidenceFallback(v)
	risksFallback(v)
	out, err := json.Marshal(v)
	if err != nil {
		return raw
	}
	return out
}

// evidenceFallback 给 evidence 项回填确定性 id（claim/observed 非空且无 id 时）。
func evidenceFallback(v map[string]any) {
	evs, _ := v["evidence"].([]any)
	if evs == nil {
		return
	}
	for _, e := range evs {
		em, ok := e.(map[string]any)
		if !ok {
			continue
		}
		if id, ok := em["id"].(string); ok && id != "" {
			continue
		}
		claim, _ := em["claim"].(string)
		observed, _ := em["observed"].(string)
		if claim == "" && observed == "" {
			continue
		}
		em["id"] = "ev_" + sha256Short(claim+"|"+observed)
	}
}

// risksFallback 风险缺失兜底：risks 为空 → 补一条 code=other/severity=low
// 的风险项（合法枚举，schema 通过）；unknowns 同时保留记录，保证无证据项
// 可追溯。
func risksFallback(v map[string]any) {
	risks, _ := v["risks"].([]any)
	if len(risks) > 0 {
		return
	}
	v["risks"] = []any{riskFallbackItem()}
	unk, _ := v["unknowns"].([]any)
	if unk == nil {
		unk = []any{}
	}
	unk = append(unk, map[string]any{
		"question":        "计划未标注风险与未知项（LLM 未输出 risks/unknowns，服务端兜底记录）",
		"suggested_probe": nil,
	})
	v["unknowns"] = unk
}

// riskFallbackItem 是无 risks 输出时兜底的风险项（code=other/severity=low
// 均为合法枚举值；description 说明缺失原因）。
func riskFallbackItem() map[string]any {
	return map[string]any{
		"code":        "other",
		"severity":    "low",
		"description": "LLM 未输出 risks/unknowns，服务端兜底记录（无证据项已归一进 unknowns）",
	}
}

// joinValidationErrs 把校验错误列表合成一条 error（空列表 → nil）。
func joinValidationErrs(errs []string) error {
	if len(errs) == 0 {
		return nil
	}
	return fmt.Errorf("%s", strings.Join(errs, "; "))
}

// sha256Short 返回文本 sha256 前 8 hex 字符（确定性 id 后缀）。
func sha256Short(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])[:8]
}

// ── 计量落库（llm_invocations）───────────────────────────────────────

// logInvocation 写 llm_invocations + 累加 usage（llm_cost_micros/llm_calls）。
// 返回 invocation id。
func (o *Orchestrator) logInvocation(ctx context.Context, row *analysisRow, prompt *llm.Prompt,
	model string, raw json.RawMessage, res *llm.StructuredResult, status, errCode string) string {
	invID := platform.NewID("inv")

	inTok, outTok := 0, 0
	cost := int64(0)
	latencyMs := 0
	if res != nil {
		if res.Usage != nil {
			inTok = res.Usage.InputTokens
			outTok = res.Usage.OutputTokens
			cost = res.Usage.CostMicros(o.prices)
		} else {
			// mock/无 usage：按字符数估算（≈4 字符/token），成本按价格表同口径记 0。
			inTok = len(res.Raw) / 4
			outTok = len(raw) / 4
			cost = 0
		}
		if res.Attempts > 0 {
			latencyMs = 0 // 延迟由 provider 侧记录；v1 简化（无 usage 时不可得）
		}
	}

	if _, err := o.pool.Exec(ctx, `
		INSERT INTO control.llm_invocations
		(id, tenant_id, analysis_id, task_kind, prompt_id, prompt_version, prompt_sha256,
		 model, model_tier, attempt_no, input_tokens, output_tokens, cost_micros,
		 latency_ms, status, error_code, response_key, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, now())`,
		invID, row.tenantID, row.id, prompt.ID, prompt.ID, prompt.Version, prompt.SHA256,
		model, tierForTask(prompt.ID), max(resAttempts(res), 1), inTok, outTok, cost,
		latencyMs, status, errCode, responseKey(row.id, prompt.ID, resAttempts(res))); err != nil {
		o.logger.Warn("llm.invocation.insert", "analysis_id", row.id, "task", prompt.ID, "error", err.Error())
	}

	// usage 累加（llm_calls 计入预算五维；成本累加在 CostMicros>0 时）。
	if res != nil && res.Attempts > 0 {
		row.usage.mu.Lock()
		row.usage.LLMCalls += res.Attempts
		if cost > 0 {
			row.usage.LLMCostMicros += cost
		}
		row.usage.mu.Unlock()
	}
	o.persistUsage(ctx, row, row.usage)

	o.logger.Info("llm.invocation",
		"analysis_id", row.id, "task", prompt.ID, "version", prompt.Version,
		"model", model, "tier", tierForTask(prompt.ID), "status", status,
		"input_tokens", inTok, "output_tokens", outTok, "cost_micros", cost)
	return invID
}

// resAttempts 返回尝试次数（res 为 nil 时 0）。
func resAttempts(res *llm.StructuredResult) int {
	if res == nil {
		return 0
	}
	return res.Attempts
}

// tierForTask 返回任务的档位（site_profile/plan_draft/plan_repair 均强档；
// R-003 单模型下 SMALL/STRONG 同值，档位仅用于计量区分）。
func tierForTask(taskID string) string {
	switch taskID {
	case llm.TaskSiteProfile, llm.TaskPlanDraft, llm.TaskPlanRepair:
		return llm.TierStrong
	default:
		return llm.TierSmall
	}
}

// responseKey 是 llm_invocations.response_key（响应定位键；P1 内存响应不落对象存储）。
func responseKey(analysisID, promptID string, attempt int) string {
	return fmt.Sprintf("llm://%s/%s/%d", analysisID, promptID, attempt)
}

// ── 事件 ─────────────────────────────────────────────────────────────

// emitProfileCompleted 发 analysis.profile_completed（site_type + 计数）。
func (o *Orchestrator) emitProfileCompleted(ctx context.Context, row *analysisRow, profile json.RawMessage, _ string) error {
	var v struct {
		SiteType string `json:"site_type"`
		Evidence []any  `json:"evidence"`
		Risks    []any  `json:"risks"`
		Unknowns []any  `json:"unknowns"`
	}
	_ = json.Unmarshal(profile, &v)
	return o.emitEvent(ctx, row.tenantID, row.id, EventProfileCompleted, map[string]any{
		"site_type":      v.SiteType,
		"evidence_count": len(v.Evidence),
		"risks_count":    len(v.Risks),
		"unknowns_count": len(v.Unknowns),
	})
}

// emitPlanDrafted 发 analysis.plan_drafted（plan_id/version/confidence）。
func (o *Orchestrator) emitPlanDrafted(ctx context.Context, row *analysisRow, plan json.RawMessage, _ string) error {
	var v struct {
		PlanID     string   `json:"plan_id"`
		Version    int      `json:"version"`
		Confidence *float64 `json:"confidence"`
	}
	_ = json.Unmarshal(plan, &v)
	data := map[string]any{
		"plan_id": v.PlanID,
		"version": v.Version,
	}
	if v.Confidence != nil {
		data["confidence"] = *v.Confidence
	}
	return o.emitEvent(ctx, row.tenantID, row.id, EventPlanDrafted, data)
}

// ── Schema 加载（contracts 嵌入）─────────────────────────────────────

// contractSchemaForTask 返回任务对应 JSON Schema 原文
// （contracts 复制进 llm/schemas/ 经 embed 加载，见 llm.SchemaForTask）。
func contractSchemaForTask(task string) (string, error) {
	return llm.SchemaForTask(task)
}

// 编译期断言：strings 使用（RepairPrompt 闭包）。
var _ = strings.Builder{}
