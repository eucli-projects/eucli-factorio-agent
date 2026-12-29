package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	euclifactorioagent "eucli-factorio-agent"
	"eucli-factorio-agent/internal/protocol"
)

func TestValidateListenAddrLoopbackPolicy(t *testing.T) {
	allowedLoopback := []string{
		"127.0.0.1:0",
		"127.0.0.1:8765",
		"localhost:8765",
		"[::1]:8765",
	}
	for _, addr := range allowedLoopback {
		if err := ValidateListenAddr(addr, false); err != nil {
			t.Fatalf("expected loopback %q allowed, got error: %v", addr, err)
		}
	}

	deniedNonLoopback := []string{
		"0.0.0.0:8765",
		":8765",
		"[::]:8765",
		"192.168.1.10:8765",
		"example.com:8765",
	}
	for _, addr := range deniedNonLoopback {
		if err := ValidateListenAddr(addr, false); err == nil {
			t.Fatalf("expected non-loopback %q rejected when allowRemote=false", addr)
		}
		if err := ValidateListenAddr(addr, true); err != nil {
			t.Fatalf("expected non-loopback %q allowed when allowRemote=true, got %v", addr, err)
		}
	}
}

func TestStreamableHTTPEndToEnd(t *testing.T) {
	tr := &stubTransport{
		callFn: func(_ context.Context, req protocol.Request) (protocol.Response, error) {
			if req.Action == protocol.ActionActorClaim {
				return protocol.Response{
					Version: 1, RID: req.RID, OK: true, Tick: 50,
					Data: json.RawMessage(`{"actor_id":"http-bot","epoch":2,"created":true}`),
				}, nil
			}
			return protocol.Response{Version: 1, RID: req.RID, OK: true, Tick: 51, Data: json.RawMessage(`{"ok":true}`)}, nil
		},
		readFn: func(_ context.Context, req protocol.Request) (protocol.Response, error) {
			if req.Action == protocol.ActionEntityInspect {
				return protocol.Response{
					Version: 1, RID: req.RID, OK: true, Tick: 52,
					Data: json.RawMessage(`{"unit_number":77,"name":"chemical-plant","fluids_count":2}`),
				}, nil
			}
			return protocol.Response{Version: 1, RID: req.RID, OK: true, Tick: 52, Data: json.RawMessage(`{"actors":[]}`)}, nil
		},
	}

	srv := newTestServer(t, tr, ServerConfig{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	pr, pw := io.Pipe()
	errCh := make(chan error, 1)
	go func() {
		errCh <- ServeHTTP(ctx, srv, HTTPConfig{
			ListenAddr:  "127.0.0.1:0",
			ReadyWriter: pw,
		})
		_ = pw.Close()
	}()

	readyLine, err := bufio.NewReader(pr).ReadString('\n')
	if err != nil {
		t.Fatalf("failed reading HTTP ready line: %v", err)
	}
	addr := strings.TrimPrefix(strings.TrimSpace(readyLine), "EFACTORIO_MCP_READY addr=")
	baseURL := "http://" + addr
	client := &http.Client{Timeout: 5 * time.Second}

	// 1. GET /healthz
	hResp, err := client.Get(baseURL + "/healthz")
	if err != nil {
		t.Fatalf("GET /healthz failed: %v", err)
	}
	var health map[string]any
	if err := json.NewDecoder(hResp.Body).Decode(&health); err != nil {
		t.Fatal(err)
	}
	_ = hResp.Body.Close()
	if hResp.StatusCode != http.StatusOK || health["ok"] != true || health["version"] != euclifactorioagent.Version() || health["transport"] != "http" {
		t.Fatalf("unexpected /healthz response: status=%d body=%+v", hResp.StatusCode, health)
	}

	// 2. POST /mcp initialize -> returns Mcp-Session-Id header
	initResp, sid := postMCP(t, client, baseURL+"/mcp", "", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`)
	if sid == "" {
		t.Fatal("expected non-empty Mcp-Session-Id response header")
	}
	if initResp.Error != nil {
		t.Fatalf("initialize failed: %+v", initResp.Error)
	}

	// 3. POST /mcp notification -> HTTP 202 Accepted
	notifReq, err := http.NewRequest(http.MethodPost, baseURL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","method":"notifications/initialized"}`))
	if err != nil {
		t.Fatal(err)
	}
	notifReq.Header.Set("Content-Type", "application/json")
	notifReq.Header.Set("Mcp-Session-Id", sid)
	notifResp, err := client.Do(notifReq)
	if err != nil {
		t.Fatalf("POST notification failed: %v", err)
	}
	_ = notifResp.Body.Close()
	if notifResp.StatusCode != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted for notification, got %d", notifResp.StatusCode)
	}

	// 4. POST /mcp tools/list -> 18 tools
	listResp, _ := postMCP(t, client, baseURL+"/mcp", sid, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	listRaw, _ := json.Marshal(listResp.Result)
	var listRes ToolsListResult
	if err := json.Unmarshal(listRaw, &listRes); err != nil || len(listRes.Tools) != len(expectedToolNames) {
		t.Fatalf("expected %d tools over HTTP, got %d (err=%v)", len(expectedToolNames), len(listRes.Tools), err)
	}

	// 5. POST /mcp tools/call -> actor_claim, entity_inspect, calc_production, and structured error
	claimResp, _ := postMCP(t, client, baseURL+"/mcp", sid, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"actor_claim","arguments":{"actor_id":"http-bot"}}}`)
	if res := decodeToolCallResult(t, claimResp); res.IsError || !strings.Contains(res.Content[0].Text, `"epoch":2`) {
		t.Fatalf("actor_claim over HTTP failed: %+v", res)
	}

	inspectResp, _ := postMCP(t, client, baseURL+"/mcp", sid, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"entity_inspect","arguments":{"unit_number":77}}}`)
	if res := decodeToolCallResult(t, inspectResp); res.IsError || !strings.Contains(res.Content[0].Text, `"fluids_count":2`) {
		t.Fatalf("entity_inspect over HTTP failed: %+v", res)
	}

	calcResp, _ := postMCP(t, client, baseURL+"/mcp", sid, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"calc_production","arguments":{"mode":"ratio","recipe":"iron-plate","target_per_sec":4}}}`)
	if res := decodeToolCallResult(t, calcResp); res.IsError || !strings.Contains(res.Content[0].Text, `"machines_needed"`) {
		t.Fatalf("calc_production over HTTP failed: %+v", res)
	}

	// Missing required unit_number/position on entity_inspect -> structured error envelope
	badResp, _ := postMCP(t, client, baseURL+"/mcp", sid, `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"entity_inspect","arguments":{}}}`)
	badErr := decodeErrorEnvelope(t, decodeToolCallResult(t, badResp))
	if badErr.Error.Code != protocol.ErrInvalidArgument || badErr.Error.Effect != string(protocol.EffectNotHappened) {
		t.Fatalf("expected structured INVALID_ARGUMENT envelope, got %+v", badErr)
	}

	// 6. DELETE /mcp -> 204 No Content
	delReq, _ := http.NewRequest(http.MethodDelete, baseURL+"/mcp", nil)
	delReq.Header.Set("Mcp-Session-Id", sid)
	delResp, err := client.Do(delReq)
	if err != nil {
		t.Fatalf("DELETE /mcp failed: %v", err)
	}
	_ = delResp.Body.Close()
	if delResp.StatusCode != http.StatusNoContent {
		t.Fatalf("expected 204 on DELETE /mcp, got %d", delResp.StatusCode)
	}

	cancel()
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("ServeHTTP returned error on shutdown: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for ServeHTTP shutdown")
	}
}

func postMCP(t *testing.T, client *http.Client, url, sessionID, body string) (JSONRPCResponse, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewBufferString(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if sessionID != "" {
		req.Header.Set("Mcp-Session-Id", sessionID)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("POST %s failed: %v", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected HTTP 200, got %d (body=%s)", resp.StatusCode, string(raw))
	}
	var rpcResp JSONRPCResponse
	if err := json.NewDecoder(resp.Body).Decode(&rpcResp); err != nil {
		t.Fatalf("decode JSON-RPC HTTP response failed: %v", err)
	}
	return rpcResp, resp.Header.Get("Mcp-Session-Id")
}
