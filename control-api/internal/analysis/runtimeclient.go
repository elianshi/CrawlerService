// runtimeclient.go — crawl-runtime 内部 API 客户端（T-P1-13）。
//
// 复用 guard 客户端的鉴权（X-Service-Token）与信封兼容（FastAPI detail 包裹），
// 新增 fetch（http 模式）与 render-sample（headless_browser）两个调用。
package analysis

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

// maxFetchBodyBytes 是 fetch 响应体上限（body_markdown 可能较大；10MiB 兜底）。
const maxFetchBodyBytes = 10 << 20

// RuntimeClient 调 crawl-runtime 的 fetch / render-sample。
type RuntimeClient struct {
	baseURL string
	token   string
	http    *http.Client
}

// RuntimeOptions 构造参数。
type RuntimeOptions struct {
	BaseURL string
	Token   string
	Timeout time.Duration
}

// NewRuntimeClient 构造客户端（默认 180s 超时：覆盖 runtime 限速等待预算 + 抓取耗时）。
func NewRuntimeClient(opts RuntimeOptions) *RuntimeClient {
	if opts.Timeout == 0 {
		// runtime 侧限速等待预算（CS_RATELIMIT_WAIT_TIMEOUT_MS）+ 抓取耗时；
		// 120s 等待预算下 HTTP 客户端必须更宽，否则 Go 侧先超时报 deadline。
		opts.Timeout = 180 * time.Second
	}
	return &RuntimeClient{
		baseURL: opts.BaseURL,
		token:   opts.Token,
		http:    &http.Client{Timeout: opts.Timeout},
	}
}

// FetchRequest 是 POST /internal/v1/fetch 请求体（contracts/internal）。
type FetchRequest struct {
	URL           string  `json:"url"`
	Mode          string  `json:"mode"`
	Provider      *string `json:"provider,omitempty"`
	BrowserFB     bool    `json:"browser_fallback,omitempty"`
	TimeoutMs     *int    `json:"timeout_ms,omitempty"`
	MaxBytes      *int64  `json:"max_bytes,omitempty"`
	MaxRedirects  *int    `json:"max_redirects,omitempty"`
	UserAgent     *string `json:"user_agent,omitempty"`
	RespectRobots bool    `json:"respect_robots"`
}

// FetchResponse 是 fetch 200 响应（契约子集；body_html 由 http provider 携带，
// 契约未声明但端点实际返回——见 crawl-runtime api/app.py _fetch_response）。
type FetchResponse struct {
	URL            string  `json:"url"`
	FinalURL       *string `json:"final_url"`
	HTTPStatus     int     `json:"http_status"`
	ContentType    *string `json:"content_type"`
	BytesRecv      int     `json:"bytes_received"`
	Encoding       *string `json:"encoding"`
	FetchMode      string  `json:"fetch_mode"`
	Provider       *string `json:"provider"`
	RobotsDecision string  `json:"robots_decision"`
	RateLimit      struct {
		WaitedMs     int  `json:"waited_ms"`
		RetryAfterMs *int `json:"retry_after_ms"`
	} `json:"rate_limit"`
	Redirects []struct {
		URL    string `json:"url"`
		Status int    `json:"status"`
	} `json:"redirects"`
	BodyMarkdown *string `json:"body_markdown"`
	BodyHTML     *string `json:"body_html"`
	BodyText     *string `json:"body_text"` // robots/sitemap/llms.txt 等文本资源原文
	Outcome      string  `json:"outcome"`
	ErrorCode    *string `json:"error_code"`
}

// Fetch 抓取（经 Guard/robots/限速）。成功返回 (resp, nil, nil)；
// 拒绝/错误返回 (nil, *RuntimeError, nil)；网络错误返回 (nil, nil, err)。
func (c *RuntimeClient) Fetch(ctx context.Context, req FetchRequest) (*FetchResponse, *RuntimeError, error) {
	var out FetchResponse
	err := c.post(ctx, "/internal/v1/fetch", req, &out)
	if err != nil {
		var re *RuntimeError
		if errors.As(err, &re) {
			return nil, re, nil
		}
		return nil, nil, err
	}
	return &out, nil, nil
}

// RenderSampleRequest 是 POST /internal/v1/render-sample 请求体。
type RenderSampleRequest struct {
	URL             string  `json:"url"`
	WaitForSelector *string `json:"wait_for_selector,omitempty"`
	WaitMs          *int    `json:"wait_ms,omitempty"`
	Scroll          bool    `json:"scroll,omitempty"`
	TimeoutMs       int     `json:"timeout_ms"`
}

// NetworkEntry 是渲染网络观察条目（仅 method/path/content-type/size）。
type NetworkEntry struct {
	Method      string  `json:"method"`
	Path        string  `json:"path"`
	ContentType *string `json:"content_type"`
	Size        *int    `json:"size"`
}

// RenderedSummary 是渲染结果摘要。
type RenderedSummary struct {
	TextChars  int     `json:"text_chars"`
	Title      *string `json:"title"`
	HTTPStatus *int    `json:"http_status"`
}

// RenderSampleResponse 是 render-sample 200 响应。
type RenderSampleResponse struct {
	URL       string          `json:"url"`
	Rendered  RenderedSummary `json:"rendered"`
	JSShell   bool            `json:"js_shell"`
	Network   []NetworkEntry  `json:"network"`
	Redirects []struct {
		URL    string `json:"url"`
		Status int    `json:"status"`
	} `json:"redirects"`
}

// RenderSample 渲染采样（headless_browser）。成功返回 (resp, nil, nil)；
// 拒绝/错误返回 (nil, *RuntimeError, nil)；网络错误返回 (nil, nil, err)。
func (c *RuntimeClient) RenderSample(ctx context.Context, req RenderSampleRequest) (*RenderSampleResponse, *RuntimeError, error) {
	var out RenderSampleResponse
	err := c.post(ctx, "/internal/v1/render-sample", req, &out)
	if err != nil {
		var re *RuntimeError
		if errors.As(err, &re) {
			return nil, re, nil
		}
		return nil, nil, err
	}
	return &out, nil, nil
}

// RuntimeError 是 runtime 端点错误（GuardReject / invalid_request 信封）。
type RuntimeError struct {
	Status  int
	Code    string
	Message string
}

func (e *RuntimeError) Error() string { return fmt.Sprintf("%s: %s", e.Code, e.Message) }

// post 统一 POST + 信封解析（400/502 信封 → RuntimeError；其余 → error）。
func (c *RuntimeClient) post(ctx context.Context, path string, body any, out any) error {
	buf, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("runtime: 序列化: %w", err)
	}
	endpoint := c.baseURL + path
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(buf))
	if err != nil {
		return fmt.Errorf("runtime: 构造请求: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if c.token != "" {
		req.Header.Set("X-Service-Token", c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("runtime: 请求 %s: %w", path, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusOK {
		// body_markdown 可达 MiB 级：限读兜底，避免超大响应无上限读入内存。
		return json.NewDecoder(io.LimitReader(resp.Body, maxFetchBodyBytes)).Decode(out)
	}
	// 错误信封：{"error":{...}} 或 FastAPI {"detail":{"error":{...}}}
	var rej struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
		Detail struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		} `json:"detail"`
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err := json.Unmarshal(raw, &rej); err == nil && rej.Error.Code != "" {
		return &RuntimeError{Status: resp.StatusCode, Code: rej.Error.Code, Message: rej.Error.Message}
	}
	if err := json.Unmarshal(raw, &rej); err == nil && rej.Detail.Error.Code != "" {
		return &RuntimeError{Status: resp.StatusCode, Code: rej.Detail.Error.Code, Message: rej.Detail.Error.Message}
	}
	return &RuntimeError{Status: resp.StatusCode, Code: "runtime_error", Message: fmt.Sprintf("status %d", resp.StatusCode)}
}
