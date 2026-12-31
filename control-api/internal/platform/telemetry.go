// Package platform — OpenTelemetry trace 初始化与全局指标注册。
//
// P1 最小范围（release 详设 §6.3/§6.4）：W3C traceparent 入站解析、出站注入；
// 导出器默认 noop，设 OTEL_EXPORTER_OTLP_ENDPOINT 时启用 OTLP HTTP；
// 指标用 prometheus client_golang（低基数，见 metrics.go）。
package platform

import (
	"context"
	"fmt"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.34.0"
	"go.opentelemetry.io/otel/trace"
)

// Telemetry 持有已初始化的 tracer provider，供关停时 Flush/Shutdown。
type Telemetry struct {
	TracerProvider *sdktrace.TracerProvider
	Tracer         trace.Tracer
}

// InitTelemetry 初始化 trace：Resource(service.name/version/env) + W3C propagator；
// endpoint 为空时注册 noop tracer provider（仍生成 trace_id 贯穿日志）。
func InitTelemetry(ctx context.Context, service, version, env, endpoint string) (*Telemetry, error) {
	// 不合并 resource.Default()（其 SchemaURL 与 SDK 版本可能冲突）；
	// 直接构造服务 Resource（SDK 内部会补 Runtime/TelemetrySDK 属性）。
	res := resource.NewWithAttributes(
		semconv.SchemaURL,
		semconv.ServiceName(service),
		semconv.ServiceVersion(version),
		attribute.String("deployment.environment", env),
	)
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{}, propagation.Baggage{},
	))

	tp := sdktrace.NewTracerProvider(sdktrace.WithResource(res))
	if endpoint != "" {
		exp, err := otlptracehttp.New(ctx, otlptracehttp.WithEndpointURL(endpoint))
		if err != nil {
			return nil, fmt.Errorf("otlp exporter: %w", err)
		}
		tp = sdktrace.NewTracerProvider(
			sdktrace.WithResource(res),
			sdktrace.WithBatcher(exp, sdktrace.WithBatchTimeout(5*time.Second)),
		)
	}
	otel.SetTracerProvider(tp)
	return &Telemetry{TracerProvider: tp, Tracer: tp.Tracer(service)}, nil
}

// Shutdown 刷新并关闭 provider。
func (t *Telemetry) Shutdown(ctx context.Context) error {
	if t == nil || t.TracerProvider == nil {
		return nil
	}
	return t.TracerProvider.Shutdown(ctx)
}
