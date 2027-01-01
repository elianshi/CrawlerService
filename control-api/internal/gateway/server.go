// Package gateway — chi 路由与 HTTP 服务（T-P1-04 骨架）。
//
// 公开路由：/healthz、/readyz（无鉴权）；管理端口 :9090 挂 /metrics。
// 中间件顺序（外→内）：RequestID → Recoverer → Logger → 边缘限流 → 鉴权 → 幂等。
package gateway

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/elianshi/CrawlerService/control-api/internal/gateway/mcp"
	"github.com/elianshi/CrawlerService/control-api/internal/platform"
)

// Dependencies 是 server 需要的组件（骨架阶段由 app 装配）。
type Dependencies struct {
	Logger        *slog.Logger
	Metrics       *platform.Metrics
	Keys          KeyStore
	Idempotency   IdempotencyStore
	Readiness     ReadinessChecker
	RatePerMin    int
	Analyses      AnalysisService    // T-P1-12；nil 时 /v1/analyses 返回 501
	Plans         PlanService        // T-P1-20；nil 时 /v1/plans/{id} 返回 501
	PlanDryRuns   PlanDryRunService  // T-P1-23；nil 时 /v1/plans/{id}/dry-run 返回 501
	PlanEditor    PlanEditor         // T-P1-26；nil 时 PATCH /v1/plans/{id} 返回 501
	PlanRevisions PlanRevisionLister // T-P1-26；nil 时 GET /v1/plans/{id}/revisions 返回 501
	PlanApprovals PlanApprover       // T-P1-27；nil 时 POST /v1/plans/{id}/approve 返回 501
	PlanRejecters PlanRejecter       // T-P1-27；nil 时 POST /v1/plans/{id}/reject 返回 501
	MCP           *mcp.Server        // T-P1-29；nil 时 /mcp/control 返回 501
}

// ReadinessChecker 聚合依赖就绪状态（/readyz）。
type ReadinessChecker interface {
	Check(ctx context.Context) map[string]string
}

// NewRouter 构造带全部中间件的路由。
func NewRouter(deps Dependencies) *chi.Mux {
	r := chi.NewRouter()
	r.Use(RequestIDMiddleware())
	r.Use(RecovererMiddleware(deps.Logger))
	r.Use(LoggerMiddleware(deps.Logger, deps.Metrics))
	r.Use(RateLimitMiddleware(deps.RatePerMin))
	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		WriteError(w, http.StatusNotFound, ErrNotFound("not_found"), RequestID(r.Context()))
	})
	r.Get("/healthz", handleHealthz)
	r.Get("/readyz", handleReadiness(deps.Readiness))

	// P1 业务路由（T-P1-12/13/14/19/20/22-27/29 落地时挂载）。
	r.Route("/v1", func(v1 chi.Router) {
		v1.Use(AuthMiddleware(deps.Keys))
		v1.Route("/analyses", func(a chi.Router) {
			// POST /v1/analyses（T-P1-12）；GET /v1/analyses/{id}（T-P1-12）；
			// GET /v1/analyses/{id}/events（T-P1-14）
			if deps.Analyses != nil {
				a.With(IdempotencyMiddleware(deps.Idempotency, "analyses")).Post("/", handleCreateAnalysis(deps.Analyses))
				a.Get("/", handleListAnalyses(deps.Analyses))
				a.Get("/{analysis_id}", handleGetAnalysis(deps.Analyses))
			} else {
				a.Post("/", notImplemented)
				a.Get("/", notImplemented)
				a.Get("/{analysis_id}", notImplemented)
			}
		})
		v1.Route("/plans", func(p chi.Router) {
			// GET/PATCH /v1/plans/{id}（T-P1-20/26）；dry-run/approve/reject/revisions（T-P1-23/24/27）
			if deps.Plans != nil {
				p.Get("/{plan_id}", handleGetPlan(deps.Plans))
			} else {
				p.Get("/{plan_id}", notImplemented)
			}
			if deps.PlanDryRuns != nil {
				p.Post("/{plan_id}/dry-run", handleDryRunPlan(deps.PlanDryRuns))
			} else {
				p.Post("/{plan_id}/dry-run", notImplemented)
			}
			if deps.PlanEditor != nil {
				p.Patch("/{plan_id}", handleEditPlan(deps.PlanEditor))
			} else {
				p.Patch("/{plan_id}", notImplemented)
			}
			if deps.PlanRevisions != nil {
				p.Get("/{plan_id}/revisions", handleListPlanRevisions(deps.PlanRevisions))
			} else {
				p.Get("/{plan_id}/revisions", notImplemented)
			}
			if deps.PlanApprovals != nil {
				p.Post("/{plan_id}/approve", handleApprovePlan(deps.PlanApprovals))
			} else {
				p.Post("/{plan_id}/approve", notImplemented)
			}
			if deps.PlanRejecters != nil {
				p.Post("/{plan_id}/reject", handleRejectPlan(deps.PlanRejecters))
			} else {
				p.Post("/{plan_id}/reject", notImplemented)
			}
		})
	})
	// /mcp/control（T-P1-29）：MCP Streamable HTTP；鉴权同 /v1（Auth 后挂）。
	// handler 内注入 principal/tenant/request_id（mcp.WithPrincipal/
	// WithTenantRequest），scope 门禁在 mcp 工具层。
	r.Route("/mcp", func(m chi.Router) {
		m.Use(AuthMiddleware(deps.Keys))
		if deps.MCP != nil {
			m.Post("/control", func(w http.ResponseWriter, req *http.Request) {
				ctx := req.Context()
				if p := PrincipalFrom(ctx); p != nil {
					ctx = mcp.WithPrincipal(ctx, p.TenantID, p.KeyID, p.Scopes)
					ctx = mcp.WithTenantRequest(ctx, p.TenantID, RequestID(ctx))
				}
				deps.MCP.ServeHTTP(w, req.WithContext(ctx))
			})
		} else {
			m.Post("/control", notImplemented)
		}
	})
	return r
}

// NewAdminRouter 构造管理端口路由（/metrics；P2 起 /admin/v1/*）。
// registry 为 nil 时用默认注册器（测试/独立使用）。
func NewAdminRouter(registry prometheus.Gatherer) *chi.Mux {
	r := chi.NewRouter()
	if registry != nil {
		r.Handle("/metrics", promhttp.HandlerFor(registry, promhttp.HandlerOpts{}))
	} else {
		r.Handle("/metrics", promhttp.Handler())
	}
	r.Get("/healthz", handleHealthz)
	return r
}

// notImplemented 未装配用例层时的占位 handler（501）。
func notImplemented(w http.ResponseWriter, r *http.Request) {
	WriteError(w, http.StatusNotImplemented, ErrInternal("not_implemented"), RequestID(r.Context()))
}

func handleHealthz(w http.ResponseWriter, _ *http.Request) {
	WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func handleReadiness(checker ReadinessChecker) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		checks := map[string]string{}
		if checker != nil {
			checks = checker.Check(r.Context())
		} else {
			checks["postgres"] = "fail"
			checks["redis"] = "fail"
			checks["object_store"] = "fail"
		}
		status := "ok"
		for _, v := range checks {
			if v != "ok" {
				status = "degraded"
				break
			}
		}
		code := http.StatusOK
		if status != "ok" {
			code = http.StatusServiceUnavailable
		}
		WriteJSON(w, code, map[string]any{"status": status, "checks": checks})
	}
}

// ServeHTTP 双端口服务：gateway :8080 + admin :9090；优雅关停。
type Server struct {
	httpSrv  *http.Server
	adminSrv *http.Server
}

// NewServer 绑定路由到端口。
func NewServer(gateway http.Handler, admin http.Handler, httpPort, adminPort int) *Server {
	return &Server{
		httpSrv: &http.Server{
			Addr:              fmt.Sprintf(":%d", httpPort),
			Handler:           gateway,
			ReadHeaderTimeout: 10 * time.Second,
			ReadTimeout:       60 * time.Second,
			WriteTimeout:      120 * time.Second,
			IdleTimeout:       120 * time.Second,
		},
		adminSrv: &http.Server{
			Addr:              fmt.Sprintf(":%d", adminPort),
			Handler:           admin,
			ReadHeaderTimeout: 10 * time.Second,
		},
	}
}

// Start 启动双端口（非阻塞）；返回错误通道（首个失败即返回）。
func (s *Server) Start() <-chan error {
	errCh := make(chan error, 2)
	go func() { errCh <- s.httpSrv.ListenAndServe() }()
	go func() { errCh <- s.adminSrv.ListenAndServe() }()
	return errCh
}

// Shutdown 优雅关停（先 admin 后 gateway，10s 宽限）。
func (s *Server) Shutdown(ctx context.Context) error {
	gErr := s.httpSrv.Shutdown(ctx)
	aErr := s.adminSrv.Shutdown(ctx)
	if gErr != nil {
		return gErr
	}
	return aErr
}
