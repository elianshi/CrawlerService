// orchestrator.go — 分析编排器（T-P1-13；docs/03 §3.1/3.2）。
//
// DB 队列认领（FOR UPDATE SKIP LOCKED + lease_owner/lease_expires_at，
// 重启恢复不重复样本——已存在 analysis_samples 按 normalized_url 去重）；
// 阶段 0 确定性侦察（robots/sitemap/llms.txt/首页/框架信号/URL 模板聚类/规模估算）；
// 阶段 1 分层抽样（模板分层 ≤12 样本）+ 渲染采样（疑似 JS 壳/高价值模板，
// ≤4 页并发 2，记录网络观察）；预算五维原子预留、超限停止并给明确状态
// （failed + error.code=analysis_budget_exceeded + stop_reason）。
//
// 事件（task_events；T-P1-14 SSE 直接消费）：analysis.started /
// analysis.recon_completed / analysis.sampling_completed / analysis.failed / analysis.ready。
// 事件写入幂等（同类型已存在则跳过，恢复重放安全）。
package analysis

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/elianshi/CrawlerService/control-api/internal/llm"
	"github.com/elianshi/CrawlerService/control-api/internal/platform"
)

// ── 常量 ─────────────────────────────────────────────────────────────

const (
	// 事件类型（contracts/events/analysis.schema.json）。
	EventAnalysisStarted   = "analysis.started"
	EventReconCompleted    = "analysis.recon_completed"
	EventSamplingCompleted = "analysis.sampling_completed"
	EventProfileCompleted  = "analysis.profile_completed"
	EventPlanDrafted       = "analysis.plan_drafted"
	EventAnalysisReady     = "analysis.ready"
	EventAnalysisFailed    = "analysis.failed"

	// 预算耗尽错误码（docs/05 §1.2 分析类）。
	CodeAnalysisBudgetExceeded = "analysis_budget_exceeded"
	// 站点不可达（首页不可用）。
	CodeSiteUnreachable = "site_unreachable"

	// 样本用途（analysis_samples.purpose）。
	PurposeRecon  = "recon"
	PurposeSample = "sample"
	PurposeRender = "render"

	// maxRenderConcurrency 渲染采样并发上限。
	maxRenderConcurrency = 2

	// maxSitemapFollow 索引 sitemap 跟进子 sitemap 上限。
	maxSitemapFollow = 3
)

// ── 配置 ─────────────────────────────────────────────────────────────

// RunnerConfig 是编排器配置（platform.Env 映射；T-P1-13）。
type RunnerConfig struct {
	Enabled         bool
	MaxRequests     int
	MaxBytes        int64
	MaxDurationSec  int
	MaxLLMCostMicro int64
	MaxLLMCalls     int
	SamplePages     int // 阶段 1 抽样上限（默认 12）
	RenderPages     int // 渲染采样上限（默认 4）
	LeaseSec        int // 认领租约（默认 120）
}

// ── 依赖接口 ─────────────────────────────────────────────────────────

// EventsStore 是事件写入接口（T-P1-14 由 events 包实现；nil = 不写事件）。
type EventsStore interface {
	Append(ctx context.Context, tenantID, subjectID string, seq int64, eventType string, data json.RawMessage) error
}

// ── Orchestrator ─────────────────────────────────────────────────────

// Orchestrator 分析编排器（serve 后台循环；ClaimOne 可单测）。
type Orchestrator struct {
	pool   Querier
	rt     *RuntimeClient
	events EventsStore
	cfg    RunnerConfig

	runnerID string
	logger   *slog.Logger
	nowFunc  func() time.Time

	// llm 是 T-P1-17 LLM 接入层（nil = 跳过 LLM 阶段，P1 骨架测试保持纯确定性）。
	llm    *LLMStage
	prices llm.Pricing
}

// NewOrchestrator 构造编排器。
func NewOrchestrator(pool Querier, rt *RuntimeClient, events EventsStore, cfg RunnerConfig) *Orchestrator {
	return &Orchestrator{
		pool:     pool,
		rt:       rt,
		events:   events,
		cfg:      cfg,
		runnerID: platform.NewID("run"),
		logger:   slog.Default(),
		nowFunc:  time.Now,
	}
}

// WithLLM 注入 LLM 阶段（T-P1-17；nil 保持跳过）。
func (o *Orchestrator) WithLLM(stage *LLMStage) *Orchestrator {
	if stage == nil {
		return o
	}
	o.llm = stage
	o.prices = stage.Pricing()
	return o
}

// WithLogger 注入日志器。
func (o *Orchestrator) WithLogger(l *slog.Logger) *Orchestrator {
	o.logger = l
	return o
}

// Run 后台循环：每 interval 认领并处理一个 queued 分析；ctx 取消即退出。
func (o *Orchestrator) Run(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 2 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			id, err := o.ClaimOne(ctx)
			if err != nil {
				o.logger.Error("orchestrator.claim", "error", err)
				continue
			}
			if id == "" {
				continue
			}
			if err := o.process(ctx, id); err != nil {
				o.logger.Error("orchestrator.process", "analysis_id", id, "error", err)
			}
		}
	}
}

// ClaimOne 认领一个 queued 分析（FOR UPDATE SKIP LOCKED；写租约与 started_at）。
// 返回空串 = 无可认领。
func (o *Orchestrator) ClaimOne(ctx context.Context) (string, error) {
	var id string
	err := o.pool.QueryRow(ctx, `
		WITH claimed AS (
			SELECT id FROM control.analyses
			WHERE status = 'queued'
			ORDER BY created_at
			FOR UPDATE SKIP LOCKED
			LIMIT 1
		)
		UPDATE control.analyses a
		SET status = 'analyzing',
		    started_at = now(),
		    lease_owner = $1,
		    lease_expires_at = now() + ($2 || ' seconds')::interval
		FROM claimed
		WHERE a.id = claimed.id
		RETURNING a.id`,
		o.runnerID, strconv.Itoa(o.cfg.LeaseSec)).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("认领分析: %w", err)
	}
	return id, nil
}

// ── 单分析处理 ───────────────────────────────────────────────────────

// analysisRow 是认领到的分析行（process 输入）。
type analysisRow struct {
	id         string
	tenantID   string
	normalized string
	budget     *Budget
	usage      *Usage
	startedAt  *time.Time
}

// process 执行一个分析：阶段 0 → 阶段 1 → 落状态。
func (o *Orchestrator) process(ctx context.Context, id string) error {
	row, err := o.loadRow(ctx, id)
	if err != nil {
		return err
	}
	if row == nil {
		return nil // 已被他人处理（并发恢复竞态）
	}
	budget := o.budgetForRow(row)
	if row.usage == nil {
		row.usage = &Usage{}
	}

	// analysis.started 事件（幂等：同类型已存在则跳过）
	if err := o.emitEvent(ctx, row.tenantID, row.id, EventAnalysisStarted, map[string]any{
		"status": StatusAnalyzing,
		"input":  map[string]any{"url": row.normalized, "intent": nil},
	}); err != nil {
		return err
	}

	// ── 阶段 0：确定性侦察 ──
	recon, stop, err := o.recon(ctx, row, budget)
	if err != nil {
		return o.fail(ctx, row, stop, err)
	}
	if stop != "" {
		return o.fail(ctx, row, stop, nil)
	}

	// ── 阶段 1：分层抽样 + 渲染采样 ──
	_, stop, err = o.sample(ctx, row, budget, recon)
	if err != nil {
		return o.fail(ctx, row, stop, err)
	}
	if stop != "" {
		return o.fail(ctx, row, stop, nil)
	}

	// ── 阶段 2：LLM（T-P1-17；site_profile → plan_draft → 落库 + 事件）──
	// 预算耗尽（llm_calls/llm_cost）→ 跳过 LLM 阶段直接 ready（部分产出语义：
	// 侦察+抽样已完成，画像/计划可后补；预算类 stop 已在阶段 1 处理）。
	if o.llm != nil {
		if err := o.llmStage(ctx, row, budget, recon); err != nil {
			return o.fail(ctx, row, "", err)
		}
	}

	// ── 完成：ready（LLM 阶段 T-P1-17/19 在此插入）──
	return o.finish(ctx, row)
}

// loadRow 读取分析行（含 budget/usage）。
func (o *Orchestrator) loadRow(ctx context.Context, id string) (*analysisRow, error) {
	var (
		row       analysisRow
		budgetJS  []byte
		usageJS   []byte
		startedAt *time.Time
	)
	err := o.pool.QueryRow(ctx, `
		SELECT id, tenant_id, normalized_url, budget, usage, started_at
		FROM control.analyses WHERE id = $1`, id).
		Scan(&row.id, &row.tenantID, &row.normalized, &budgetJS, &usageJS, &startedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取分析: %w", err)
	}
	row.startedAt = startedAt
	if len(budgetJS) > 0 {
		var b Budget
		if err := json.Unmarshal(budgetJS, &b); err == nil {
			row.budget = &b
		}
	}
	if len(usageJS) > 0 {
		var u Usage
		if err := json.Unmarshal(usageJS, &u); err == nil {
			row.usage = &u
		}
	}
	return &row, nil
}

// budgetForRow 行内 budget 缺失时按配置补默认（best-effort 落库）。
func (o *Orchestrator) budgetForRow(row *analysisRow) *Budget {
	if row.budget != nil {
		return row.budget
	}
	b := Budget{
		MaxRequests:     o.cfg.MaxRequests,
		MaxBytes:        o.cfg.MaxBytes,
		MaxDurationSec:  o.cfg.MaxDurationSec,
		MaxLLMCostMicro: o.cfg.MaxLLMCostMicro,
		MaxLLMCalls:     o.cfg.MaxLLMCalls,
	}
	row.budget = &b
	if _, err := o.pool.Exec(context.Background(),
		`UPDATE control.analyses SET budget = $2 WHERE id = $1 AND budget IS NULL`,
		row.id, MarshalBudget(&b)); err != nil {
		o.logger.Warn("budget.persist", "analysis_id", row.id, "error", err)
	}
	return &b
}

// persistUsage 落用量并续租约（best-effort）。
func (o *Orchestrator) persistUsage(ctx context.Context, row *analysisRow, usage *Usage) {
	if _, err := o.pool.Exec(ctx,
		`UPDATE control.analyses SET usage = $2, lease_expires_at = now() + ($3 || ' seconds')::interval
		 WHERE id = $1`,
		row.id, MarshalUsage(usage), strconv.Itoa(o.cfg.LeaseSec)); err != nil {
		o.logger.Warn("usage.persist", "analysis_id", row.id, "error", err)
	}
}

// ── 阶段 0：侦察 ─────────────────────────────────────────────────────

// ReconOutput 是侦察产出（T-P1-19 SiteProfile 的输入；事件信号摘要来源）。
type ReconOutput struct {
	EntryURL        string        `json:"entry_url"`
	RobotsPresent   bool          `json:"robots_present"`
	RobotsAllows    bool          `json:"robots_allows_crawl"`
	RobotsSitemaps  []string      `json:"robots_sitemaps"`
	SitemapCount    int           `json:"sitemap_urls_count"`
	SitemapIndexed  bool          `json:"sitemap_indexed"`
	LLMSTextPresent bool          `json:"llms_txt_present"`
	LLMSTitle       string        `json:"llms_title,omitempty"`
	HomeSignals     HomeSignals   `json:"home_signals"`
	HomeBytes       int64         `json:"home_bytes"`
	Templates       []URLTemplate `json:"url_templates"`
	EstimatedPages  int           `json:"estimated_pages"`
}

// recon 执行阶段 0（首页 → robots → sitemap → llms.txt → 信号 → 模板聚类）。
// 返回 (产出, stop_reason, err)；stop_reason 非空 = 预算超限或站点不可达。
func (o *Orchestrator) recon(ctx context.Context, row *analysisRow, budget *Budget) (*ReconOutput, string, error) {
	out := &ReconOutput{EntryURL: row.normalized}

	entry, err := url.Parse(row.normalized)
	if err != nil {
		return nil, "", errInvalidRequest("entry url 非法", Detail{"field": "url"})
	}
	origin := entry.Scheme + "://" + entry.Host

	// 1) 首页抓取（走 runtime fetch → Guard/robots/限速）
	home, httpStatus, err := o.fetchViaRuntime(ctx, row, origin+"/", budget, PurposeRecon)
	if err != nil {
		return nil, "", err
	}
	if httpStatus == 0 {
		return nil, CodeSiteUnreachable, nil // 不可达/robots 拒首页 → 站点级失败
	}
	out.HomeBytes = int64(home.BytesRecv)
	row.usage.AddUsage(1, int64(home.BytesRecv))

	// 2) 首页信号（框架/渲染）
	if home.BodyHTML != nil {
		out.HomeSignals = ParseHomeSignals(*home.BodyHTML)
	}
	_ = out.HomeSignals

	// 3) robots.txt
	if robotsRes, _ := o.fetchText(ctx, row, origin+"/robots.txt", budget); robotsRes != nil {
		rp := ParseRobots(*robotsRes, path.Join("/", entry.Path))
		out.RobotsPresent = rp.Present
		out.RobotsAllows = rp.Allowed
		out.RobotsSitemaps = rp.Sitemaps
	}

	// 4) sitemap（显式声明 > /sitemap.xml 惯例；index 跟进一层）
	sitemapURLs := o.collectSitemapURLs(ctx, row, entry, out.RobotsSitemaps, budget)
	out.SitemapCount = len(sitemapURLs)
	// 归一到 origin 主机（sitemap <loc> 可能写 https://mirror-docs.local 而入口是
	// http://…:8081；样本抓取按 origin 主机解析，模板聚类不受 scheme 影响）。
	if len(sitemapURLs) > 0 {
		sitemapURLs = rebaseURLsToOrigin(sitemapURLs, entry.Host)
	}

	// 5) llms.txt
	if llmsRes, _ := o.fetchText(ctx, row, origin+"/llms.txt", budget); llmsRes != nil {
		lr := ParseLLMSText(*llmsRes)
		out.LLMSTextPresent = lr.Present
		out.LLMSTitle = lr.Title
	}

	// 6) URL 模板聚类（sitemap + 首页链接）+ 规模估算
	allURLs := append([]string{}, sitemapURLs...)
	if home.BodyHTML != nil {
		allURLs = append(allURLs, extractHomeLinks(*home.BodyHTML, origin)...)
	}
	out.Templates = ClusterURLTemplates(allURLs, 3)
	out.EstimatedPages = EstimatePages(out.Templates, out.SitemapCount)

	// 7) 用量落库 + 事件
	o.persistUsage(ctx, row, row.usage)
	stop := row.usage.BudgetExhausted(*budget)
	if err := o.emitEvent(ctx, row.tenantID, row.id, EventReconCompleted, map[string]any{
		"signals": map[string]any{
			"robots_present":      out.RobotsPresent,
			"robots_allows_crawl": out.RobotsAllows,
			"sitemap_urls_count":  out.SitemapCount,
			"sitemap_indexed":     out.SitemapIndexed,
			"llms_txt_present":    out.LLMSTextPresent,
			"framework":           out.HomeSignals.Framework,
			"rendering":           out.HomeSignals.Rendering,
			"requires_js":         out.HomeSignals.RequiresJS,
			"estimated_pages":     out.EstimatedPages,
		},
		"url_templates_count": len(out.Templates),
		"sitemap_urls_count":  &out.SitemapCount,
		"estimated_pages":     &out.EstimatedPages,
	}); err != nil {
		return nil, "", err
	}
	return out, stop, nil
}

// fetchViaRuntime 经 runtime 抓取并返回响应与 HTTP 状态；
// 不可达/robots 拒首页返回 httpStatus=0 且 err=nil。
func (o *Orchestrator) fetchViaRuntime(ctx context.Context, row *analysisRow, u string, budget *Budget, purpose string) (*FetchResponse, int, error) {
	resp, rerr, err := o.rt.Fetch(ctx, FetchRequest{URL: u, Mode: "http", RespectRobots: true})
	if err != nil {
		if rerr != nil && (rerr.Code == "connection_error" || rerr.Code == "timeout") {
			return nil, 0, nil // 站点不可达
		}
		return nil, 0, fmt.Errorf("fetch %s: %w", u, err)
	}
	if resp == nil {
		return nil, 0, nil
	}
	row.usage.AddUsage(1, int64(resp.BytesRecv))
	if resp.Outcome != "success" && resp.Outcome != "not_modified" {
		if resp.ErrorCode != nil && *resp.ErrorCode == "robots_disallowed" {
			return nil, 0, nil // robots 拒首页 → 站点级失败
		}
		// 其余可重试类（rate_limited/timeout/connection_error 等）：runtime 侧
		// 已等待预算仍失败 → 站点不可达语义（避免 1 req/s 令牌桶饿死整轮分析）。
		code := ""
		if resp.ErrorCode != nil {
			code = *resp.ErrorCode
		}
		if code == "" || code == "rate_limited" || code == "timeout" || code == "connection_error" {
			return nil, 0, nil
		}
		return nil, 0, fmt.Errorf("fetch %s: outcome=%s", u, resp.Outcome)
	}
	return resp, resp.HTTPStatus, nil
}

// fetchText 抓取文本类资源（robots/llms.txt/sitemap）；404/不可达返回 (nil, nil)。
func (o *Orchestrator) fetchText(ctx context.Context, row *analysisRow, u string, budget *Budget) (*string, error) {
	resp, rerr, err := o.rt.Fetch(ctx, FetchRequest{URL: u, Mode: "http", RespectRobots: true})
	if err != nil {
		if rerr != nil && (rerr.Code == "connection_error" || rerr.Code == "timeout" || rerr.Code == "url_rejected_by_guard") {
			return nil, nil
		}
		return nil, fmt.Errorf("fetch text %s: %w", u, err)
	}
	if resp == nil {
		return nil, nil
	}
	if resp.Outcome != "success" && resp.Outcome != "not_modified" {
		return nil, nil
	}
	row.usage.AddUsage(1, int64(resp.BytesRecv))
	return fetchBodyText(resp), nil
}

// fetchBodyText 取响应正文（markdown 优先，其次 text/html 原文）。
func fetchBodyText(resp *FetchResponse) *string {
	if resp.BodyMarkdown != nil {
		return resp.BodyMarkdown
	}
	if resp.BodyText != nil {
		return resp.BodyText
	}
	return resp.BodyHTML
}

// collectSitemapURLs 解析 sitemap（显式声明 > /sitemap.xml 惯例；index 跟进一层）。
func (o *Orchestrator) collectSitemapURLs(ctx context.Context, row *analysisRow, entry *url.URL, declared []string, budget *Budget) []string {
	candidates := declared
	if len(candidates) == 0 {
		candidates = []string{"/sitemap.xml"}
	}
	origin := entry.Scheme + "://" + entry.Host
	var urls []string
	for _, c := range candidates {
		if row.usage.RequestCount() >= budget.MaxRequests {
			break
		}
		sitemapURL := c
		if !strings.HasPrefix(c, "http") {
			if !strings.HasPrefix(c, "/") {
				sitemapURL = origin + "/" + c
			} else {
				sitemapURL = origin + c
			}
		}
		resp, _, err := o.rt.Fetch(ctx, FetchRequest{URL: sitemapURL, Mode: "http", RespectRobots: true})
		if err != nil || resp == nil || (resp.Outcome != "success" && resp.Outcome != "not_modified") {
			continue
		}
		row.usage.AddUsage(1, int64(resp.BytesRecv))
		body := ""
		if t := fetchBodyText(resp); t != nil {
			body = *t
		}
		parsed := ParseSitemap(body)
		if parsed.IsIndex {
			followed := 0
			for _, e := range parsed.URLs {
				if followed >= maxSitemapFollow || row.usage.RequestCount() >= budget.MaxRequests {
					break
				}
				sub, _, err := o.rt.Fetch(ctx, FetchRequest{URL: e.Loc, Mode: "http", RespectRobots: true})
				if err != nil || sub == nil || sub.Outcome != "success" {
					continue
				}
				followed++
				row.usage.AddUsage(1, int64(sub.BytesRecv))
				subBody := ""
				if t := fetchBodyText(sub); t != nil {
					subBody = *t
				}
				for _, u := range ParseSitemap(subBody).URLs {
					if !u.IsIndex {
						urls = append(urls, u.Loc)
					}
				}
			}
			continue
		}
		for _, u := range parsed.URLs {
			if !u.IsIndex {
				urls = append(urls, u.Loc)
			}
		}
	}
	return urls
}

// ── 阶段 1：分层抽样 + 渲染采样 ──────────────────────────────────────

// SampleRecord 是一个样本（analysis_samples 行）。
type SampleRecord struct {
	URL        string
	Template   string
	Purpose    string
	Outcome    string
	HTTPStatus *int
	BodyBytes  int64
}

// sample 执行阶段 1：模板分层抽样 ≤SamplePages；渲染采样 ≤RenderPages（并发 2）。
// 恢复不重复：已有样本按 normalized_url 去重。
// 返回样本记录与 stop_reason（预算超限）。
func (o *Orchestrator) sample(ctx context.Context, row *analysisRow, budget *Budget, recon *ReconOutput) ([]SampleRecord, string, error) {
	cap := o.cfg.SamplePages
	if cap <= 0 {
		cap = 12
	}
	existing, err := o.sampleURLs(ctx, row.id)
	if err != nil {
		return nil, "", err
	}

	// 分层：每模板 1–3 个代表（模板样本序 = sitemap 优先 + 模板内序）
	var chosen []string
	seen := map[string]struct{}{}
	for _, t := range recon.Templates {
		taken := 0
		for _, s := range t.SampleURLs {
			if taken >= 3 || len(chosen) >= cap {
				break
			}
			if _, dup := seen[s]; dup {
				continue
			}
			seen[s] = struct{}{}
			chosen = append(chosen, s)
			taken++
		}
		if len(chosen) >= cap {
			break
		}
	}

	// 抓取样本（预算内；并发 2）
	var (
		mu      sync.Mutex
		records []SampleRecord
		wg      sync.WaitGroup
		sem     = make(chan struct{}, maxRenderConcurrency)
	)
	for _, u := range chosen {
		if _, dup := existing[strings.TrimRight(u, "/")]; dup {
			continue // 恢复不重复
		}
		if !row.usage.CanReserve(*budget, 1, 0) {
			break
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(u string) {
			defer wg.Done()
			defer func() { <-sem }()
			rec, err := o.fetchSample(ctx, row, u, t_templateOf(u, recon.Templates))
			if err != nil {
				o.logger.Warn("sample.fetch", "url", u, "error", err)
				return
			}
			mu.Lock()
			records = append(records, rec)
			mu.Unlock()
		}(u)
	}
	wg.Wait()

	// 渲染采样：疑似 JS 壳（或高价值模板）→ ≤RenderPages 页
	renderCap := o.cfg.RenderPages
	renderCount := 0
	if renderCap > 0 && recon.HomeSignals.RequiresJS {
		for _, rec := range records {
			if renderCap <= 0 {
				break
			}
			if !row.usage.CanReserve(*budget, 1, 0) {
				break
			}
			if _, err := o.renderSample(ctx, row, rec.URL, recon.Templates); err != nil {
				o.logger.Warn("sample.render", "url", rec.URL, "error", err)
				continue
			}
			renderCount++
			renderCap--
		}
	}

	// 用量落库 + 事件
	o.persistUsage(ctx, row, row.usage)
	stop := row.usage.BudgetExhausted(*budget)
	if err := o.emitEvent(ctx, row.tenantID, row.id, EventSamplingCompleted, map[string]any{
		"samples_count":        len(records),
		"render_samples_count": renderCount,
		"js_shell_detected":    recon.HomeSignals.RequiresJS,
	}); err != nil {
		return nil, "", err
	}
	return records, stop, nil
}

// fetchSample 抓取一个样本并写 analysis_samples（幂等：ON CONFLICT 不更新）。
func (o *Orchestrator) fetchSample(ctx context.Context, row *analysisRow, u, template string) (SampleRecord, error) {
	rec := SampleRecord{URL: u, Template: template, Purpose: PurposeSample}
	resp, _, err := o.rt.Fetch(ctx, FetchRequest{URL: u, Mode: "http", RespectRobots: true})
	if err != nil || resp == nil {
		return rec, err
	}
	rec.HTTPStatus = &resp.HTTPStatus
	rec.BodyBytes = int64(resp.BytesRecv)
	rec.Outcome = resp.Outcome
	row.usage.AddUsage(1, int64(resp.BytesRecv))

	if _, err := o.pool.Exec(ctx, `
		INSERT INTO control.analysis_samples (id, analysis_id, url, normalized_url, template, purpose, fetch_mode, outcome, http_status, metrics, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, now())
		ON CONFLICT (id) DO NOTHING`,
		platform.NewID("sp"), row.id, u, strings.TrimRight(u, "/"), template, PurposeSample, "http", resp.Outcome, resp.HTTPStatus, sampleMetrics(resp)); err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return rec, nil // 并发恢复竞态：已有行
		}
		return rec, fmt.Errorf("写样本: %w", err)
	}
	return rec, nil
}

// renderSample 渲染采样（JS 壳判定 + 网络观察）并写样本行。
func (o *Orchestrator) renderSample(ctx context.Context, row *analysisRow, u string, tpls []URLTemplate) (*RenderSampleResponse, error) {
	resp, rerr, err := o.rt.RenderSample(ctx, RenderSampleRequest{URL: u, TimeoutMs: 30000})
	if err != nil {
		return nil, err
	}
	if rerr != nil {
		// 预期降级（如 CS_HEADLESS_ENABLED=false → provider_unavailable）：
		// 渲染样本可缺，不阻塞整轮分析。
		return nil, rerr
	}
	row.usage.AddUsage(1, 0)
	if _, err := o.pool.Exec(ctx, `
		INSERT INTO control.analysis_samples (id, analysis_id, url, normalized_url, template, purpose, fetch_mode, outcome, metrics, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, now())
		ON CONFLICT (id) DO NOTHING`,
		platform.NewID("sp"), row.id, u, strings.TrimRight(u, "/"), t_templateOf(u, tpls), PurposeRender, "headless_browser", "success", renderMetrics(resp)); err != nil {
		return resp, fmt.Errorf("写渲染样本: %w", err)
	}
	return resp, nil
}

// sampleURLs 返回已有样本的 normalized_url 集合（恢复去重）。
func (o *Orchestrator) sampleURLs(ctx context.Context, analysisID string) (map[string]struct{}, error) {
	rows, err := o.pool.Query(ctx, `SELECT normalized_url FROM control.analysis_samples WHERE analysis_id = $1`, analysisID)
	if err != nil {
		return nil, fmt.Errorf("读样本: %w", err)
	}
	defer rows.Close()
	out := map[string]struct{}{}
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			return nil, err
		}
		out[strings.TrimRight(u, "/")] = struct{}{}
	}
	return out, nil
}

// ── 收尾 ─────────────────────────────────────────────────────────────

// finish 标记 ready（P1 无 LLM 阶段；T-P1-17/19 在此插入）。
func (o *Orchestrator) finish(ctx context.Context, row *analysisRow) error {
	if _, err := o.pool.Exec(ctx, `
		UPDATE control.analyses
		SET status = 'ready', finished_at = now(), lease_owner = NULL, lease_expires_at = NULL
		WHERE id = $1`, row.id); err != nil {
		return fmt.Errorf("标记 ready: %w", err)
	}
	return o.emitEvent(ctx, row.tenantID, row.id, EventAnalysisReady, map[string]any{
		"status": StatusReady,
	})
}

// fail 标记 failed（stop_reason + error 信封；预算耗尽 partial=true）。
func (o *Orchestrator) fail(ctx context.Context, row *analysisRow, stop string, cause error) error {
	errCode := "internal_error"
	errMsg := "分析失败"
	partial := false
	switch stop {
	case CodeSiteUnreachable:
		errCode = CodeSiteUnreachable
		errMsg = "站点不可达"
	case "":
		if cause != nil {
			errMsg = cause.Error()
			var apiErr *APIError
			if errors.As(cause, &apiErr) {
				errCode = apiErr.Code
			}
		}
	default:
		// 预算耗尽类（budget_* / analysis_budget_exceeded）
		errCode = CodeAnalysisBudgetExceeded
		errMsg = "预算耗尽"
		partial = true
	}
	errJSON, _ := json.Marshal(map[string]any{"code": errCode, "message": errMsg, "stop_reason": stop})
	if _, err := o.pool.Exec(ctx, `
		UPDATE control.analyses
		SET status = 'failed', error = $2, stop_reason = $3, finished_at = now(),
		    lease_owner = NULL, lease_expires_at = NULL
		WHERE id = $1`, row.id, errJSON, stop); err != nil {
		return fmt.Errorf("标记 failed: %w", err)
	}
	return o.emitEvent(ctx, row.tenantID, row.id, EventAnalysisFailed, map[string]any{
		"error":   map[string]any{"code": errCode, "message": errMsg},
		"partial": partial,
	})
}

// ── 事件与杂项 ───────────────────────────────────────────────────────

// emitEvent 写 task_events（幂等：同类型事件已存在则跳过；seq = subject 内 max+1）。
// events 为 nil 时直接落库（P1 单实现；EventsStore 接缝留给多写者场景）。
func (o *Orchestrator) emitEvent(ctx context.Context, tenantID, analysisID, eventType string, data map[string]any) error {
	var exists bool
	_ = o.pool.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM control.task_events WHERE subject_kind = 'analysis' AND subject_id = $1 AND type = $2)`,
		analysisID, eventType).Scan(&exists)
	if exists {
		return nil
	}
	var seq int64
	_ = o.pool.QueryRow(ctx, `
		SELECT COALESCE(MAX(seq), 0) + 1 FROM control.task_events
		WHERE subject_kind = 'analysis' AND subject_id = $1`, analysisID).Scan(&seq)
	raw, _ := json.Marshal(data)
	if o.events != nil {
		return o.events.Append(ctx, tenantID, analysisID, seq, eventType, raw)
	}
	_, err := o.pool.Exec(ctx, `
		INSERT INTO control.task_events (event_id, tenant_id, subject_kind, subject_id, seq, type, data)
		VALUES ($1, $2, 'analysis', $3, $4, $5, $6)`,
		platform.NewID("ev"), tenantID, analysisID, seq, eventType, raw)
	return err
}

// rebaseURLsToOrigin 把 sitemap/首页链接的主机归一到入口主机
// （sitemap <loc> 常写 https://host 而入口是 http://host:port；scheme/port 不同
// 但主机相同时按入口重写，主机不同则原样保留）。
func rebaseURLsToOrigin(urls []string, entryHost string) []string {
	if entryHost == "" {
		return urls
	}
	entryURL, err := url.Parse("http://" + entryHost)
	if err != nil {
		return urls
	}
	out := make([]string, 0, len(urls))
	for _, u := range urls {
		parsed, err := url.Parse(u)
		if err != nil || parsed.Host == "" {
			out = append(out, u)
			continue
		}
		if parsed.Hostname() == entryURL.Hostname() && parsed.Host != entryHost {
			parsed.Scheme = entryURL.Scheme
			parsed.Host = entryHost
			out = append(out, parsed.String())
			continue
		}
		out = append(out, u)
	}
	return out
}

// extractHomeLinks 提取首页站内链接（绝对化；供模板聚类）。
func extractHomeLinks(html, origin string) []string {
	var out []string
	seen := map[string]struct{}{}
	for _, m := range linkHrefRE.FindAllStringSubmatch(html, -1) {
		href := m[1]
		if !strings.HasPrefix(href, "/") && !strings.HasPrefix(href, origin) {
			continue
		}
		// 上面已保证 href 以 "/" 或 origin 开头；TrimPrefix 对 "/" 开头是 no-op。
		href = strings.TrimPrefix(href, origin)
		if href == "" || href == "/" {
			continue
		}
		if i := strings.IndexAny(href, "?#"); i >= 0 {
			href = href[:i]
		}
		if _, dup := seen[href]; dup {
			continue
		}
		seen[href] = struct{}{}
		out = append(out, origin+href)
	}
	return out
}

var linkHrefRE = regexp.MustCompile(`(?i)<a[^>]+href=["']([^"']+)["']`)

// sampleMetrics 样本指标（jsonb）。
func sampleMetrics(resp *FetchResponse) json.RawMessage {
	m := map[string]any{}
	if resp.ContentType != nil {
		m["content_type"] = *resp.ContentType
	}
	if resp.Encoding != nil {
		m["encoding"] = *resp.Encoding
	}
	if resp.RateLimit.WaitedMs > 0 {
		m["ratelimit_waited_ms"] = resp.RateLimit.WaitedMs
	}
	// markdown 字符数（dryrun 抽样产出评估输入：T-P1-23 yield_threshold 检查）。
	if body := fetchBodyText(resp); body != nil {
		m["markdown_chars"] = len([]rune(*body))
	}
	out, _ := json.Marshal(m)
	return out
}

// renderMetrics 渲染样本指标。
func renderMetrics(resp *RenderSampleResponse) json.RawMessage {
	m := map[string]any{
		"text_chars": resp.Rendered.TextChars,
		"js_shell":   resp.JSShell,
	}
	if resp.Rendered.Title != nil {
		m["title"] = *resp.Rendered.Title
	}
	if resp.Network != nil {
		m["network_requests"] = len(resp.Network)
	}
	out, _ := json.Marshal(m)
	return out
}

// t_templateOf 返回 URL 所属模板。
func t_templateOf(u string, tpls []URLTemplate) string {
	parsed, err := url.Parse(u)
	if err != nil {
		return ""
	}
	for _, t := range tpls {
		if t.Template == templateOf(parsed.Path) {
			return t.Template
		}
	}
	return templateOf(parsed.Path)
}
