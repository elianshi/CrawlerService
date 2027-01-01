// Package dryrun — US-3 干跑执行 + 范围仿真（T-P1-23）+ 自动修订（T-P1-24）。
//
// POST /v1/plans/{plan_id}/dry-run（契约 operationId dryRunPlan，202 异步）：
//
//	受理（同步）：计划存在且属当前租户 → 写 dry_runs 一行（status=running，
//	  plan_version=当前最大版本）→ 返回 {plan_id, version, status: running}。
//	执行（goroutine，P1 单实例、无恢复机制）：validator 校验 + 范围仿真 +
//	  抽样抽取质量 + 落结果（dry_runs 更新 passed|failed + checks/sample_yield/
//	  estimated_*/finished_at；passed → crawl_plans.status=validated）+ 事件
//	  plan.dry_run_completed。
//	修订（T-P1-24，WithRepair 注入后启用）：failed → 同 goroutine ≤2 轮
//	  plan_repair 修订（新版本 crawl_plans + plan_revisions + 事件
//	  analysis.plan_repaired；passed → validated）；轮数耗尽仍 failed →
//	  requires_human 标记 + 最终事件 repair_round=实际轮数。见 repair.go。
//
// base_version 给了且 ≠ 当前版本 → 409；不存在或跨租户 → 404 plan_not_found。
// 同版本重复受理：产生新 dry_runs 行 + 新事件（简单且留痕；注释按 tech-lead
// 倾向定）。
package dryrun

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/elianshi/CrawlerService/control-api/api"
	"github.com/elianshi/CrawlerService/control-api/internal/analysis"
	"github.com/elianshi/CrawlerService/control-api/internal/analysis/validator"
	"github.com/elianshi/CrawlerService/control-api/internal/guard"
	"github.com/elianshi/CrawlerService/control-api/internal/llm"
	"github.com/elianshi/CrawlerService/control-api/internal/platform"
)

// 事件与状态常量。
const (
	EventPlanDryRunCompleted = "plan.dry_run_completed"
	EventPlanRepaired        = "analysis.plan_repaired"
	DryRunStatusRunning      = "running"
	DryRunStatusPassed       = "passed"
	DryRunStatusFailed       = "failed"
)

// 补样约束（契约 docs/05 §3.3：≤6 页 / ≤10MB / ≤20s，全部经 runtime）。
const (
	sampleMaxPages = 6
	sampleMaxBytes = 10 << 20
	sampleMaxSec   = 20
)

// AcceptRequest 是干跑受理结果（202 响应体）。
type AcceptRequest struct {
	PlanID  string `json:"plan_id"`
	Version int    `json:"version"`
	Status  string `json:"status"`
}

// APIError 复用 analysis 侧错误类型（gateway 经别名桥接）。
type APIError = analysis.APIError

// Detail 复用 analysis 侧错误明细项。
type Detail = analysis.Detail

// Service 干跑服务（gateway.PlanDryRunService 实现）。
type Service struct {
	pool   analysis.Querier
	rt     *analysis.RuntimeClient
	events analysis.EventsStore
	guard  *guard.Client
	sv     *validator.SchemaValidator
	log    *slog.Logger
	now    func() time.Time
	prices llm.Pricing

	// repair 修订依赖（T-P1-24；WithRepair 注入，nil = 不修订）。
	repair *repairDeps
}

// NewService 构造服务。sv 为 nil 时 schema 检查跳过（校验器仍跑其余 8 类）。
func NewService(pool analysis.Querier, rt *analysis.RuntimeClient, events analysis.EventsStore, gc *guard.Client, sv *validator.SchemaValidator, logger *slog.Logger) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{pool: pool, rt: rt, events: events, guard: gc, sv: sv, log: logger, now: time.Now, prices: llm.DefaultPricing()}
}

// WithPrices 注入价格表（LLM_PRICE_* 同源；nil 保持默认）。
func (s *Service) WithPrices(p llm.Pricing) *Service {
	s.prices = p
	return s
}

// Accept 处理 POST /v1/plans/{plan_id}/dry-run：受理（同步）+ 异步执行。
// baseVersion nil = 不限版本（默认最新）；给了且 ≠ 当前版本 → 409。
func (s *Service) Accept(ctx context.Context, tenantID, planID string, baseVersion *int) (*AcceptRequest, *APIError) {
	// 1) 计划行（当前最大版本）+ analysis options（预算检查输入）
	var (
		analysisID  string
		version     int
		status      string
		planJSON    []byte
		entryURL    string
		optionsJSON []byte
	)
	row := s.pool.QueryRow(ctx, `
		SELECT p.analysis_id, p.version, p.status, p.plan_json,
		       a.normalized_url, a.options
		FROM control.crawl_plans p
		JOIN control.analyses a ON a.id = p.analysis_id
		WHERE p.id = $1 AND p.tenant_id = $2`,
		planID, tenantID)
	if err := row.Scan(&analysisID, &version, &status, &planJSON, &entryURL,
		&optionsJSON); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, errNotFound("plan_not_found", Detail{"plan_id": planID})
		}
		return nil, errInternal("查询计划失败")
	}
	if baseVersion != nil && *baseVersion != version {
		return nil, errConflict("plan_version_conflict",
			fmt.Sprintf("base_version(%d) ≠ 当前版本(%d)", *baseVersion, version),
			Detail{"plan_id": planID, "expected": version, "given": *baseVersion})
	}
	// options：max_pages / max_llm_cost_micros（创建 analysis 时的预算输入）
	var opts struct {
		MaxPages         *int64 `json:"max_pages"`
		MaxLLMCostMicros *int64 `json:"max_llm_cost_micros"`
	}
	optsMaxPages := 0
	optsLLMCost := int64(0)
	if len(optionsJSON) > 0 && json.Unmarshal(optionsJSON, &opts) == nil {
		if opts.MaxPages != nil {
			optsMaxPages = int(*opts.MaxPages)
		}
		if opts.MaxLLMCostMicros != nil {
			optsLLMCost = *opts.MaxLLMCostMicros
		}
	}

	// 2) 写 dry_runs running 行（同版本重复受理 → 新行 + 新事件，留痕）
	dryRunID := platform.NewID("dr")
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO control.dry_runs (id, plan_id, tenant_id, plan_version, status, checks, created_at)
		VALUES ($1, $2, $3, $4, $5, '[]', now())`,
		dryRunID, planID, tenantID, version, DryRunStatusRunning); err != nil {
		return nil, errInternal("写干跑记录失败")
	}

	// 3) 异步执行（goroutine；P1 单实例，无恢复）
	go s.run(context.WithoutCancel(ctx), tenantID, planID, analysisID, version, dryRunID, dryRunCtx{
		entryURL:     entryURL,
		optsMaxPages: optsMaxPages,
		optsLLMCost:  optsLLMCost,
		planJSON:     planJSON,
		dryRunID:     dryRunID,
	})

	return &AcceptRequest{PlanID: planID, Version: version, Status: DryRunStatusRunning}, nil
}

// dryRunCtx 是受理时从 DB 取到的执行上下文（goroutine 只读）。
// dryRunID 是受理时写的 dry_runs 行 id（修订重跑兜底收尾用）。
// repairRound 携带实际修订轮数（修订重跑路径：finish 事件 repair_round；
// 常规路径为 0）。
type dryRunCtx struct {
	entryURL     string
	optsMaxPages int
	optsLLMCost  int64
	planJSON     []byte
	dryRunID     string
	repairRound  int
}

// run 异步执行：校验 + 仿真 + 抽样 + 落结果 + 事件。
func (s *Service) run(ctx context.Context, tenantID, planID, analysisID string, version int, dryRunID string, dc dryRunCtx) {
	defer func() {
		if r := recover(); r != nil {
			s.log.Error("dryrun.run.panic", "plan_id", planID, "version", version, "panic", r)
		}
	}()

	// 反序列化计划（与 gateway toPlanDetailResponse 同路径）
	var plan api.CrawlPlan
	if len(dc.planJSON) > 0 {
		if err := json.Unmarshal(dc.planJSON, &plan); err != nil {
			s.finish(ctx, tenantID, planID, analysisID, version, dryRunID, nil, dc,
				fmt.Errorf("计划反序列化失败: %w", err))
			return
		}
	}

	// 样本查询（analysis_samples：url/metrics）
	samples, err := s.querySamples(ctx, analysisID)
	if err != nil {
		s.log.Warn("dryrun.samples", "analysis_id", analysisID, "error", err)
	}

	// 侦察信号（site_profiles.profile.signals）：requires_js / estimated_pages
	requiresJS, estPages := s.signals(ctx, analysisID)

	in := validator.Input{
		Plan:            plan,
		EntryURL:        dc.entryURL,
		EstimatedPages:  estPages,
		RequiresJS:      requiresJS,
		SampleURLs:      sampleURLsOf(samples),
		OptionsMaxPages: dc.optsMaxPages,
		MaxLlmCostMicro: dc.optsLLMCost,
	}
	for _, sm := range samples {
		in.SampleMetrics = append(in.SampleMetrics, validator.SampleMetric{
			URL: sm.URL, MarkdownChars: sm.MarkdownChars,
		})
	}

	res, err := validator.Validate(ctx, in, s.sv, nil)
	if err != nil {
		s.finish(ctx, tenantID, planID, analysisID, version, dryRunID, nil, dc, err)
		return
	}

	// 范围仿真：页数区间（侦察 estimated_pages 为下界、budget.max_pages 为上界；
	// estimated_pages 存中值，区间语义写进 estimate check detail）。
	est := s.simulate(dc, plan, res, estPages)
	res.Estimate = est

	// 抽样抽取质量：复用 analysis_samples 缓存算 sample_yield
	sampleYield := s.sampleYield(samples, plan)

	// 补样（≤6 页/≤10MB/≤20s，越界 URL 不发请求）：缓存样本不足且计划
	// 需要样本时补样。P1 只做「缓存不足 → 记 0 补样」路径，实际补样请求
	// 走 runtime（Guard/robots/限速/预算在 runtime 侧）。
	if len(samples) < 2 && len(plan.PageArchetypes) > 0 && s.rt != nil {
		supplemented, bytesTotal := s.supplementSamples(ctx, plan, samples)
		sampleYield = append(sampleYield, supplemented...)
		s.log.Info("dryrun.supplement", "plan_id", planID, "pages", len(supplemented), "bytes", bytesTotal)
	}

	// 落结果
	failed := hasFailed(res.Checks)
	status := DryRunStatusPassed
	if failed {
		status = DryRunStatusFailed
	}
	failedErr := &runErr{status: status, checks: res.Checks, est: est, yield: sampleYield}

	// 修订（T-P1-24）：failed 且注入了修订依赖 → 同 goroutine ≤2 轮；
	// 每轮 runRepair 写新版本行（crawl_plans + plan_revisions + dry_runs
	// 新行 + plan_repaired 事件），新版本经 rerunRepaired 重跑（校验 →
	// 仿真 → finish）；重跑仍 failed → 第 2 轮修订；轮数耗尽仍 failed：
	// checks 补 requires_human 标记 + finish repair_round=实际轮数。
	if failed && s.repair != nil {
		rr := s.runRepair(ctx, tenantID, planID, analysisID, version, dc, res, 1)
		if rr.newPlanID != "" {
			s.rerunRepaired(ctx, tenantID, planID, analysisID, version, dc, failedErr, rr, res)
			return
		}
		// 无新版本（LLM 中断）：按原 failed 收尾。
		s.finish(ctx, tenantID, planID, analysisID, version, dryRunID, res, dc, failedErr)
		return
	}

	s.finish(ctx, tenantID, planID, analysisID, version, dryRunID, res, dc, failedErr)
}

// rerunRepaired 修订后重跑：recordRepair 已为新版本写 dry_runs 新行
// （running），此处对最新版本重跑管线（校验 → 仿真 → finish），最终事件
// 带 repair_round=实际轮数（经 dc.repairRound 传递）。
//
// 重跑仍 failed 且轮数 < 2 → 第 2 轮修订（runRepair round=2）+ 再重跑；
// 轮数耗尽仍 failed → checks 补 requires_human 标记 + finish repair_round。
// 无新行（recordRepair 失败后中断）：按原 dry_runs 行收尾。
//
// failedErr/res 为上一轮（被修订版本）的结果：计划反序列化失败等异常时
// 兜底收尾用。
func (s *Service) rerunRepaired(ctx context.Context, tenantID, planID, analysisID string, version int, dc dryRunCtx, failedErr *runErr, rr repairResult, res *validator.Result) {
	newDryRunID := s.latestDryRunID(ctx, rr.newPlanID, rr.newVersion)
	if newDryRunID == "" {
		// recordRepair 失败 → 无新版本行：按原 dry_runs 行收尾。
		s.finish(ctx, tenantID, planID, analysisID, version, dc.dryRunID, nil, dc,
			&repairWrap{runErr: failedErr, rounds: rr.rounds})
		return
	}
	newDC := dc
	newDC.planJSON = rr.newPlan
	newDC.dryRunID = newDryRunID
	newDC.repairRound = rr.rounds

	// 先对新版本跑校验（不 finish），判定是否还需第 2 轮。
	newRes, err := s.validatePlan(ctx, rr.newPlan, newDC, analysisID)
	if err != nil || newRes == nil {
		// 计划反序列化失败等：按 failed 收尾（事件仍带 repair_round）。
		s.finishErr(ctx, tenantID, rr.newPlanID, analysisID, rr.newVersion, newDryRunID, newDC, failedErr)
		return
	}
	newFailed := hasFailed(newRes.Checks)
	if !newFailed || rr.rounds >= maxRepairRounds {
		// passed → finish（validated + 事件 repair_round）；
		// 轮数耗尽仍 failed → 标记 requires_human + finish（repair_round=2）。
		if newFailed {
			markRequiresHuman(newRes.Checks)
		}
		s.finishNewRun(ctx, tenantID, rr.newPlanID, analysisID, rr.newVersion, newDryRunID, newDC, newRes)
		return
	}
	// 仍 failed 且未达轮数上限 → 第 2 轮修订。
	rr2 := s.runRepair(ctx, tenantID, rr.newPlanID, analysisID, rr.newVersion, newDC, newRes, 2)
	if rr2.newPlanID == "" {
		// LLM 中断：按第 1 轮产物 failed 收尾（事件带 round=1）。
		s.finishNewRun(ctx, tenantID, rr.newPlanID, analysisID, rr.newVersion, newDryRunID, newDC, newRes)
		return
	}
	newDC2 := newDC
	newDC2.planJSON = rr2.newPlan
	newDC2.repairRound = rr2.rounds
	newDC2.dryRunID = s.latestDryRunID(ctx, rr2.newPlanID, rr2.newVersion)
	if newDC2.dryRunID == "" {
		s.finishNewRun(ctx, tenantID, rr.newPlanID, analysisID, rr.newVersion, newDryRunID, newDC, newRes)
		return
	}
	newRes2, err2 := s.validatePlan(ctx, rr2.newPlan, newDC2, analysisID)
	if err2 != nil || newRes2 == nil {
		s.finishErr(ctx, tenantID, rr2.newPlanID, analysisID, rr2.newVersion, newDC2.dryRunID, newDC2, failedErr)
		return
	}
	if hasFailed(newRes2.Checks) {
		markRequiresHuman(newRes2.Checks)
	}
	s.finishNewRun(ctx, tenantID, rr2.newPlanID, analysisID, rr2.newVersion, newDC2.dryRunID, newDC2, newRes2)
}

// finishErr 收尾（异常路径：res 为上一轮结果或 nil，无 est/yield 重算）。
func (s *Service) finishErr(ctx context.Context, tenantID, planID, analysisID string, version int, dryRunID string, dc dryRunCtx, e *runErr) {
	s.finish(ctx, tenantID, planID, analysisID, version, dryRunID, nil, dc, e)
}

// latestDryRunID 返回 plan+version 最新 dry_runs 行 id（无行 → ""）。
func (s *Service) latestDryRunID(ctx context.Context, planID string, version int) string {
	var id string
	err := s.pool.QueryRow(ctx, `
		SELECT id FROM control.dry_runs
		WHERE plan_id = $1 AND plan_version = $2
		ORDER BY created_at DESC LIMIT 1`,
		planID, version).Scan(&id)
	if err != nil {
		return ""
	}
	return id
}

// validatePlan 对计划 JSON 跑校验器（重跑路径复用；不落库不发事件）。
func (s *Service) validatePlan(ctx context.Context, planJSON []byte, dc dryRunCtx, analysisID string) (*validator.Result, error) {
	var plan api.CrawlPlan
	if len(planJSON) > 0 {
		if err := json.Unmarshal(planJSON, &plan); err != nil {
			return nil, fmt.Errorf("计划反序列化失败: %w", err)
		}
	}
	samples, err := s.querySamples(ctx, analysisID)
	if err != nil {
		s.log.Warn("dryrun.samples", "analysis_id", analysisID, "error", err)
	}
	requiresJS, estPages := s.signals(ctx, analysisID)
	in := validator.Input{
		Plan:            plan,
		EntryURL:        dc.entryURL,
		EstimatedPages:  estPages,
		RequiresJS:      requiresJS,
		SampleURLs:      sampleURLsOf(samples),
		OptionsMaxPages: dc.optsMaxPages,
		MaxLlmCostMicro: dc.optsLLMCost,
	}
	for _, sm := range samples {
		in.SampleMetrics = append(in.SampleMetrics, validator.SampleMetric{
			URL: sm.URL, MarkdownChars: sm.MarkdownChars,
		})
	}
	res, err := validator.Validate(ctx, in, s.sv, nil)
	if err != nil {
		return nil, err
	}
	est := s.simulate(dc, plan, res, estPages)
	res.Estimate = est
	return res, nil
}

// finishNewRun 收尾修订后版本（含重跑事件 repair_round=dc.repairRound；
// res 为校验结果——failed 判定由调用方做，此处仅落库）。
func (s *Service) finishNewRun(ctx context.Context, tenantID, planID, analysisID string, version int, dryRunID string, dc dryRunCtx, res *validator.Result) {
	samples, err := s.querySamples(ctx, analysisID)
	if err != nil {
		s.log.Warn("dryrun.samples", "analysis_id", analysisID, "error", err)
	}
	sampleYield := s.sampleYield(samples, planOfJSON(dc))
	failed := hasFailed(res.Checks)
	status := DryRunStatusPassed
	if failed {
		status = DryRunStatusFailed
	}
	s.finish(ctx, tenantID, planID, analysisID, version, dryRunID, res, dc,
		&runErr{status: status, checks: res.Checks, est: res.Estimate, yield: sampleYield})
}

// planOfJSON 返回 dc 对应计划（sampleYield 输入；反序列化失败零值）。
func planOfJSON(dc dryRunCtx) api.CrawlPlan {
	var p api.CrawlPlan
	_ = json.Unmarshal(dc.planJSON, &p)
	return p
}

// repairWrap 携带 runErr + 实际修订轮数（finish 事件 repair_round；
// 收尾兜底路径——正常重跑经 dc.repairRound）。
type repairWrap struct {
	runErr *runErr
	rounds int
}

func (w *repairWrap) Error() string { return w.runErr.Error() }

// runErr 携带 finish 所需结果（避免签名过长）。
type runErr struct {
	status string
	checks []validator.Check
	est    validator.Estimate
	yield  []SampleYield
}

func (e *runErr) Error() string { return e.status }

// finish 更新 dry_runs + crawl_plans.status + 事件。
// e 可为 *runErr（status/checks/est/yield）；*repairWrap 可选附加
// repair_round（收尾兜底路径）；常规路径经 dc.repairRound（修订重跑）。
func (s *Service) finish(ctx context.Context, tenantID, planID, analysisID string, version int, dryRunID string, _ *validator.Result, dc dryRunCtx, e error) {
	st := DryRunStatusFailed
	var (
		checks   []byte
		estPages *int
		estDur   *int
		estCost  *int64
		yield    []byte
	)
	if e != nil {
		var re *runErr
		if errors.As(e, &re) {
			st = re.status
			if b, err := json.Marshal(checksContract(re.checks)); err == nil {
				checks = b
			}
			estPages = &re.est.Pages
			estDur = &re.est.DurationSec
			estCost = &re.est.LLMCostMicros
			if len(re.yield) > 0 {
				if b, err := json.Marshal(re.yield); err == nil {
					yield = b
				}
			}
		}
	}
	// repair_round：修订重跑路径经 dc.repairRound；收尾兜底经 *repairWrap。
	// 优先 dc（正常重跑）；dc 为 0 且错误带 wrap → wrap。
	repRound := 0
	if dc.repairRound > 0 {
		repRound = dc.repairRound
	} else if e != nil {
		var rw *repairWrap
		if errors.As(e, &rw) {
			repRound = rw.rounds
		}
	}

	if _, err := s.pool.Exec(ctx, `
		UPDATE control.dry_runs
		SET status = $2, checks = COALESCE($3, checks),
		    estimated_pages = COALESCE($4, estimated_pages),
		    estimated_duration_sec = COALESCE($5, estimated_duration_sec),
		    estimated_llm_cost_micros = COALESCE($6, estimated_llm_cost_micros),
		    sample_yield = COALESCE($7, sample_yield),
		    finished_at = now()
		WHERE id = $1`,
		dryRunID, st, checks, estPages, estDur, estCost, yield); err != nil {
		s.log.Error("dryrun.update", "dry_run_id", dryRunID, "error", err)
		return
	}

	// passed → crawl_plans.status = validated（仅该 plan_version）
	if st == DryRunStatusPassed {
		if _, err := s.pool.Exec(ctx, `
			UPDATE control.crawl_plans SET status = 'validated'
			WHERE id = $1 AND version = $2 AND status = 'draft'`,
			planID, version); err != nil {
			s.log.Error("dryrun.plan_status", "plan_id", planID, "error", err)
		}
	}

	// 事件 plan.dry_run_completed（subject=analysis；与 analysis.* 共用 seq 序列；
	// 重复受理新 dry_runs 行 → 新事件，不幂等跳过）
	// repair_round：修订实际轮数（0 轮 → nil；契约 integer|null）。
	data := map[string]any{
		"plan_id":        planID,
		"version":        version,
		"dry_run_status": st,
		"repair_round":   nil,
	}
	if repRound > 0 {
		data["repair_round"] = repRound
	}
	var seq int64
	_ = s.pool.QueryRow(ctx, `
		SELECT COALESCE(MAX(seq), 0) + 1 FROM control.task_events
		WHERE subject_kind = 'analysis' AND subject_id = $1`, analysisID).Scan(&seq)
	raw, _ := json.Marshal(data)
	if s.events != nil {
		if err := s.events.Append(ctx, tenantID, analysisID, seq, EventPlanDryRunCompleted, raw); err != nil {
			s.log.Error("dryrun.event", "plan_id", planID, "error", err)
		}
		return
	}
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO control.task_events (event_id, tenant_id, subject_kind, subject_id, seq, type, data)
		VALUES ($1, $2, 'analysis', $3, $4, $5, $6)`,
		platform.NewID("ev"), tenantID, analysisID, seq, EventPlanDryRunCompleted, raw); err != nil {
		s.log.Error("dryrun.event", "plan_id", planID, "error", err)
	}
}

// SampleYield 是 dry_runs.sample_yield 项（契约形状；quality 分析阶段无质量分 → nil，
// T-P1-25 前补）。
type SampleYield struct {
	URL           string   `json:"url"`
	MarkdownChars int      `json:"markdown_chars"`
	Quality       *float64 `json:"quality"`
}

// sampleYield 用 analysis_samples 缓存算 sample_yield（quality 置 nil + 注释留 T-P1-25）。
func (s *Service) sampleYield(samples []sampleRow, plan api.CrawlPlan) []SampleYield {
	out := make([]SampleYield, 0, len(samples))
	for _, sm := range samples {
		out = append(out, SampleYield{URL: sm.URL, MarkdownChars: sm.MarkdownChars, Quality: nil})
	}
	return out
}

// simulate 范围仿真：页数区间。假设见包注释——侦察 estimated_pages 为下界
// （0 = 缺 → budget.max_pages 兜底）、budget.max_pages 为上界；
// estimated_pages 存中值，区间写进 estimate check detail。
func (s *Service) simulate(dc dryRunCtx, plan api.CrawlPlan, res *validator.Result, estPages int) validator.Estimate {
	lower := estPages
	if lower <= 0 {
		lower = plan.Budget.MaxPages
	}
	upper := plan.Budget.MaxPages
	if upper <= 0 {
		upper = lower
	}
	if lower > upper {
		upper = lower
	}
	mid := (lower + upper) / 2

	// 时长 = 页数 / 每 host rps（per_host.delay_ms → rps = 1000/delay；
	// concurrency 1 假设）；LLM 成本 = 页数 × 单页系数（LLM_PRICE_* 同源，
	// 默认 0 → 0）。
	perHost := plan.Strategy.PerHost
	rps := 1.0
	if perHost.DelayMs > 0 {
		rps = 1000.0 / float64(perHost.DelayMs)
	}
	if rps <= 0 {
		rps = 1
	}
	durationSec := int(float64(mid) / rps)
	// LLM 成本 = 页数 × 单页系数。价格表（LLM_PRICE_* 同源）非 0 时按
	// 输入+输出每页 token 估算换算（3k+1k token/页经验值）；为 0 时取占位
	// 系数 1000 micros/页（保守，R-003 默认价 0 → 成本 0 不冲突：占位只在
	// 价格表配置后使用，避免 0 估算掩盖配置）。
	cost := int64(mid) * 1000
	if s.prices.InputPerMillion > 0 || s.prices.OutputPerMillion > 0 {
		per := float64(3000)*s.prices.InputPerMillion/1e6 + float64(1000)*s.prices.OutputPerMillion/1e6
		cost = int64(float64(mid) * math.Ceil(per*1e6))
	}

	est := validator.Estimate{Pages: mid, DurationSec: durationSec, LLMCostMicros: cost}

	// 区间语义写进 estimate check detail
	detail := fmt.Sprintf("估算页数区间 [%d, %d]（sitemap 条数为下界、模板聚类计数和为上界、budget.max_pages 兜底）；estimated_pages=%d",
		lower, upper, mid)
	for i, c := range res.Checks {
		if c.CheckID == "estimate" {
			res.Checks[i].Detail = &detail
			break
		}
	}
	return est
}

// querySamples 返回 analysis_samples（url + metrics.markdown_chars）。
func (s *Service) querySamples(ctx context.Context, analysisID string) ([]sampleRow, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT s.url, COALESCE((s.metrics->>'markdown_chars')::int, 0)
		FROM control.analysis_samples s
		WHERE s.analysis_id = $1 AND s.purpose IN ('analysis', 'sample') AND s.outcome = 'success'
		ORDER BY s.created_at`, analysisID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []sampleRow
	for rows.Next() {
		var r sampleRow
		if err := rows.Scan(&r.URL, &r.MarkdownChars); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

type sampleRow struct {
	URL           string
	MarkdownChars int
}

// signals 从 site_profiles.profile.signals 取 requires_js / estimated_pages。
func (s *Service) signals(ctx context.Context, analysisID string) (requiresJS bool, estPages int) {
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

// supplementSamples 补样：对 plan 首个 archetype 的样本 URL 发 runtime fetch
// （≤6 页 / 总时长 ≤20s；越界 URL 不发）。返回新增 yield 项与总字节。
func (s *Service) supplementSamples(ctx context.Context, plan api.CrawlPlan, existing []sampleRow) ([]SampleYield, int) {
	var out []SampleYield
	totalBytes := 0
	seen := map[string]struct{}{}
	for _, r := range existing {
		seen[r.URL] = struct{}{}
	}
	deadline := time.Now().Add(sampleMaxSec * time.Second)
	count := 0
	for _, arch := range plan.PageArchetypes {
		for _, u := range arch.SampleUrls {
			if count >= sampleMaxPages || totalBytes >= sampleMaxBytes || time.Now().After(deadline) {
				return out, totalBytes
			}
			if _, ok := seen[u]; ok {
				continue
			}
			allowed := s.inURLAllowed(ctx, u, plan.Scope.AllowedHosts)
			if !allowed {
				s.log.Info("dryrun.supplement.skip", "url", u, "reason", "out_of_scope")
				continue
			}
			resp, _, err := s.rt.Fetch(ctx, analysis.FetchRequest{URL: u, Mode: "http", RespectRobots: true})
			if err != nil || resp == nil {
				continue
			}
			totalBytes += resp.BytesRecv
			seen[u] = struct{}{}
			count++
			out = append(out, SampleYield{URL: u, MarkdownChars: resp.BytesRecv, Quality: nil})
		}
	}
	return out, totalBytes
}

func sampleURLsOf(rows []sampleRow) []string {
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.URL)
	}
	return out
}

// checksContract 把 validator.Check 映射为契约 dry_run.checks 形状
// {check_id, status, detail}（field_path/evidence/requires_human 保留进 jsonb，
// REST 摘要只读前三键——T-P1-23 起）。
func checksContract(checks []validator.Check) []map[string]any {
	out := make([]map[string]any, 0, len(checks))
	for _, c := range checks {
		m := map[string]any{"check_id": c.CheckID, "status": c.Status}
		if c.Detail != nil {
			m["detail"] = *c.Detail
		}
		if c.FieldPath != nil {
			m["field_path"] = *c.FieldPath
		}
		if c.Evidence != nil {
			m["evidence"] = *c.Evidence
		}
		if c.RequiresHuman {
			m["requires_human"] = true
		}
		out = append(out, m)
	}
	return out
}

func hasFailed(checks []validator.Check) bool {
	for _, c := range checks {
		if c.Status == validator.StatusFailed {
			return true
		}
	}
	return false
}

// ── 错误构造（复用 analysis 风格）────────────────────────────────────

func errNotFound(message string, details ...analysis.Detail) *APIError {
	return analysis.NewError(404, "not_found", message, details...)
}

func errConflict(code, message string, details ...analysis.Detail) *APIError {
	return analysis.NewError(409, code, message, details...)
}

func errInternal(message string) *APIError {
	return analysis.NewError(500, "internal_error", message)
}

// ── 常量别名（与 llm.Pricing 同源的价格占位）────────────────────────

var _ = llm.DefaultPricing

// inURLAllowed 检查 URL 是否越界（私网/非 allowed_hosts）——不发请求的判定。
// 私网判定复用 guard 客户端（guard/check）；无 guard 时跳过（越界判定由
// runtime 侧兜底）。
func (s *Service) inURLAllowed(ctx context.Context, u string, allowedHosts []string) bool {
	if s.guard == nil {
		return true
	}
	parsed, err := url.Parse(u)
	if err != nil || parsed.Hostname() == "" {
		return false
	}
	if len(allowedHosts) > 0 {
		host := strings.ToLower(parsed.Hostname())
		ok := false
		for _, h := range allowedHosts {
			hl := strings.ToLower(strings.TrimSuffix(h, "."))
			if hl == host || strings.HasSuffix(host, "."+hl) || strings.HasSuffix(hl, "."+host) {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	rej, _, gerr := s.guard.Check(ctx, u)
	if gerr != nil {
		return true // guard 故障不阻塞（runtime 侧兜底）
	}
	return rej == nil
}
