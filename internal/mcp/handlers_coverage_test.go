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

func TestPR7ReviewFieldPassthroughAndSchemas(t *testing.T) {
	tr := &stubTransport{
		callFn: func(_ context.Context, req protocol.Request) (protocol.Response, error) {
			raw, _ := json.Marshal(map[string]any{"action": req.Action, "args": req.Args})
			return protocol.Response{Version: 1, RID: req.RID, OK: true, Tick: 600, Data: raw}, nil
		},
		readFn: func(_ context.Context, req protocol.Request) (protocol.Response, error) {
			raw, _ := json.Marshal(map[string]any{"read_action": req.Action, "args": req.Args})
			return protocol.Response{Version: 1, RID: req.RID, OK: true, Tick: 600, Data: raw}, nil
		},
	}

	srv := newTestServer(t, tr, ServerConfig{BoundActor: "eng-2"})
	srv.svc.SetLease("eng-2", 7)

	// 1. Verify Schema exposes all newly added properties and set_reflex op.
	listResp := srv.HandleRequest(context.Background(), JSONRPCRequest{
		JSONRPC: JSONRPCVersion,
		ID:      json.RawMessage(`"schema-check"`),
		Method:  "tools/list",
	})
	listRaw, _ := json.Marshal(listResp.Result)
	var listRes ToolsListResult
	if err := json.Unmarshal(listRaw, &listRes); err != nil {
		t.Fatal(err)
	}
	schemaProps := make(map[string]map[string]any, len(listRes.Tools))
	for _, td := range listRes.Tools {
		props, _ := td.InputSchema["properties"].(map[string]any)
		schemaProps[td.Name] = props
	}
	wantSchemaKeys := map[string][]string{
		"world_observe":   {"names", "types", "center"},
		"blueprint_plan":  {"dry_run", "plan_id", "names", "positions", "ghosts", "width", "height", "size", "tag", "clear", "ttl_ticks", "color", "guards"},
		"actor_claim":     {"reflex_enabled"},
		"actor_configure": {"reflex_enabled", "silo_position"},
	}
	for tool, keys := range wantSchemaKeys {
		for _, k := range keys {
			if _, ok := schemaProps[tool][k]; !ok {
				t.Fatalf("tool %q schema missing property %q", tool, k)
			}
		}
	}

	// 2. Verify runtime passthrough into protocol.Request.Args for every review item.
	checks := []struct {
		name     string
		tool     string
		args     map[string]any
		wantKeys []string
	}{
		{
			name: "world_observe names/types/center",
			tool: "world_observe",
			args: map[string]any{
				"names":  []any{"iron-ore", "copper-ore"},
				"types":  []any{"resource", "tree"},
				"center": map[string]any{"x": 10, "y": -5},
			},
			wantKeys: []string{"names", "types", "center"},
		},
		{
			name: "blueprint_plan remove_ghosts dry_run/plan_id/names/positions/ghosts",
			tool: "blueprint_plan",
			args: map[string]any{
				"op":        "remove_ghosts",
				"dry_run":   true,
				"plan_id":   "plan-42",
				"names":     []any{"transport-belt"},
				"positions": []any{map[string]any{"x": 1, "y": 2}},
				"ghosts":    []any{map[string]any{"name": "inserter"}},
			},
			wantKeys: []string{"op", "dry_run", "plan_id", "names", "positions", "ghosts"},
		},
		{
			name: "blueprint_plan find_buildable width/height/size",
			tool: "blueprint_plan",
			args: map[string]any{
				"op":          "find_buildable",
				"entity_name": "assembling-machine-2",
				"width":       3,
				"height":      3,
				"size":        3,
			},
			wantKeys: []string{"op", "entity_name", "width", "height", "size"},
		},
		{
			name: "blueprint_plan annotate tag/clear/ttl_ticks/radius/color/op",
			tool: "blueprint_plan",
			args: map[string]any{
				"op":        "annotate",
				"position":  map[string]any{"x": 4, "y": 8},
				"text":      "iron-bus",
				"tag":       "bus-1",
				"clear":     false,
				"ttl_ticks": 3600,
				"radius":    2.5,
				"color":     map[string]any{"r": 0, "g": 1, "b": 0, "a": 1},
			},
			wantKeys: []string{"op", "position", "text", "tag", "clear", "ttl_ticks", "radius", "color"},
		},
		{
			name: "blueprint_plan queue_submit guards",
			tool: "blueprint_plan",
			args: map[string]any{
				"op":                "queue_submit",
				"steps":             []any{map[string]any{"action": "actor_move"}},
				"expected_revision": 2,
				"guards":            map[string]any{"min_health": 50},
			},
			wantKeys: []string{"steps", "expected_revision", "guards"},
		},
		{
			name: "actor_claim reflex_enabled",
			tool: "actor_claim",
			args: map[string]any{
				"actor_id":       "eng-2",
				"reflex_enabled": true,
			},
			wantKeys: []string{"reflex_enabled"},
		},
		{
			name: "actor_configure set_reflex reflex_enabled",
			tool: "actor_configure",
			args: map[string]any{
				"op":             "set_reflex",
				"reflex_enabled": false,
			},
			wantKeys: []string{"op", "reflex_enabled"},
		},
		{
			name: "actor_configure space_travel silo_position",
			tool: "actor_configure",
			args: map[string]any{
				"op":            "space_travel",
				"travel_op":     "board_rocket",
				"platform":      "vulcanus-express",
				"silo_position": map[string]any{"x": 20, "y": -10},
			},
			wantKeys: []string{"op", "platform", "silo_position"},
		},
	}

	for _, tc := range checks {
		t.Run(tc.name, func(t *testing.T) {
			resp := callToolDirect(t, srv, tc.tool, tc.args)
			res := decodeToolCallResult(t, resp)
			if res.IsError {
				t.Fatalf("unexpected error: %+v", res)
			}
			var env struct {
				Data struct {
					Args map[string]any `json:"args"`
					Data struct {
						Args map[string]any `json:"args"`
					} `json:"data"`
				} `json:"data"`
			}
			if err := json.Unmarshal([]byte(res.Content[0].Text), &env); err != nil {
				t.Fatalf("decode response failed: %v (%s)", err, res.Content[0].Text)
			}
			gotArgs := env.Data.Args
			if len(gotArgs) == 0 {
				gotArgs = env.Data.Data.Args
			}
			for _, k := range tc.wantKeys {
				if _, ok := gotArgs[k]; !ok {
					t.Fatalf("missing forwarded key %q in mod args (got=%+v, raw=%s)", k, gotArgs, res.Content[0].Text)
				}
			}
		})
	}
}

func TestActorSayMCPDispatchAndValidation(t *testing.T) {
	tr := &stubTransport{
		callFn: func(_ context.Context, req protocol.Request) (protocol.Response, error) {
			raw, _ := json.Marshal(map[string]any{
				"action":   req.Action,
				"actor_id": req.ActorID,
				"rid":      req.RID,
				"args":     req.Args,
			})
			return protocol.Response{Version: 1, RID: req.RID, OK: true, Tick: 700, Data: raw}, nil
		},
	}
	srv := newTestServer(t, tr, ServerConfig{BoundActor: "alpha"})
	srv.svc.SetLease("alpha", 3)

	validCases := []struct {
		name      string
		args      map[string]any
		wantCheck func(t *testing.T, got protocol.Request)
	}{
		{
			name: "default force with bubble",
			args: map[string]any{"message": "你好 [gps=10,20]"},
			wantCheck: func(t *testing.T, got protocol.Request) {
				if got.Action != protocol.ActionActorSay || got.ActorID != "alpha" {
					t.Fatalf("unexpected req: %+v", got)
				}
				if got.Args["message"] != "你好 [gps=10,20]" {
					t.Fatalf("unexpected message arg: %+v", got.Args)
				}
			},
		},
		{
			name: "global scope without bubble",
			args: map[string]any{"message": "global ping", "scope": "global", "bubble": false, "request_id": "say-global-1"},
			wantCheck: func(t *testing.T, got protocol.Request) {
				if got.RID != "say-global-1" || got.Args["scope"] != "global" || got.Args["bubble"] != false {
					t.Fatalf("unexpected global say req: %+v", got)
				}
			},
		},
		{
			name: "player whisper with bubble ticks",
			args: map[string]any{"message": "psst", "scope": "player", "target_player": "engineer", "bubble": true, "bubble_ticks": 180},
			wantCheck: func(t *testing.T, got protocol.Request) {
				if got.Args["scope"] != "player" || got.Args["target_player"] != "engineer" || got.Args["bubble"] != true || got.Args["bubble_ticks"] != 180 {
					t.Fatalf("unexpected player whisper args: %+v", got.Args)
				}
			},
		},
	}

	for _, tc := range validCases {
		t.Run(tc.name, func(t *testing.T) {
			before := tr.callsCount()
			resp := callToolDirect(t, srv, "actor_say", tc.args)
			res := decodeToolCallResult(t, resp)
			if res.IsError {
				t.Fatalf("actor_say failed unexpectedly: %+v", res)
			}
			if tr.callsCount() != before+1 {
				t.Fatalf("expected 1 transport call, got %d", tr.callsCount()-before)
			}
			tr.mu.Lock()
			last := tr.callReqs[len(tr.callReqs)-1]
			tr.mu.Unlock()
			tc.wantCheck(t, last)
		})
	}

	callsBeforeBad := tr.callsCount()
	invalidCases := []struct {
		name string
		args map[string]any
	}{
		{name: "empty message", args: map[string]any{"message": "   "}},
		{name: "missing message", args: map[string]any{}},
		{name: "invalid scope", args: map[string]any{"message": "hi", "scope": "surface"}},
		{name: "player scope missing target_player", args: map[string]any{"message": "hi", "scope": "player"}},
		{name: "non-positive bubble_ticks", args: map[string]any{"message": "hi", "bubble_ticks": 0}},
	}
	for _, tc := range invalidCases {
		t.Run("invalid/"+tc.name, func(t *testing.T) {
			resp := callToolDirect(t, srv, "actor_say", tc.args)
			env := decodeErrorEnvelope(t, decodeToolCallResult(t, resp))
			if env.Error.Code != protocol.ErrInvalidArgument || env.Error.Effect != string(protocol.EffectNotHappened) {
				t.Fatalf("expected INVALID_ARGUMENT/not_happened, got %+v", env)
			}
		})
	}
	if tr.callsCount() != callsBeforeBad {
		t.Fatalf("invalid actor_say calls must fail fast before transport (before=%d after=%d)", callsBeforeBad, tr.callsCount())
	}
}

func TestParityFieldPassthroughAndSchemas(t *testing.T) {
	tr := &stubTransport{
		callFn: func(_ context.Context, req protocol.Request) (protocol.Response, error) {
			raw, _ := json.Marshal(map[string]any{"action": req.Action, "args": req.Args})
			return protocol.Response{Version: 1, RID: req.RID, OK: true, Tick: 800, Data: raw}, nil
		},
		readFn: func(_ context.Context, req protocol.Request) (protocol.Response, error) {
			raw, _ := json.Marshal(map[string]any{"read_action": req.Action, "args": req.Args})
			return protocol.Response{Version: 1, RID: req.RID, OK: true, Tick: 800, Data: raw}, nil
		},
	}

	srv := newTestServer(t, tr, ServerConfig{BoundActor: "eng-3"})
	srv.svc.SetLease("eng-3", 9)

	// 1. Verify schema exposes all newly aligned fields and clarifies research_queue global reach.
	listResp := srv.HandleRequest(context.Background(), JSONRPCRequest{
		JSONRPC: JSONRPCVersion,
		ID:      json.RawMessage(`"parity-schema"`),
		Method:  "tools/list",
	})
	listRaw, _ := json.Marshal(listResp.Result)
	var listRes ToolsListResult
	if err := json.Unmarshal(listRaw, &listRes); err != nil {
		t.Fatal(err)
	}
	schemaProps := make(map[string]map[string]any, len(listRes.Tools))
	for _, td := range listRes.Tools {
		props, _ := td.InputSchema["properties"].(map[string]any)
		schemaProps[td.Name] = props
	}
	wantSchemaKeys := map[string][]string{
		"blueprint_plan":  {"shape", "all", "target_unit_number", "filled", "scale"},
		"actor_configure": {"target_name"},
		"world_observe":   {"entity_force", "saturation_limit"},
		"world_overview":  {"max_cells"},
	}
	for tool, keys := range wantSchemaKeys {
		for _, k := range keys {
			if _, ok := schemaProps[tool][k]; !ok {
				t.Fatalf("tool %q schema missing property %q", tool, k)
			}
		}
	}
	techProp, _ := schemaProps["actor_configure"]["technology"].(map[string]any)
	techDesc, _ := techProp["description"].(string)
	if !strings.Contains(techDesc, "全图") {
		t.Fatalf("actor_configure.technology description should note global availability, got %q", techDesc)
	}

	// 2. Verify runtime passthrough & unit_number -> target_unit_number compatibility mapping.
	checks := []struct {
		name  string
		tool  string
		args  map[string]any
		check func(t *testing.T, got map[string]any)
	}{
		{
			name: "blueprint_plan annotate full fields",
			tool: "blueprint_plan",
			args: map[string]any{
				"op":                 "annotate",
				"shape":              "rectangle",
				"area":               map[string]any{"left_top": map[string]any{"x": 0, "y": 0}, "right_bottom": map[string]any{"x": 4, "y": 4}},
				"target_unit_number": 55,
				"all":                true,
				"width":              3,
				"filled":             true,
				"scale":              1.5,
				"text":               "bus",
			},
			check: func(t *testing.T, got map[string]any) {
				for _, k := range []string{"shape", "area", "target_unit_number", "all", "width", "filled", "scale", "text"} {
					if _, ok := got[k]; !ok {
						t.Fatalf("missing forwarded key %q in annotate args: %+v", k, got)
					}
				}
			},
		},
		{
			name: "blueprint_plan annotate maps unit_number to target_unit_number",
			tool: "blueprint_plan",
			args: map[string]any{
				"op":          "annotate",
				"unit_number": 77,
				"text":        "furnace",
			},
			check: func(t *testing.T, got map[string]any) {
				if got["target_unit_number"] != float64(77) {
					t.Fatalf("expected target_unit_number=77 mapped from unit_number, got %+v", got)
				}
			},
		},
		{
			name: "blueprint_plan annotate preserves explicit target_unit_number over unit_number",
			tool: "blueprint_plan",
			args: map[string]any{
				"op":                 "annotate",
				"unit_number":        77,
				"target_unit_number": 88,
				"text":               "prefer-explicit",
			},
			check: func(t *testing.T, got map[string]any) {
				if got["target_unit_number"] != float64(88) {
					t.Fatalf("expected explicit target_unit_number=88 preserved, got %+v", got)
				}
			},
		},
		{
			name: "actor_configure wire_connect forwards target_name",
			tool: "actor_configure",
			args: map[string]any{
				"op":              "wire_connect",
				"unit_number":     10,
				"target_position": map[string]any{"x": 2, "y": 3},
				"target_name":     "small-electric-pole",
				"wire":            "circuit_green",
			},
			check: func(t *testing.T, got map[string]any) {
				if got["target_name"] != "small-electric-pole" {
					t.Fatalf("expected target_name forwarded, got %+v", got)
				}
			},
		},
		{
			name: "actor_configure wire_disconnect forwards target_name",
			tool: "actor_configure",
			args: map[string]any{
				"op":              "wire_disconnect",
				"unit_number":     10,
				"target_position": map[string]any{"x": 2, "y": 3},
				"target_name":     "medium-electric-pole",
				"wire":            "circuit_red",
			},
			check: func(t *testing.T, got map[string]any) {
				if got["target_name"] != "medium-electric-pole" {
					t.Fatalf("expected target_name forwarded, got %+v", got)
				}
			},
		},
		{
			name: "world_observe forwards entity_force and saturation_limit",
			tool: "world_observe",
			args: map[string]any{
				"entity_force":     "enemy",
				"saturation_limit": 256,
			},
			check: func(t *testing.T, got map[string]any) {
				if got["entity_force"] != "enemy" || got["saturation_limit"] != float64(256) {
					t.Fatalf("expected entity_force & saturation_limit forwarded, got %+v", got)
				}
			},
		},
		{
			name: "world_overview forwards max_cells",
			tool: "world_overview",
			args: map[string]any{
				"max_cells": 128,
			},
			check: func(t *testing.T, got map[string]any) {
				if got["max_cells"] != float64(128) {
					t.Fatalf("expected max_cells=128 forwarded, got %+v", got)
				}
			},
		},
	}

	for _, tc := range checks {
		t.Run(tc.name, func(t *testing.T) {
			resp := callToolDirect(t, srv, tc.tool, tc.args)
			res := decodeToolCallResult(t, resp)
			if res.IsError {
				t.Fatalf("unexpected error: %+v", res)
			}
			var env struct {
				Data struct {
					Args map[string]any `json:"args"`
					Data struct {
						Args map[string]any `json:"args"`
					} `json:"data"`
				} `json:"data"`
			}
			if err := json.Unmarshal([]byte(res.Content[0].Text), &env); err != nil {
				t.Fatalf("decode response failed: %v (%s)", err, res.Content[0].Text)
			}
			gotArgs := env.Data.Args
			if len(gotArgs) == 0 {
				gotArgs = env.Data.Data.Args
			}
			tc.check(t, gotArgs)
		})
	}
}

func TestActorDisplayProfileMCPSchemaAndPassthrough(t *testing.T) {
	tr := &stubTransport{
		callFn: func(_ context.Context, req protocol.Request) (protocol.Response, error) {
			raw, _ := json.Marshal(map[string]any{"action": req.Action, "actor_id": req.ActorID, "args": req.Args})
			return protocol.Response{Version: 1, RID: req.RID, OK: true, Tick: 900, Data: raw}, nil
		},
	}

	srv := newTestServer(t, tr, ServerConfig{BoundActor: "eng-4"})
	srv.svc.SetLease("eng-4", 11)

	// 1. Verify 20 golden tools count preserved and schemas expose display profile fields + set_profile op.
	listResp := srv.HandleRequest(context.Background(), JSONRPCRequest{
		JSONRPC: JSONRPCVersion,
		ID:      json.RawMessage(`"profile-schema"`),
		Method:  "tools/list",
	})
	listRaw, _ := json.Marshal(listResp.Result)
	var listRes ToolsListResult
	if err := json.Unmarshal(listRaw, &listRes); err != nil {
		t.Fatal(err)
	}
	if len(listRes.Tools) != 20 {
		t.Fatalf("expected 20 golden MCP tools, got %d", len(listRes.Tools))
	}

	schemaProps := make(map[string]map[string]any, len(listRes.Tools))
	for _, td := range listRes.Tools {
		props, _ := td.InputSchema["properties"].(map[string]any)
		schemaProps[td.Name] = props
	}
	for _, k := range []string{"display_name", "clear_display_name", "color", "show_ai_tag"} {
		if _, ok := schemaProps["actor_configure"][k]; !ok {
			t.Fatalf("actor_configure schema missing %q", k)
		}
	}
	for _, k := range []string{"display_name", "color", "show_ai_tag"} {
		if _, ok := schemaProps["actor_claim"][k]; !ok {
			t.Fatalf("actor_claim schema missing %q", k)
		}
	}
	opProp, _ := schemaProps["actor_configure"]["op"].(map[string]any)
	opEnum, _ := opProp["enum"].([]any)
	hasSetProfile := false
	for _, v := range opEnum {
		if s, ok := v.(string); ok && s == "set_profile" {
			hasSetProfile = true
			break
		}
	}
	if !hasSetProfile {
		t.Fatalf("actor_configure.op enum missing 'set_profile': %+v", opEnum)
	}
	opDesc, _ := opProp["description"].(string)
	if !strings.Contains(opDesc, "set_profile") || !strings.Contains(opDesc, "actor_id") {
		t.Fatalf("actor_configure.op description should mention set_profile and immutable actor_id, got %q", opDesc)
	}

	// 2. Verify runtime passthrough for actor_configure(set_profile) and actor_claim.
	cases := []struct {
		name    string
		tool    string
		args    map[string]any
		wantAct string
		check   func(t *testing.T, got map[string]any)
	}{
		{
			name:    "actor_configure set_profile full profile",
			tool:    "actor_configure",
			wantAct: protocol.ActionActorConfigure,
			args: map[string]any{
				"op":           "set_profile",
				"display_name": "铁匠晶晶",
				"color":        "coral",
				"show_ai_tag":  false,
			},
			check: func(t *testing.T, got map[string]any) {
				if got["op"] != "set_profile" || got["display_name"] != "铁匠晶晶" || got["color"] != "coral" || got["show_ai_tag"] != false {
					t.Fatalf("unexpected set_profile forwarded args: %+v", got)
				}
			},
		},
		{
			name:    "actor_configure set_profile clear_display_name and RGB color",
			tool:    "actor_configure",
			wantAct: protocol.ActionActorConfigure,
			args: map[string]any{
				"op":                 "set_profile",
				"clear_display_name": true,
				"color":              map[string]any{"r": 0.2, "g": 0.9, "b": 0.45, "a": 1.0},
				"show_ai_tag":        true,
			},
			check: func(t *testing.T, got map[string]any) {
				if got["op"] != "set_profile" || got["clear_display_name"] != true || got["show_ai_tag"] != true {
					t.Fatalf("unexpected clear set_profile args: %+v", got)
				}
				col, _ := got["color"].(map[string]any)
				if col["r"] != float64(0.2) || col["g"] != float64(0.9) || col["b"] != float64(0.45) {
					t.Fatalf("unexpected forwarded RGB color: %+v", got["color"])
				}
			},
		},
		{
			name:    "actor_configure set_profile empty display_name string preserved",
			tool:    "actor_configure",
			wantAct: protocol.ActionActorConfigure,
			args: map[string]any{
				"op":           "set_profile",
				"display_name": "",
			},
			check: func(t *testing.T, got map[string]any) {
				v, ok := got["display_name"]
				if !ok || v != "" {
					t.Fatalf("expected empty display_name preserved, got %+v", got)
				}
			},
		},
		{
			name:    "actor_claim forwards display_name color show_ai_tag",
			tool:    "actor_claim",
			wantAct: protocol.ActionActorClaim,
			args: map[string]any{
				"actor_id":     "eng-4",
				"display_name": "采矿小龙",
				"color":        "emerald",
				"show_ai_tag":  false,
			},
			check: func(t *testing.T, got map[string]any) {
				if got["display_name"] != "采矿小龙" || got["color"] != "emerald" || got["show_ai_tag"] != false {
					t.Fatalf("unexpected actor_claim display args: %+v", got)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := tr.callsCount()
			resp := callToolDirect(t, srv, tc.tool, tc.args)
			res := decodeToolCallResult(t, resp)
			if res.IsError {
				t.Fatalf("unexpected error: %+v", res)
			}
			if tr.callsCount() != before+1 {
				t.Fatalf("expected 1 transport call, got %d", tr.callsCount()-before)
			}
			tr.mu.Lock()
			last := tr.callReqs[len(tr.callReqs)-1]
			tr.mu.Unlock()
			if last.Action != tc.wantAct {
				t.Fatalf("last action=%q want=%q", last.Action, tc.wantAct)
			}
			tc.check(t, last.Args)
		})
	}
}
