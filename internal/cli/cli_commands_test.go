package cli_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"eucli-factorio-agent/internal/calc"
	"eucli-factorio-agent/internal/cli"
	"eucli-factorio-agent/internal/exitcode"
	"eucli-factorio-agent/internal/identity"
	"eucli-factorio-agent/internal/protocol"
	"eucli-factorio-agent/internal/rcon"
)

type envelope struct {
	OK    bool            `json:"ok"`
	Data  json.RawMessage `json:"data"`
	Error *struct {
		Code    string         `json:"code"`
		Message string         `json:"message"`
		Details map[string]any `json:"details,omitempty"`
	} `json:"error"`
}

// mockFactorioRCON is a lightweight in-memory TCP Factorio Source RCON server
// that speaks the real binary RCON framing and /efa JSON protocol.
type mockFactorioRCON struct {
	ln       net.Listener
	host     string
	port     int
	password string

	mu      sync.Mutex
	conns   map[net.Conn]struct{}
	reqs    []protocol.Request
	handler func(req protocol.Request) (protocol.Response, bool) // bool=dropConnAfterRecv
	wg      sync.WaitGroup
	closed  atomic.Bool
}

func startMockFactorioRCON(t *testing.T, password string, handler func(req protocol.Request) (protocol.Response, bool)) *mockFactorioRCON {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock RCON: %v", err)
	}
	tcpAddr := ln.Addr().(*net.TCPAddr)
	s := &mockFactorioRCON{
		ln:       ln,
		host:     tcpAddr.IP.String(),
		port:     tcpAddr.Port,
		password: password,
		conns:    make(map[net.Conn]struct{}),
		handler:  handler,
	}
	s.wg.Add(1)
	go s.acceptLoop()
	t.Cleanup(s.Close)
	return s
}

func (s *mockFactorioRCON) Close() {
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

func (s *mockFactorioRCON) Requests() []protocol.Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]protocol.Request, len(s.reqs))
	copy(out, s.reqs)
	return out
}

func (s *mockFactorioRCON) acceptLoop() {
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
		go s.serveConn(conn)
	}
}

func (s *mockFactorioRCON) serveConn(conn net.Conn) {
	defer func() {
		s.mu.Lock()
		delete(s.conns, conn)
		s.mu.Unlock()
		_ = conn.Close()
		s.wg.Done()
	}()

	authPkt, err := rcon.ReadPacket(conn, rcon.DefaultMaxFrameBytes)
	if err != nil {
		return
	}
	if authPkt.Type != rcon.PacketTypeAuth || authPkt.Body != s.password {
		_ = rcon.WritePacket(conn, rcon.Packet{ID: rcon.AuthFailedID, Type: rcon.PacketTypeAuthResponse}, rcon.DefaultMaxFrameBytes)
		return
	}
	if err := rcon.WritePacket(conn, rcon.Packet{ID: authPkt.ID, Type: rcon.PacketTypeAuthResponse}, rcon.DefaultMaxFrameBytes); err != nil {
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
		rawJSON := strings.TrimPrefix(pkt.Body, prefix)
		var req protocol.Request
		if uerr := json.Unmarshal([]byte(rawJSON), &req); uerr != nil {
			resp := protocol.Response{
				Version: protocol.ProtocolVersion,
				OK:      false,
				Error:   &protocol.RPCError{Code: protocol.ErrInvalidArgument, Message: uerr.Error(), Effect: protocol.EffectNotHappened},
			}
			_ = rcon.WritePacket(conn, rcon.Packet{ID: pkt.ID, Type: rcon.PacketTypeResponseValue, Body: frameResponse(resp)}, rcon.DefaultMaxFrameBytes)
			continue
		}
		s.mu.Lock()
		s.reqs = append(s.reqs, req)
		s.mu.Unlock()

		var resp protocol.Response
		drop := false
		if s.handler != nil {
			resp, drop = s.handler(req)
		} else {
			resp = defaultMockResponse(req)
		}
		if drop {
			return
		}
		if resp.Version == 0 {
			resp.Version = protocol.ProtocolVersion
		}
		if resp.RID == "" {
			resp.RID = req.RID
		}
		if err := rcon.WritePacket(conn, rcon.Packet{ID: pkt.ID, Type: rcon.PacketTypeResponseValue, Body: frameResponse(resp)}, rcon.DefaultMaxFrameBytes); err != nil {
			return
		}
	}
}

func defaultMockResponse(req protocol.Request) protocol.Response {
	data, _ := json.Marshal(map[string]any{
		"action":   req.Action,
		"actor_id": req.ActorID,
		"epoch":    req.Epoch,
		"args":     req.Args,
	})
	return protocol.Response{
		Version: protocol.ProtocolVersion,
		RID:     req.RID,
		OK:      true,
		Tick:    420,
		Data:    data,
	}
}

func okResponse(rid string, tick uint64, payload any) protocol.Response {
	raw, _ := json.Marshal(payload)
	return protocol.Response{
		Version: protocol.ProtocolVersion,
		RID:     rid,
		OK:      true,
		Tick:    tick,
		Data:    raw,
	}
}

func frameResponse(resp protocol.Response) string {
	raw, _ := json.Marshal(resp)
	return identity.ResponsePrefix + resp.RID + ":" + string(raw)
}

func runCLI(args []string, stdin string) (int, string, string) {
	var out, errBuf bytes.Buffer
	code := cli.Run(args, strings.NewReader(stdin), &out, &errBuf)
	return code, out.String(), errBuf.String()
}

func parseEnvelope(t *testing.T, raw string) envelope {
	t.Helper()
	var env envelope
	if err := json.Unmarshal([]byte(raw), &env); err != nil {
		t.Fatalf("expected valid JSON envelope, got err=%v raw=%q", err, raw)
	}
	return env
}

func addMockServer(t *testing.T, dataDir, name string, srv *mockFactorioRCON, extra ...string) {
	t.Helper()
	args := []string{
		"--data-dir", dataDir, "--json",
		"config", "server", "add", name,
		"--host", srv.host,
		"--port", strconv.Itoa(srv.port),
		"--password", srv.password,
	}
	args = append(args, extra...)
	code, out, errOut := runCLI(args, "")
	if code != exitcode.OK {
		t.Fatalf("config server add %q failed: code=%d out=%q err=%q", name, code, out, errOut)
	}
}

func TestConfigServerManagementAndPasswordRedaction(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "data")
	secret := "mock-local-pass-only"

	// Dry-run add validates without persisting.
	code, out, errOut := runCLI([]string{
		"--data-dir", dataDir, "--json",
		"config", "server", "add", "local",
		"--host", "127.0.0.1", "--port", "27015",
		"--password", secret, "--dry-run",
	}, "")
	if code != exitcode.OK {
		t.Fatalf("dry-run server add failed: code=%d out=%q err=%q", code, out, errOut)
	}
	if strings.Contains(out, secret) {
		t.Fatalf("dry-run output leaked password: %s", out)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "config.json")); !os.IsNotExist(err) {
		t.Fatalf("dry-run must not write config.json")
	}

	// Non-loopback host rejected without --allow-remote.
	code, _, _ = runCLI([]string{
		"--data-dir", dataDir,
		"config", "server", "add", "remote1",
		"--host", "192.168.1.99", "--port", "27015",
		"--password", secret,
	}, "")
	if code != exitcode.InvalidArgument {
		t.Fatalf("expected exit 2 for non-loopback without --allow-remote, got %d", code)
	}

	// Add via stdin --password-file - (with trailing newline stripped cleanly).
	code, out, errOut = runCLI([]string{
		"--data-dir", dataDir, "--json",
		"config", "server", "add", "local",
		"--host", "127.0.0.1", "--port", "27015",
		"--password-file", "-",
		"--default-actor", "alpha",
		"--connect-timeout-ms", "2000",
		"--rpc-timeout-ms", "8000",
		"--idle-timeout-ms", "60000",
		"--expected-version", "0",
	}, secret+"\n")
	if code != exitcode.OK {
		t.Fatalf("server add via stdin failed: code=%d out=%q err=%q", code, out, errOut)
	}
	if strings.Contains(out, secret) {
		t.Fatalf("server add JSON leaked password: %s", out)
	}

	// Mutual exclusion: --password and --password-file together MUST fail with exit 2.
	code, _, _ = runCLI([]string{
		"--data-dir", dataDir,
		"config", "server", "add", "dup",
		"--host", "127.0.0.1", "--port", "27016",
		"--password", "a", "--password-file", "-",
	}, "b")
	if code != exitcode.InvalidArgument {
		t.Fatalf("expected exit 2 for mutually exclusive password flags, got %d", code)
	}

	// config show (text + JSON) and config server list (text + JSON) MUST redact rconPassword.
	for _, cmd := range [][]string{
		{"--data-dir", dataDir, "config", "show"},
		{"--data-dir", dataDir, "--json", "config", "show"},
		{"--data-dir", dataDir, "config", "server", "list"},
		{"--data-dir", dataDir, "--json", "config", "server", "list"},
	} {
		code, out, errOut = runCLI(cmd, "")
		if code != exitcode.OK {
			t.Fatalf("cmd %v failed: code=%d out=%q err=%q", cmd, code, out, errOut)
		}
		if strings.Contains(out, secret) || strings.Contains(errOut, secret) {
			t.Fatalf("cmd %v leaked raw password! out=%q err=%q", cmd, out, errOut)
		}
		if !strings.Contains(out, "***") {
			t.Fatalf("cmd %v should display masked password ***, got: %q", cmd, out)
		}
	}

	// Optimistic lock conflict on remove with stale expected-version.
	code, _, _ = runCLI([]string{
		"--data-dir", dataDir,
		"config", "server", "remove", "local", "--expected-version", "0",
	}, "")
	if code != exitcode.Conflict {
		t.Fatalf("expected exit 6 for stale remove version, got %d", code)
	}

	// Valid remove succeeds.
	code, _, errOut = runCLI([]string{
		"--data-dir", dataDir, "--json",
		"config", "server", "remove", "local", "--expected-version", "1",
	}, "")
	if code != exitcode.OK {
		t.Fatalf("server remove failed: code=%d err=%q", code, errOut)
	}
}

func TestMultiServerForbidsImplicitDefaultAndEnvSelection(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "data")
	t.Setenv(identity.ServerEnvVar, "")
	_ = os.Unsetenv(identity.ServerEnvVar)

	srv1 := startMockFactorioRCON(t, "pass-one", func(req protocol.Request) (protocol.Response, bool) {
		return okResponse(req.RID, 101, map[string]any{"pong": true, "which": "srv1"}), false
	})
	srv2 := startMockFactorioRCON(t, "pass-two", func(req protocol.Request) (protocol.Response, bool) {
		return okResponse(req.RID, 202, map[string]any{"pong": true, "which": "srv2"}), false
	})

	// 0 servers -> exit 3 (ConfigInvalid).
	code, _, _ := runCLI([]string{"--data-dir", dataDir, "--json", "ping"}, "")
	if code != exitcode.ConfigInvalid {
		t.Fatalf("expected exit 3 with 0 servers, got %d", code)
	}

	// 1 server -> auto-selects cleanly.
	addMockServer(t, dataDir, "alpha-srv", srv1)
	code, out, errOut := runCLI([]string{"--data-dir", dataDir, "--json", "ping"}, "")
	if code != exitcode.OK || !strings.Contains(out, `"srv1"`) {
		t.Fatalf("single-server ping failed: code=%d out=%q err=%q", code, out, errOut)
	}

	// 2 servers -> implicit default FORBIDDEN (exit 2).
	addMockServer(t, dataDir, "beta-srv", srv2)
	code, out, _ = runCLI([]string{"--data-dir", dataDir, "--json", "ping"}, "")
	if code != exitcode.InvalidArgument {
		t.Fatalf("expected exit 2 in multi-server mode without --server, got %d (%s)", code, out)
	}

	// Explicit --server selects beta-srv.
	code, out, errOut = runCLI([]string{"--data-dir", dataDir, "--server", "beta-srv", "--json", "ping"}, "")
	if code != exitcode.OK || !strings.Contains(out, `"srv2"`) {
		t.Fatalf("explicit --server ping failed: code=%d out=%q err=%q", code, out, errOut)
	}

	// EFACTORIO_SERVER env var selects alpha-srv, and --server overrides env var.
	t.Setenv(identity.ServerEnvVar, "alpha-srv")
	code, out, errOut = runCLI([]string{"--data-dir", dataDir, "--json", "ping"}, "")
	if code != exitcode.OK || !strings.Contains(out, `"srv1"`) {
		t.Fatalf("EFACTORIO_SERVER ping failed: code=%d out=%q err=%q", code, out, errOut)
	}
	code, out, errOut = runCLI([]string{"--data-dir", dataDir, "--server", "beta-srv", "--json", "ping"}, "")
	if code != exitcode.OK || !strings.Contains(out, `"srv2"`) {
		t.Fatalf("--server override of env var failed: code=%d out=%q err=%q", code, out, errOut)
	}
}

func TestControlActorWorldEventsTaskAndBlueprintPlanCommands(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "data")
	var movePolls atomic.Int32
	srv := startMockFactorioRCON(t, "test-pass", func(req protocol.Request) (protocol.Response, bool) {
		switch req.Action {
		case protocol.ActionPing:
			return okResponse(req.RID, 10, map[string]any{"pong": true, "mod_version": "0.1.0", "protocol_version": 1, "emergency_stopped": false}), false
		case protocol.ActionActorClaim:
			return okResponse(req.RID, 11, map[string]any{"actor_id": req.ActorID, "epoch": 4, "created": true, "alive": true}), false
		case protocol.ActionActorMove:
			return okResponse(req.RID, 12, map[string]any{"task_id": "task-12-1", "rid": req.RID, "actor_id": req.ActorID, "action": "actor_move", "status": "running"}), false
		case protocol.ActionTaskStatus:
			n := movePolls.Add(1)
			if tid, _ := req.Args["task_id"].(string); tid == "task-12-1" && n < 2 {
				return okResponse(req.RID, 13, map[string]any{"found": true, "task_id": "task-12-1", "actor_id": "alpha", "action": "actor_move", "status": "running"}), false
			}
			return okResponse(req.RID, 14, map[string]any{"found": true, "task_id": "task-12-1", "actor_id": "alpha", "action": "actor_move", "status": "completed", "result": map[string]any{"arrived": true}}), false
		case protocol.ActionTaskCancel:
			return okResponse(req.RID, 15, map[string]any{"actor_id": req.ActorID, "cancelled": true}), false
		default:
			return defaultMockResponse(req), false
		}
	})
	addMockServer(t, dataDir, "local", srv, "--default-actor", "alpha")

	// Forbidden hidden server commands must never exist.
	for _, forbidden := range []string{"serve", "mcp"} {
		if code, _, _ := runCLI([]string{forbidden}, ""); code != exitcode.InvalidArgument {
			t.Fatalf("forbidden subcommand %q must return exit 2, got %d", forbidden, code)
		}
	}

	cases := []struct {
		name      string
		args      []string
		stdin     string
		wantAct   string
		checkArgs func(t *testing.T, req protocol.Request)
	}{
		{
			name:    "emergency stop",
			args:    []string{"--data-dir", dataDir, "--json", "emergency", "stop", "--reason", "drill"},
			wantAct: protocol.ActionEmergStop,
			checkArgs: func(t *testing.T, req protocol.Request) {
				if req.Args["reason"] != "drill" {
					t.Fatalf("expected reason=drill, got %+v", req.Args)
				}
			},
		},
		{
			name:    "emergency reset",
			args:    []string{"--data-dir", dataDir, "--json", "emergency", "reset", "--reason", "resume"},
			wantAct: protocol.ActionEmergReset,
		},
		{
			name:    "actor list",
			args:    []string{"--data-dir", dataDir, "--json", "actor", "list"},
			wantAct: protocol.ActionActorList,
		},
		{
			name:    "actor claim",
			args:    []string{"--data-dir", dataDir, "--json", "actor", "claim", "alpha", "--force", "player", "--surface", "nauvis", "--x", "3", "--y", "4", "--heartbeat-timeout-ticks", "120"},
			wantAct: protocol.ActionActorClaim,
			checkArgs: func(t *testing.T, req protocol.Request) {
				if req.ActorID != "alpha" || req.Args["force"] != "player" || req.Args["surface"] != "nauvis" {
					t.Fatalf("unexpected claim req: %+v", req)
				}
				pos, _ := req.Args["position"].(map[string]any)
				if pos["x"] != float64(3) || pos["y"] != float64(4) {
					t.Fatalf("unexpected claim position: %+v", req.Args)
				}
			},
		},
		{
			name:    "actor status",
			args:    []string{"--data-dir", dataDir, "--json", "actor", "status", "--actor", "alpha"},
			wantAct: protocol.ActionActorStatus,
		},
		{
			name:    "actor move with bounded wait",
			args:    []string{"--data-dir", dataDir, "--actor", "alpha", "--epoch", "4", "--wait-ms", "1500", "--rid", "mv-1", "--json", "actor", "move", "--x", "10.5", "--y", "-2", "--radius", "1.5"},
			wantAct: protocol.ActionTaskStatus, // final polled RPC on server
		},
		{
			name:    "actor mine",
			args:    []string{"--data-dir", dataDir, "--epoch", "4", "--json", "actor", "mine", "--x", "2", "--y", "3", "--name", "iron-ore", "--type", "resource", "--count", "5", "--radius", "2"},
			wantAct: protocol.ActionActorMine,
		},
		{
			name:    "actor craft",
			args:    []string{"--data-dir", dataDir, "--epoch", "4", "--json", "actor", "craft", "--recipe", "iron-gear-wheel", "--count", "3"},
			wantAct: protocol.ActionActorCraft,
		},
		{
			name:    "actor place",
			args:    []string{"--data-dir", dataDir, "--epoch", "4", "--json", "actor", "place", "--name", "transport-belt", "--x", "5", "--y", "6", "--direction", "east", "--mode", "line", "--count", "3", "--fast-replace", "--quality", "rare"},
			wantAct: protocol.ActionActorPlace,
			checkArgs: func(t *testing.T, req protocol.Request) {
				if req.Args["name"] != "transport-belt" || req.Args["direction"] != "east" || req.Args["mode"] != "line" || req.Args["fast_replace"] != true || req.Args["quality"] != "rare" {
					t.Fatalf("unexpected place args: %+v", req.Args)
				}
			},
		},
		{
			name:    "actor transfer insert normalized to put",
			args:    []string{"--data-dir", dataDir, "--epoch", "4", "--json", "actor", "transfer", "--op", "insert", "--unit-number", "77", "--item", "coal", "--count", "10"},
			wantAct: protocol.ActionActorTransfer,
			checkArgs: func(t *testing.T, req protocol.Request) {
				if req.Args["direction"] != "put" || req.Args["item"] != "coal" {
					t.Fatalf("expected direction=put for --op insert, got %+v", req.Args)
				}
			},
		},
		{
			name:    "actor transfer extract normalized to take",
			args:    []string{"--data-dir", dataDir, "--epoch", "4", "--json", "actor", "transfer", "--op", "extract", "--unit-number", "77", "--item", "iron-plate", "--count", "8"},
			wantAct: protocol.ActionActorTransfer,
			checkArgs: func(t *testing.T, req protocol.Request) {
				if req.Args["direction"] != "take" || req.Args["item"] != "iron-plate" {
					t.Fatalf("expected direction=take for --op extract, got %+v", req.Args)
				}
			},
		},
		{
			name:    "actor configure via stdin",
			args:    []string{"--data-dir", dataDir, "--epoch", "4", "--json", "actor", "configure", "--args-file", "-"},
			stdin:   `{"op":"set_recipe","unit_number":12,"recipe":"iron-gear-wheel"}`,
			wantAct: protocol.ActionActorConfigure,
		},
		{
			name:    "actor construct",
			args:    []string{"--data-dir", dataDir, "--epoch", "4", "--json", "actor", "construct", "--x", "1", "--y", "2", "--radius", "16"},
			wantAct: protocol.ActionActorConstruct,
		},
		{
			name:    "actor repair",
			args:    []string{"--data-dir", dataDir, "--epoch", "4", "--json", "actor", "repair", "--unit-number", "88"},
			wantAct: protocol.ActionActorRepair,
		},
		{
			name:    "actor space-travel status",
			args:    []string{"--data-dir", dataDir, "--epoch", "4", "--json", "actor", "space-travel", "--op", "status"},
			wantAct: protocol.ActionSpaceTravel,
			checkArgs: func(t *testing.T, req protocol.Request) {
				if req.Args["op"] != "status" {
					t.Fatalf("unexpected space-travel args: %+v", req.Args)
				}
			},
		},
		{
			name:    "actor say via stdin",
			args:    []string{"--data-dir", dataDir, "--epoch", "4", "--json", "actor", "say", "--message-file", "-", "--scope", "global", "--bubble=false", "--bubble-ticks", "240"},
			stdin:   "hello team [gps=5,6]\n",
			wantAct: protocol.ActionActorSay,
			checkArgs: func(t *testing.T, req protocol.Request) {
				if req.Args["message"] != "hello team [gps=5,6]" || req.Args["scope"] != "global" || req.Args["bubble"] != false || req.Args["bubble_ticks"] != float64(240) {
					t.Fatalf("unexpected say args: %+v", req.Args)
				}
			},
		},
		{
			name:    "actor release",
			args:    []string{"--data-dir", dataDir, "--json", "actor", "release", "--actor", "alpha", "--epoch", "4", "--destroy"},
			wantAct: protocol.ActionActorRelease,
			checkArgs: func(t *testing.T, req protocol.Request) {
				if req.Args["destroy"] != true {
					t.Fatalf("expected destroy=true, got %+v", req.Args)
				}
			},
		},
		{
			name:    "world overview",
			args:    []string{"--data-dir", dataDir, "--json", "world", "overview", "--surface", "nauvis", "--cell-size", "64"},
			wantAct: protocol.ActionWorldOverview,
		},
		{
			name:    "world observe",
			args:    []string{"--data-dir", dataDir, "--json", "world", "observe", "--x", "10", "--y", "20", "--radius", "16", "--max-bytes", "2048", "--cursor", "1", "--fields", "name,position", "--types", "furnace", "--names", "electric-furnace"},
			wantAct: protocol.ActionWorldObserve,
			checkArgs: func(t *testing.T, req protocol.Request) {
				center, _ := req.Args["center"].(map[string]any)
				if center["x"] != float64(10) || center["y"] != float64(20) {
					t.Fatalf("expected center={10,20}, got %+v", req.Args)
				}
			},
		},
		{
			name:    "world inspect",
			args:    []string{"--data-dir", dataDir, "--json", "world", "inspect", "--unit-number", "101"},
			wantAct: protocol.ActionEntityInspect,
		},
		{
			name:    "world annotate",
			args:    []string{"--data-dir", dataDir, "--json", "world", "annotate", "--args-json", `{"op":"add","position":{"x":1,"y":2},"text":"mark"}`},
			wantAct: protocol.ActionWorldAnnotate,
		},
		{
			name:    "events summary",
			args:    []string{"--data-dir", dataDir, "--json", "events", "summary"},
			wantAct: protocol.ActionEventsSum,
		},
		{
			name:    "events poll",
			args:    []string{"--data-dir", dataDir, "--json", "events", "poll", "--cursor", "5", "--limit", "10"},
			wantAct: protocol.ActionEventsPoll,
			checkArgs: func(t *testing.T, req protocol.Request) {
				if req.Args["since_seq"] != float64(5) || req.Args["limit"] != float64(10) {
					t.Fatalf("unexpected events poll args: %+v", req.Args)
				}
			},
		},
		{
			name:    "task wait",
			args:    []string{"--data-dir", dataDir, "--json", "task", "wait", "--task-id", "task-12-1", "--wait-ms", "500"},
			wantAct: protocol.ActionTaskStatus,
		},
		{
			name:    "task status",
			args:    []string{"--data-dir", dataDir, "--json", "task", "status", "--rid", "mv-1"},
			wantAct: protocol.ActionTaskStatus,
		},
		{
			name:    "task cancel",
			args:    []string{"--data-dir", dataDir, "--json", "task", "cancel", "--actor", "alpha", "--epoch", "4", "--reason", "stop-now", "--cancel-crafting"},
			wantAct: protocol.ActionTaskCancel,
			checkArgs: func(t *testing.T, req protocol.Request) {
				if req.Args["reason"] != "stop-now" || req.Args["cancel_crafting"] != true {
					t.Fatalf("unexpected cancel args: %+v", req.Args)
				}
			},
		},
		{
			name:    "task queue",
			args:    []string{"--data-dir", dataDir, "--epoch", "4", "--json", "task", "queue", "--args-file", "-"},
			stdin:   `{"steps":[{"action":"actor_move","args":{"position":{"x":1,"y":1}}}]}`,
			wantAct: protocol.ActionQueueSubmit,
		},
		{
			name:    "bp plan dry-run",
			args:    []string{"--data-dir", dataDir, "--json", "bp", "plan", "--op", "place_ghosts", "--dry-run", "--args-json", `{"as_of_tick":10,"entities":[{"name":"transport-belt","position":{"x":0,"y":0}}]}`},
			wantAct: protocol.ActionBlueprintPlan,
			checkArgs: func(t *testing.T, req protocol.Request) {
				if req.Args["op"] != "place_ghosts" || req.Args["dry_run"] != true {
					t.Fatalf("unexpected bp plan args: %+v", req.Args)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := len(srv.Requests())
			code, out, errOut := runCLI(tc.args, tc.stdin)
			if code != exitcode.OK {
				t.Fatalf("cmd failed: code=%d out=%q err=%q", code, out, errOut)
			}
			env := parseEnvelope(t, out)
			if !env.OK {
				t.Fatalf("expected ok=true envelope, got %s", out)
			}
			reqs := srv.Requests()
			if len(reqs) <= before {
				t.Fatalf("expected at least one RCON request")
			}
			last := reqs[len(reqs)-1]
			if last.Action != tc.wantAct {
				t.Fatalf("last action=%q want=%q", last.Action, tc.wantAct)
			}
			if tc.checkArgs != nil {
				tc.checkArgs(t, last)
			}
		})
	}
}

func TestTaskUncertainAndReadOnlyResumeReconciliation(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "data")
	var placeCalls atomic.Int32
	srv := startMockFactorioRCON(t, "test-pass", func(req protocol.Request) (protocol.Response, bool) {
		switch req.Action {
		case protocol.ActionActorPlace:
			placeCalls.Add(1)
			// Drop connection after receiving write to force UNCERTAIN WAL entry.
			return protocol.Response{}, true
		case protocol.ActionTaskStatus:
			return okResponse(req.RID, 77, map[string]any{
				"found":  false,
				"status": "not_happened",
				"rid":    req.Args["rid"],
			}), false
		default:
			return defaultMockResponse(req), false
		}
	})
	addMockServer(t, dataDir, "local", srv, "--default-actor", "alpha")

	// 1. Mutating write drops mid-flight -> returns UNCERTAIN (exit 6).
	code, out, _ := runCLI([]string{
		"--data-dir", dataDir, "--actor", "alpha", "--epoch", "1", "--rid", "uncertain-place-1", "--json",
		"actor", "place", "--name", "wooden-chest", "--x", "1", "--y", "1",
	}, "")
	if code != exitcode.Conflict {
		t.Fatalf("expected exit 6 (UNCERTAIN), got code=%d out=%q", code, out)
	}
	env := parseEnvelope(t, out)
	if env.Error == nil || env.Error.Code != protocol.ErrUncertain {
		t.Fatalf("expected UNCERTAIN error envelope, got %s", out)
	}

	// 2. `task uncertain` lists the pending entry offline.
	code, out, errOut := runCLI([]string{"--data-dir", dataDir, "--json", "task", "uncertain", "--actor", "alpha"}, "")
	if code != exitcode.OK || !strings.Contains(out, `"uncertain-place-1"`) {
		t.Fatalf("task uncertain failed: code=%d out=%q err=%q", code, out, errOut)
	}

	// 3. `task resume --rid uncertain-place-1` reconciles strictly via read-only task_status (NEVER replays actor_place!).
	callsBeforeResume := placeCalls.Load()
	code, out, errOut = runCLI([]string{"--data-dir", dataDir, "--json", "task", "resume", "--rid", "uncertain-place-1"}, "")
	if code != exitcode.OK {
		t.Fatalf("task resume failed: code=%d out=%q err=%q", code, out, errOut)
	}
	if !strings.Contains(out, `"not_happened"`) {
		t.Fatalf("expected not_happened outcome in resume output, got %s", out)
	}
	if placeCalls.Load() != callsBeforeResume {
		t.Fatalf("task resume MUST NEVER replay mutating actor_place calls!")
	}

	// 4. `task uncertain` is now empty.
	code, out, _ = runCLI([]string{"--data-dir", dataDir, "--json", "task", "uncertain", "--actor", "alpha"}, "")
	if code != exitcode.OK || strings.Contains(out, `"uncertain-place-1"`) {
		t.Fatalf("expected uncertain list to be cleared, got code=%d out=%q", code, out)
	}
}

func TestOfflineBlueprintCalcAndProtoCommands(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "offline-data")
	sampleData := filepath.Join("..", "calc", "testdata", "sample_data_raw.json")

	// 1. Offline bp inspect via --string and --string-file - (zero servers configured!).
	bpStr, err := calc.EncodeBlueprint(map[string]any{
		"blueprint": map[string]any{
			"label":   "Starter Smelter",
			"version": 281479278886912,
			"entities": []any{
				map[string]any{"entity_number": 1, "name": "electric-furnace", "position": map[string]any{"x": 0, "y": 0}},
				map[string]any{"entity_number": 2, "name": "transport-belt", "position": map[string]any{"x": 2, "y": 0}},
			},
		},
	})
	if err != nil {
		t.Fatalf("encode sample blueprint: %v", err)
	}

	code, out, errOut := runCLI([]string{"--data-dir", dataDir, "--json", "bp", "inspect", "--string", bpStr}, "")
	if code != exitcode.OK || !strings.Contains(out, `"Starter Smelter"`) || !strings.Contains(out, `"entity_count": 2`) {
		t.Fatalf("bp inspect --string failed: code=%d out=%q err=%q", code, out, errOut)
	}
	code, out, errOut = runCLI([]string{"--data-dir", dataDir, "--json", "bp", "inspect", "--string-file", "-", "--raw"}, bpStr)
	if code != exitcode.OK || !strings.Contains(out, `"raw"`) {
		t.Fatalf("bp inspect --string-file - --raw failed: code=%d out=%q err=%q", code, out, errOut)
	}

	// 2. Offline calc/proto MUST require explicit --data-file or --factorio-bin (never scan host dirs).
	code, _, _ = runCLI([]string{"--data-dir", dataDir, "calc", "ratio", "--recipe", "iron-gear-wheel", "--rate", "2"}, "")
	if code != exitcode.InvalidArgument {
		t.Fatalf("expected exit 2 without --data-file/--factorio-bin, got %d", code)
	}

	// 3. calc ratio (with quality, modules, beacons).
	code, out, errOut = runCLI([]string{
		"--data-dir", dataDir, "--json",
		"calc", "ratio",
		"--data-file", sampleData,
		"--recipe", "electronic-circuit",
		"--rate", "10",
		"--machine", "assembling-machine-3",
		"--quality", "rare",
		"--modules", "productivity-module-3,productivity-module-3",
		"--beacon-count", "2",
		"--beacon-modules", "speed-module-3,speed-module-3",
	}, "")
	if code != exitcode.OK || !strings.Contains(out, `"assembling-machine-3"`) || !strings.Contains(out, `"machines_needed"`) {
		t.Fatalf("calc ratio failed: code=%d out=%q err=%q", code, out, errOut)
	}

	// 4. calc chain (planet-aware).
	code, out, errOut = runCLI([]string{
		"--data-dir", dataDir, "--json",
		"calc", "chain",
		"--data-file", sampleData,
		"--target", "iron-gear-wheel",
		"--rate", "2",
		"--planet", "vulcanus",
		"--allow-recycling",
		"--max-depth", "8",
	}, "")
	if code != exitcode.OK || !strings.Contains(out, `"vulcanus"`) || !strings.Contains(out, `"raw_inputs"`) {
		t.Fatalf("calc chain failed: code=%d out=%q err=%q", code, out, errOut)
	}

	// 5. proto lookup with field projection.
	code, out, errOut = runCLI([]string{
		"--data-dir", dataDir, "--json",
		"proto", "lookup",
		"--data-file", sampleData,
		"--type", "assembling-machine",
		"--name", "foundry",
		"--fields", "crafting_speed,module_slots",
	}, "")
	if code != exitcode.OK || !strings.Contains(out, `"crafting_speed": 4`) || strings.Contains(out, `"energy_usage"`) {
		t.Fatalf("proto lookup failed: code=%d out=%q err=%q", code, out, errOut)
	}

	// 6. proto recipe summary.
	code, out, errOut = runCLI([]string{
		"--data-dir", dataDir, "--json",
		"proto", "recipe",
		"--data-file", sampleData,
		"--name", "foundation",
	}, "")
	if code != exitcode.OK || !strings.Contains(out, `"foundation"`) || !strings.Contains(out, `"tungsten-plate"`) {
		t.Fatalf("proto recipe failed: code=%d out=%q err=%q", code, out, errOut)
	}
}

func TestHelpCoversAllCommandGroups(t *testing.T) {
	code, rootOut, _ := runCLI([]string{"--help"}, "")
	if code != exitcode.OK {
		t.Fatalf("root --help failed: %d", code)
	}
	for _, token := range []string{
		"config", "ping", "emergency", "actor", "world", "events", "task", "bp", "calc", "proto", "guide", "version", "help",
		"--server", "--actor", "--epoch", "--wait-ms", "--rid", "--data-dir", "--json",
	} {
		if !strings.Contains(rootOut, token) {
			t.Fatalf("root --help missing %q:\n%s", token, rootOut)
		}
	}

	for _, sub := range []string{"config", "ping", "emergency", "actor", "world", "events", "task", "bp", "calc", "proto", "guide", "version", "help"} {
		code, out, errOut := runCLI([]string{"help", sub}, "")
		if code != exitcode.OK || strings.TrimSpace(out) == "" {
			t.Fatalf("help %s failed: code=%d out=%q err=%q", sub, code, out, errOut)
		}
		code, out, errOut = runCLI([]string{sub, "--help"}, "")
		if code != exitcode.OK || strings.TrimSpace(out) == "" {
			t.Fatalf("%s --help failed: code=%d out=%q err=%q", sub, code, out, errOut)
		}
	}
}

func TestHumanModeAndValidationEdgeCases(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "edge")
	sampleData := filepath.Join("..", "calc", "testdata", "sample_data_raw.json")
	srv := startMockFactorioRCON(t, "edge-pass", func(req protocol.Request) (protocol.Response, bool) {
		return defaultMockResponse(req), false
	})
	addMockServer(t, dataDir, "local", srv, "--default-actor", "alpha")

	// Human-readable output across online & offline commands.
	humanCases := [][]string{
		{"--data-dir", dataDir, "ping"},
		{"--data-dir", dataDir, "emergency", "stop", "--reason", "check"},
		{"--data-dir", dataDir, "task", "uncertain"},
		{"--data-dir", dataDir, "bp", "plan", "--op", "place_ghosts", "--args-json", `{"as_of_tick":1,"entities":[{"name":"transport-belt","position":{"x":0,"y":0}}]}`},
		{"--data-dir", dataDir, "bp", "plan", "--op", "find_buildable", "--args-json", `{"entity":"assembling-machine-2"}`},
		{"--data-dir", dataDir, "calc", "ratio", "--data-file", sampleData, "--recipe", "iron-gear-wheel", "--rate", "2"},
		{"--data-dir", dataDir, "calc", "chain", "--data-file", sampleData, "--target", "iron-gear-wheel", "--rate", "2", "--planet", "nauvis"},
		{"--data-dir", dataDir, "proto", "lookup", "--data-file", sampleData, "--type", "item", "--name", "iron-plate"},
		{"--data-dir", dataDir, "proto", "recipe", "--data-file", sampleData, "--name", "iron-gear-wheel"},
	}
	for _, cmd := range humanCases {
		code, out, errOut := runCLI(cmd, "")
		if code != exitcode.OK || strings.TrimSpace(out) == "" {
			t.Fatalf("human cmd %v failed: code=%d out=%q err=%q", cmd, code, out, errOut)
		}
	}

	bpStr, err := calc.EncodeBlueprint(map[string]any{
		"blueprint": map[string]any{
			"label": "Human BP",
			"entities": []any{
				map[string]any{"entity_number": 1, "name": "iron-chest", "position": map[string]any{"x": 0, "y": 0}},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	code, out, errOut := runCLI([]string{"bp", "inspect", "--string", bpStr, "--raw"}, "")
	if code != exitcode.OK || !strings.Contains(out, "Human BP") {
		t.Fatalf("bp inspect human failed: code=%d out=%q err=%q", code, out, errOut)
	}

	// Negative / validation edge cases with semantic exit codes.
	badCases := []struct {
		args     []string
		wantCode int
	}{
		{[]string{"--server", "", "ping"}, exitcode.InvalidArgument},
		{[]string{"--actor", "", "ping"}, exitcode.InvalidArgument},
		{[]string{"--rid", "", "ping"}, exitcode.InvalidArgument},
		{[]string{"--epoch", "-1", "ping"}, exitcode.InvalidArgument},
		{[]string{"--wait-ms", "-5", "ping"}, exitcode.InvalidArgument},
		{[]string{"--data-dir", dataDir, "actor", "move", "--x", "1"}, exitcode.InvalidArgument},
		{[]string{"--data-dir", dataDir, "actor", "transfer", "--op", "bogus", "--item", "coal"}, exitcode.InvalidArgument},
		{[]string{"--data-dir", dataDir, "actor", "configure", "--args-json", "{}", "--args-file", "-"}, exitcode.InvalidArgument},
		{[]string{"--data-dir", dataDir, "actor", "space-travel", "--op", "warp"}, exitcode.InvalidArgument},
		{[]string{"--data-dir", dataDir, "bp", "inspect", "--string", "not-a-bp"}, exitcode.InvalidArgument},
		{[]string{"--data-dir", dataDir, "bp", "plan", "--op", "nuke", "--args-json", "{}"}, exitcode.InvalidArgument},
		{[]string{"--data-dir", dataDir, "task", "wait"}, exitcode.InvalidArgument},
		{[]string{"--data-dir", dataDir, "task", "resume"}, exitcode.InvalidArgument},
		{[]string{"--data-dir", dataDir, "proto", "lookup", "--data-file", sampleData, "--type", "item", "--name", "no-such-item"}, exitcode.NotFound},
		{[]string{"--data-dir", dataDir, "proto", "recipe", "--data-file", sampleData, "--name", "no-such-recipe"}, exitcode.NotFound},
	}
	for _, tc := range badCases {
		got, gotOut, gotErr := runCLI(tc.args, "")
		if got != tc.wantCode {
			t.Fatalf("cmd %v: got exit %d want %d (out=%q err=%q)", tc.args, got, tc.wantCode, gotOut, gotErr)
		}
	}
	_ = fmt.Sprint()
}
