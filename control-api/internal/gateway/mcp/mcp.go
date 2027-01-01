// Package mcp — /mcp/control MCP Streamable HTTP 端点（T-P1-29）。
//
// JSON-RPC 2.0 三方法：initialize / tools/list / tools/call（契约
// operationId mcpControl）。P1 会话语义从简：无状态（每次请求独立处理，
// 不维护 session id；initialize 仍实现以兼容客户端握手）——P2 再上
// session/notifications。
//
// 工具清单由 specs/mcp/tools.json 驱动（embed 复制进本包，同 llm/schemas
// 模式——Dockerfile 只拷 control-api+migrations，embed 不能越出包目录）；
// P1 实现前 6 个：analyze_site / get_analysis / get_plan / edit_plan /
// dry_run_plan / approve_plan。tools/list 只输出已实现的 6 个（未实现的
// 跳过，不报错）；input_schema 从 tools.json 透传。
//
// 每个工具调与 REST 同一用例层（analysis.Service / dryrun.Service）；
// 参数映射（arguments → 请求体）在 mcp.go 内做（tools.json input_schema
// 为准，jsonschema v5 校验后映射）。
//
// 鉴权：/mcp/control 路由挂 AuthMiddleware（同 /v1 的 KeyStore 路径）；
// required_scopes 从 tools.json 读（approve_plan 需 mcp:approve）。
// approve_plan 还需 confirm: true（缺 → 403 forbidden）；审计
// action=mcp.approve（MCP 面单独审计行，与用例层 plan.approved 并存——
// details 含 channel=mcp + arguments 摘要，见 mcp.go auditMCP）。
//
// 错误承载：工具错误 = JSON-RPC error 对象 {code,message,data}，data
// 携带同 REST 错误码（tools.json error_codes 为字符串码集合，REST 信封
// code 同名字符串——MCP error.data 取之，注释说明选择：JSON-RPC error
// 的 code 为 JSON-RPC 数值域（-32xxx），REST 字符串码放 data 不丢信息）。
// 协议错误（方法不存在/参数非法等）用 JSON-RPC 标准错误码。
package mcp

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v5"

	"github.com/elianshi/CrawlerService/control-api/internal/analysis"
	"github.com/elianshi/CrawlerService/control-api/internal/analysis/dryrun"
)

//go:embed tools.json
var toolsRaw embed.FS

// Tool 是 tools.json 单个工具定义（input_schema/error_codes 透传）。
type Tool struct {
	Name            string          `json:"name"`
	Title           string          `json:"title"`
	Description     string          `json:"description"`
	RequiredScopes  []string        `json:"required_scopes"`
	ErrorCodes      []string        `json:"error_codes"`
	InputSchema     json.RawMessage `json:"input_schema"`
	SideEffects     string          `json:"side_effects"`
	Async           bool            `json:"async"`
	Idempotent      bool            `json:"idempotent"`
	ContractVersion string          `json:"contract_version"`
}

// ToolsFile 是 tools.json 根。
type ToolsFile struct {
	SpecVersion string `json:"spec_version"`
	UpdatedAt   string `json:"updated_at"`
	Description string `json:"description"`
	Tools       []Tool `json:"tools"`
}

// LoadTools 解析 tools.json（embed 原文）。
func LoadTools() (*ToolsFile, error) {
	b, err := toolsRaw.ReadFile("tools.json")
	if err != nil {
		return nil, fmt.Errorf("mcp: 读 tools.json: %w", err)
	}
	var tf ToolsFile
	if err := json.Unmarshal(b, &tf); err != nil {
		return nil, fmt.Errorf("mcp: 解析 tools.json: %w", err)
	}
	return &tf, nil
}

// Server 是 MCP 端点服务（无状态 JSON-RPC）。
type Server struct {
	tf   *ToolsFile
	log  *slog.Logger
	impl *impls
	// audit 审计落库（analysis.Service 注入；nil 安全——只跳过审计行）。
	audit auditStore
}

// auditStore 是审计落库接口（analysis.Service 实现；mcp 包定义避免
// import 环）。
type auditStore interface {
	MCPAudit(ctx context.Context, line MCPUauditLine) error
}

// MCPUauditLine 是审计行（analysis 包组装落库；字段与 analysis.MCPUauditInfo
// 同形——analysis 侧以结构体传参，mcp 侧经此别名转发）。
type MCPUauditLine = analysis.MCPUauditInfo

// NewServer 构造 MCP 端点（impl 提供 6 工具实现；logger nil 安全）。
func NewServer(impl *impls, logger *slog.Logger) (*Server, error) {
	tf, err := LoadTools()
	if err != nil {
		return nil, err
	}
	return &Server{tf: tf, log: logger, impl: impl}, nil
}

// NewServerDefault 装配默认 6 工具端点（analysis/dryrun service 复用既有
// 实例；audit 未注入——WithAudit 落库；mcp 包测试与 main 共用）。
func NewServerDefault(analysisSvc *analysis.Service, dryRunSvc *dryrun.Service, logger *slog.Logger) (*Server, error) {
	impl, err := NewImpls(analysisSvc, dryRunSvc)
	if err != nil {
		return nil, err
	}
	return NewServer(impl, logger)
}

// WithAudit 注入审计落库（gateway/main 装配 analysis.Service）。
func (s *Server) WithAudit(a auditStore) *Server {
	s.audit = a
	return s
}

// ServeHTTP POST /mcp/control（JSON-RPC 2.0 单请求）。
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeRPCError(w, nil, rpcInvalidRequest, "仅支持 POST")
		return
	}
	var req rpcRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeRPCError(w, nil, rpcInvalidRequest, "JSON 解析失败")
		return
	}
	if req.JSONRPC != "2.0" || req.Method == "" {
		writeRPCError(w, req.ID, rpcInvalidRequest, "jsonrpc=2.0 且 method 必填")
		return
	}
	switch req.Method {
	case "initialize":
		s.handleInitialize(w, req.ID)
	case "tools/list":
		s.handleToolsList(w, req.ID)
	case "tools/call":
		s.handleToolsCall(w, r, req.ID, req.Params)
	default:
		writeRPCError(w, req.ID, rpcMethodNotFound, "方法不存在: "+req.Method)
	}
}

// ── initialize ───────────────────────────────────────────────────────

// protocolVersion 是 P1 采用的 MCP 协议版本（Streamable HTTP 同期）。
const protocolVersion = "2025-06-18"

// serverInfo 是 MCP serverInfo（契约 initialize 响应键集）。
var serverInfo = map[string]any{
	"name":    "crawler-control",
	"version": "1.0.0",
}

func (s *Server) handleInitialize(w http.ResponseWriter, id any) {
	writeRPCResult(w, id, map[string]any{
		"protocolVersion": protocolVersion,
		"serverInfo":      serverInfo,
		"capabilities": map[string]any{
			"tools": map[string]any{}, // tools 能力（list/call）；P1 无其它能力
		},
	})
}

// ── tools/list ───────────────────────────────────────────────────────

// implementedTools 是 P1 已实现工具集（与 impls 注册表一致；未实现的
// tools.json 工具 tools/list 跳过，不报错）。
var implementedTools = []string{
	"analyze_site", "get_analysis", "get_plan",
	"edit_plan", "dry_run_plan", "approve_plan",
}

func (s *Server) handleToolsList(w http.ResponseWriter, id any) {
	tools := make([]map[string]any, 0, len(implementedTools))
	for _, name := range implementedTools {
		var t *Tool
		for i := range s.tf.Tools {
			if s.tf.Tools[i].Name == name {
				t = &s.tf.Tools[i]
				break
			}
		}
		if t == nil {
			continue // tools.json 无此工具（防御；impl 注册表同源）
		}
		tools = append(tools, map[string]any{
			"name":           t.Name,
			"title":          t.Title,
			"description":    t.Description,
			"inputSchema":    t.InputSchema,
			"requiredScopes": t.RequiredScopes,
			"sideEffects":    t.SideEffects,
			"async":          t.Async,
			"idempotent":     t.Idempotent,
		})
	}
	writeRPCResult(w, id, map[string]any{"tools": tools})
}

// ── JSON-RPC 编解码 ──────────────────────────────────────────────────

// rpcRequest 是 JSON-RPC 2.0 请求（契约 mcpControl requestBody）。
type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

// rpcResponse 是 JSON-RPC 2.0 响应（result/error 二选一）。
type rpcResponse struct {
	JSONRPC string    `json:"jsonrpc"`
	ID      any       `json:"id"`
	Result  any       `json:"result,omitempty"`
	Error   *rpcError `json:"error,omitempty"`
}

// RPCResponse 是 rpcResponse 的导出别名（gateway 合同对拍测试等包外
// 消费方使用；不复制结构体避免双份定义漂移）。
type RPCResponse = rpcResponse

// rpcError 是 JSON-RPC 2.0 错误对象。
type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

// JSON-RPC 标准错误码（-32700/-32600/-32601/-32602；业务码在 data）。
const (
	rpcInvalidRequest = -32600
	rpcMethodNotFound = -32601
	rpcInvalidParams  = -32602
)

func writeRPCResult(w http.ResponseWriter, id any, result any) {
	writeJSONRPC(w, rpcResponse{JSONRPC: "2.0", ID: id, Result: result})
}

func writeRPCError(w http.ResponseWriter, id any, code int, message string, data ...any) {
	var d any
	if len(data) > 0 {
		d = data[0]
	}
	writeJSONRPC(w, rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: message, Data: d}})
}

func writeJSONRPC(w http.ResponseWriter, resp rpcResponse) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(resp)
}

// ── tools/call 分发 ──────────────────────────────────────────────────

// toolCallParams 是 tools/call 的 params（{name, arguments}）。
type toolCallParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

// schemaCache 缓存 input_schema 编译结果（tools/list 与 tools/call 共用；
// 首次编译后只读，sync.Map 免锁）。
var schemaCache sync.Map

// compileSchema 编译并缓存 input_schema（jsonschema v5）。
func compileSchema(name string, raw json.RawMessage) (*jsonschema.Schema, error) {
	if cached, ok := schemaCache.Load(name); ok {
		return cached.(*jsonschema.Schema), nil
	}
	sch, err := jsonschema.CompileString("mcp://"+name, string(raw))
	if err != nil {
		return nil, err
	}
	schemaCache.Store(name, sch)
	return sch, nil
}

func (s *Server) handleToolsCall(w http.ResponseWriter, r *http.Request, id any, params json.RawMessage) {
	var p toolCallParams
	if len(params) > 0 {
		if err := json.Unmarshal(params, &p); err != nil {
			writeRPCError(w, id, rpcInvalidParams, "params 解析失败")
			return
		}
	}
	if p.Name == "" {
		writeRPCError(w, id, rpcInvalidParams, "params.name 必填")
		return
	}
	d, ok := s.impl.byName(p.Name)
	if !ok {
		// 未实现工具（tools.json 有但未进 P1 集合）→ method_not_found 同语义。
		writeRPCError(w, id, rpcMethodNotFound, "工具未实现: "+p.Name)
		return
	}
	// 上下文注入（principal/tenant/request_id——gateway 层调用前注入或
	// 此处从 chi 上下文取；见 mcp.go 顶部 WithPrincipal/WithTenantRequest）。
	ctx := r.Context()
	if p := principalFrom(ctx); p != nil {
		ctx = WithTenantRequest(ctx, p.TenantID, requestIDFrom(ctx))
	}
	r = r.WithContext(ctx)
	// scope 门禁（required_scopes；缺 → 403 forbidden，信封同 REST）。
	if apiErr := d.checkScope(ctx); apiErr != nil {
		writeRPCAPIError(w, id, apiErr)
		return
	}
	// input_schema 校验（arguments 缺省视为空对象；失败 → invalid_params +
	// 校验错误摘要）。
	var args map[string]any
	if len(p.Arguments) > 0 {
		if err := json.Unmarshal(p.Arguments, &args); err != nil {
			writeRPCError(w, id, rpcInvalidParams, "arguments 非 JSON 对象")
			return
		}
	} else {
		args = map[string]any{}
	}
	if sch, err := compileSchema(p.Name, d.schema); err == nil {
		if verr := sch.Validate(args); verr != nil {
			writeRPCError(w, id, rpcInvalidParams, "arguments 校验失败",
				map[string]any{"error": strings.TrimSpace(verr.Error())})
			return
		}
	}
	result, apiErr := d.call(r, args)
	if apiErr != nil {
		writeRPCAPIError(w, id, apiErr)
		return
	}
	// 审计（mcp.<tool> 行；nil 安全——audit 未注入或落库失败只 warn）。
	s.auditToolCall(ctx, d, args)
	writeRPCResult(w, id, result)
}

// auditToolCall 记 mcp.<tool> 审计行（失败只 warn，不阻塞响应）。
func (s *Server) auditToolCall(ctx context.Context, d *impl, args map[string]any) {
	if s.audit == nil {
		return
	}
	p := principalFrom(ctx)
	actor := ""
	tenantID := tenantFrom(ctx)
	if p != nil {
		actor = p.KeyID
	}
	line := MCPUauditLine{
		TenantID:    tenantID,
		Actor:       actor,
		Action:      "mcp." + d.name,
		SubjectKind: d.audit.subjectKind,
		SubjectID:   d.audit.subjectID(args),
		Details:     BuildAuditArgs(args, requestIDFrom(ctx)),
		RequestID:   requestIDFrom(ctx),
	}
	if err := s.audit.MCPAudit(ctx, line); err != nil && s.log != nil {
		s.log.Warn("mcp.audit", "tool", d.name, "error", err.Error())
	}
}

// writeRPCAPIError 把用例层 APIError 转成 JSON-RPC error（data 携带同
// REST 错误码 + message + details——tools.json error_codes 为字符串码，
// JSON-RPC code 为数值域，字符串码放 data 不丢信息）。
func writeRPCAPIError(w http.ResponseWriter, id any, e *analysis.APIError) {
	writeRPCError(w, id, rpcInvalidRequest, e.Message,
		map[string]any{
			"code":    e.Code,
			"details": e.Details,
		})
}
