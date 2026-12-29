package cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"eucli-factorio-agent/internal/exitcode"
	"eucli-factorio-agent/internal/protocol"
)

func TestActorConfigureHelpAndGuideParity(t *testing.T) {
	allConfigureOps := []string{
		"research_queue",
		"set_recipe",
		"rotate",
		"set_filter",
		"wire_connect",
		"wire_disconnect",
		"deconstruct",
		"set_reflex",
	}

	for _, args := range [][]string{{"help", "actor"}, {"actor", "--help"}} {
		code, out, errOut := runCLI(args, "")
		if code != exitcode.OK {
			t.Fatalf("%v failed: code=%d err=%q", args, code, errOut)
		}
		for _, op := range allConfigureOps {
			if !strings.Contains(out, op) {
				t.Fatalf("%v missing actor configure op %q:\n%s", args, op, out)
			}
		}
		for _, want := range []string{"全图", "target_name", "allow_foreign_building", "reflex_enabled"} {
			if !strings.Contains(out, want) {
				t.Fatalf("%v missing configure detail %q:\n%s", args, want, out)
			}
		}
	}

	code, usageOut, errOut := runCLI([]string{"guide", "usage"}, "")
	if code != exitcode.OK {
		t.Fatalf("guide usage failed: code=%d err=%q", code, errOut)
	}
	for _, op := range allConfigureOps {
		if !strings.Contains(usageOut, op) {
			t.Fatalf("guide usage missing actor configure op %q:\n%s", op, usageOut)
		}
	}
	for _, want := range []string{
		`"op":"research_queue"`,
		"actor vehicle",
		"actor transfer",
		"world annotate",
		"events poll",
		"--scope",
		"player_chat",
		"task queue",
		"bp plan",
	} {
		if !strings.Contains(usageOut, want) {
			t.Fatalf("guide usage missing quick-reference token %q:\n%s", want, usageOut)
		}
	}
}

func TestSubcommandHelpFlagsParity(t *testing.T) {
	code, rootOut, _ := runCLI([]string{"--help"}, "")
	if code != exitcode.OK {
		t.Fatalf("root --help failed: %d", code)
	}
	if !strings.Contains(rootOut, "vehicle") {
		t.Fatalf("root --help actor summary missing vehicle:\n%s", rootOut)
	}

	checks := []struct {
		sub    string
		tokens []string
	}{
		{
			sub: "actor",
			tokens: []string{
				"actor vehicle",
				"--acceleration",
				"--steering",
				"--ticks",
				"--reflex-enabled",
				"insert|extract|put|take",
				"--inventory",
				"--quality",
				"allow_base_supply",
				"--args-json",
				"silo_position",
				"platform_index",
				"line_direction",
				"as_of_tick",
				"allow_foreign_building",
			},
		},
		{
			sub: "world",
			tokens: []string{
				"world overview",
				"--x",
				"--y",
				"--radius",
				"world observe",
				"--surface",
				"unit_number",
				"ghost_name",
				"world inspect",
				"world annotate",
				"circle",
				"rectangle",
				"target_unit_number",
				"area",
				"ttl_ticks",
				"all",
				"list",
				"clear",
				"--alt-mode",
			},
		},
		{
			sub: "events",
			tokens: []string{
				"events summary",
				"--cursor",
				"events poll",
				"--scope both|global|actor",
				"player_chat",
			},
		},
		{
			sub: "task",
			tokens: []string{
				"task queue",
				"expected_revision",
				"guards",
				"on_fail",
				"wait_ticks",
				"actor_move",
				"actor_mine",
				"actor_craft",
				"actor_place",
				"actor_transfer",
				"actor_configure",
				"actor_construct",
				"actor_repair",
				"actor_vehicle",
				"space_travel",
			},
		},
		{
			sub: "bp",
			tokens: []string{
				"place_ghosts",
				"remove_ghosts",
				"mark_deconstruction",
				"get_occupancy",
				"trace_belt",
				"check_train_stop",
				"find_buildable",
				"as_of_tick",
				"plan_id",
				"entity_name",
				"wagons",
				"max_steps",
			},
		},
		{
			sub:    "calc",
			tokens: []string{"--mod-dir", "--target-product", "--beacon"},
		},
		{
			sub:    "proto",
			tokens: []string{"--mod-dir"},
		},
	}

	for _, tc := range checks {
		t.Run(tc.sub, func(t *testing.T) {
			code, out, errOut := runCLI([]string{"help", tc.sub}, "")
			if code != exitcode.OK {
				t.Fatalf("help %s failed: code=%d err=%q", tc.sub, code, errOut)
			}
			for _, tok := range tc.tokens {
				if !strings.Contains(out, tok) {
					t.Fatalf("help %s missing token %q:\n%s", tc.sub, tok, out)
				}
			}
		})
	}
}

func TestGuideMetadataAndNoOutdatedCopy(t *testing.T) {
	code, listJSON, errOut := runCLI([]string{"guide", "--json"}, "")
	if code != exitcode.OK {
		t.Fatalf("guide --json failed: code=%d err=%q", code, errOut)
	}
	var env struct {
		OK   bool `json:"ok"`
		Data struct {
			Topics []struct {
				Name    string `json:"name"`
				Title   string `json:"title"`
				Summary string `json:"summary"`
			} `json:"topics"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(listJSON), &env); err != nil || !env.OK {
		t.Fatalf("invalid guide --json output: %v (%s)", err, listJSON)
	}
	foundOverview := false
	for _, topic := range env.Data.Topics {
		if topic.Name == "overview" {
			foundOverview = true
			if topic.Title != "体系概览与双二进制架构" {
				t.Fatalf("overview title mismatch: got %q want %q", topic.Title, "体系概览与双二进制架构")
			}
		}
		for _, banned := range []string{"十六核心能力", "七项 CLI 契约"} {
			if strings.Contains(topic.Title, banned) || strings.Contains(topic.Summary, banned) {
				t.Fatalf("guide topic %q still contains outdated wording %q: %+v", topic.Name, banned, topic)
			}
		}
	}
	if !foundOverview {
		t.Fatal("guide --json missing overview topic")
	}

	code, allOut, errOut := runCLI([]string{"guide", "all"}, "")
	if code != exitcode.OK {
		t.Fatalf("guide all failed: code=%d err=%q", code, errOut)
	}
	for _, banned := range []string{"十六核心能力", "七项 CLI 契约"} {
		if strings.Contains(allOut, banned) {
			t.Fatalf("guide all contains outdated wording %q", banned)
		}
	}

	for _, rel := range []string{"README.md", filepath.Join("docs", "README.md")} {
		raw, err := os.ReadFile(filepath.Join("..", "..", rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		for _, banned := range []string{"十六核心能力", "七项 CLI 契约"} {
			if strings.Contains(string(raw), banned) {
				t.Fatalf("%s still contains outdated wording %q", rel, banned)
			}
		}
	}
}

func TestNewAndPatchedCLICommandsBehavior(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "parity-data")
	srv := startMockFactorioRCON(t, "parity-pass", func(req protocol.Request) (protocol.Response, bool) {
		return defaultMockResponse(req), false
	})
	addMockServer(t, dataDir, "local", srv, "--default-actor", "alpha")

	validCases := []struct {
		name      string
		args      []string
		stdin     string
		wantAct   string
		checkArgs func(t *testing.T, req protocol.Request)
	}{
		{
			name:    "actor vehicle enter by unit-number",
			args:    []string{"--data-dir", dataDir, "--epoch", "3", "--json", "actor", "vehicle", "--op", "enter", "--unit-number", "42", "--name", "car"},
			wantAct: protocol.ActionActorVehicle,
			checkArgs: func(t *testing.T, req protocol.Request) {
				if req.Args["op"] != "enter" || req.Args["unit_number"] != float64(42) || req.Args["name"] != "car" {
					t.Fatalf("unexpected vehicle enter args: %+v", req.Args)
				}
			},
		},
		{
			name:    "actor vehicle enter by position",
			args:    []string{"--data-dir", dataDir, "--epoch", "3", "--json", "actor", "vehicle", "--op", "enter", "--x", "12.5", "--y", "-4"},
			wantAct: protocol.ActionActorVehicle,
			checkArgs: func(t *testing.T, req protocol.Request) {
				pos, _ := req.Args["position"].(map[string]any)
				if req.Args["op"] != "enter" || pos["x"] != float64(12.5) || pos["y"] != float64(-4) {
					t.Fatalf("unexpected vehicle enter position args: %+v", req.Args)
				}
			},
		},
		{
			name:    "actor vehicle exit",
			args:    []string{"--data-dir", dataDir, "--epoch", "3", "--json", "actor", "vehicle", "--op", "exit"},
			wantAct: protocol.ActionActorVehicle,
			checkArgs: func(t *testing.T, req protocol.Request) {
				if req.Args["op"] != "exit" {
					t.Fatalf("unexpected vehicle exit args: %+v", req.Args)
				}
			},
		},
		{
			name:    "actor vehicle drive with flags",
			args:    []string{"--data-dir", dataDir, "--epoch", "3", "--json", "actor", "vehicle", "--op", "drive", "--acceleration", "accelerating", "--steering", "left", "--ticks", "90"},
			wantAct: protocol.ActionActorVehicle,
			checkArgs: func(t *testing.T, req protocol.Request) {
				if req.Args["op"] != "drive" || req.Args["acceleration"] != "accelerating" || req.Args["steering"] != "left" || req.Args["ticks"] != float64(90) {
					t.Fatalf("unexpected vehicle drive args: %+v", req.Args)
				}
			},
		},
		{
			name:    "actor vehicle via args-json",
			args:    []string{"--data-dir", dataDir, "--epoch", "3", "--json", "actor", "vehicle", "--args-json", `{"op":"drive","acceleration":"reversing","steering":"right","ticks":30}`},
			wantAct: protocol.ActionActorVehicle,
			checkArgs: func(t *testing.T, req protocol.Request) {
				if req.Args["op"] != "drive" || req.Args["acceleration"] != "reversing" || req.Args["steering"] != "right" || req.Args["ticks"] != float64(30) {
					t.Fatalf("unexpected vehicle args-json: %+v", req.Args)
				}
			},
		},
		{
			name:    "actor claim reflex-enabled true",
			args:    []string{"--data-dir", dataDir, "--json", "actor", "claim", "alpha", "--reflex-enabled=true"},
			wantAct: protocol.ActionActorClaim,
			checkArgs: func(t *testing.T, req protocol.Request) {
				if req.Args["reflex_enabled"] != true {
					t.Fatalf("expected reflex_enabled=true, got %+v", req.Args)
				}
			},
		},
		{
			name:    "actor claim reflex-enabled false",
			args:    []string{"--data-dir", dataDir, "--json", "actor", "claim", "alpha", "--reflex-enabled=false"},
			wantAct: protocol.ActionActorClaim,
			checkArgs: func(t *testing.T, req protocol.Request) {
				if req.Args["reflex_enabled"] != false {
					t.Fatalf("expected reflex_enabled=false, got %+v", req.Args)
				}
			},
		},
		{
			name:    "world overview with center and radius",
			args:    []string{"--data-dir", dataDir, "--json", "world", "overview", "--surface", "nauvis", "--x", "10", "--y", "-20", "--radius", "64"},
			wantAct: protocol.ActionWorldOverview,
			checkArgs: func(t *testing.T, req protocol.Request) {
				center, _ := req.Args["center"].(map[string]any)
				if center["x"] != float64(10) || center["y"] != float64(-20) || req.Args["radius"] != float64(64) {
					t.Fatalf("unexpected world overview args: %+v", req.Args)
				}
			},
		},
		{
			name:    "events poll scope global",
			args:    []string{"--data-dir", dataDir, "--json", "events", "poll", "--scope", "global", "--cursor", "0", "--limit", "20"},
			wantAct: protocol.ActionEventsPoll,
			checkArgs: func(t *testing.T, req protocol.Request) {
				if req.Args["scope"] != "global" {
					t.Fatalf("expected scope=global, got %+v", req.Args)
				}
			},
		},
		{
			name:    "events poll scope actor",
			args:    []string{"--data-dir", dataDir, "--json", "events", "poll", "--scope", "actor"},
			wantAct: protocol.ActionEventsPoll,
			checkArgs: func(t *testing.T, req protocol.Request) {
				if req.Args["scope"] != "actor" {
					t.Fatalf("expected scope=actor, got %+v", req.Args)
				}
			},
		},
		{
			name:    "events poll scope both",
			args:    []string{"--data-dir", dataDir, "--json", "events", "poll", "--scope", "both"},
			wantAct: protocol.ActionEventsPoll,
			checkArgs: func(t *testing.T, req protocol.Request) {
				if req.Args["scope"] != "both" {
					t.Fatalf("expected scope=both, got %+v", req.Args)
				}
			},
		},
	}

	for _, tc := range validCases {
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
				t.Fatalf("expected RCON request to be sent")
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

	reqsBeforeBad := len(srv.Requests())
	badCases := [][]string{
		{"--data-dir", dataDir, "actor", "vehicle"},
		{"--data-dir", dataDir, "actor", "vehicle", "--op", "fly"},
		{"--data-dir", dataDir, "actor", "vehicle", "--args-json", `{"op":"teleport"}`},
		{"--data-dir", dataDir, "actor", "vehicle", "--op", "drive", "--acceleration", "turbo"},
		{"--data-dir", dataDir, "actor", "vehicle", "--op", "drive", "--steering", "up"},
		{"--data-dir", dataDir, "actor", "vehicle", "--op", "drive", "--ticks", "0"},
		{"--data-dir", dataDir, "actor", "vehicle", "--op", "enter", "--x", "10"},
		{"--data-dir", dataDir, "actor", "claim", "alpha", "--reflex-enabled=maybe"},
		{"--data-dir", dataDir, "world", "overview", "--x", "10"},
		{"--data-dir", dataDir, "world", "overview", "--radius", "0"},
		{"--data-dir", dataDir, "events", "poll", "--scope", "chat"},
	}
	for _, cmd := range badCases {
		code, out, errOut := runCLI(cmd, "")
		if code != exitcode.InvalidArgument {
			t.Fatalf("bad cmd %v: got exit %d want %d (out=%q err=%q)", cmd, code, exitcode.InvalidArgument, out, errOut)
		}
	}
	if len(srv.Requests()) != reqsBeforeBad {
		t.Fatalf("invalid CLI invocations must fail fast before RCON (before=%d after=%d)", reqsBeforeBad, len(srv.Requests()))
	}
}
