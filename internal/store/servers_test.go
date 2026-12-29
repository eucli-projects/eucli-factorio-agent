package store

import (
	"path/filepath"
	"testing"

	"eucli-factorio-agent/internal/datadir"
	"eucli-factorio-agent/internal/exitcode"
)

func TestServerProfileValidationAndResolution(t *testing.T) {
	resolved, err := datadir.Resolve(true, filepath.Join(t.TempDir(), "data"))
	if err != nil {
		t.Fatal(err)
	}
	st := New(resolved)

	// Zero servers configured must fail fast with ConfigInvalid.
	cfg, err := st.Load()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, rerr := cfg.ResolveServer(""); exitcode.FromError(rerr).ExitCode != exitcode.ConfigInvalid {
		t.Fatalf("expected ConfigInvalid when no servers exist, got %v", rerr)
	}

	// Non-loopback without allowRemote must fail fast with InvalidArgument.
	_, err = st.UpsertServer("remote-bad", ServerProfile{
		Host:         "192.168.1.50",
		RCONPort:     27015,
		RCONPassword: "test-password",
	}, nil, false)
	if exitcode.FromError(err).ExitCode != exitcode.InvalidArgument {
		t.Fatalf("expected InvalidArgument for non-loopback without allowRemote, got %v", err)
	}

	// Single local server auto-resolves cleanly (including optional ScriptOutputDir).
	cfg, err = st.UpsertServer("local", ServerProfile{
		Host:            "127.0.0.1",
		RCONPort:        27015,
		RCONPassword:    "test-password",
		ScriptOutputDir: "/tmp/factorio-script-output",
	}, nil, false)
	if err != nil {
		t.Fatalf("UpsertServer local failed: %v", err)
	}
	name, srv, err := cfg.ResolveServer("")
	if err != nil || name != "local" || srv.RCONPort != 27015 || srv.ScriptOutputDir != "/tmp/factorio-script-output" {
		t.Fatalf("expected sole server local with scriptOutputDir, got name=%q srv=%+v err=%v", name, srv, err)
	}

	// Adding a second server (with allowRemote=true) switches to multi-server mode:
	// implicit default MUST be forbidden!
	cfg, err = st.UpsertServer("friend", ServerProfile{
		Host:         "192.168.1.50",
		RCONPort:     27016,
		RCONPassword: "friend-password",
		AllowRemote:  true,
	}, &cfg.Version, false)
	if err != nil {
		t.Fatalf("UpsertServer friend failed: %v", err)
	}
	if _, _, rerr := cfg.ResolveServer(""); exitcode.FromError(rerr).ExitCode != exitcode.InvalidArgument {
		t.Fatalf("multi-server mode MUST reject empty server name, got %v", rerr)
	}
	name, srv, err = cfg.ResolveServer("friend")
	if err != nil || name != "friend" || !srv.AllowRemote {
		t.Fatalf("explicit server lookup failed: name=%q srv=%+v err=%v", name, srv, err)
	}

	// Removing friend returns cleanly to single-server auto-select.
	cfg, err = st.RemoveServer("friend", &cfg.Version, false)
	if err != nil {
		t.Fatalf("RemoveServer failed: %v", err)
	}
	if name, _, rerr := cfg.ResolveServer(""); rerr != nil || name != "local" {
		t.Fatalf("expected return to sole server local, got name=%q err=%v", name, rerr)
	}
}
