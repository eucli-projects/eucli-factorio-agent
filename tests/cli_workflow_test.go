package tests

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"eucli-factorio-agent/internal/calc"
	"eucli-factorio-agent/internal/exitcode"
	"eucli-factorio-agent/internal/identity"
	"eucli-factorio-agent/internal/protocol"
	"eucli-factorio-agent/internal/rcon"
)

type workflowMockServer struct {
	ln       net.Listener
	host     string
	port     int
	password string

	mu      sync.Mutex
	conns   map[net.Conn]struct{}
	actions []string
	handler func(req protocol.Request) (protocol.Response, bool)
	wg      sync.WaitGroup
	closed  atomic.Bool
}

func startWorkflowMockServer(t *testing.T, password string, handler func(req protocol.Request) (protocol.Response, bool)) *workflowMockServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen workflow mock server: %v", err)
	}
	addr := ln.Addr().(*net.TCPAddr)
	s := &workflowMockServer{
		ln:       ln,
		host:     addr.IP.String(),
		port:     addr.Port,
		password: password,
		conns:    make(map[net.Conn]struct{}),
		handler:  handler,
	}
	s.wg.Add(1)
	go s.acceptLoop()
	t.Cleanup(s.Close)
	return s
}

func (s *workflowMockServer) Close() {
	if s.closed.Swap(true) {
		return
	}
	_ = s.ln.Close()
	s.mu.Lock()
	for c := range s.conns {
		_ = c.Close()
	}
	s.mu.Unlock()
	s.wg.Wait()
}

func (s *workflowMockServer) ActionLog() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(s.actions))
	copy(out, s.actions)
	return out
}

func (s *workflowMockServer) acceptLoop() {
	defer s.wg.Done()
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		s.mu.Lock()
		s.conns[conn] = struct{}{}
		s.mu.Unlock()
		s.wg.Add(1)
		go s.serve(conn)
	}
}

func (s *workflowMockServer) serve(conn net.Conn) {
	defer func() {
		s.mu.Lock()
		delete(s.conns, conn)
		s.mu.Unlock()
		_ = conn.Close()
		s.wg.Done()
	}()
	auth, err := rcon.ReadPacket(conn, rcon.DefaultMaxFrameBytes)
	if err != nil {
		return
	}
	if auth.Type != rcon.PacketTypeAuth || auth.Body != s.password {
		_ = rcon.WritePacket(conn, rcon.Packet{ID: rcon.AuthFailedID, Type: rcon.PacketTypeAuthResponse}, rcon.DefaultMaxFrameBytes)
		return
	}
	if err := rcon.WritePacket(conn, rcon.Packet{ID: auth.ID, Type: rcon.PacketTypeAuthResponse}, rcon.DefaultMaxFrameBytes); err != nil {
		return
	}
	prefix := "/" + identity.ModCommand + " "
	for {
		pkt, err := rcon.ReadPacket(conn, rcon.DefaultMaxFrameBytes)
		if err != nil {
			return
		}
		if pkt.Type == rcon.PacketTypeResponseValue && pkt.Body == "" {
			_ = rcon.WritePacket(conn, rcon.Packet{ID: pkt.ID, Type: rcon.PacketTypeResponseValue}, rcon.DefaultMaxFrameBytes)
			continue
		}
		if pkt.Type != rcon.PacketTypeExecCommand {
			continue
		}
		var req protocol.Request
		if err := json.Unmarshal([]byte(strings.TrimPrefix(pkt.Body, prefix)), &req); err != nil {
			return
		}
		s.mu.Lock()
		s.actions = append(s.actions, req.Action)
		s.mu.Unlock()
		resp, drop := s.handler(req)
		if drop {
			return
		}
		if resp.Version == 0 {
			resp.Version = protocol.ProtocolVersion
		}
		if resp.RID == "" {
			resp.RID = req.RID
		}
		raw, _ := json.Marshal(resp)
		body := identity.ResponsePrefix + resp.RID + ":" + string(raw)
		if err := rcon.WritePacket(conn, rcon.Packet{ID: pkt.ID, Type: rcon.PacketTypeResponseValue, Body: body}, rcon.DefaultMaxFrameBytes); err != nil {
			return
		}
	}
}

func wfOK(rid string, tick uint64, data any) protocol.Response {
	raw, _ := json.Marshal(data)
	return protocol.Response{Version: protocol.ProtocolVersion, RID: rid, OK: true, Tick: tick, Data: raw}
}

func TestContractCLIFullRCONWorkflowAndRecovery(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "workflow-data")
	t.Setenv(identity.ServerEnvVar, "")
	_ = os.Unsetenv(identity.ServerEnvVar)
	t.Setenv(identity.ActorEnvVar, "")
	_ = os.Unsetenv(identity.ActorEnvVar)

	var movePollCount atomic.Int32
	var placeCallCount atomic.Int32
	secret := "workflow-mock-pass"

	srv := startWorkflowMockServer(t, secret, func(req protocol.Request) (protocol.Response, bool) {
		switch req.Action {
		case protocol.ActionPing:
			return wfOK(req.RID, 100, map[string]any{"pong": true, "mod_version": "0.1.0", "protocol_version": 1}), false
		case protocol.ActionActorClaim:
			return wfOK(req.RID, 101, map[string]any{"actor_id": "builder-1", "epoch": 1, "created": true, "alive": true}), false
		case protocol.ActionActorMove:
			return wfOK(req.RID, 102, map[string]any{"task_id": "task-102-1", "rid": req.RID, "actor_id": "builder-1", "action": "actor_move", "status": "running"}), false
		case protocol.ActionWorldOverview:
			return wfOK(req.RID, 105, map[string]any{"surface": "nauvis", "charted_chunks": 12, "as_of_tick": 105}), false
		case protocol.ActionTaskCancel:
			return wfOK(req.RID, 106, map[string]any{"actor_id": "builder-1", "cancelled": true}), false
		case protocol.ActionActorPlace:
			placeCallCount.Add(1)
			return protocol.Response{}, true // drop mid-flight to trigger UNCERTAIN
		case protocol.ActionTaskStatus:
			if rid, _ := req.Args["rid"].(string); rid == "wf-uncertain-1" {
				return wfOK(req.RID, 108, map[string]any{"found": true, "task_id": "task-107-2", "rid": rid, "actor_id": "builder-1", "action": "actor_place", "status": "completed", "result": map[string]any{"unit_number": 501}}), false
			}
			if movePollCount.Add(1) < 2 {
				return wfOK(req.RID, 103, map[string]any{"found": true, "task_id": "task-102-1", "actor_id": "builder-1", "action": "actor_move", "status": "running"}), false
			}
			return wfOK(req.RID, 104, map[string]any{"found": true, "task_id": "task-102-1", "actor_id": "builder-1", "action": "actor_move", "status": "completed", "result": map[string]any{"arrived": true}}), false
		case protocol.ActionEmergStop:
			return wfOK(req.RID, 110, map[string]any{"emergency_stopped": true, "reason": req.Args["reason"], "stopped_actors": []string{"builder-1"}}), false
		default:
			return wfOK(req.RID, 120, map[string]any{"echo": req.Action}), false
		}
	})

	// Step 1: config server add + verify config show redacts password in text & JSON.
	code, out, errOut := runCLI([]string{
		"--data-dir", dataDir, "--json",
		"config", "server", "add", "local",
		"--host", srv.host, "--port", strconv.Itoa(srv.port),
		"--password", secret,
	}, "")
	if code != exitcode.OK {
		t.Fatalf("config server add failed: code=%d out=%q err=%q", code, out, errOut)
	}
	code, showJSON, _ := runCLI([]string{"--data-dir", dataDir, "--json", "config", "show"}, "")
	code2, showText, _ := runCLI([]string{"--data-dir", dataDir, "config", "show"}, "")
	if code != exitcode.OK || code2 != exitcode.OK {
		t.Fatalf("config show failed: json=%d text=%d", code, code2)
	}
	if strings.Contains(showJSON, secret) || strings.Contains(showText, secret) {
		t.Fatalf("password leaked in config show! json=%s text=%s", showJSON, showText)
	}

	// Step 2: ping.
	code, out, errOut = runCLI([]string{"--data-dir", dataDir, "--json", "ping"}, "")
	if code != exitcode.OK || !strings.Contains(out, `"pong": true`) {
		t.Fatalf("ping failed: code=%d out=%q err=%q", code, out, errOut)
	}

	// Step 3: actor claim.
	code, out, errOut = runCLI([]string{"--data-dir", dataDir, "--json", "actor", "claim", "builder-1"}, "")
	if code != exitcode.OK || !strings.Contains(out, `"epoch": 1`) {
		t.Fatalf("actor claim failed: code=%d out=%q err=%q", code, out, errOut)
	}

	// Step 4: actor move --wait-ms (async -> completed via read lane poll).
	code, out, errOut = runCLI([]string{
		"--data-dir", dataDir, "--actor", "builder-1", "--epoch", "1", "--wait-ms", "1500", "--rid", "wf-move-1", "--json",
		"actor", "move", "--x", "12", "--y", "-4",
	}, "")
	if code != exitcode.OK || !strings.Contains(out, `"completed": true`) {
		t.Fatalf("actor move --wait-ms failed: code=%d out=%q err=%q", code, out, errOut)
	}

	// Step 5: world overview.
	code, out, errOut = runCLI([]string{"--data-dir", dataDir, "--json", "world", "overview", "--surface", "nauvis"}, "")
	if code != exitcode.OK || !strings.Contains(out, `"charted_chunks": 12`) {
		t.Fatalf("world overview failed: code=%d out=%q err=%q", code, out, errOut)
	}

	// Step 6: task cancel.
	code, out, errOut = runCLI([]string{"--data-dir", dataDir, "--json", "task", "cancel", "--actor", "builder-1", "--epoch", "1", "--reason", "manual-stop"}, "")
	if code != exitcode.OK || !strings.Contains(out, `"cancelled": true`) {
		t.Fatalf("task cancel failed: code=%d out=%q err=%q", code, out, errOut)
	}

	// Step 7: uncertain write -> task resume (read-only reconciliation, never replays).
	code, out, _ = runCLI([]string{
		"--data-dir", dataDir, "--actor", "builder-1", "--epoch", "1", "--rid", "wf-uncertain-1", "--json",
		"actor", "place", "--name", "wooden-chest", "--x", "2", "--y", "2",
	}, "")
	if code != exitcode.Conflict || !strings.Contains(out, `"UNCERTAIN"`) {
		t.Fatalf("expected UNCERTAIN conflict exit 6, got code=%d out=%q", code, out)
	}
	callsBefore := placeCallCount.Load()
	code, out, errOut = runCLI([]string{"--data-dir", dataDir, "--json", "task", "resume", "--rid", "wf-uncertain-1"}, "")
	if code != exitcode.OK || !strings.Contains(out, `"outcome": "completed"`) {
		t.Fatalf("task resume failed: code=%d out=%q err=%q", code, out, errOut)
	}
	if placeCallCount.Load() != callsBefore {
		t.Fatalf("task resume replayed mutating place call!")
	}

	// Step 8: emergency stop.
	code, out, errOut = runCLI([]string{"--data-dir", dataDir, "--json", "emergency", "stop", "--reason", "end-of-workflow"}, "")
	if code != exitcode.OK || !strings.Contains(out, `"emergency_stopped": true`) {
		t.Fatalf("emergency stop failed: code=%d out=%q err=%q", code, out, errOut)
	}

	// Step 9: Adding a second server MUST forbid implicit default (exit code 2).
	code, _, errOut = runCLI([]string{
		"--data-dir", dataDir,
		"config", "server", "add", "secondary",
		"--host", srv.host, "--port", strconv.Itoa(srv.port),
		"--password", secret,
	}, "")
	if code != exitcode.OK {
		t.Fatalf("add secondary server failed: code=%d err=%q", code, errOut)
	}
	code, _, _ = runCLI([]string{"--data-dir", dataDir, "--json", "ping"}, "")
	if code != exitcode.InvalidArgument {
		t.Fatalf("multi-server mode MUST return exit 2 without --server, got %d", code)
	}
	code, _, errOut = runCLI([]string{"--data-dir", dataDir, "--server", "secondary", "--json", "ping"}, "")
	if code != exitcode.OK {
		t.Fatalf("explicit --server secondary ping failed: code=%d err=%q", code, errOut)
	}
}

func TestContractCLIOfflineBlueprintCalcAndProtoWorkflow(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "offline-workflow")
	sampleData := filepath.Join("..", "internal", "calc", "testdata", "sample_data_raw.json")

	bpStr, err := calc.EncodeBlueprint(map[string]any{
		"blueprint": map[string]any{
			"label":   "Green Circuits",
			"version": 281479278886912,
			"entities": []any{
				map[string]any{"entity_number": 1, "name": "assembling-machine-3", "position": map[string]any{"x": 0, "y": 0}},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Offline bp inspect requires zero servers.
	code, out, errOut := runCLI([]string{"--data-dir", dataDir, "--json", "bp", "inspect", "--string", bpStr}, "")
	if code != exitcode.OK || !strings.Contains(out, `"Green Circuits"`) {
		t.Fatalf("offline bp inspect failed: code=%d out=%q err=%q", code, out, errOut)
	}

	// Offline calc ratio.
	code, out, errOut = runCLI([]string{
		"--data-dir", dataDir, "--json",
		"calc", "ratio", "--data-file", sampleData,
		"--recipe", "iron-gear-wheel", "--rate", "4",
	}, "")
	if code != exitcode.OK || !strings.Contains(out, `"machines_needed"`) {
		t.Fatalf("offline calc ratio failed: code=%d out=%q err=%q", code, out, errOut)
	}

	// Offline calc chain.
	code, out, errOut = runCLI([]string{
		"--data-dir", dataDir, "--json",
		"calc", "chain", "--data-file", sampleData,
		"--target", "electronic-circuit", "--rate", "2", "--planet", "nauvis",
	}, "")
	if code != exitcode.OK || !strings.Contains(out, `"iron-ore"`) {
		t.Fatalf("offline calc chain failed: code=%d out=%q err=%q", code, out, errOut)
	}

	// Offline proto recipe.
	code, out, errOut = runCLI([]string{
		"--data-dir", dataDir, "--json",
		"proto", "recipe", "--data-file", sampleData,
		"--name", "electronic-circuit",
	}, "")
	if code != exitcode.OK || !strings.Contains(out, `"copper-cable"`) {
		t.Fatalf("offline proto recipe failed: code=%d out=%q err=%q", code, out, errOut)
	}
}

func TestContractCLIWorldSnapshotDualModeAndScriptOutputDir(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "snap-data")
	t.Setenv(identity.ServerEnvVar, "")
	_ = os.Unsetenv(identity.ServerEnvVar)
	t.Setenv(identity.ActorEnvVar, "")
	_ = os.Unsetenv(identity.ActorEnvVar)

	scenePayload := map[string]any{
		"surface":       "nauvis",
		"force":         "player",
		"as_of_tick":    555,
		"world_rev":     4,
		"center":        map[string]any{"x": 0, "y": 0},
		"origin":        map[string]any{"x": -8, "y": -8},
		"width":         16,
		"height":        16,
		"charted_tiles": 256,
		"fog_tiles":     0,
		"tiles": []string{
			"................", "................", "................", "................",
			"................", "................", "................", "................",
			"................", "................", "................", "................",
			"................", "................", "................", "................",
		},
		"entities":       map[string]any{},
		"reserved_slots": map[string]any{},
		"actors": []any{
			map[string]any{"actor_id": "alpha", "position": map[string]any{"x": 0.5, "y": 0.5}, "unit_number": 1},
		},
	}

	srv := startWorkflowMockServer(t, "snap-pass", func(req protocol.Request) (protocol.Response, bool) {
		switch req.Action {
		case protocol.ActionWorldVisualScene:
			return wfOK(req.RID, 555, scenePayload), false
		default:
			return wfOK(req.RID, 555, map[string]any{}), false
		}
	})

	// 1. Add server without script-output-dir, run `world snapshot --mode auto --out <tmp> --include-base64 --json`.
	code, out, errOut := runCLI([]string{
		"--data-dir", dataDir, "--json",
		"config", "server", "add", "local",
		"--host", srv.host, "--port", strconv.Itoa(srv.port),
		"--password", "snap-pass",
	}, "")
	if code != exitcode.OK {
		t.Fatalf("config server add failed: code=%d out=%q err=%q", code, out, errOut)
	}

	outPNG := filepath.Join(t.TempDir(), "nested", "snap.png")
	code, out, errOut = runCLI([]string{
		"--data-dir", dataDir, "--actor", "alpha", "--json",
		"world", "snapshot", "--mode", "auto", "--width", "16", "--height", "16",
		"--out", outPNG, "--include-base64",
	}, "")
	if code != exitcode.OK {
		t.Fatalf("world snapshot --mode auto failed: code=%d out=%q err=%q", code, out, errOut)
	}
	var env struct {
		OK   bool `json:"ok"`
		Data struct {
			OutPath     string `json:"out_path"`
			ModeUsed    string `json:"mode_used"`
			ImageWidth  int    `json:"image_width"`
			ImageHeight int    `json:"image_height"`
			PNGBytes    int    `json:"png_bytes"`
			Grid        bool   `json:"grid"`
			Coords      bool   `json:"coords"`
			AsOfTick    uint64 `json:"as_of_tick"`
			ImageBase64 string `json:"image_base64"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil || !env.OK {
		t.Fatalf("invalid snapshot JSON envelope: err=%v raw=%s", err, out)
	}
	if env.Data.ModeUsed != "schematic" || !env.Data.Grid || !env.Data.Coords || env.Data.AsOfTick != 555 || env.Data.ImageBase64 == "" {
		t.Fatalf("unexpected CLI snapshot metadata: %+v", env.Data)
	}
	diskBytes, err := os.ReadFile(outPNG)
	if err != nil || len(diskBytes) != env.Data.PNGBytes || len(diskBytes) < 100 {
		t.Fatalf("expected written PNG file at %q (len=%d err=%v)", outPNG, len(diskBytes), err)
	}

	// 2. Explicit --mode native without script-output-dir fails cleanly with NATIVE_SCREENSHOT_UNAVAILABLE (exit 4).
	code, out, _ = runCLI([]string{
		"--data-dir", dataDir, "--actor", "alpha", "--json",
		"world", "snapshot", "--mode", "native",
	}, "")
	if code != exitcode.SourceFailed || !strings.Contains(out, protocol.ErrNativeUnavailable) {
		t.Fatalf("expected exit 4 + NATIVE_SCREENSHOT_UNAVAILABLE, got code=%d out=%q", code, out)
	}

	// 3. Omitting --out writes inside <dataDir>/snapshots/snapshot-<tick>.png without polluting CWD.
	code, out, errOut = runCLI([]string{
		"--data-dir", dataDir, "--actor", "alpha", "--json",
		"world", "snapshot", "--mode", "schematic", "--grid=false", "--coords=false",
	}, "")
	if code != exitcode.OK {
		t.Fatalf("world snapshot default out path failed: code=%d out=%q err=%q", code, out, errOut)
	}
	defaultOut := filepath.Join(dataDir, "snapshots", "snapshot-555.png")
	if _, err := os.Stat(defaultOut); err != nil {
		t.Fatalf("expected default snapshot under dataDir at %q, err=%v", defaultOut, err)
	}

	// 4. config server add --script-output-dir persists cleanly.
	scriptDir := filepath.Join(t.TempDir(), "script-output")
	code, out, errOut = runCLI([]string{
		"--data-dir", dataDir, "--json",
		"config", "server", "add", "local",
		"--host", srv.host, "--port", strconv.Itoa(srv.port),
		"--password", "snap-pass",
		"--script-output-dir", scriptDir,
	}, "")
	if code != exitcode.OK || !strings.Contains(out, "scriptOutputDir") {
		t.Fatalf("config server add --script-output-dir failed: code=%d out=%q err=%q", code, out, errOut)
	}
}
