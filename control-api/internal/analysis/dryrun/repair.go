// repair.go — 干跑失败自动修订（T-P1-24）。
//
// 触发：run 判定 failed（且仅 failed；requires_human 不触发）且注入了
// repairDeps → 同一 goroutine 内循环 ≤2 轮：
//
//	validator.BuildRepairInput(res) → llm.Structured（plan_repair prompt，
//	  RepairPrompt 闭包先例 llmstage.runPlanDraft）→ 新计划 JSON
//	  （服务端字段 version=旧+1、source=dry_run_fix、supersedes=旧、
//	  status=draft）→ llm_invocations 计量 → INSERT crawl_plans +
//	  UPDATE 旧版本 superseded + INSERT plan_revisions（round、changes
//	  深 diff、llm_invocation_id）→ 事件 analysis.plan_repaired →
//	  新版本重跑 validate→simulate→sample→finish（passed → validated）。
//
// 轮数耗尽仍 failed：失败 checks 补 requires_human 标记（人工处理路径）；
// 最终 plan.dry_run_completed 事件带 repair_round=实际轮数（0 轮 → nil）。
package dryrun

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/elianshi/CrawlerService/control-api/internal/analysis"
	"github.com/elianshi/CrawlerService/control-api/internal/analysis/validator"
	"github.com/elianshi/CrawlerService/control-api/internal/llm"
	"github.com/elianshi/CrawlerService/control-api/internal/platform"
)

// maxRepairRounds 是自动修订轮数上限（契约事件 round 1–2；DoD ≤2）。
const maxRepairRounds = 2

// repairDeps 是自动修订依赖（WithRepair 注入；nil = 不修订，保持 T-P1-23 行为）。
type repairDeps struct {
	provider     llm.Provider
	prompts      *llm.Registry
	structuredOK bool
	temperature  float64
	maxTokens    int
	modelForTier func(tier string) string
}

// WithRepair 注入修订依赖（prompts 为 nil 时加载 embed.FS 注册表；加载失败
// 返回服务原样——修订能力按未注入处理）。
func (s *Service) WithRepair(provider llm.Provider, prompts *llm.Registry, structuredOK bool, temperature float64, maxTokens int, modelForTier func(tier string) string) *Service {
	if provider == nil {
		return s
	}
	if prompts == nil {
		reg, err := llm.LoadRegistry()
		if err != nil {
			s.log.Warn("dryrun.repair.prompts", "error", err)
			return s
		}
		prompts = reg
	}
	if temperature == 0 {
		temperature = 0.1
	}
	s.repair = &repairDeps{
		provider:     provider,
		prompts:      prompts,
		structuredOK: structuredOK,
		temperature:  temperature,
		maxTokens:    maxTokens,
		modelForTier: modelForTier,
	}
	return s
}

// repairResult 是修订流程结果（finish 事件 repair_round=rounds）。
type repairResult struct {
	rounds     int    // 实际修订轮数（0 = 未修订）
	newPlan    []byte // 最新版本计划 JSON（重跑用；无修订/失败为 nil）
	newPlanID  string // 最新版本 crawl_plans.id（新版本新 id；无新版本为 ""）
	newVersion int    // 最新版本号（无新版本为 0）
}

// runRepair 执行一轮修订（round 由调用方传入——run 主流程为 1，
// rerunRepaired 重跑仍 failed 时为 2）。LLM plan_repair → 服务端字段 →
// 落库（crawl_plans 新版本 + plan_revisions + dry_runs 新行 + 事件
// analysis.plan_repaired）。
//
// 返回 result.rounds 为本次实际修订轮数（0 = LLM 中断/落库失败）；
// newPlanID 非 "" = 有最新版本可重跑。
func (s *Service) runRepair(ctx context.Context, tenantID, planID, analysisID string, version int, dc dryRunCtx, res *validator.Result, round int) repairResult {
	ri := validator.BuildRepairInput(res)
	if len(ri.Failed) == 0 {
		return repairResult{} // requires_human 不触发修订
	}
	if s.repair == nil {
		return repairResult{}
	}
	trigger := triggerCheckIDs(ri.Failed)

	newPlan, invID, err := s.repairRound(ctx, tenantID, planID, analysisID, version, dc, round, ri.Prompt)
	if err != nil {
		s.log.Warn("dryrun.repair", "plan_id", planID, "round", round, "error", err)
		return repairResult{rounds: 0}
	}
	oldPlanJSON := dc.planJSON
	oldVersion := version
	version = version + 1
	changes := deepDiff(oldPlanJSON, newPlan, ri.Prompt)
	newPlanID := platform.NewID("pl") // 新版本新 id（plan_id 唯一性 + GET /v1/plans/{id} 定位新版本）
	if err := s.recordRepair(ctx, tenantID, planID, analysisID, newPlanID, version, round, trigger, changes, invID, newPlan, oldVersion); err != nil {
		s.log.Error("dryrun.repair.record", "plan_id", newPlanID, "round", round, "error", err)
		return repairResult{rounds: round}
	}
	return repairResult{rounds: round, newPlan: newPlan, newPlanID: newPlanID, newVersion: version}
}

// repairRound 执行一轮修订：LLM plan_repair → 服务端字段 → llm_invocations。
// 返回新计划 JSON 与 invocation id。
func (s *Service) repairRound(ctx context.Context, tenantID, planID, analysisID string, version int, dc dryRunCtx, round int, repairPromptText string) ([]byte, string, error) {
	rp, ok := s.repair.prompts.GetLatest(llm.TaskPlanRepair)
	if !ok {
		return nil, "", fmt.Errorf("prompt %s 缺失", llm.TaskPlanRepair)
	}
	schema, err := llm.SchemaForTask(llm.TaskPlanRepair)
	if err != nil {
		return nil, "", err
	}
	data := repairDataJSON(planID, analysisID, version, dc, repairPromptText)
	rendered := llm.BuildPrompt(rp, data)

	model := ""
	if s.repair.modelForTier != nil {
		model = s.repair.modelForTier(llm.TierStrong)
	}
	req := llm.StructuredRequest{
		TaskKind:     llm.TaskPlanRepair,
		Model:        model,
		Tier:         llm.TierStrong,
		Prompt:       rendered,
		Schema:       schema,
		Provider:     s.repair.provider,
		StructuredOK: s.repair.structuredOK,
		Temperature:  s.repair.temperature,
		MaxTokens:    s.repair.maxTokens,
		RepairPrompt: func(prior, schemaErr string) string {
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
		s.logInvocation(ctx, tenantID, analysisID, rp, model, nil, res, llm.StatusError, err.Error())
		return nil, "", fmt.Errorf("plan_repair: %w", err)
	}
	if res.SchemaErr != "" {
		s.logInvocation(ctx, tenantID, analysisID, rp, model, res.Raw, res, llm.StatusInvalid, res.SchemaErr)
		return nil, "", fmt.Errorf("plan_repair 修复重试耗尽: %s", res.SchemaErr)
	}
	invID := s.logInvocation(ctx, tenantID, analysisID, rp, model, res.Raw, res, llm.StatusOK, "")
	newPlan := withRepairServerFields(res.Raw, version+1, version)
	return newPlan, invID, nil
}

// recordRepair 落一轮修订：INSERT crawl_plans（新版本）+ UPDATE 旧版本
// superseded + INSERT plan_revisions（changes/round/llm_invocation_id）+
// INSERT dry_runs（新版本行）+ 事件 analysis.plan_repaired。
func (s *Service) recordRepair(ctx context.Context, tenantID, planID, analysisID, newPlanID string, newVersion, round int, trigger []string, changes []DiffChange, invID string, newPlan []byte, oldVersion int) error {
	dryRunIDNew := platform.NewID("dr")

	if _, err := s.pool.Exec(ctx, `
		INSERT INTO control.crawl_plans (id, analysis_id, tenant_id, version, status, source, supersedes, plan_json, editable_fields, created_by, created_at)
		VALUES ($1, $2, $3, $4, 'draft', 'dry_run_fix', $5, $6, $7, 'system', now())
		ON CONFLICT (analysis_id, version) DO NOTHING`,
		newPlanID, analysisID, tenantID, newVersion, oldVersion, newPlan, analysis.MarshalEditableFields()); err != nil {
		return err
	}
	if _, err := s.pool.Exec(ctx, `
		UPDATE control.crawl_plans SET status = 'superseded'
		WHERE id = $1 AND version = $2`,
		planID, oldVersion); err != nil {
		return err
	}
	if b, err := json.Marshal(changes); err == nil {
		if _, err := s.pool.Exec(ctx, `
			INSERT INTO control.plan_revisions (id, plan_id, tenant_id, version, source, note, round, changes, llm_invocation_id, created_at)
			VALUES ($1, $2, $3, $4, 'dry_run_fix', $5, $6, $7, $8, now())`,
			platform.NewID("pr"), newPlanID, tenantID, newVersion, repairNote(round), round, b, invID); err != nil {
			return err
		}
	}
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO control.dry_runs (id, plan_id, tenant_id, plan_version, status, checks, created_at)
		VALUES ($1, $2, $3, $4, $5, '[]', now())`,
		dryRunIDNew, newPlanID, tenantID, newVersion, DryRunStatusRunning); err != nil {
		return err
	}

	// 事件 analysis.plan_repaired（subject=analysis；与 analysis.* 共用 seq 序列）
	data := map[string]any{
		"plan_id":        newPlanID,
		"version":        newVersion,
		"trigger_checks": trigger,
		"round":          round,
	}
	var seq int64
	_ = s.pool.QueryRow(ctx, `
		SELECT COALESCE(MAX(seq), 0) + 1 FROM control.task_events
		WHERE subject_kind = 'analysis' AND subject_id = $1`, analysisID).Scan(&seq)
	raw, _ := json.Marshal(data)
	if s.events != nil {
		if err := s.events.Append(ctx, tenantID, analysisID, seq, EventPlanRepaired, raw); err != nil {
			s.log.Error("dryrun.event", "plan_id", planID, "error", err)
		}
		return nil
	}
	_, err := s.pool.Exec(ctx, `
		INSERT INTO control.task_events (event_id, tenant_id, subject_kind, subject_id, seq, type, data)
		VALUES ($1, $2, 'analysis', $3, $4, $5, $6)`,
		platform.NewID("ev"), tenantID, analysisID, seq, EventPlanRepaired, raw)
	return err
}

// logInvocation 写 llm_invocations（llmstage.go logInvocation 同口径；
// dryrun 侧无 analysisRow usage 累加——修订计量独立）。
func (s *Service) logInvocation(ctx context.Context, tenantID, analysisID string, prompt *llm.Prompt,
	model string, raw json.RawMessage, res *llm.StructuredResult, status, errCode string) string {
	invID := platform.NewID("inv")
	inTok, outTok := 0, 0
	cost := int64(0)
	if res != nil {
		if res.Usage != nil {
			inTok = res.Usage.InputTokens
			outTok = res.Usage.OutputTokens
			cost = res.Usage.CostMicros(s.prices)
		} else {
			// mock/无 usage：按字符数估算（≈4 字符/token）。
			inTok = len(res.Raw) / 4
			outTok = len(raw) / 4
		}
	}
	attempt := max(resAttempts(res), 1)
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO control.llm_invocations
		(id, tenant_id, analysis_id, task_kind, prompt_id, prompt_version, prompt_sha256,
		 model, model_tier, attempt_no, input_tokens, output_tokens, cost_micros,
		 latency_ms, status, error_code, response_key, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, now())`,
		invID, tenantID, analysisID, prompt.ID, prompt.ID, prompt.Version, prompt.SHA256,
		model, llm.TierStrong, attempt, inTok, outTok, cost,
		0, status, errCode, fmt.Sprintf("llm://%s/%s/%d", analysisID, prompt.ID, attempt)); err != nil {
		s.log.Warn("dryrun.llm.invocation", "analysis_id", analysisID, "task", prompt.ID, "error", err.Error())
	}
	return invID
}

func resAttempts(res *llm.StructuredResult) int {
	if res == nil {
		return 0
	}
	return res.Attempts
}

// repairDataJSON 组装 plan_repair 数据区：上一版计划 + 错误列表 + 分析上下文。
func repairDataJSON(planID, analysisID string, version int, dc dryRunCtx, repairPromptText string) string {
	plan := map[string]any{}
	_ = json.Unmarshal(dc.planJSON, &plan)
	b, _ := json.Marshal(map[string]any{
		"analysis_id": analysisID,
		"plan_id":     planID,
		"version":     version,
		"entry_url":   dc.entryURL,
		"budget": map[string]any{
			"max_pages":          dc.optsMaxPages,
			"max_llm_cost_micro": dc.optsLLMCost,
		},
		"repair_errors": repairPromptText,
	})
	return string(b)
}

// repairNote 是 plan_revisions.note 文本（轮数 + 触发说明）。
func repairNote(round int) string {
	return fmt.Sprintf("干跑失败自动修订第 %d/%d 轮（source=dry_run_fix）", round, maxRepairRounds)
}

// triggerCheckIDs 返回 failed/requires_human 检查的 check_id 列表（去重保序；
// 事件 trigger_checks）。
func triggerCheckIDs(checks []validator.Check) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(checks))
	for _, c := range checks {
		if seen[c.CheckID] {
			continue
		}
		seen[c.CheckID] = true
		out = append(out, c.CheckID)
	}
	return out
}

// withRepairServerFields 服务端填修订版字段（version=新、source=dry_run_fix、
// supersedes=旧、status=draft；LLM 输出覆盖为服务端值——llmstage.withServerFields 先例）。
// plan_id/analysis_id 不改：plan_json 内字段是版本标识，plan_id 沿用原计划
// （同一分析的计划族）；行级 id 由 recordRepair 生成新 id。
func withRepairServerFields(raw json.RawMessage, newVersion, oldVersion int) json.RawMessage {
	var v map[string]any
	if err := json.Unmarshal(raw, &v); err != nil {
		return raw
	}
	v["version"] = newVersion
	v["status"] = "draft"
	v["source"] = "dry_run_fix"
	v["supersedes"] = oldVersion
	out, err := json.Marshal(v)
	if err != nil {
		return raw
	}
	return out
}

// markRequiresHuman 轮数耗尽仍 failed：失败 checks 补 requires_human 标记
// （人工处理路径；不改变 status）。
func markRequiresHuman(checks []validator.Check) {
	for i, c := range checks {
		if c.Status == validator.StatusFailed {
			checks[i].RequiresHuman = true
		}
	}
}
