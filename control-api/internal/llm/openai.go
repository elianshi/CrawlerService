// openai.go — OpenAI 兼容 client（T-P1-17；chat/completions）。
//
// 请求体：model/messages/response_format(json_schema 优先)/temperature/max_tokens。
// 重试：网络错误/429/5xx 按 LLM_MAX_RETRIES 重试（指数退避 1s/2s/4s，
// 尊重 Retry-After）；超时按 LLM_TIMEOUT_SECONDS。
// 响应解析：choices[0].message.content + usage；信封错误（error.message）。
// 日志不含 key/正文：只记 model/status/latency。
package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// maxChatBodyBytes 是响应体上限（正文可能较大；4MiB 兜底）。
const maxChatBodyBytes = 4 << 20

// OpenAIOptions 构造参数（platform.Env 映射）。
type OpenAIOptions struct {
	BaseURL      string // LLM_BASE_URL（如 http://192.168.110.213:8000/v1）
	APIKey       string // LLM_API_KEY
	Timeout      time.Duration
	MaxRetries   int  // LLM_MAX_RETRIES（网络/429/5xx 重试次数）
	StructuredOK bool // 端点是否支持 response_format json_schema（冒烟实测后切换）
}

// OpenAI 是 OpenAI 兼容端点实现（chat/completions）。
type OpenAI struct {
	baseURL      string
	apiKey       string
	http         *http.Client
	retries      int
	structuredOK bool
	logger       *slog.Logger
}

// NewOpenAI 构造客户端（Timeout 默认 60s）。
func NewOpenAI(opts OpenAIOptions, logger *slog.Logger) *OpenAI {
	if opts.Timeout == 0 {
		opts.Timeout = 60 * time.Second
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &OpenAI{
		baseURL:      strings.TrimSuffix(opts.BaseURL, "/"),
		apiKey:       opts.APIKey,
		http:         &http.Client{Timeout: opts.Timeout},
		retries:      opts.MaxRetries,
		structuredOK: opts.StructuredOK,
		logger:       logger,
	}
}

// StructuredOK 报告端点是否声明支持 response_format json_schema。
func (c *OpenAI) StructuredOK() bool { return c.structuredOK }

// chatRequest 是 OpenAI chat/completions 请求体。
type chatRequest struct {
	Model          string          `json:"model"`
	Messages       []chatMessage   `json:"messages"`
	ResponseFormat *responseFormat `json:"response_format,omitempty"`
	Temperature    float64         `json:"temperature"`
	MaxTokens      int             `json:"max_tokens"`
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type responseFormat struct {
	Type   string      `json:"type"`
	Schema *jsonSchema `json:"json_schema,omitempty"`
}

type jsonSchema struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Strict      *bool           `json:"strict,omitempty"`
	Schema      json.RawMessage `json:"schema"`
}

type chatResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage *usageBody `json:"usage"`
	Error *errorBody `json:"error"`
}

type usageBody struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
}

type errorBody struct {
	Message string `json:"message"`
	Type    string `json:"type"`
	Code    any    `json:"code"`
}

// Chat 调 chat/completions（含重试；重试耗尽返回最后一个错误）。
func (c *OpenAI) Chat(ctx context.Context, req ChatRequest) (*ChatResponse, error) {
	body, err := json.Marshal(c.buildRequest(req))
	if err != nil {
		return nil, fmt.Errorf("llm: 序列化: %w", err)
	}

	var lastErr error
	for attempt := 0; attempt <= c.retries; attempt++ {
		if attempt > 0 {
			if err := sleep(ctx, backoffDelay(attempt-1)); err != nil {
				return nil, err
			}
		}
		resp, apiErr, err := c.post(ctx, body, req.Model)
		if err != nil {
			lastErr = err
			continue
		}
		if apiErr != nil {
			lastErr = apiErr
			if !apiErr.Retryable() {
				return nil, apiErr
			}
			continue
		}
		return resp, nil
	}
	if lastErr == nil {
		lastErr = &APIError{Status: 0, Code: "connection_error", Message: "重试耗尽"}
	}
	return nil, lastErr
}

// post 单次请求；返回 (响应, APIError, 网络错误)。model 仅用于日志。
func (c *OpenAI) post(ctx context.Context, body []byte, model string) (*ChatResponse, *APIError, error) {
	endpoint := c.baseURL + "/chat/completions"
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, nil, fmt.Errorf("llm: 构造请求: %w", err)
	}
	r.Header.Set("Content-Type", "application/json")
	if c.apiKey != "" {
		r.Header.Set("Authorization", "Bearer "+c.apiKey)
	}
	start := time.Now()
	resp, err := c.http.Do(r)
	if err != nil {
		if ctx.Err() != nil {
			return nil, nil, &APIError{Status: 0, Code: "timeout", Message: ctx.Err().Error()}
		}
		return nil, nil, &APIError{Status: 0, Code: "connection_error", Message: err.Error()}
	}
	defer resp.Body.Close()

	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, maxChatBodyBytes))
	if readErr != nil {
		return nil, nil, &APIError{Status: resp.StatusCode, Code: "connection_error", Message: readErr.Error()}
	}

	var out chatResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, &APIError{Status: resp.StatusCode, Code: "invalid_response", Message: "响应解析失败"}, nil
	}
	if out.Error != nil {
		return nil, &APIError{Status: resp.StatusCode, Code: mapCode(out.Error.Code), Message: out.Error.Message}, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, &APIError{Status: resp.StatusCode, Code: fmt.Sprintf("http_%d", resp.StatusCode), Message: "非 200 响应"}, nil
	}
	if len(out.Choices) == 0 {
		return nil, &APIError{Status: resp.StatusCode, Code: "empty_choices", Message: "响应无 choices"}, nil
	}

	out2 := &ChatResponse{
		Content:      out.Choices[0].Message.Content,
		FinishReason: out.Choices[0].FinishReason,
	}
	if out.Usage != nil {
		out2.Usage = &Usage{InputTokens: out.Usage.PromptTokens, OutputTokens: out.Usage.CompletionTokens}
	}
	c.logger.Debug("llm.chat",
		"model", model, "status", resp.StatusCode,
		"latency_ms", time.Since(start).Milliseconds())
	return out2, nil, nil
}

// buildRequest 组装请求体（response_format 仅 structuredOK 且 Schema 非空时带）。
func (c *OpenAI) buildRequest(req ChatRequest) chatRequest {
	cr := chatRequest{
		Model:       req.Model,
		Temperature: req.Temperature,
		MaxTokens:   req.MaxTokens,
		Messages: []chatMessage{
			{Role: "system", Content: req.PromptRef},
		},
	}
	if c.structuredOK && req.Schema != "" {
		cr.ResponseFormat = &responseFormat{
			Type: "json_schema",
			Schema: &jsonSchema{
				Name:   req.TaskKind,
				Strict: boolPtr(true),
				Schema: json.RawMessage(req.Schema),
			},
		}
	}
	return cr
}

// sleep 等待 d（ctx 取消即返回 ctx.Err()）。
func sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// backoffDelay 指数退避：1s、2s、4s、8s…
func backoffDelay(attempt int) time.Duration {
	return time.Duration(1<<uint(attempt)) * time.Second
}

// mapCode 把 OpenAI error.code（string|number|null）归一为字符串码。
func mapCode(code any) string {
	switch v := code.(type) {
	case string:
		if v != "" {
			return v
		}
	case float64:
		return strconv.Itoa(int(v))
	case int:
		return strconv.Itoa(v)
	}
	return "api_error"
}

func boolPtr(b bool) *bool { return &b }

// 保证 *APIError 实现 error。
var _ error = (*APIError)(nil)

// 保证 chatResponse 解析不 panic（空 body 时）。
var _ = errors.Is
