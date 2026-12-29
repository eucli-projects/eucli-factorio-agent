package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	euclifactorioagent "eucli-factorio-agent"
	"eucli-factorio-agent/internal/protocol"
)

func TestStdioFullHandshakeToolsAndPayloadGuard(t *testing.T) {
	var movePolls int
	tr := &stubTransport{
		callFn: func(_ context.Context, req protocol.Request) (protocol.Response, error) {
			switch req.Action {
			case protocol.ActionActorClaim:
				return protocol.Response{
					Version: 1, RID: req.RID, OK: true, Tick: 100,
					Data: json.RawMessage(`{"actor_id":"alpha","epoch":5,"created":true}`),
				}, nil
			case protocol.ActionActorMove:
				return protocol.Response{
					Version: 1, RID: req.RID, OK: true, Tick: 101,
					Data: json.RawMessage(`{"task_id":"task-101-1","rid":"` + req.RID + `","actor_id":"alpha","action":"actor_move","status":"running"}`),
				}, nil
			case protocol.ActionActorTransfer:
				dir, _ := req.Args["direction"].(string)
				return protocol.Response{
					Version: 1, RID: req.RID, OK: true, Tick: 105,
					Data: json.RawMessage(`{"direction":"` + dir + `","transferred":10}`),
				}, nil
			default:
				return protocol.Response{Version: 1, RID: req.RID, OK: true, Tick: 110, Data: json.RawMessage(`{"handled":true}`)}, nil
			}
		},
		readFn: func(_ context.Context, req protocol.Request) (protocol.Response, error) {
			switch req.Action {
			case protocol.ActionTaskStatus:
				movePolls++
				if movePolls < 2 {
					return protocol.Response{
						Version: 1, RID: req.RID, OK: true, Tick: 102,
						Data: json.RawMessage(`{"task_id":"task-101-1","actor_id":"alpha","action":"actor_move","status":"running"}`),
					}, nil
				}
				return protocol.Response{
					Version: 1, RID: req.RID, OK: true, Tick: 103,
					Data: json.RawMessage(`{"task_id":"task-101-1","actor_id":"alpha","action":"actor_move","status":"completed","result":{"arrived":true}}`),
				}, nil
			case protocol.ActionWorldOverview:
				return protocol.Response{
					Version: 1, RID: req.RID, OK: true, Tick: 120,
					Data: json.RawMessage(`{"surface":"nauvis","cells":4,"planet_profile":{"gravity":10}}`),
				}, nil
			case protocol.ActionWorldObserve:
				if big, _ := req.Args["name"].(string); big == "huge-payload" {
					blob := strings.Repeat("x", DefaultMaxResultSize+1024)
					raw, _ := json.Marshal(map[string]any{"blob": blob})
					return protocol.Response{Version: 1, RID: req.RID, OK: true, Tick: 121, Data: raw}, nil
				}
				return protocol.Response{
					Version: 1, RID: req.RID, OK: true, Tick: 121,
					Data: json.RawMessage(`{"as_of_tick":121,"entities":[]}`),
				}, nil
			case protocol.ActionActorStatus:
				return protocol.Response{
					Version: 1, RID: req.RID, OK: true, Tick: 122,
					Data: json.RawMessage(`{"actor_id":"alpha","alive":true,"epoch":5}`),
				}, nil
			default:
				return protocol.Response{Version: 1, RID: req.RID, OK: true, Tick: 125, Data: json.RawMessage(`{}`)}, nil
			}
		},
	}

	srv := newTestServer(t, tr, ServerConfig{})
	bp := makeSampleBlueprintString(t)

	requests := []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","clientInfo":{"name":"test-client","version":"1.0"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"actor_claim","arguments":{"actor_id":"alpha"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"actor_move","arguments":{"x":12.5,"y":-4,"radius":1.5,"request_id":"req-move-1","wait_ms":500}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"actor_transfer","arguments":{"op":"put","unit_number":42,"item":"iron-plate","count":10}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"world_overview","arguments":{"cell_size":32,"include_planet_profile":true}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"blueprint_plan","arguments":{"op":"decode","blueprint":` + mustQuoteJSON(bp) + `}}}`,
		`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"calc_production","arguments":{"mode":"ratio","recipe":"iron-gear-wheel","target_per_sec":2,"machine":"assembling-machine-2"}}}`,
		`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"calc_production","arguments":{"mode":"chain","target_item":"iron-gear-wheel","target_per_sec":1,"planet":"nauvis"}}}`,
		`{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"proto_query","arguments":{"mode":"recipe","name":"electronic-circuit"}}}`,
		`{"jsonrpc":"2.0","id":12,"method":"tools/call","params":{"name":"proto_query","arguments":{"mode":"lookup","type":"planet","name":"vulcanus","fields":["surface_properties"]}}}`,
		`{"jsonrpc":"2.0","id":13,"method":"tools/call","params":{"name":"world_observe","arguments":{"name":"huge-payload"}}}`,
		`{"jsonrpc":"2.0","id":14,"method":"tools/call","params":{"name":"nonexistent_tool","arguments":{}}}`,
	}

	var stdout, stderr bytes.Buffer
	// Run requests sequentially in one stream? Wait: stdio dispatches concurrently!
	// Because actor_claim updates session lease used by actor_move, send initialize..claim first,
	// then the remaining batch to keep deterministic lease ordering while testing full stdio framing.
	batch1 := strings.Join(requests[:5], "\n") + "\n"
	if err := ServeStdio(context.Background(), srv, strings.NewReader(batch1), &stdout, &stderr); err != nil {
		t.Fatalf("ServeStdio batch1 failed: %v", err)
	}
	batch2 := strings.Join(requests[5:], "\n") + "\n"
	if err := ServeStdio(context.Background(), srv, strings.NewReader(batch2), &stdout, &stderr); err != nil {
		t.Fatalf("ServeStdio batch2 failed: %v", err)
	}
	if stderr.Len() != 0 {
		t.Fatalf("unexpected stderr output: %q", stderr.String())
	}

	byID := parseStdioResponses(t, stdout.Bytes())
	// 15 messages minus 1 notification = 14 responses!
	if len(byID) != 14 {
		t.Fatalf("expected 14 responses (notification must produce none), got %d", len(byID))
	}

	// 1. Verify initialize.
	initRaw, _ := json.Marshal(byID["1"].Result)
	var initRes InitializeResult
	if err := json.Unmarshal(initRaw, &initRes); err != nil {
		t.Fatalf("unmarshal initialize failed: %v", err)
	}
	if initRes.ProtocolVersion != ProtocolVersion || initRes.ServerInfo.Name != "efactorio-mcp" || initRes.ServerInfo.Version != euclifactorioagent.Version() {
		t.Fatalf("unexpected initialize result: %+v", initRes)
	}

	// 3. Verify tools/list has all 18 tools with complete schemas.
	listRaw, _ := json.Marshal(byID["3"].Result)
	var listRes ToolsListResult
	if err := json.Unmarshal(listRaw, &listRes); err != nil {
		t.Fatalf("unmarshal tools/list failed: %v", err)
	}
	if len(listRes.Tools) != len(expectedToolNames) {
		t.Fatalf("expected %d tools, got %d", len(expectedToolNames), len(listRes.Tools))
	}
	seenTools := make(map[string]ToolDefinition, len(listRes.Tools))
	for _, tool := range listRes.Tools {
		if tool.Description == "" || tool.InputSchema == nil || tool.InputSchema["type"] != "object" {
			t.Fatalf("tool %q has incomplete schema: %+v", tool.Name, tool)
		}
		seenTools[tool.Name] = tool
	}
	for _, name := range expectedToolNames {
		if _, ok := seenTools[name]; !ok {
			t.Fatalf("missing expected MCP tool %q in tools/list", name)
		}
	}

	// 4. Verify actor_claim updated lease and populated both content + structuredContent.
	claimRes := decodeToolCallResult(t, byID["4"])
	if claimRes.IsError || len(claimRes.Content) != 1 || claimRes.StructuredContent == nil {
		t.Fatalf("unexpected actor_claim result: %+v", claimRes)
	}
	if lease := srv.svc.ActiveLease(); lease.ActorID != "alpha" || lease.Epoch != 5 {
		t.Fatalf("expected active lease alpha@5 after claim, got %+v", lease)
	}

	// 5. Verify actor_move completed via bounded wait.
	moveRes := decodeToolCallResult(t, byID["5"])
	if moveRes.IsError || !strings.Contains(moveRes.Content[0].Text, `"completed":true`) {
		t.Fatalf("expected completed actor_move, got %+v", moveRes)
	}

	// 6. Verify actor_transfer mapped op="put" -> mod direction="put".
	xferRes := decodeToolCallResult(t, byID["6"])
	if xferRes.IsError || !strings.Contains(xferRes.Content[0].Text, `"direction":"put"`) {
		t.Fatalf("unexpected actor_transfer result: %+v", xferRes)
	}

	// 7. Verify world_overview.
	ovRes := decodeToolCallResult(t, byID["7"])
	if ovRes.IsError || !strings.Contains(ovRes.Content[0].Text, `"surface":"nauvis"`) {
		t.Fatalf("unexpected world_overview result: %+v", ovRes)
	}

	// 8. Verify offline blueprint_plan(decode).
	bpRes := decodeToolCallResult(t, byID["8"])
	if bpRes.IsError || !strings.Contains(bpRes.Content[0].Text, `"entity_count":2`) || !strings.Contains(bpRes.Content[0].Text, `"label":"test-smelter"`) {
		t.Fatalf("unexpected blueprint_plan(decode) result: %+v", bpRes)
	}

	// 9 & 10. Verify calc_production ratio & chain.
	ratioRes := decodeToolCallResult(t, byID["9"])
	if ratioRes.IsError || !strings.Contains(ratioRes.Content[0].Text, `"machines_needed"`) {
		t.Fatalf("unexpected calc_production(ratio) result: %+v", ratioRes)
	}
	chainRes := decodeToolCallResult(t, byID["10"])
	if chainRes.IsError || !strings.Contains(chainRes.Content[0].Text, `"raw_inputs"`) {
		t.Fatalf("unexpected calc_production(chain) result: %+v", chainRes)
	}

	// 11 & 12. Verify proto_query recipe & lookup.
	recRes := decodeToolCallResult(t, byID["11"])
	if recRes.IsError || !strings.Contains(recRes.Content[0].Text, `"electronic-circuit"`) {
		t.Fatalf("unexpected proto_query(recipe) result: %+v", recRes)
	}
	lkpRes := decodeToolCallResult(t, byID["12"])
	if lkpRes.IsError || !strings.Contains(lkpRes.Content[0].Text, `"gravity":40`) {
		t.Fatalf("unexpected proto_query(lookup) result: %+v", lkpRes)
	}

	// 13. Verify 256 KiB payload size guard returns structured truncation error with hint.
	bigRes := decodeToolCallResult(t, byID["13"])
	bigErr := decodeErrorEnvelope(t, bigRes)
	if bigErr.Error.Code != "PAYLOAD_TOO_LARGE" || bigErr.Error.Effect != string(protocol.EffectNotHappened) || !strings.Contains(bigErr.Error.Hint, "fields") {
		t.Fatalf("unexpected PAYLOAD_TOO_LARGE error envelope: %+v", bigErr)
	}

	// 14. Verify unknown tool returns structured error envelope (never bare string).
	unkRes := decodeToolCallResult(t, byID["14"])
	unkErr := decodeErrorEnvelope(t, unkRes)
	if unkErr.Error.Code != protocol.ErrUnknownAction || unkErr.Error.Effect != string(protocol.EffectNotHappened) {
		t.Fatalf("unexpected unknown tool error envelope: %+v", unkErr)
	}
}

func parseStdioResponses(t *testing.T, data []byte) map[string]JSONRPCResponse {
	t.Helper()
	out := make(map[string]JSONRPCResponse)
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var resp JSONRPCResponse
		if err := json.Unmarshal([]byte(line), &resp); err != nil {
			t.Fatalf("non-JSON-RPC line leaked onto stdout: %q (%v)", line, err)
		}
		idKey := strings.TrimSpace(string(resp.ID))
		out[idKey] = resp
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan stdio output failed: %v", err)
	}
	return out
}

func mustQuoteJSON(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
