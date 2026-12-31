// Package platform — Prometheus 指标注册（低基数；label 不用 URL/host/tenant/analysis_id）。
//
// P1 骨架最小集（release 详设 §6.4）：build_info、http_server_requests_total、
// http_server_request_duration_seconds；其余（analyses/dry_runs/plan/llm/guard/robots/sse）
// 在对应任务卡落地时注册。
package platform

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
)

// Metrics 持有全部进程级指标。
type Metrics struct {
	BuildInfo       *prometheus.GaugeVec
	RequestsTotal   *prometheus.CounterVec
	RequestDuration *prometheus.HistogramVec
}

// NewMetrics 创建并注册指标；service/version 进 build_info。
func NewMetrics(reg prometheus.Registerer, service, version string) *Metrics {
	m := &Metrics{
		BuildInfo: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "build_info",
			Help: "Build information.",
		}, []string{"service", "version"}),
		RequestsTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "http_server_requests_total",
			Help: "Total HTTP server requests by route, method and status class.",
		}, []string{"route", "method", "status_class"}),
		RequestDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "http_server_request_duration_seconds",
			Help:    "HTTP server request duration seconds by route and method.",
			Buckets: prometheus.DefBuckets,
		}, []string{"route", "method"}),
	}
	reg.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
		m.BuildInfo, m.RequestsTotal, m.RequestDuration,
	)
	m.BuildInfo.WithLabelValues(service, version).Set(1)
	return m
}
