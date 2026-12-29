package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"strings"
	"sync/atomic"
	"time"
)

const (
	mcpHTTPReqTimeout   = 45 * time.Second
	mcpReadyWaitBudget  = 20 * time.Second
	mcpReadyLinePrefix  = "EFACTORIO_MCP_READY addr="
	mcpStdioMaxLineSize = 4 * 1024 * 1024
)

type mcpRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

type mcpContentItem struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	Data     string `json:"data,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
}

type mcpToolCallResult struct {
	Content           []mcpContentItem `json:"content"`
	StructuredContent json.RawMessage  `json:"structuredContent"`
	IsError           bool             `json:"isError"`
}

type mcpToolEnvelope struct {
	OK    bool            `json:"ok"`
	Tick  uint64          `json:"tick"`
	Data  json.RawMessage `json:"data"`
	Error *struct {
		Code      string `json:"code"`
		Message   string `json:"message"`
		Effect    string `json:"effect"`
		Retriable bool   `json:"retriable"`
	} `json:"error,omitempty"`
}

// stdioMCPClient drives a real `efactorio-mcp --transport stdio` child process.
type stdioMCPClient struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout *bufio.Scanner
	stderr *syncBuffer
	seq    atomic.Int64
}

func startStdioMCP(ctx context.Context, mcpBin string, args ...string) (*stdioMCPClient, error) {
	cmd := exec.CommandContext(ctx, mcpBin, args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	errBuf := &syncBuffer{}
	cmd.Stderr = errBuf
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	sc := bufio.NewScanner(stdoutPipe)
	sc.Buffer(make([]byte, 64*1024), mcpStdioMaxLineSize)
	return &stdioMCPClient{cmd: cmd, stdin: stdin, stdout: sc, stderr: errBuf}, nil
}

func (c *stdioMCPClient) Notify(method string, params any) error {
	payload := map[string]any{"jsonrpc": "2.0", "method": method}
	if params != nil {
		payload["params"] = params
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = c.stdin.Write(append(raw, '\n'))
	return err
}

func (c *stdioMCPClient) Call(method string, params any) (mcpRPCResponse, error) {
	id := c.seq.Add(1)
	payload := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		payload["params"] = params
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return mcpRPCResponse{}, err
	}
	if _, err := c.stdin.Write(append(raw, '\n')); err != nil {
		return mcpRPCResponse{}, fmt.Errorf("write stdio request: %w", err)
	}
	if !c.stdout.Scan() {
		return mcpRPCResponse{}, fmt.Errorf("stdio EOF waiting for response to %s (scanErr=%w stderr=%s)",
			method, c.stdout.Err(), trimTail(c.stderr.String(), 600))
	}
	var resp mcpRPCResponse
	if err := json.Unmarshal(c.stdout.Bytes(), &resp); err != nil {
		return mcpRPCResponse{}, fmt.Errorf("decode stdio response: %w", err)
	}
	if resp.Error != nil {
		return resp, fmt.Errorf("JSON-RPC error %d: %s", resp.Error.Code, resp.Error.Message)
	}
	return resp, nil
}

func (c *stdioMCPClient) CallTool(name string, args map[string]any) (mcpToolCallResult, mcpToolEnvelope, error) {
	resp, err := c.Call("tools/call", map[string]any{"name": name, "arguments": args})
	if err != nil {
		return mcpToolCallResult{}, mcpToolEnvelope{}, err
	}
	return decodeToolResult(resp.Result)
}

func (c *stdioMCPClient) CloseClean() error {
	_ = c.stdin.Close()
	if err := c.cmd.Wait(); err != nil {
		return fmt.Errorf("efactorio-mcp stdio exited non-zero: %w (stderr=%s)", err, trimTail(c.stderr.String(), 600))
	}
	return nil
}

func (c *stdioMCPClient) ForceClose() {
	if c == nil || c.cmd == nil || c.cmd.Process == nil {
		return
	}
	_ = c.stdin.Close()
	_ = c.cmd.Process.Kill()
	_ = c.cmd.Wait()
}

// httpMCPClient drives a real `efactorio-mcp --transport http` child process.
type httpMCPClient struct {
	proc      *managedProcess
	stderr    *syncBuffer
	baseURL   string
	sessionID string
	client    *http.Client
	seq       atomic.Int64
}

func startHTTPMCP(ctx context.Context, mcpBin string, args ...string) (*httpMCPClient, error) {
	cmd := exec.CommandContext(ctx, mcpBin, args...)
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	errBuf := &syncBuffer{}
	cmd.Stderr = errBuf
	proc, err := startManagedProcess(cmd)
	if err != nil {
		return nil, err
	}

	readyCh := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(stdoutPipe)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if strings.HasPrefix(line, mcpReadyLinePrefix) {
				addr := strings.TrimSpace(strings.TrimPrefix(line, mcpReadyLinePrefix))
				select {
				case readyCh <- addr:
				default:
				}
			}
		}
	}()

	readyCtx, cancel := context.WithTimeout(ctx, mcpReadyWaitBudget)
	defer cancel()
	select {
	case addr := <-readyCh:
		return &httpMCPClient{
			proc:    proc,
			stderr:  errBuf,
			baseURL: "http://" + addr,
			client:  &http.Client{Timeout: mcpHTTPReqTimeout},
		}, nil
	case <-proc.Done():
		return nil, fmt.Errorf("efactorio-mcp HTTP exited before ready: %w (stderr=%s)", proc.Err(), trimTail(errBuf.String(), 600))
	case <-readyCtx.Done():
		_ = proc.Stop()
		return nil, fmt.Errorf("timeout waiting for EFACTORIO_MCP_READY: %w (stderr=%s)", readyCtx.Err(), trimTail(errBuf.String(), 600))
	}
}

func (c *httpMCPClient) Close() {
	if c != nil && c.proc != nil {
		_ = c.proc.Stop()
	}
}

func (c *httpMCPClient) Healthz(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/healthz", nil)
	if err != nil {
		return err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET /healthz status=%d body=%s", resp.StatusCode, string(raw))
	}
	var payload struct {
		OK bool `json:"ok"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil || !payload.OK {
		return fmt.Errorf("GET /healthz ok!=true: %s", string(raw))
	}
	return nil
}

func (c *httpMCPClient) Notify(ctx context.Context, method string) error {
	raw, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": method})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/mcp", bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.sessionID != "" {
		req.Header.Set("Mcp-Session-Id", c.sessionID)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusAccepted {
		return fmt.Errorf("notification %s expected HTTP 202, got %d", method, resp.StatusCode)
	}
	return nil
}

func (c *httpMCPClient) Call(ctx context.Context, method string, params any) (mcpRPCResponse, error) {
	id := c.seq.Add(1)
	payload := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		payload["params"] = params
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return mcpRPCResponse{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/mcp", bytes.NewReader(raw))
	if err != nil {
		return mcpRPCResponse{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.sessionID != "" {
		req.Header.Set("Mcp-Session-Id", c.sessionID)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return mcpRPCResponse{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if sid := strings.TrimSpace(resp.Header.Get("Mcp-Session-Id")); sid != "" {
		c.sessionID = sid
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return mcpRPCResponse{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return mcpRPCResponse{}, fmt.Errorf("POST /mcp (%s) status=%d body=%s", method, resp.StatusCode, trimTail(string(body), 400))
	}
	var rpcResp mcpRPCResponse
	if err := json.Unmarshal(body, &rpcResp); err != nil {
		return mcpRPCResponse{}, fmt.Errorf("decode HTTP MCP response: %w", err)
	}
	if rpcResp.Error != nil {
		return rpcResp, fmt.Errorf("JSON-RPC error %d: %s", rpcResp.Error.Code, rpcResp.Error.Message)
	}
	return rpcResp, nil
}

func (c *httpMCPClient) CallTool(ctx context.Context, name string, args map[string]any) (mcpToolCallResult, mcpToolEnvelope, error) {
	resp, err := c.Call(ctx, "tools/call", map[string]any{"name": name, "arguments": args})
	if err != nil {
		return mcpToolCallResult{}, mcpToolEnvelope{}, err
	}
	return decodeToolResult(resp.Result)
}

func (c *httpMCPClient) DeleteSession(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, c.baseURL+"/mcp", nil)
	if err != nil {
		return err
	}
	if c.sessionID != "" {
		req.Header.Set("Mcp-Session-Id", c.sessionID)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("DELETE /mcp expected 204, got %d", resp.StatusCode)
	}
	return nil
}

func decodeToolResult(raw json.RawMessage) (mcpToolCallResult, mcpToolEnvelope, error) {
	var res mcpToolCallResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return mcpToolCallResult{}, mcpToolEnvelope{}, fmt.Errorf("decode ToolCallResult: %w", err)
	}
	var env mcpToolEnvelope
	envBytes := res.StructuredContent
	if len(bytes.TrimSpace(envBytes)) == 0 && len(res.Content) > 0 {
		envBytes = []byte(res.Content[0].Text)
	}
	if err := json.Unmarshal(envBytes, &env); err != nil {
		return res, mcpToolEnvelope{}, fmt.Errorf("decode tool envelope (%s): %w", trimTail(string(envBytes), 300), err)
	}
	return res, env, nil
}
