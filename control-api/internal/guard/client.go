// Package guard — control-api 侧的 URL Guard 客户端（T-P1-12）。
//
// 预检代理到 crawl-runtime 的 “POST /internal/v1/guard/check“（仅解析分类，
// 不发 HTTP 请求；X-Service-Token 鉴权）。失败关闭：网络/非 2xx 均返回错误，
// 调用方映射为 502/503 类信封（docs/05 §1.2）；Guard 拒绝按原因码映射
// “url_rejected_by_guard“ / “url_blocked_private_address“ 等。
package guard

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

// Client 调 crawl-runtime guard/check。
type Client struct {
	baseURL string
	token   string
	http    *http.Client
}

// Options 构造参数。
type Options struct {
	BaseURL string
	Token   string
	Timeout time.Duration
}

// NewClient 构造 Guard 客户端。
func NewClient(opts Options) *Client {
	if opts.Timeout == 0 {
		opts.Timeout = 5 * time.Second
	}
	return &Client{
		baseURL: opts.BaseURL,
		token:   opts.Token,
		http:    &http.Client{Timeout: opts.Timeout},
	}
}

// GuardReject 是 runtime 拒绝时的原因码（contracts/internal GuardReject.error.code）。
type GuardReject struct {
	Code    string
	Message string
}

// CheckResult 是 guard/check 的通过结果。
type CheckResult struct {
	Host string
	Port int
	IPs  []string
}

// Check 预检 URL：通过返回 (nil, result)；拒绝返回 (*GuardReject, nil)；
// 网络/服务错误返回 (nil, nil, err)（失败关闭，不视为拒绝）。
func (c *Client) Check(ctx context.Context, url string) (*GuardReject, *CheckResult, error) {
	body, err := json.Marshal(map[string]any{"url": url})
	if err != nil {
		return nil, nil, fmt.Errorf("guard: 序列化请求: %w", err)
	}
	endpoint := c.baseURL + "/internal/v1/guard/check"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, nil, fmt.Errorf("guard: 构造请求: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if c.token != "" {
		req.Header.Set("X-Service-Token", c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("guard: 请求 runtime: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusOK {
		var out struct {
			Allowed bool     `json:"allowed"`
			IPs     []string `json:"ips"`
			Host    string   `json:"host"`
			Port    int      `json:"port"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			return nil, nil, fmt.Errorf("guard: 解析响应: %w", err)
		}
		return nil, &CheckResult{Host: out.Host, Port: out.Port, IPs: out.IPs}, nil
	}

	// 非 200：runtime 返回 GuardReject 信封。FastAPI HTTPException 会把信封
	// 包进 detail（{"detail":{"error":{...}}}），两层都兼容。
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
	if err := json.NewDecoder(resp.Body).Decode(&rej); err == nil {
		if rej.Error.Code != "" {
			return &GuardReject{Code: rej.Error.Code, Message: rej.Error.Message}, nil, nil
		}
		if rej.Detail.Error.Code != "" {
			return &GuardReject{Code: rej.Detail.Error.Code, Message: rej.Detail.Error.Message}, nil, nil
		}
	}
	return nil, nil, fmt.Errorf("guard: runtime 状态 %d", resp.StatusCode)
}
