// Package llm — LLM 接入层（T-P1-17）。
//
// Provider 接口（mock / OpenAI 兼容直连两种实现）+ Structured 结构化输出
// （response_format json_schema 优先，回落 JSON 抽取 + Schema 校验 +
// 修复重试 ≤2）+ prompt 注册表（prompts/<id>/v<N>.md embed.FS，
// 常量 PromptRef "site_profile@1"）+ 数据区封装（随机边界标记、转义、
// data only 声明）+ 价格表成本（整数 micros，LLM_PRICE_* 配置）。
//
// 日志不含 key/网页正文：请求/响应只记 prompt_id/version、model、tier、
// attempt、tokens、latency、status、error code；正文只在数据区（user 消息）。
// 成本换算：cost_micros = ceil(in/1e6 × price_in_usd + out/1e6 × price_out_usd)。
package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v5"
)

// ── 常量 ─────────────────────────────────────────────────────────────

// 任务类型（llm_invocations.task_kind）。
const (
	TaskSiteProfile = "site_profile"
	TaskPlanDraft   = "plan_draft"
	TaskPlanRepair  = "plan_repair"
)

// 模型档位（llm_invocations.model_tier）。
const (
	TierSmall  = "small"
	TierStrong = "strong"
)

// 调用状态（llm_invocations.status）。
const (
	StatusOK      = "ok"
	StatusError   = "error"
	StatusInvalid = "invalid"
)

// 默认模型档位（任务卡未指定；契约 site_profile 走强档，plan_draft 走强档）。
const (
	DefaultTierSmall  = TierStrong
	DefaultTierStrong = TierStrong
)

// maxSchemaRetries 是 Schema 校验失败后的修复重试上限（任务卡 ≤2）。
const maxSchemaRetries = 2

// Provider 是一次 LLM 调用（chat/completions 语义；OpenAI 兼容端点或 mock）。
// model/tier 由调用方按 Prompt 档位解析后传入；usage 为 null 时
// Structured 以字符数估算 tokens（mock 无 usage）。
type Provider interface {
	Chat(ctx context.Context, req ChatRequest) (*ChatResponse, error)
}

// ── 请求/响应 ────────────────────────────────────────────────────────

// ChatRequest 是一次结构化输出请求。
type ChatRequest struct {
	TaskKind     string // site_profile | plan_draft | plan_repair
	Model        string // 已解析模型名
	Tier         string // small | strong
	PromptRef    string // 渲染后 prompt（prompt 文件 + 数据区）
	Schema       string // JSON Schema 原文（response_format json_schema 用）
	Temperature  float64
	MaxTokens    int
	StructuredOK bool // 端点是否支持 response_format json_schema
}

// ChatResponse 是一次调用响应。
type ChatResponse struct {
	Content      string
	Usage        *Usage
	FinishReason string // stop | length | error | invalid_schema | …
}

// Usage 是 token 用量（OpenAI usage 字段；mock 为 null）。
type Usage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
}

// CostMicros 返回整数 micros 成本（按价格表；usage 为 null 返回 0）。
func (u *Usage) CostMicros(pricing Pricing) int64 {
	if u == nil {
		return 0
	}
	in := float64(u.InputTokens) / 1e6 * pricing.InputPerMillion
	out := float64(u.OutputTokens) / 1e6 * pricing.OutputPerMillion
	total := in + out
	if total <= 0 {
		return 0
	}
	return int64(math.Ceil(total))
}

// ── 错误 ─────────────────────────────────────────────────────────────

// APIError 是 provider 错误（code 供 llm_invocations.error_code / fail 映射）。
type APIError struct {
	Status  int
	Code    string
	Message string
}

func (e *APIError) Error() string { return fmt.Sprintf("%s: %s", e.Code, e.Message) }

// Retryable 报告是否可重试（网络/超时/429/5xx）。
func (e *APIError) Retryable() bool {
	return e.Code == "timeout" || e.Code == "connection_error" ||
		e.Status == 429 || e.Status >= 500
}

// ── Schema 校验（jsonschema v5；draft 2020-12）────────────────────────

// NewSchema 编译 JSON Schema 原文（contracts/*.schema.json 直接可用）。
func NewSchema(raw string) (*jsonschema.Schema, error) {
	sch, err := jsonschema.CompileString("llm://schema", raw)
	if err != nil {
		return nil, err
	}
	return sch, nil
}

// Validate 校验 JSON 值；返回 SchemaError（ValidationError 树）或 nil。
func Validate(sch *jsonschema.Schema, v any) error {
	return sch.Validate(v)
}

// DecodeContent 解析 JSON 内容：先整体解析；失败则抽取首个 ```json fenced
// 块再解析（回落路径——部分端点把 JSON 包在代码块里）。
func DecodeContent(content string) (json.RawMessage, error) {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return nil, errors.New("空内容")
	}
	var raw json.RawMessage
	if err := json.Unmarshal([]byte(trimmed), &raw); err == nil {
		return raw, nil
	}
	// fenced 代码块抽取（```json … ```）
	const fence = "```"
	if idx := strings.Index(trimmed, fence); idx >= 0 {
		start := idx + len(fence)
		rest := trimmed[start:]
		if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
			rest = rest[nl+1:]
		}
		if end := strings.Index(rest, fence); end >= 0 {
			candidate := strings.TrimSpace(rest[:end])
			if err := json.Unmarshal([]byte(candidate), &raw); err == nil {
				return raw, nil
			}
		}
	}
	return nil, fmt.Errorf("JSON 解析失败: %w", json.Unmarshal([]byte(trimmed), &raw))
}

// ── Structured 结构化输出（json_schema 优先 → JSON 抽取 + Schema 校验 + 修复重试 ≤2）──

// StructuredRequest 是 Structured 的输入。
type StructuredRequest struct {
	TaskKind     string // site_profile | plan_draft | plan_repair
	Model        string
	Tier         string
	Prompt       string // 已渲染 prompt（文件 + 数据区）
	Schema       string // JSON Schema 原文（json_schema response_format 用）
	Provider     Provider
	StructuredOK bool // 端点支持 response_format json_schema（R-003 待实测）
	Temperature  float64
	MaxTokens    int
	// RepairPrompt 可选：plan_repair 渲染（校验失败时以错误列表+原输出修复）。
	// 为 nil 时用同 Provider 重发原 prompt（Schema 错误信息附于数据区后）。
	RepairPrompt func(prior string, schemaErr string) string
	// ValidateExtra 可选：Schema 校验通过后的额外校验（T-P1-19 证据引用等）。
	// 返回错误时并入修复重试通道（≤maxSchemaRetries 次），错误消息进入
	// RepairPrompt 回调的 schemaErr 参数。
	ValidateExtra func(v any) error
}

// StructuredResult 是一次结构化输出结果。
type StructuredResult struct {
	Raw       json.RawMessage // 最终输出（校验通过的 JSON）
	Value     any             // 反序列化值（供 Schema 校验；调用方可忽略）
	Attempts  int             // 实际调用次数（1 = 无修复重试）
	SchemaErr string          // 最后一次校验错误（空 = 通过）
	Usage     *Usage          // 最后一次调用的 token 用量（成本计量；mock 为 nil）
}

// Structured 执行结构化输出：
//  1. 首选 response_format=json_schema（StructuredOK 时带 schema）；
//  2. 解析内容（整体 JSON 或 fenced 抽取）；
//  3. Schema 校验；失败则修复重试（≤2 次，用 RepairPrompt 或重发原 prompt 附错误）。
//
// 返回 SchemaErr 非空 = 重试耗尽仍未通过（调用方按 invalid 状态落库/降级）。
func Structured(ctx context.Context, req StructuredRequest) (*StructuredResult, error) {
	if req.Provider == nil {
		return nil, errors.New("llm: provider 为 nil")
	}
	sch, err := NewSchema(req.Schema)
	if err != nil {
		return nil, fmt.Errorf("llm: schema 编译: %w", err)
	}

	prompt := req.Prompt
	var prior string
	result := &StructuredResult{}
	for attempt := 1; attempt <= maxSchemaRetries+1; attempt++ {
		resp, err := req.Provider.Chat(ctx, ChatRequest{
			TaskKind:     req.TaskKind,
			Model:        req.Model,
			Tier:         req.Tier,
			PromptRef:    prompt,
			Schema:       req.Schema,
			Temperature:  req.Temperature,
			MaxTokens:    req.MaxTokens,
			StructuredOK: req.StructuredOK,
		})
		if err != nil {
			return nil, err
		}
		result.Attempts = attempt
		result.Usage = resp.Usage

		raw, derr := DecodeContent(resp.Content)
		if derr != nil {
			prior = resp.Content
			result.Usage = resp.Usage
			if attempt <= maxSchemaRetries {
				prompt = repairPrompt(req, prior, derr.Error(), result)
				continue
			}
			result.Raw = raw
			result.SchemaErr = derr.Error()
			return result, nil
		}
		var v any
		if err := json.Unmarshal(raw, &v); err != nil {
			prior = resp.Content
			result.Usage = resp.Usage
			if attempt <= maxSchemaRetries {
				prompt = repairPrompt(req, prior, err.Error(), result)
				continue
			}
			result.Raw = raw
			result.SchemaErr = err.Error()
			return result, nil
		}
		verr := sch.Validate(v)
		if verr == nil && req.ValidateExtra != nil {
			verr = req.ValidateExtra(v)
		}
		if verr != nil {
			prior = string(raw)
			result.Usage = resp.Usage
			if attempt <= maxSchemaRetries {
				prompt = repairPrompt(req, prior, verr.Error(), result)
				continue
			}
			result.Raw = raw
			result.Value = v
			result.SchemaErr = verr.Error()
			return result, nil
		}
		result.Raw = raw
		result.Value = v
		result.Usage = resp.Usage
		return result, nil
	}
	return result, nil
}

// repairPrompt 组装修复重试的 prompt（RepairPrompt 优先；否则原 prompt 附错误）。
func repairPrompt(req StructuredRequest, prior, schemaErr string, result *StructuredResult) string {
	if req.RepairPrompt != nil {
		return req.RepairPrompt(prior, schemaErr)
	}
	var b strings.Builder
	b.WriteString(req.Prompt)
	b.WriteString("\n\n上次输出未通过校验，错误：\n")
	b.WriteString(schemaErr)
	b.WriteString("\n\n上次输出：\n")
	b.WriteString(prior)
	_ = result
	return b.String()
}
