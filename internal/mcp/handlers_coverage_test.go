package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"eucli-factorio-agent/internal/exitcode"
	"eucli-factorio-agent/internal/protocol"
)

func TestAllToolHandlersRoutingAndValidation(t *testing.T) {
	tr := &stubTransport{
		callFn: func(_ context.Context, req protocol.Request) (protocol.Response, error) {
			raw, _ := json.Marshal(map[string]any{
				"action":   req.Action,
				"actor_id": req.ActorID,
				"args":     req.Args,
			})
			return protocol.Response{Version: 1, RID: req.RID, OK: true, Tick: 500, Data: raw}, nil
		},
		readFn: func(_ context.Context, req protocol.Request) (protocol.Response, error) {
			raw, _ := json.Marshal(map[string]any{
				"read_action": req.Action,
				"actor_id":    req.ActorID,
				"args":        req.Args,
			})
			return protocol.Response{Version: 1, RID: req.RID, OK: true, Tick: 500, Data: raw}, nil
		},
	}

	srv := newTestServer(t, tr, ServerConfig{BoundActor: "eng-1"})
	srv.svc.SetLease("eng-1", 4)

	cases := []struct {
		tool       string
		args       map[string]any
		wantSubstr string
	}{
		{
			tool:       "actor_claim",
			args:       map[string]any{"release": true, "destroy": true},
			wantSubstr: `"action":"actor_release"`,
		},
		{
			tool:       "actor_status",
			args:       map[string]any{"include_events": true},
			wantSubstr: `"events_summary"`,
		},
		{
			tool:       "actor_mine",
			args:       map[string]any{"position": map[string]any{"x": 1, "y": 2}, "count": 5, "wait_ms": 0},
			wantSubstr: `"action":"actor_mine"`,
		},
		{
			tool:       "actor_craft",
			args:       map[string]any{"recipe": "iron-gear-wheel", "count": 2, "wait_ms": 0},
			wantSubstr: `"action":"actor_craft"`,
		},
		{
			tool:       "actor_place",
			args:       map[string]any{"name": "transport-belt", "position": map[string]any{"x": 0, "y": 0}, "mode": "line", "count": 4, "direction": "east"},
			wantSubstr: `"action":"actor_place"`,
		},
		{
			tool:       "actor_configure",
			args:       map[string]any{"op": "set_recipe", "unit_number": 10, "recipe": "iron-gear-wheel"},
			wantSubstr: `"action":"actor_configure"`,
		},
		{
			tool:       "actor_configure",
			args:       map[string]any{"op": "construct", "position": map[string]any{"x": 0, "y": 0}, "radius": 16, "wait_ms": 0},
			wantSubstr: `"action":"actor_construct"`,
		},
		{
			tool:       "actor_configure",
			args:       map[string]any{"op": "repair", "unit_number": 11, "wait_ms": 0},
			wantSubstr: `"action":"actor_repair"`,
		},
		{
			tool:       "actor_configure",
			args:       map[string]any{"op": "vehicle_enter", "unit_number": 12},
			wantSubstr: `"op":"enter"`,
		},
		{
			tool:       "actor_configure",
			args:       map[string]any{"op": "vehicle_exit"},
			wantSubstr: `"op":"exit"`,
		},
		{
			tool:       "actor_configure",
			args:       map[string]any{"op": "vehicle_drive", "acceleration": "accelerating", "ticks": 30, "wait_ms": 0},
			wantSubstr: `"op":"drive"`,
		},
		{
			tool:       "actor_configure",
			args:       map[string]any{"op": "space_travel", "travel_op": "board_rocket", "platform": "orbit-1"},
			wantSubstr: `"action":"space_travel"`,
		},
		{
			tool:       "actor_configure",
			args:       map[string]any{"op": "emergency_reset", "reason": "all-clear"},
			wantSubstr: `"action":"emergency_reset"`,
		},
		{
			tool:       "task_cancel",
			args:       map[string]any{"emergency_stop": true, "reason": "safety"},
			wantSubstr: `"action":"emergency_stop"`,
		},
		{
			tool:       "task_cancel",
			args:       map[string]any{"emergency_reset": true, "reason": "resume"},
			wantSubstr: `"action":"emergency_reset"`,
		},
		{
			tool:       "blueprint_plan",
			args:       map[string]any{"op": "encode", "raw": map[string]any{"blueprint": map[string]any{"label": "enc"}}},
			wantSubstr: `"blueprint":"0`,
		},
		{
			tool:       "blueprint_plan",
			args:       map[string]any{"op": "get_occupancy", "position": map[string]any{"x": 0, "y": 0}, "radius": 8},
			wantSubstr: `"read_action":"blueprint_plan"`,
		},
		{
			tool:       "blueprint_plan",
			args:       map[string]any{"op": "annotate", "position": map[string]any{"x": 1, "y": 1}, "text": "smelter"},
			wantSubstr: `"action":"world_annotate"`,
		},
		{
			tool:       "blueprint_plan",
			args:       map[string]any{"op": "queue_submit", "steps": []any{map[string]any{"action": "actor_move"}}, "expected_revision": 1},
			wantSubstr: `"action":"queue_submit"`,
		},
		{
			tool:       "blueprint_plan",
			args:       map[string]any{"op": "place_ghosts", "position": map[string]any{"x": 5, "y": 5}},
			wantSubstr: `"action":"blueprint_plan"`,
		},
	}

	for _, tc := range cases {
		resp := callToolDirect(t, srv, tc.tool, tc.args)
		res := decodeToolCallResult(t, resp)
		if res.IsError {
			t.Fatalf("tool %s(%+v) failed: %+v", tc.tool, tc.args, res)
		}
		if !strings.Contains(res.Content[0].Text, tc.wantSubstr) {
			t.Fatalf("tool %s output %s missing %q", tc.tool, res.Content[0].Text, tc.wantSubstr)
		}
	}

	// Protocol-level JSON-RPC errors (-32601 method not found, -32602 invalid tools/call params, -32700 parse error).
	badMethodResp := srv.HandleRequest(context.Background(), JSONRPCRequest{
		JSONRPC: JSONRPCVersion,
		ID:      json.RawMessage(`"m1"`),
		Method:  "resources/unknown",
	})
	if badMethodResp.Error == nil || badMethodResp.Error.Code != JSONRPCMethodNotFound {
		t.Fatalf("expected -32601 for unknown method, got %+v", badMethodResp)
	}

	badParamsResp := srv.HandleRequest(context.Background(), JSONRPCRequest{
		JSONRPC: JSONRPCVersion,
		ID:      json.RawMessage(`"p1"`),
		Method:  "tools/call",
		Params:  json.RawMessage(`{}`),
	})
	if badParamsResp.Error == nil || badParamsResp.Error.Code != JSONRPCInvalidParams {
		t.Fatalf("expected -32602 for missing tool name, got %+v", badParamsResp)
	}

	// Malformed JSON line over stdio emits -32700 cleanly without crashing.
	var out, errBuf bytes.Buffer
	if err := ServeStdio(context.Background(), srv, strings.NewReader("{bad-json\n"), &out, &errBuf); err != nil {
		t.Fatalf("ServeStdio should recover from malformed JSON line, got %v", err)
	}
	var parseErrResp JSONRPCResponse
	if err := json.Unmarshal(bytes.TrimSpace(out.Bytes()), &parseErrResp); err != nil || parseErrResp.Error == nil || parseErrResp.Error.Code != JSONRPCParseError {
		t.Fatalf("expected -32700 parse error frame, got %q", out.String())
	}
}

func TestMCPRunStdioOfflineWithDataFileFlag(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "offline-data")
	stdin := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"proto_query","arguments":{"mode":"recipe","name":"iron-gear-wheel"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"actor_list","arguments":{}}}`,
	}, "\n") + "\n"

	var stdout, stderr bytes.Buffer
	code := RunWithContext(context.Background(), []string{
		"--data-dir", dataDir,
		"--transport", "stdio",
		"--data-file", sampleDataRawPath(t),
	}, strings.NewReader(stdin), &stdout, &stderr)
	if code != exitcode.OK {
		t.Fatalf("expected exit 0 in offline stdio mode, got %d (stderr=%q)", code, stderr.String())
	}
	byID := parseStdioResponses(t, stdout.Bytes())
	if len(byID) != 3 {
		t.Fatalf("expected 3 responses, got %d", len(byID))
	}
	// Offline proto_query succeeds using --data-file!
	protoRes := decodeToolCallResult(t, byID["2"])
	if protoRes.IsError || !strings.Contains(protoRes.Content[0].Text, `"iron-gear-wheel"`) {
		t.Fatalf("offline proto_query via --data-file failed: %+v", protoRes)
	}
	// Live RCON tool in offline mode returns structured NO_TRANSPORT error envelope!
	liveErr := decodeErrorEnvelope(t, decodeToolCallResult(t, byID["3"]))
	if liveErr.Error.Code != "NO_TRANSPORT" || liveErr.Error.Effect != string(protocol.EffectNotHappened) {
		t.Fatalf("expected structured NO_TRANSPORT in offline mode, got %+v", liveErr)
	}
}
