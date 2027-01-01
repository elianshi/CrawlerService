// Package validator — 计划校验器（T-P1-22）。
//
// 输入：CrawlPlan（api 生成类型）+ 分析上下文（侦察产出、样本、options）；
// 输出：Check 列表（status = passed|failed|requires_human，与契约
// PlanDetailResponse.dry_run.checks 同形；T-P1-23 直接落 dry_runs.checks）。
//
// 9 类检查（逐项 check_id）：
//  1. schema            —— 已落库计划对 crawl-plan.schema.json 复检（jsonschema v5）
//  2. scope_sanity      —— allowed_hosts 与入口域可证关系 / include/exclude 匹配样本 /
//     max_pages 与估算量级（数量级偏离 → requires_human）
//  3. regex_safety      —— RE2 编译 + 模式长度/量词嵌套上限（RE2 无灾难性回溯，
//     断言「长度与嵌套在限内」并在 detail 写明理由）
//  4. selectors         —— page_archetypes[].extract.selectors 抽样验证（注入接口，
//     纯单测友好）
//  5. fetch_mode        —— JS 壳 + http 必须 browser_fallback；fingerprint_browser_mcp
//     显式；cli/provider 白名单
//  6. yield_threshold   —— ≥80% 样本达 expected_yield.min_chars（样本不足 → requires_human）
//  7. estimate          —— 页数/时长/LLM 成本估算（T-P1-23 复用做区间仿真）
//  8. budget_consistency —— budget.max_pages ≤ options.max_pages；recrawl 区间
//  9. compliance        —— respect_robots=false 需 robots_override_reason
//
// 不落库、不发事件（T-P1-23 负责）；失败项经 RepairInput 映射为 plan_repair 输入
// （T-P1-24 用；llmstage.go 的 RepairPrompt 闭包先例）。
package validator

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v5"

	"github.com/elianshi/CrawlerService/control-api/api"
)

// CheckStatus 检查状态三值语义。
const (
	StatusPassed        = "passed"
	StatusFailed        = "failed"
	StatusRequiresHuman = "requires_human"
)

// Check 单条检查结果（与契约 dry_run.checks 同形；field_path/evidence/
// requires_human 为扩展字段，T-P1-23 落库时保留）。
type Check struct {
	CheckID       string  `json:"check_id"`
	Status        string  `json:"status"`
	Detail        *string `json:"detail,omitempty"`
	FieldPath     *string `json:"field_path,omitempty"`
	Evidence      *string `json:"evidence,omitempty"`
	RequiresHuman bool    `json:"requires_human,omitempty"`
}

// Estimate 基础估算（页数/时长/LLM 成本）。
type Estimate struct {
	Pages         int   `json:"pages"`
	DurationSec   int   `json:"duration_sec"`
	LLMCostMicros int64 `json:"llm_cost_micros"`
}

// Result 校验产出。
type Result struct {
	Checks   []Check
	Estimate Estimate // 估算（T-P1-23 复用）
}

// RepairInput 是 failed checks 到 plan_repair 的映射（T-P1-24 用）。
type RepairInput struct {
	// Failed 为 failed/requires_human 检查列表。
	Failed []Check
	// Prompt 为渲染后的错误列表文本（每行一条）。
	Prompt string
}

// SampleMetric 单个样本的抽取指标（yield 阈值检查用）。
type SampleMetric struct {
	URL           string
	MarkdownChars int
}

// Input 校验上下文。
type Input struct {
	Plan            api.CrawlPlan  // 已落库计划（plan_json 反序列化）
	EntryURL        string         // 入口 URL（侦察产出）
	EstimatedPages  int            // 侦察规模估算
	RequiresJS      bool           // 首页信号 home_signals.requires_js
	SampleURLs      []string       // 分析样本 URL（analysis_samples）
	SampleMetrics   []SampleMetric // 样本抽取指标（可选）
	OptionsMaxPages int            // options.max_pages（≤0 表示无限制）
	MaxLlmCostMicro int64          // options.max_llm_cost_micros（≤0 表示无限制）
}

// SchemaValidator 是 schema 复检依赖（注入，避免直接依赖 internal/llm）。
type SchemaValidator struct {
	sch *jsonschema.Schema
}

// NewSchemaValidator 用 crawl-plan.schema.json 构造复检器（raw 为 schema 文本）。
func NewSchemaValidator(raw string) (*SchemaValidator, error) {
	sch, err := jsonschema.CompileString("crawl-plan.schema.json", raw)
	if err != nil {
		return nil, fmt.Errorf("validator: 编译 schema: %w", err)
	}
	return &SchemaValidator{sch: sch}, nil
}

// SelectorClient 是选择器抽样验证接口（注入，纯单测友好；runtime 调用）。
type SelectorClient interface {
	// ValidateSelectors 对 URL 用 selectors 验证抽取；返回每个 selector 的命中数。
	ValidateSelectors(ctx context.Context, url string, selectors []string) (map[string]int, error)
}

// maxPatternLen 是单个正则模式长度上限（RE2 线性，长度即主要成本）。
const maxPatternLen = 512

// maxQuantNest 是量词嵌套深度上限（`{n,m}`/`*`/`+`/`?` 相邻叠加深度的粗略代理）。
const maxQuantNest = 4

// quantNestRE 匹配量词后接嵌套量词（粗略深度代理）。
var quantNestRE = regexp.MustCompile(`(\{[^{}]*\}|[*+?]){2,}`)

// cliWhitelist 是 cli/provider 抓取模式的能力白名单（登记内）。
var cliWhitelist = map[string]bool{"cli": true, "provider": true}

// yieldSampleFloor 是 yield 阈值检查的样本数下限（不足 → requires_human）。
const yieldSampleFloor = 4

// Validate 执行全部 9 类检查（纯函数 + 注入接口；不落库不发事件）。
func Validate(ctx context.Context, in Input, sv *SchemaValidator, sel SelectorClient) (*Result, error) {
	res := &Result{}
	add := func(c Check) { res.Checks = append(res.Checks, c) }

	// 1) schema：已落库计划复检
	checkSchema(in, add, sv)

	// 2) scope_sanity
	checkScope(in, add)

	// 3) regex_safety
	checkRegexSafety(in, add)

	// 4) selectors（注入接口；无 client 时跳过）
	checkSelectors(ctx, in, sel, add)

	// 5) fetch_mode
	checkFetchMode(in, add)

	// 6) yield_threshold
	checkYield(in, add)

	// 7) estimate
	res.Estimate = EstimatePlan(in.Plan)

	// 8) budget_consistency
	checkBudget(in, add)

	// 9) compliance
	checkCompliance(in, add)

	return res, nil
}

// ── 1) schema ────────────────────────────────────────────────────────

func checkSchema(in Input, add func(Check), sv *SchemaValidator) {
	if sv == nil {
		return
	}
	planJSON, err := json.Marshal(in.Plan)
	if err != nil {
		add(Check{CheckID: "schema", Status: StatusFailed, Detail: str("计划序列化失败")})
		return
	}
	var v any
	if err := json.Unmarshal(planJSON, &v); err != nil {
		add(Check{CheckID: "schema", Status: StatusFailed, Detail: str("计划 JSON 解析失败")})
		return
	}
	if err := sv.sch.Validate(v); err != nil {
		add(Check{CheckID: "schema", Status: StatusFailed, Detail: str("schema 复检未通过: " + err.Error())})
		return
	}
	add(Check{CheckID: "schema", Status: StatusPassed})
}

// ── 2) scope_sanity ──────────────────────────────────────────────────

func checkScope(in Input, add func(Check)) {
	notes := []string{}
	failed := false

	entry, err := url.Parse(in.EntryURL)
	if err == nil && len(in.Plan.Scope.AllowedHosts) > 0 {
		host := strings.ToLower(entry.Hostname())
		proven := false
		for _, h := range in.Plan.Scope.AllowedHosts {
			hl := strings.ToLower(strings.TrimSuffix(h, "."))
			if hl == host || strings.HasSuffix(host, "."+hl) || strings.HasSuffix(hl, "."+host) {
				proven = true
				break
			}
		}
		if !proven {
			add(Check{CheckID: "scope_sanity", Status: StatusRequiresHuman, RequiresHuman: true,
				FieldPath: str("scope.allowed_hosts"),
				Detail:    str(fmt.Sprintf("allowed_hosts 与入口域 %s 无可证同域/子域关系", host))})
		} else {
			notes = append(notes, "allowed_hosts 与入口域可证")
		}
	}

	// include_patterns 至少匹配 1 个样本 URL
	if len(in.Plan.Scope.IncludePatterns) > 0 && len(in.SampleURLs) > 0 && !failed {
		matched := false
		for _, p := range in.Plan.Scope.IncludePatterns {
			re, cerr := regexp.Compile(p.Pattern)
			if cerr != nil {
				continue
			}
			for _, u := range in.SampleURLs {
				if re.MatchString(u) {
					matched = true
					break
				}
			}
			if matched {
				break
			}
		}
		if !matched {
			add(Check{CheckID: "scope_sanity", Status: StatusFailed, FieldPath: str("scope.include_patterns"),
				Detail: str("include_patterns 不匹配任何样本 URL")})
			failed = true
		}
	}

	// exclude_patterns 不排除入口 URL
	if len(in.Plan.Scope.ExcludePatterns) > 0 && in.EntryURL != "" && !failed {
		excluded := false
		for _, p := range in.Plan.Scope.ExcludePatterns {
			re, cerr := regexp.Compile(p.Pattern)
			if cerr != nil {
				continue
			}
			if re.MatchString(in.EntryURL) {
				excluded = true
				break
			}
		}
		if excluded {
			add(Check{CheckID: "scope_sanity", Status: StatusFailed, FieldPath: str("scope.exclude_patterns"),
				Detail: str("exclude_patterns 排除了入口 URL")})
			failed = true
		}
	}

	// max_pages 与估算量级：数量级偏离（>10x 或 <0.1x）→ requires_human
	if in.EstimatedPages > 0 && in.Plan.Budget.MaxPages > 0 && !failed {
		ratio := float64(in.Plan.Budget.MaxPages) / float64(in.EstimatedPages)
		if ratio > 10 || ratio < 0.1 {
			add(Check{CheckID: "scope_sanity", Status: StatusRequiresHuman, RequiresHuman: true,
				FieldPath: str("budget.max_pages"),
				Detail: str(fmt.Sprintf("max_pages(%d) 与估算(%d) 量级偏离 %.1fx",
					in.Plan.Budget.MaxPages, in.EstimatedPages, ratio))})
		}
	}

	if len(notes) > 0 && !failed {
		add(Check{CheckID: "scope_sanity", Status: StatusPassed, Detail: str(strings.Join(notes, "；"))})
	}
}

// ── 3) regex_safety ──────────────────────────────────────────────────

func checkRegexSafety(in Input, add func(Check)) {
	var bad []string
	for _, group := range []struct {
		name string
		pats []api.UrlPattern
	}{
		{"include", in.Plan.Scope.IncludePatterns},
		{"exclude", in.Plan.Scope.ExcludePatterns},
	} {
		for _, p := range group.pats {
			if len(p.Pattern) > maxPatternLen {
				bad = append(bad, fmt.Sprintf("%s 模式超长（%d>%d）", group.name, len(p.Pattern), maxPatternLen))
				continue
			}
			re, cerr := regexp.Compile(p.Pattern)
			if cerr != nil {
				bad = append(bad, fmt.Sprintf("%s 模式编译失败: %v", group.name, cerr))
				continue
			}
			if nest := quantNestRE.FindString(re.String()); nest != "" {
				depth := strings.Count(nest, "{") + strings.Count(nest, "*") + strings.Count(nest, "+")
				if depth > maxQuantNest {
					bad = append(bad, fmt.Sprintf("%s 量词嵌套过深: %s", group.name, nest))
				}
			}
		}
	}
	if len(bad) > 0 {
		add(Check{CheckID: "regex_safety", Status: StatusFailed,
			Detail:    str(strings.Join(bad, "；")),
			FieldPath: str("scope.*_patterns[].pattern")})
	} else {
		add(Check{CheckID: "regex_safety", Status: StatusPassed, Detail: str(
			fmt.Sprintf("RE2 线性无灾难性回溯；模式长度 ≤%d、量词嵌套 ≤%d 在限内",
				maxPatternLen, maxQuantNest))})
	}
}

// ── 4) selectors ─────────────────────────────────────────────────────

func checkSelectors(ctx context.Context, in Input, sel SelectorClient, add func(Check)) {
	if sel == nil || len(in.SampleURLs) == 0 {
		return
	}
	missed, checked := 0, 0
	for _, arch := range in.Plan.PageArchetypes {
		sels := selectorsOf(arch.Extract.Selectors)
		if len(sels) == 0 {
			continue
		}
		hits, err := sel.ValidateSelectors(ctx, in.SampleURLs[0], sels)
		if err != nil {
			add(Check{CheckID: "selectors", Status: StatusFailed,
				FieldPath: str("page_archetypes[*].extract.selectors"),
				Detail:    str("抽样验证失败: " + err.Error())})
			return
		}
		for _, s := range sels {
			checked++
			if hits[s] == 0 {
				missed++
			}
		}
	}
	if checked == 0 {
		return
	}
	if missed > 0 {
		add(Check{CheckID: "selectors", Status: StatusFailed,
			FieldPath: str("page_archetypes[*].extract.selectors"),
			Detail:    str(fmt.Sprintf("%d/%d 选择器未命中样本", missed, checked))})
	} else {
		add(Check{CheckID: "selectors", Status: StatusPassed,
			Detail: str(fmt.Sprintf("%d 选择器全部命中样本", checked))})
	}
}

// selectorsOf 把 extract.selectors 具名结构展平为选择器列表。
func selectorsOf(s struct {
	Author      *string `json:"author"`
	Breadcrumbs *string `json:"breadcrumbs"`
	Content     *string `json:"content"`
	Date        *string `json:"date"`
	Title       *string `json:"title"`
}) []string {
	var out []string
	for _, v := range []*string{s.Author, s.Breadcrumbs, s.Content, s.Date, s.Title} {
		if v != nil && *v != "" {
			out = append(out, *v)
		}
	}
	return out
}

// ── 5) fetch_mode ────────────────────────────────────────────────────

func checkFetchMode(in Input, add func(Check)) {
	var bad []string
	if anyToString(in.Plan.Strategy.DefaultFetch.Mode) == "http" &&
		in.RequiresJS && !in.Plan.Strategy.DefaultFetch.BrowserFallback {
		bad = append(bad, "JS 壳站点 + fetch.mode=http 需 browser_fallback=true")
	}
	for i, arch := range in.Plan.PageArchetypes {
		mode := anyToString(arch.Fetch.Mode)
		switch mode {
		case "http":
			if in.RequiresJS && !arch.Fetch.BrowserFallback {
				bad = append(bad, fmt.Sprintf("archetype[%d] JS 壳 + http 需 browser_fallback", i))
			}
		case "fingerprint_browser_mcp":
			if !in.RequiresJS {
				bad = append(bad, fmt.Sprintf("archetype[%d] fingerprint_browser_mcp 需 JS 壳显式", i))
			}
		case "cli", "provider":
			if !cliWhitelist[mode] {
				bad = append(bad, fmt.Sprintf("archetype[%d] 模式 %s 不在白名单", i, mode))
			}
		}
	}
	if len(bad) > 0 {
		add(Check{CheckID: "fetch_mode", Status: StatusFailed, Detail: str(strings.Join(bad, "；")),
			FieldPath: str("strategy.default_fetch / page_archetypes[*].fetch")})
	} else {
		add(Check{CheckID: "fetch_mode", Status: StatusPassed})
	}
}

func anyToString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	if s, ok := v.(*string); ok && s != nil {
		return *s
	}
	return ""
}

// ── 6) yield_threshold ───────────────────────────────────────────────

func checkYield(in Input, add func(Check)) {
	if len(in.Plan.PageArchetypes) == 0 {
		return
	}
	minChars := in.Plan.PageArchetypes[0].ExpectedYield.MinChars
	if minChars <= 0 {
		add(Check{CheckID: "yield_threshold", Status: StatusRequiresHuman, RequiresHuman: true,
			FieldPath: str("page_archetypes[*].expected_yield.min_chars"),
			Detail:    str("min_chars 未设，无法判定产出阈值")})
		return
	}
	if len(in.SampleMetrics) < yieldSampleFloor {
		add(Check{CheckID: "yield_threshold", Status: StatusRequiresHuman, RequiresHuman: true,
			FieldPath: str("page_archetypes[*].expected_yield.min_chars"),
			Detail:    str(fmt.Sprintf("样本不足（%d<%d），无法判定 ≥80%% 达 min_chars", len(in.SampleMetrics), yieldSampleFloor))})
		return
	}
	pass := 0
	for _, m := range in.SampleMetrics {
		if m.MarkdownChars >= minChars {
			pass++
		}
	}
	ratio := float64(pass) / float64(len(in.SampleMetrics))
	if ratio >= 0.8 {
		add(Check{CheckID: "yield_threshold", Status: StatusPassed,
			Detail: str(fmt.Sprintf("%.0f%% 样本达 min_chars(%d)", ratio*100, minChars))})
	} else {
		add(Check{CheckID: "yield_threshold", Status: StatusFailed,
			FieldPath: str("page_archetypes[*].expected_yield.min_chars"),
			Detail:    str(fmt.Sprintf("仅 %.0f%% 样本达 min_chars(%d)，要求 ≥80%%", ratio*100, minChars))})
	}
}

// ── 7) estimate ──────────────────────────────────────────────────────

// EstimatePlan 基础估算：页数取 budget.max_pages（无则 100 兜底），
// 时长按 1.5s/页，成本取 budget.max_llm_cost_micros。T-P1-23 做区间仿真时
// 替换/扩展（本卡只出基础估算与 check）。
func EstimatePlan(p api.CrawlPlan) Estimate {
	pages := p.Budget.MaxPages
	if pages <= 0 {
		pages = 100
	}
	duration := int(math.Ceil(float64(pages) * 1.5))
	return Estimate{Pages: pages, DurationSec: duration, LLMCostMicros: int64(p.Budget.MaxLlmCostMicros)}
}

// ── 8) budget_consistency ────────────────────────────────────────────

func checkBudget(in Input, add func(Check)) {
	var bad []string
	if in.OptionsMaxPages > 0 && in.Plan.Budget.MaxPages > in.OptionsMaxPages {
		bad = append(bad, fmt.Sprintf("budget.max_pages(%d) > options.max_pages(%d)",
			in.Plan.Budget.MaxPages, in.OptionsMaxPages))
	}
	if in.MaxLlmCostMicro > 0 && int64(in.Plan.Budget.MaxLlmCostMicros) > in.MaxLlmCostMicro {
		bad = append(bad, fmt.Sprintf("budget.max_llm_cost_micros(%d) > options(%d)",
			in.Plan.Budget.MaxLlmCostMicros, in.MaxLlmCostMicro))
	}
	if in.Plan.Recrawl.MinIntervalHours > in.Plan.Recrawl.DefaultIntervalHours ||
		in.Plan.Recrawl.DefaultIntervalHours > in.Plan.Recrawl.MaxIntervalHours {
		bad = append(bad, fmt.Sprintf("recrawl 区间 %g ≤ %g ≤ %g 不成立",
			in.Plan.Recrawl.MinIntervalHours, in.Plan.Recrawl.DefaultIntervalHours, in.Plan.Recrawl.MaxIntervalHours))
	}
	if len(bad) > 0 {
		add(Check{CheckID: "budget_consistency", Status: StatusFailed, Detail: str(strings.Join(bad, "；")),
			FieldPath: str("budget / recrawl")})
	} else {
		add(Check{CheckID: "budget_consistency", Status: StatusPassed})
	}
}

// ── 9) compliance ────────────────────────────────────────────────────

func checkCompliance(in Input, add func(Check)) {
	if !in.Plan.Scope.RespectRobots {
		if in.Plan.Scope.RobotsOverrideReason == nil || strings.TrimSpace(*in.Plan.Scope.RobotsOverrideReason) == "" {
			add(Check{CheckID: "compliance", Status: StatusFailed, FieldPath: str("scope.robots_override_reason"),
				Detail: str("respect_robots=false 需 robots_override_reason 非空")})
			return
		}
	}
	add(Check{CheckID: "compliance", Status: StatusPassed})
}

// ── RepairInput：failed checks → plan_repair 输入（T-P1-24）──────────

// BuildRepairInput 把 failed/requires_human 检查渲染成 plan_repair 错误列表。
func BuildRepairInput(res *Result) RepairInput {
	var lines []string
	var failed []Check
	for _, c := range res.Checks {
		if c.Status == StatusFailed || c.Status == StatusRequiresHuman {
			failed = append(failed, c)
			if c.Detail != nil {
				lines = append(lines, fmt.Sprintf("- [%s] %s%s", c.CheckID, *c.Detail, fieldSuffix(c.FieldPath)))
			} else {
				lines = append(lines, fmt.Sprintf("- [%s]%s", c.CheckID, fieldSuffix(c.FieldPath)))
			}
		}
	}
	if len(lines) == 0 {
		return RepairInput{Prompt: ""}
	}
	return RepairInput{
		Failed: failed,
		Prompt: "计划校验未通过，修复以下检查项：\n" + strings.Join(lines, "\n"),
	}
}

func fieldSuffix(p *string) string {
	if p != nil && *p != "" {
		return "（字段 " + *p + "）"
	}
	return ""
}

func str(s string) *string { return &s }
