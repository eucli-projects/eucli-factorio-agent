package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	euclifactorioagent "eucli-factorio-agent"
	"eucli-factorio-agent/internal/exitcode"
	"eucli-factorio-agent/internal/identity"
	"eucli-factorio-agent/internal/protocol"
	"eucli-factorio-agent/internal/service"
)

// ServerConfig configures an MCP Server instance wired to the shared Service facade.
type ServerConfig struct {
	Service        *service.Client
	BoundActor     string
	LockActor      bool
	DataFile       string
	FactorioBin    string
	ModDir         string
	MaxInFlight    int
	MaxResultBytes int
}

// ToolHandler executes one MCP tool call and returns a structured ToolCallResult.
type ToolHandler func(ctx context.Context, args map[string]any) ToolCallResult

// Server implements the MCP 2025-06-18 JSON-RPC 2.0 dispatcher with:
//   - concurrent normal request semaphore (MaxInFlight)
//   - dedicated reserved priority slot for task_cancel and emergency_stop
//   - optional --lock-actor lease fence preventing cross-actor mutations
//   - 256 KiB per-call response size protection
type Server struct {
	svc            *service.Client
	boundActor     string
	lockActor      bool
	dataFile       string
	factorioBin    string
	modDir         string
	maxInFlight    int
	maxResultBytes int

	lifeCtx    context.Context
	lifeCancel context.CancelFunc

	normalQueueSem chan struct{}
	normalExecSem  chan struct{}
	cancelSem      chan struct{}

	tools    []ToolDefinition
	handlers map[string]ToolHandler
}

// NewServer constructs a validated MCP Server ready to serve stdio and/or Streamable HTTP.
func NewServer(cfg ServerConfig) (*Server, error) {
	if cfg.Service == nil {
		return nil, exitcode.ConfigErr("SERVICE_REQUIRED", "初始化 MCP 服务端需要非空的 service.Client", nil)
	}
	bound := strings.TrimSpace(cfg.BoundActor)
	if bound == "" {
		bound = strings.TrimSpace(cfg.Service.ActiveLease().ActorID)
	}
	if cfg.LockActor && bound == "" {
		return nil, exitcode.InvalidArg("--lock-actor 需要通过 --actor、EFACTORIO_ACTOR 或服务器默认角色指定绑定角色")
	}
	maxInFlight := cfg.MaxInFlight
	if maxInFlight <= 0 {
		maxInFlight = DefaultMaxInFlight
	}
	maxResultBytes := cfg.MaxResultBytes
	if maxResultBytes <= 0 {
		maxResultBytes = DefaultMaxResultSize
	}

	lifeCtx, lifeCancel := context.WithCancel(context.Background())
	s := &Server{
		svc:            cfg.Service,
		boundActor:     bound,
		lockActor:      cfg.LockActor,
		dataFile:       strings.TrimSpace(cfg.DataFile),
		factorioBin:    strings.TrimSpace(cfg.FactorioBin),
		modDir:         strings.TrimSpace(cfg.ModDir),
		maxInFlight:    maxInFlight,
		maxResultBytes: maxResultBytes,
		lifeCtx:        lifeCtx,
		lifeCancel:     lifeCancel,
		normalQueueSem: make(chan struct{}, maxInFlight*4),
		normalExecSem:  make(chan struct{}, maxInFlight),
		cancelSem:      make(chan struct{}, DefaultCancelInFlight),
		tools:          buildToolDefinitions(),
	}
	s.handlers = s.buildHandlers()
	return s, nil
}

// Close cancels background lifecycles (e.g. heartbeats started by actor_claim).
func (s *Server) Close() error {
	s.lifeCancel()
	return nil
}

func (s *Server) buildHandlers() map[string]ToolHandler {
	return map[string]ToolHandler{
		"actor_list":      s.handleActorList,
		"actor_claim":     s.handleActorClaim,
		"actor_status":    s.handleActorStatus,
		"world_overview":  s.handleWorldOverview,
		"world_observe":   s.handleWorldObserve,
		"entity_inspect":  s.handleEntityInspect,
		"world_snapshot":  s.handleWorldSnapshot,
		"actor_move":      s.handleActorMove,
		"actor_mine":      s.handleActorMine,
		"actor_craft":     s.handleActorCraft,
		"actor_place":     s.handleActorPlace,
		"actor_transfer":  s.handleActorTransfer,
		"actor_configure": s.handleActorConfigure,
		"actor_say":       s.handleActorSay,
		"task_wait":       s.handleTaskWait,
		"task_cancel":     s.handleTaskCancel,
		"task_resume":     s.handleTaskResume,
		"blueprint_plan":  s.handleBlueprintPlan,
		"calc_production": s.handleCalcProduction,
		"proto_query":     s.handleProtoQuery,
	}
}

// IsPriorityRequest identifies control and cancellation requests that MUST use the
// dedicated reserved priority lane so saturated task_wait/actor_move calls never block them.
func (s *Server) IsPriorityRequest(req JSONRPCRequest) bool {
	switch req.Method {
	case "initialize", "ping", "tools/list":
		return true
	case "tools/call":
		var p ToolCallParams
		if json.Unmarshal(req.Params, &p) != nil {
			return false
		}
		if p.Name == "task_cancel" {
			return true
		}
		if p.Name == "actor_configure" {
			return argString(p.Arguments, "op") == "emergency_stop"
		}
	}
	return false
}

// AdmitNormalQueue performs a non-blocking bounded queue admission check for normal requests.
// If admitted, the caller must invoke releaseQueue (usually via defer) and later acquire an
// execution slot via AcquireExecSlot.
func (s *Server) AdmitNormalQueue() (releaseQueue func(), saturated bool) {
	select {
	case s.normalQueueSem <- struct{}{}:
		return func() { <-s.normalQueueSem }, false
	default:
		return nil, true
	}
}

// AcquireExecSlot reserves either the dedicated priority cancel semaphore or one of the
// MaxInFlight normal execution slots, honoring ctx cancellation.
func (s *Server) AcquireExecSlot(ctx context.Context, priority bool) (release func(), err error) {
	sem := s.normalExecSem
	if priority {
		sem = s.cancelSem
	}
	select {
	case sem <- struct{}{}:
		return func() { <-sem }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// ExecuteWithLane acquires the appropriate concurrency lane and executes req.
// Returns (response, true) for requests with IDs and (zero, false) for notifications.
func (s *Server) ExecuteWithLane(ctx context.Context, req JSONRPCRequest) (JSONRPCResponse, bool) {
	if !req.hasID() {
		s.HandleNotification(ctx, req)
		return JSONRPCResponse{}, false
	}
	if req.JSONRPC != JSONRPCVersion || strings.TrimSpace(req.Method) == "" {
		return makeRPCError(req.ID, JSONRPCInvalidRequest, "invalid JSON-RPC 2.0 request", nil), true
	}

	priority := s.IsPriorityRequest(req)
	if !priority {
		releaseQueue, saturated := s.AdmitNormalQueue()
		if saturated {
			return s.saturatedResponse(req), true
		}
		defer releaseQueue()
	}
	releaseExec, err := s.AcquireExecSlot(ctx, priority)
	if err != nil {
		return makeRPCResult(req.ID, buildErrorToolResult(ToStructuredError(err))), true
	}
	defer releaseExec()
	return s.HandleRequest(ctx, req), true
}

func (s *Server) saturatedResponse(req JSONRPCRequest) JSONRPCResponse {
	se := StructuredError{
		Code:      protocol.ErrRateLimited,
		Message:   fmt.Sprintf("concurrent in-flight request limit reached (%d); task_cancel remains available on reserved lane", s.maxInFlight),
		Effect:    string(protocol.EffectNotHappened),
		Retriable: true,
		Details:   map[string]any{"max_in_flight": s.maxInFlight},
		Hint:      "等待在途请求完成或调用 task_cancel 取消长等待任务后重试",
	}
	if req.Method == "tools/call" {
		return makeRPCResult(req.ID, buildErrorToolResult(se))
	}
	return makeRPCError(req.ID, JSONRPCInternalError, se.Message, se)
}

// HandleNotification processes JSON-RPC notifications without sending any response.
func (s *Server) HandleNotification(_ context.Context, _ JSONRPCRequest) {
	// notifications/initialized and notifications/cancelled are acknowledged silently.
}

// HandleRequest dispatches a single validated JSON-RPC 2.0 request (caller owns lane slot).
func (s *Server) HandleRequest(ctx context.Context, req JSONRPCRequest) JSONRPCResponse {
	if req.JSONRPC != JSONRPCVersion || strings.TrimSpace(req.Method) == "" {
		return makeRPCError(req.ID, JSONRPCInvalidRequest, "invalid JSON-RPC 2.0 request", nil)
	}
	switch req.Method {
	case "initialize":
		return makeRPCResult(req.ID, InitializeResult{
			ProtocolVersion: ProtocolVersion,
			Capabilities:    ServerCapabilities{Tools: map[string]any{}},
			ServerInfo: ServerInfo{
				Name:    identity.MCPBinName,
				Version: euclifactorioagent.Version(),
			},
		})
	case "ping":
		return makeRPCResult(req.ID, map[string]any{})
	case "tools/list":
		return makeRPCResult(req.ID, ToolsListResult{Tools: s.tools})
	case "tools/call":
		return s.dispatchToolCall(ctx, req)
	default:
		return makeRPCError(req.ID, JSONRPCMethodNotFound, fmt.Sprintf("method not found: %s", req.Method), nil)
	}
}

func (s *Server) dispatchToolCall(ctx context.Context, req JSONRPCRequest) JSONRPCResponse {
	var params ToolCallParams
	if len(req.Params) == 0 || json.Unmarshal(req.Params, &params) != nil || strings.TrimSpace(params.Name) == "" {
		return makeRPCError(req.ID, JSONRPCInvalidParams, "tools/call requires object params with non-empty string name", nil)
	}
	handler, ok := s.handlers[params.Name]
	if !ok {
		return makeRPCResult(req.ID, buildErrorToolResult(StructuredError{
			Code:      protocol.ErrUnknownAction,
			Message:   fmt.Sprintf("unknown MCP tool: %s", params.Name),
			Effect:    string(protocol.EffectNotHappened),
			Retriable: false,
			Hint:      "请先调用 tools/list 查看 20 个可用工具名称",
		}))
	}
	args := params.Arguments
	if args == nil {
		args = map[string]any{}
	}
	return makeRPCResult(req.ID, handler(ctx, args))
}

// resolveActorForWrite enforces the --lock-actor lease fence on mutating tools.
func (s *Server) resolveActorForWrite(requested string) (string, error) {
	reqActor := strings.TrimSpace(requested)
	if s.lockActor {
		if reqActor != "" && reqActor != s.boundActor {
			return "", &protocol.RPCError{
				Code:      protocol.ErrUnauthorized,
				Message:   fmt.Sprintf("会话已通过 --lock-actor 锁定角色 %q，拒绝操控其他角色 %q", s.boundActor, reqActor),
				Effect:    protocol.EffectNotHappened,
				Retriable: false,
				Details: map[string]any{
					"bound_actor":     s.boundActor,
					"requested_actor": reqActor,
				},
				Hint: "请省略 actor_id 使用当前绑定角色，或为目标角色启动独立 MCP 会话",
			}
		}
		return s.boundActor, nil
	}
	if reqActor != "" {
		return reqActor, nil
	}
	if leaseActor := strings.TrimSpace(s.svc.ActiveLease().ActorID); leaseActor != "" {
		return leaseActor, nil
	}
	return s.boundActor, nil
}

func (s *Server) resolveActorForRead(requested string) string {
	if reqActor := strings.TrimSpace(requested); reqActor != "" {
		return reqActor
	}
	if leaseActor := strings.TrimSpace(s.svc.ActiveLease().ActorID); leaseActor != "" {
		return leaseActor
	}
	return s.boundActor
}

func (s *Server) okResult(data any, tick uint64, isWrite bool) ToolCallResult {
	return buildSuccessToolResult(data, tick, s.maxResultBytes, isWrite)
}

func (s *Server) errResult(err error) ToolCallResult {
	return buildErrorToolResult(ToStructuredError(err))
}
