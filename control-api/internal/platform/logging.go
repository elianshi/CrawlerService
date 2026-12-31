// Package platform — 结构化日志（log/slog）。
//
// 字段约定（release 详设 §6.2、AGENTS.md §6）：公共字段 ts/level/service/version/env/
// msg/trace_id/span_id/request_id/tenant_id；网页正文、Cookie、Authorization、密钥不进日志。
// JSONHandler 输出 stdout；console 仅开发用。
package platform

import (
	"context"
	"log/slog"
	"os"
	"strings"

	"go.opentelemetry.io/otel/trace"
)

// 公共字段键（与 Python structlog / web 日志字段同名，snake_case）。
const (
	FieldTS         = "ts"
	FieldService    = "service"
	FieldVersion    = "version"
	FieldEnv        = "env"
	FieldTraceID    = "trace_id"
	FieldSpanID     = "span_id"
	FieldRequestID  = "request_id"
	FieldTenantID   = "tenant_id"
)

// NewLogger 按配置构造根 logger。level 非法时回退 info。
func NewLogger(level, format, service, version, env string) *slog.Logger {
	var lvl slog.Level
	switch strings.ToLower(level) {
	case "debug":
		lvl = slog.LevelDebug
	case "warn":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	default:
		lvl = slog.LevelInfo
	}
	opts := &slog.HandlerOptions{Level: lvl, ReplaceAttr: replaceTSField}
	var h slog.Handler
	if strings.ToLower(format) == "console" {
		h = slog.NewTextHandler(os.Stdout, opts)
	} else {
		h = slog.NewJSONHandler(os.Stdout, opts)
	}
	return slog.New(h).With(
		FieldService, service,
		FieldVersion, version,
		FieldEnv, env,
	)
}

// replaceTSField 把 slog 默认 time 字段替换为 RFC3339 毫秒 UTC 的 ts 字段（毫秒精度）。
func replaceTSField(_ []string, a slog.Attr) slog.Attr {
	if a.Key != slog.TimeKey {
		return a
	}
	if a.Value.Kind() != slog.KindTime {
		return a
	}
	return slog.String(FieldTS, a.Value.Time().UTC().Format("2006-01-02T15:04:05.000Z"))
}

// WithRequest 给日志附加 request_id（若上下文中有）。
func WithRequest(ctx context.Context, logger *slog.Logger, requestID string) *slog.Logger {
	if requestID != "" {
		logger = logger.With(FieldRequestID, requestID)
	}
	return withTrace(ctx, logger)
}

// withTrace 从 OTel span context 提取 trace_id/span_id 附加到日志。
func withTrace(ctx context.Context, logger *slog.Logger) *slog.Logger {
	sc := trace.SpanContextFromContext(ctx)
	if !sc.IsValid() {
		return logger
	}
	if sc.TraceID().IsValid() {
		logger = logger.With(FieldTraceID, sc.TraceID().String())
	}
	if sc.SpanID().IsValid() {
		logger = logger.With(FieldSpanID, sc.SpanID().String())
	}
	return logger
}