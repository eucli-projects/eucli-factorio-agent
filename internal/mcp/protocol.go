package mcp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"eucli-factorio-agent/internal/exitcode"
	"eucli-factorio-agent/internal/protocol"
)

// Protocol, concurrency, payload guard, and tiered HTTP/stdio lifecycle budgets.
const (
	ProtocolVersion = "2025-06-18"
	JSONRPCVersion  = "2.0"

	DefaultMaxInFlight        = 8
	DefaultCancelInFlight     = 4
	DefaultMaxResultSize      = 256 * 1024      // 256 KiB per-call text response payload limit
	DefaultMaxImageResultSize = 4 * 1024 * 1024 // 4 MiB per-call PNG image payload limit
	DefaultActionWaitMs       = 15000
	MaxActionWaitMs           = 30000
	DefaultListenAddr         = "127.0.0.1:8765"

	DefaultHTTPReadHeaderTimeout = 10 * time.Second
	DefaultHTTPIdleTimeout       = 120 * time.Second
	DefaultHTTPShutdownTimeout   = 5 * time.Second
	DefaultMaxHTTPBodyBytes      = 4 * 1024 * 1024
	DefaultStdioMaxLineBytes     = 4 * 1024 * 1024

	ErrPayloadTooLarge = "PAYLOAD_TOO_LARGE"
	ErrRequestCanceled = "REQUEST_CANCELLED"
	ErrRequestTimeout  = "REQUEST_TIMEOUT"
)

// Standard JSON-RPC 2.0 protocol error codes.
const (
	JSONRPCParseError     = -32700
	JSONRPCInvalidRequest = -32600
	JSONRPCMethodNotFound = -32601
	JSONRPCInvalidParams  = -32602
	JSONRPCInternalError  = -32603
)

// JSONRPCRequest represents an inbound JSON-RPC 2.0 request or notification.
type JSONRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

func (r JSONRPCRequest) hasID() bool {
	return len(bytes.TrimSpace(r.ID)) > 0
}

// JSONRPCError represents a JSON-RPC 2.0 protocol-level error object.
type JSONRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

// JSONRPCResponse represents an outbound JSON-RPC 2.0 response frame.
type JSONRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *JSONRPCError   `json:"error,omitempty"`
}

// InitializeResult is returned by the MCP `initialize` handshake.
type InitializeResult struct {
	ProtocolVersion string             `json:"protocolVersion"`
	Capabilities    ServerCapabilities `json:"capabilities"`
	ServerInfo      ServerInfo         `json:"serverInfo"`
}

// ServerCapabilities advertises supported MCP capabilities.
type ServerCapabilities struct {
	Tools map[string]any `json:"tools"`
}

// ServerInfo identifies the MCP server name and version.
type ServerInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// ToolDefinition declares one MCP tool name, description, and JSON Schema.
type ToolDefinition struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

// ToolsListResult is returned by `tools/list`.
type ToolsListResult struct {
	Tools []ToolDefinition `json:"tools"`
}

// ToolCallParams decodes `tools/call` parameters.
type ToolCallParams struct {
	Name      string         `json:"name"`
	Arguments map[string]any `json:"arguments,omitempty"`
}

// ContentItem carries one MCP content entry (compact JSON text or base64 image).
type ContentItem struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	Data     string `json:"data,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
}

// ToolCallResult carries both human/LLM text JSON and MCP 2025-06-18 structuredContent.
type ToolCallResult struct {
	Content           []ContentItem `json:"content"`
	StructuredContent any           `json:"structuredContent,omitempty"`
	IsError           bool          `json:"isError,omitempty"`
}

// SuccessEnvelope wraps every successful tool result in a consistent JSON object.
type SuccessEnvelope struct {
	OK   bool   `json:"ok"`
	Tick uint64 `json:"tick,omitempty"`
	Data any    `json:"data"`
}

// StructuredError standardizes machine-readable failure semantics across all MCP tools.
type StructuredError struct {
	Code      string         `json:"code"`
	Message   string         `json:"message"`
	Effect    string         `json:"effect"`
	Retriable bool           `json:"retriable"`
	Details   map[string]any `json:"details,omitempty"`
	Hint      string         `json:"hint,omitempty"`
}

// ErrorEnvelope wraps every tool error in a uniform structured JSON object.
type ErrorEnvelope struct {
	OK    bool            `json:"ok"`
	Error StructuredError `json:"error"`
}

func makeRPCResult(id json.RawMessage, result any) JSONRPCResponse {
	return JSONRPCResponse{
		JSONRPC: JSONRPCVersion,
		ID:      normalizeResponseID(id),
		Result:  result,
	}
}

func makeRPCError(id json.RawMessage, code int, msg string, data any) JSONRPCResponse {
	return JSONRPCResponse{
		JSONRPC: JSONRPCVersion,
		ID:      normalizeResponseID(id),
		Error: &JSONRPCError{
			Code:    code,
			Message: msg,
			Data:    data,
		},
	}
}

func normalizeResponseID(id json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(id)
	if len(trimmed) == 0 {
		return json.RawMessage(`null`)
	}
	return trimmed
}

func buildSuccessToolResult(data any, tick uint64, maxBytes int, isWrite bool) ToolCallResult {
	if raw, ok := data.(json.RawMessage); ok && len(bytes.TrimSpace(raw)) == 0 {
		data = json.RawMessage(`{}`)
	}
	if data == nil {
		data = map[string]any{}
	}
	env := SuccessEnvelope{
		OK:   true,
		Tick: tick,
		Data: data,
	}
	compact, err := json.Marshal(env)
	if err != nil {
		return buildErrorToolResult(StructuredError{
			Code:      protocol.ErrInternal,
			Message:   fmt.Sprintf("failed to encode tool response: %v", err),
			Effect:    string(protocol.EffectUnknown),
			Retriable: false,
		})
	}
	if maxBytes > 0 && len(compact) > maxBytes {
		eff := string(protocol.EffectNotHappened)
		if isWrite {
			eff = string(protocol.EffectUnknown)
		}
		return buildErrorToolResult(StructuredError{
			Code:      ErrPayloadTooLarge,
			Message:   fmt.Sprintf("tool response size %d bytes exceeds limit %d bytes", len(compact), maxBytes),
			Effect:    eff,
			Retriable: true,
			Details: map[string]any{
				"actual_bytes": len(compact),
				"max_bytes":    maxBytes,
			},
			Hint: "缩小查询半径 radius、减小 limit 分页，或通过 fields 字段投影只拉取必要字段",
		})
	}
	return ToolCallResult{
		Content:           []ContentItem{{Type: "text", Text: string(compact)}},
		StructuredContent: env,
	}
}

func buildImageToolResult(meta any, tick uint64, pngBytes []byte, maxImgBytes int) ToolCallResult {
	if maxImgBytes <= 0 {
		maxImgBytes = DefaultMaxImageResultSize
	}
	if len(pngBytes) > maxImgBytes {
		return buildErrorToolResult(StructuredError{
			Code:      ErrPayloadTooLarge,
			Message:   fmt.Sprintf("snapshot PNG size %d bytes exceeds image limit %d bytes", len(pngBytes), maxImgBytes),
			Effect:    string(protocol.EffectNotHappened),
			Retriable: true,
			Details: map[string]any{
				"actual_bytes": len(pngBytes),
				"max_bytes":    maxImgBytes,
			},
			Hint: "请缩小 width/height、减小 tile_px，或在 native 模式下降低 resolution_x/resolution_y",
		})
	}
	if meta == nil {
		meta = map[string]any{}
	}
	env := SuccessEnvelope{
		OK:   true,
		Tick: tick,
		Data: meta,
	}
	compact, err := json.Marshal(env)
	if err != nil {
		return buildErrorToolResult(StructuredError{
			Code:      protocol.ErrInternal,
			Message:   fmt.Sprintf("failed to encode snapshot metadata: %v", err),
			Effect:    string(protocol.EffectUnknown),
			Retriable: false,
		})
	}
	return ToolCallResult{
		Content: []ContentItem{
			{Type: "text", Text: string(compact)},
			{Type: "image", Data: base64.StdEncoding.EncodeToString(pngBytes), MimeType: "image/png"},
		},
		StructuredContent: env,
	}
}

func buildErrorToolResult(se StructuredError) ToolCallResult {
	if se.Code == "" {
		se.Code = protocol.ErrInternal
	}
	if se.Effect == "" {
		se.Effect = string(protocol.EffectNotHappened)
	}
	env := ErrorEnvelope{
		OK:    false,
		Error: se,
	}
	compact, err := json.Marshal(env)
	if err != nil {
		compact = []byte(`{"ok":false,"error":{"code":"INTERNAL_ERROR","message":"failed to marshal error","effect":"unknown","retriable":false}}`)
	}
	return ToolCallResult{
		Content:           []ContentItem{{Type: "text", Text: string(compact)}},
		StructuredContent: env,
		IsError:           true,
	}
}

// ToStructuredError maps any internal, protocol, exitcode, or context error to StructuredError.
func ToStructuredError(err error) StructuredError {
	if err == nil {
		return StructuredError{
			Code:   protocol.ErrInternal,
			Effect: string(protocol.EffectUnknown),
		}
	}
	var rpcErr *protocol.RPCError
	if errors.As(err, &rpcErr) {
		eff := string(rpcErr.Effect)
		if eff == "" {
			eff = string(protocol.EffectNotHappened)
		}
		return StructuredError{
			Code:      rpcErr.Code,
			Message:   rpcErr.Message,
			Effect:    eff,
			Retriable: rpcErr.Retriable,
			Details:   rpcErr.Details,
			Hint:      rpcErr.Hint,
		}
	}
	var appErr *exitcode.AppError
	if errors.As(err, &appErr) {
		return structuredErrorFromAppError(appErr)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return StructuredError{
			Code:      ErrRequestTimeout,
			Message:   err.Error(),
			Effect:    string(protocol.EffectUnknown),
			Retriable: true,
		}
	}
	if errors.Is(err, context.Canceled) {
		return StructuredError{
			Code:      ErrRequestCanceled,
			Message:   err.Error(),
			Effect:    string(protocol.EffectUnknown),
			Retriable: true,
		}
	}
	return StructuredError{
		Code:      protocol.ErrInternal,
		Message:   err.Error(),
		Effect:    string(protocol.EffectUnknown),
		Retriable: false,
	}
}

func structuredErrorFromAppError(appErr *exitcode.AppError) StructuredError {
	se := StructuredError{
		Code:    appErr.Code,
		Message: appErr.Message,
	}
	if se.Code == "" {
		se.Code = protocol.ErrInternal
	}
	if len(appErr.Details) > 0 {
		details := make(map[string]any, len(appErr.Details))
		for k, v := range appErr.Details {
			switch k {
			case "effect":
				if s, ok := v.(string); ok {
					se.Effect = s
				}
			case "retriable":
				if b, ok := v.(bool); ok {
					se.Retriable = b
				}
			case "hint":
				if s, ok := v.(string); ok {
					se.Hint = s
				}
			default:
				details[k] = v
			}
		}
		if len(details) > 0 {
			se.Details = details
		}
	}
	if se.Effect == "" {
		if se.Code == protocol.ErrUncertain || appErr.ExitCode == exitcode.Internal {
			se.Effect = string(protocol.EffectUnknown)
		} else {
			se.Effect = string(protocol.EffectNotHappened)
		}
	}
	return se
}
