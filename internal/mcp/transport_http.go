package mcp

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	euclifactorioagent "eucli-factorio-agent"
	"eucli-factorio-agent/internal/exitcode"
)

// ReadySignalPrefix is printed to stdout once the Streamable HTTP listener is bound.
const ReadySignalPrefix = "EFACTORIO_MCP_READY addr="

// HTTPConfig configures the Streamable HTTP MCP transport.
type HTTPConfig struct {
	ListenAddr        string
	AllowRemoteListen bool
	ReadHeaderTimeout time.Duration
	IdleTimeout       time.Duration
	ShutdownTimeout   time.Duration
	ReadyWriter       io.Writer
}

// ValidateListenAddr enforces loopback-only binding by default unless allowRemote is true.
func ValidateListenAddr(addr string, allowRemote bool) error {
	trimmed := strings.TrimSpace(addr)
	if trimmed == "" {
		return exitcode.InvalidArg("HTTP 监听地址不能为空")
	}
	host, portStr, err := net.SplitHostPort(trimmed)
	if err != nil {
		return exitcode.InvalidArg(fmt.Sprintf("非法的监听地址 %q（需形如 127.0.0.1:8765）: %v", trimmed, err))
	}
	port, perr := strconv.Atoi(portStr)
	if perr != nil || port < 0 || port > 65535 {
		return exitcode.InvalidArg(fmt.Sprintf("非法监听端口 %q（有效范围 0..65535）", portStr))
	}
	if !allowRemote && !isLoopbackListenHost(host) {
		return exitcode.InvalidArg(fmt.Sprintf(
			"安全护栏拒绝非回环监听地址 %q；默认仅允许 127.0.0.1 / localhost / ::1，若确需跨主机监听请显式传 --allow-remote-listen",
			trimmed,
		))
	}
	return nil
}

func isLoopbackListenHost(host string) bool {
	trimmed := strings.TrimSpace(host)
	trimmed = strings.TrimPrefix(trimmed, "[")
	trimmed = strings.TrimSuffix(trimmed, "]")
	if trimmed == "" {
		// Empty host (e.g. ":8765") binds all interfaces -> non-loopback!
		return false
	}
	if strings.EqualFold(trimmed, "localhost") {
		return true
	}
	ip := net.ParseIP(trimmed)
	return ip != nil && ip.IsLoopback()
}

// ServeHTTP starts the Streamable HTTP MCP server, emits the Ready line once bound,
// and gracefully drains in-flight requests when ctx is cancelled.
func ServeHTTP(ctx context.Context, srv *Server, cfg HTTPConfig) error {
	if srv == nil {
		return exitcode.ConfigErr("SERVER_REQUIRED", "ServeHTTP requires non-nil Server", nil)
	}
	addr := strings.TrimSpace(cfg.ListenAddr)
	if addr == "" {
		addr = DefaultListenAddr
	}
	if err := ValidateListenAddr(addr, cfg.AllowRemoteListen); err != nil {
		return err
	}

	readHeaderTimeout := cfg.ReadHeaderTimeout
	if readHeaderTimeout <= 0 {
		readHeaderTimeout = DefaultHTTPReadHeaderTimeout
	}
	idleTimeout := cfg.IdleTimeout
	if idleTimeout <= 0 {
		idleTimeout = DefaultHTTPIdleTimeout
	}
	shutdownTimeout := cfg.ShutdownTimeout
	if shutdownTimeout <= 0 {
		shutdownTimeout = DefaultHTTPShutdownTimeout
	}

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return exitcode.SourceErr("HTTP_LISTEN_FAILED", fmt.Sprintf("监听地址 %q 失败: %v", addr, err), err)
	}

	sessionID := generateSessionID()
	httpSrv := &http.Server{
		Handler:           NewHTTPHandler(srv, sessionID),
		ReadHeaderTimeout: readHeaderTimeout,
		IdleTimeout:       idleTimeout,
		// WriteTimeout is intentionally left at 0 so bounded wait_ms up to 30000ms
		// is never prematurely severed by a fixed write deadline.
	}

	if cfg.ReadyWriter != nil {
		_, _ = fmt.Fprintf(cfg.ReadyWriter, "%s%s\n", ReadySignalPrefix, ln.Addr().String())
	}

	errCh := make(chan error, 1)
	go func() {
		serveErr := httpSrv.Serve(ln)
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			errCh <- serveErr
			return
		}
		errCh <- nil
	}()

	select {
	case serveErr := <-errCh:
		return serveErr
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		_ = httpSrv.Shutdown(shutdownCtx)
		return <-errCh
	}
}

// NewHTTPHandler constructs the Streamable HTTP mux exposing GET /healthz and POST/DELETE /mcp.
func NewHTTPHandler(srv *Server, defaultSessionID string) http.Handler {
	if strings.TrimSpace(defaultSessionID) == "" {
		defaultSessionID = generateSessionID()
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", handleHealthz)
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		handleMCPEndpoint(w, r, srv, defaultSessionID)
	})
	return mux
}

func handleHealthz(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	writeHTTPJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"version":   euclifactorioagent.Version(),
		"transport": "http",
	})
}

func handleMCPEndpoint(w http.ResponseWriter, r *http.Request, srv *Server, defaultSessionID string) {
	sid := strings.TrimSpace(r.Header.Get("Mcp-Session-Id"))
	if sid == "" {
		sid = defaultSessionID
	}
	w.Header().Set("Mcp-Session-Id", sid)

	switch r.Method {
	case http.MethodDelete:
		w.WriteHeader(http.StatusNoContent)
		return
	case http.MethodPost:
		handleMCPPost(w, r, srv)
		return
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
}

func handleMCPPost(w http.ResponseWriter, r *http.Request, srv *Server) {
	limited := http.MaxBytesReader(w, r.Body, DefaultMaxHTTPBodyBytes)
	body, err := io.ReadAll(limited)
	if err != nil {
		writeHTTPJSON(w, http.StatusBadRequest, makeRPCError(nil, JSONRPCParseError, fmt.Sprintf("read HTTP request body: %v", err), nil))
		return
	}

	var req JSONRPCRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeHTTPJSON(w, http.StatusBadRequest, makeRPCError(nil, JSONRPCParseError, fmt.Sprintf("parse JSON-RPC body: %v", err), nil))
		return
	}

	if !req.hasID() {
		srv.HandleNotification(r.Context(), req)
		w.WriteHeader(http.StatusAccepted)
		return
	}

	resp, _ := srv.ExecuteWithLane(r.Context(), req)
	writeHTTPJSON(w, http.StatusOK, resp)
}

func writeHTTPJSON(w http.ResponseWriter, status int, payload any) {
	raw, err := json.Marshal(payload)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":null,"error":{"code":-32603,"message":"marshal HTTP response failed"}}`))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

func generateSessionID() string {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "efactorio-mcp-session"
	}
	return "efa-" + hex.EncodeToString(buf[:])
}
