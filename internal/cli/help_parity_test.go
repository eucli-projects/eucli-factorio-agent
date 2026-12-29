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
		"set_profile",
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
		`"op":"set_profile"`,
		"actor profile",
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
	for _, want := range []string{"vehicle", "profile"} {
		if !strings.Contains(rootOut, want) {
			t.Fatalf("root --help actor summary missing %q:\n%s", want, rootOut)
		}
	}

	checks := []struct {
		sub    string
		tokens []string
	}{
		{
			sub: "actor",
			tokens: []string{
				"actor profile",
				"--display-name",
				"--display-name-file",
				"--clear-display-name",
				"--color",
				"--show-ai-tag",
				"set_profile",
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

func TestActorProfileAndClaimDisplayFlags(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "profile-data")
	srv := startMockFactorioRCON(t, "profile-pass", func(req protocol.Request) (protocol.Response, bool) {
		return defaultMockResponse(req), false
	})
	addMockServer(t, dataDir, "local", srv, "--default-actor", "alpha")

	nameFile := filepath.Join(t.TempDir(), "display-name.txt")
	if err := os.WriteFile(nameFile, []byte("铁匠晶晶\r\n"), 0o644); err != nil {
		t.Fatalf("write display-name file: %v", err)
	}

	validCases := []struct {
		name      string
		args      []string
		stdin     string
		wantAct   string
		checkArgs func(t *testing.T, req protocol.Request)
	}{
		{
			name:    "actor profile inline display-name preset color and show-ai-tag false",
			args:    []string{"--data-dir", dataDir, "--epoch", "5", "--json", "actor", "profile", "--display-name", "Smith-01", "--color", "coral", "--show-ai-tag=false"},
			wantAct: protocol.ActionActorConfigure,
			checkArgs: func(t *testing.T, req protocol.Request) {
				if req.Args["op"] != "set_profile" || req.Args["display_name"] != "Smith-01" || req.Args["color"] != "coral" || req.Args["show_ai_tag"] != false {
					t.Fatalf("unexpected profile args: %+v", req.Args)
				}
			},
		},
		{
			name:    "actor profile display-name-file from stdin with Chinese UTF-8",
			args:    []string{"--data-dir", dataDir, "--epoch", "5", "--json", "actor", "profile", "--display-name-file", "-", "--show-ai-tag=true"},
			stdin:   "  锻造小龙 \r\n",
			wantAct: protocol.ActionActorConfigure,
			checkArgs: func(t *testing.T, req protocol.Request) {
				if req.Args["op"] != "set_profile" || req.Args["display_name"] != "锻造小龙" || req.Args["show_ai_tag"] != true {
					t.Fatalf("unexpected stdin profile args: %+v", req.Args)
				}
			},
		},
		{
			name:    "actor profile display-name-file from disk and RGB color",
			args:    []string{"--data-dir", dataDir, "--epoch", "5", "--json", "actor", "profile", "--display-name-file", nameFile, "--color", "255,128,64"},
			wantAct: protocol.ActionActorConfigure,
			checkArgs: func(t *testing.T, req protocol.Request) {
				if req.Args["op"] != "set_profile" || req.Args["display_name"] != "铁匠晶晶" {
					t.Fatalf("unexpected file profile args: %+v", req.Args)
				}
				col, _ := req.Args["color"].(map[string]any)
				if col["r"] != float64(255) || col["g"] != float64(128) || col["b"] != float64(64) {
					t.Fatalf("unexpected RGB color map: %+v", req.Args["color"])
				}
			},
		},
		{
			name:    "actor profile RGBA color",
			args:    []string{"--data-dir", dataDir, "--epoch", "5", "--json", "actor", "profile", "--color", "0.2,0.8,0.4,0.9"},
			wantAct: protocol.ActionActorConfigure,
			checkArgs: func(t *testing.T, req protocol.Request) {
				col, _ := req.Args["color"].(map[string]any)
				if col["r"] != float64(0.2) || col["g"] != float64(0.8) || col["b"] != float64(0.4) || col["a"] != float64(0.9) {
					t.Fatalf("unexpected RGBA color map: %+v", req.Args["color"])
				}
			},
		},
		{
			name:    "actor profile clear-display-name",
			args:    []string{"--data-dir", dataDir, "--epoch", "5", "--json", "actor", "profile", "--clear-display-name"},
			wantAct: protocol.ActionActorConfigure,
			checkArgs: func(t *testing.T, req protocol.Request) {
				if req.Args["op"] != "set_profile" || req.Args["clear_display_name"] != true {
					t.Fatalf("unexpected clear profile args: %+v", req.Args)
				}
			},
		},
		{
			name:    "actor profile explicit empty display-name clears to actor_id",
			args:    []string{"--data-dir", dataDir, "--epoch", "5", "--json", "actor", "profile", "--display-name", ""},
			wantAct: protocol.ActionActorConfigure,
			checkArgs: func(t *testing.T, req protocol.Request) {
				if req.Args["op"] != "set_profile" || req.Args["display_name"] != "" {
					t.Fatalf("unexpected empty display_name args: %+v", req.Args)
				}
			},
		},
		{
			name:    "actor profile via args-json",
			args:    []string{"--data-dir", dataDir, "--epoch", "5", "--json", "actor", "profile", "--args-json", `{"display_name":"矿工一号","color":"emerald","show_ai_tag":false}`},
			wantAct: protocol.ActionActorConfigure,
			checkArgs: func(t *testing.T, req protocol.Request) {
				if req.Args["op"] != "set_profile" || req.Args["display_name"] != "矿工一号" || req.Args["color"] != "emerald" || req.Args["show_ai_tag"] != false {
					t.Fatalf("unexpected args-json profile args: %+v", req.Args)
				}
			},
		},
		{
			name:    "actor claim with display-name color and show-ai-tag",
			args:    []string{"--data-dir", dataDir, "--json", "actor", "claim", "alpha", "--display-name", "铁匠晶晶", "--color", "sky", "--show-ai-tag=false"},
			wantAct: protocol.ActionActorClaim,
			checkArgs: func(t *testing.T, req protocol.Request) {
				if req.Args["display_name"] != "铁匠晶晶" || req.Args["color"] != "sky" || req.Args["show_ai_tag"] != false {
					t.Fatalf("unexpected claim display args: %+v", req.Args)
				}
			},
		},
		{
			name:    "actor claim with display-name-file stdin and RGB color",
			args:    []string{"--data-dir", dataDir, "--json", "actor", "claim", "alpha", "--display-name-file", "-", "--color", "10,20,30"},
			stdin:   "采矿小龙\n",
			wantAct: protocol.ActionActorClaim,
			checkArgs: func(t *testing.T, req protocol.Request) {
				if req.Args["display_name"] != "采矿小龙" {
					t.Fatalf("unexpected claim display_name: %+v", req.Args)
				}
				col, _ := req.Args["color"].(map[string]any)
				if col["r"] != float64(10) || col["g"] != float64(20) || col["b"] != float64(30) {
					t.Fatalf("unexpected claim RGB color: %+v", req.Args["color"])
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
			tc.checkArgs(t, last)
		})
	}

	reqsBeforeBad := len(srv.Requests())
	badCases := []struct {
		args  []string
		stdin string
	}{
		{args: []string{"--data-dir", dataDir, "actor", "profile"}},
		{args: []string{"--data-dir", dataDir, "actor", "profile", "--args-json", `{}`}},
		{args: []string{"--data-dir", dataDir, "actor", "profile", "--args-json", `{"op":"rotate","display_name":"x"}`}},
		{args: []string{"--data-dir", dataDir, "actor", "profile", "--display-name", "a", "--display-name-file", "-"}, stdin: "b"},
		{args: []string{"--data-dir", dataDir, "actor", "profile", "--display-name", "a", "--clear-display-name"}},
		{args: []string{"--data-dir", dataDir, "actor", "profile", "--display-name", "   "}},
		{args: []string{"--data-dir", dataDir, "actor", "profile", "--display-name-file", "-"}, stdin: "   \n"},
		{args: []string{"--data-dir", dataDir, "actor", "profile", "--color", "not-a-color"}},
		{args: []string{"--data-dir", dataDir, "actor", "profile", "--color", "10,20"}},
		{args: []string{"--data-dir", dataDir, "actor", "profile", "--color", "-1,20,30"}},
		{args: []string{"--data-dir", dataDir, "actor", "profile", "--color", "300,20,30"}},
		{args: []string{"--data-dir", dataDir, "actor", "profile", "--show-ai-tag=maybe"}},
		{args: []string{"--data-dir", dataDir, "actor", "profile", "--args-file", "-", "--display-name-file", "-"}, stdin: `{"color":"cyan"}`},
		{args: []string{"--data-dir", dataDir, "actor", "claim", "alpha", "--color", "unknown-hue"}},
		{args: []string{"--data-dir", dataDir, "actor", "claim", "alpha", "--display-name", "a", "--display-name-file", "-"}, stdin: "b"},
		{args: []string{"--data-dir", dataDir, "actor", "claim", "alpha", "--show-ai-tag=nope"}},
	}
	for _, tc := range badCases {
		code, out, errOut := runCLI(tc.args, tc.stdin)
		if code != exitcode.InvalidArgument {
			t.Fatalf("bad cmd %v: got exit %d want %d (out=%q err=%q)", tc.args, code, exitcode.InvalidArgument, out, errOut)
		}
	}
	if len(srv.Requests()) != reqsBeforeBad {
		t.Fatalf("invalid profile/claim CLI invocations must fail fast before RCON (before=%d after=%d)", reqsBeforeBad, len(srv.Requests()))
	}
}
