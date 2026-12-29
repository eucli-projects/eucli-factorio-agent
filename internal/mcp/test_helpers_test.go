package mcp

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"eucli-factorio-agent/internal/calc"
	"eucli-factorio-agent/internal/datadir"
	"eucli-factorio-agent/internal/protocol"
	"eucli-factorio-agent/internal/service"
)

type stubTransport struct {
	mu       sync.Mutex
	callFn   func(ctx context.Context, req protocol.Request) (protocol.Response, error)
	readFn   func(ctx context.Context, req protocol.Request) (protocol.Response, error)
	callReqs []protocol.Request
	readReqs []protocol.Request
}

func (s *stubTransport) Call(ctx context.Context, req protocol.Request) (protocol.Response, error) {
	s.mu.Lock()
	s.callReqs = append(s.callReqs, req)
	fn := s.callFn
	s.mu.Unlock()
	if fn == nil {
		return protocol.Response{Version: 1, RID: req.RID, OK: true, Tick: 1, Data: json.RawMessage(`{}`)}, nil
	}
	return fn(ctx, req)
}

func (s *stubTransport) Read(ctx context.Context, req protocol.Request) (protocol.Response, error) {
	s.mu.Lock()
	s.readReqs = append(s.readReqs, req)
	fn := s.readFn
	s.mu.Unlock()
	if fn == nil {
		return protocol.Response{Version: 1, RID: req.RID, OK: true, Tick: 1, Data: json.RawMessage(`{}`)}, nil
	}
	return fn(ctx, req)
}

func (s *stubTransport) Ping(ctx context.Context) error {
	_, err := s.Read(ctx, protocol.Request{Action: protocol.ActionPing})
	return err
}

func (s *stubTransport) Close() error { return nil }

func (s *stubTransport) callsCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.callReqs)
}

func (s *stubTransport) readsCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.readReqs)
}

func sampleDataRawPath(t *testing.T) string {
	t.Helper()
	return filepath.Join("..", "calc", "testdata", "sample_data_raw.json")
}

func loadSampleCalcEngine(t *testing.T) calc.Engine {
	t.Helper()
	eng, err := calc.LoadFromFile(sampleDataRawPath(t), calc.SourceInfo{
		Mode:            "static",
		FactorioVersion: "2.1.28",
	})
	if err != nil {
		t.Fatalf("load sample calc engine failed: %v", err)
	}
	return eng
}

func makeSampleBlueprintString(t *testing.T) string {
	t.Helper()
	raw := map[string]any{
		"blueprint": map[string]any{
			"label":   "test-smelter",
			"version": 562949955223552,
			"entities": []any{
				map[string]any{
					"entity_number": 1,
					"name":          "electric-furnace",
					"position":      map[string]any{"x": 0.5, "y": 0.5},
				},
				map[string]any{
					"entity_number": 2,
					"name":          "assembling-machine-2",
					"position":      map[string]any{"x": 4.5, "y": 0.5},
				},
			},
		},
	}
	bp, err := calc.EncodeBlueprint(raw)
	if err != nil {
		t.Fatalf("encode sample blueprint failed: %v", err)
	}
	return bp
}

func newTestServer(t *testing.T, tr *stubTransport, cfg ServerConfig) *Server {
	t.Helper()
	resolved, err := datadir.Resolve(true, filepath.Join(t.TempDir(), "data"))
	if err != nil {
		t.Fatalf("resolve temp data dir failed: %v", err)
	}
	svcOpts := service.Options{
		DataDir:      resolved,
		ActorID:      cfg.BoundActor,
		PollInterval: 5 * time.Millisecond,
		MaxWaitMs:    MaxActionWaitMs,
		Transport:    tr,
	}
	if cfg.DataFile == "" {
		svcOpts.CalcEngine = loadSampleCalcEngine(t)
	}
	svc, err := service.Open(svcOpts)
	if err != nil {
		t.Fatalf("open test service failed: %v", err)
	}
	cfg.Service = svc
	srv, err := NewServer(cfg)
	if err != nil {
		_ = svc.Close()
		t.Fatalf("NewServer failed: %v", err)
	}
	t.Cleanup(func() {
		_ = srv.Close()
		_ = svc.Close()
	})
	return srv
}

var expectedToolNames = []string{
	"actor_list",
	"actor_claim",
	"actor_status",
	"world_overview",
	"world_observe",
	"entity_inspect",
	"world_snapshot",
	"actor_move",
	"actor_mine",
	"actor_craft",
	"actor_place",
	"actor_transfer",
	"actor_configure",
	"actor_say",
	"task_wait",
	"task_cancel",
	"task_resume",
	"blueprint_plan",
	"calc_production",
	"proto_query",
}

func decodeToolCallResult(t *testing.T, resp JSONRPCResponse) ToolCallResult {
	t.Helper()
	if resp.Error != nil {
		t.Fatalf("unexpected JSON-RPC error: %+v", resp.Error)
	}
	raw, err := json.Marshal(resp.Result)
	if err != nil {
		t.Fatalf("marshal resp.Result failed: %v", err)
	}
	var res ToolCallResult
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatalf("unmarshal ToolCallResult failed: %v (raw=%s)", err, string(raw))
	}
	return res
}

func decodeErrorEnvelope(t *testing.T, res ToolCallResult) ErrorEnvelope {
	t.Helper()
	if !res.IsError {
		t.Fatalf("expected IsError=true, got false (content=%+v)", res.Content)
	}
	if len(res.Content) == 0 || res.Content[0].Type != "text" {
		t.Fatalf("expected non-empty text content item, got %+v", res.Content)
	}
	var env ErrorEnvelope
	if err := json.Unmarshal([]byte(res.Content[0].Text), &env); err != nil {
		t.Fatalf("error content must be structured JSON envelope, got %q: %v", res.Content[0].Text, err)
	}
	if env.OK {
		t.Fatalf("expected ok=false in error envelope, got %+v", env)
	}
	if env.Error.Code == "" || env.Error.Message == "" || env.Error.Effect == "" {
		t.Fatalf("incomplete structured error envelope: %+v", env.Error)
	}
	return env
}
