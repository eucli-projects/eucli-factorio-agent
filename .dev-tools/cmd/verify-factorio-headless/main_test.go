package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHeadlessSkipWhenUnsetAndFailWhenRequired(t *testing.T) {
	t.Setenv(envFactorioBin, "")
	t.Setenv(envFactorioRequire, "")

	var out, errBuf bytes.Buffer
	if code := run([]string{"--root", t.TempDir()}, &out, &errBuf); code != 0 {
		t.Fatalf("expected clean skip (exit 0) when env unset, got code=%d err=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "SKIP") {
		t.Fatalf("expected SKIP notice, got %q", out.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := run([]string{"--root", t.TempDir(), "--require"}, &out, &errBuf); code == 0 {
		t.Fatal("expected failure when --require is set without binary")
	}
}

func TestConfigINIAndModListGeneration(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.ini")
	if err := writeIsolatedConfigINI(cfgPath, filepath.Join(tmp, "read-data"), filepath.Join(tmp, "write-data")); err != nil {
		t.Fatal(err)
	}
	rawCfg, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rawCfg), "read-data=") || !strings.Contains(string(rawCfg), "write-data=") {
		t.Fatalf("unexpected config.ini: %s", string(rawCfg))
	}

	mlPath := filepath.Join(tmp, "mod-list.json")
	if err := writeModList(mlPath, true); err != nil {
		t.Fatal(err)
	}
	rawML, err := os.ReadFile(mlPath)
	if err != nil {
		t.Fatal(err)
	}
	var parsed modListFile
	if err := json.Unmarshal(rawML, &parsed); err != nil {
		t.Fatal(err)
	}
	if len(parsed.Mods) != 6 {
		t.Fatalf("expected 6 mods in mod-list.json, got %d", len(parsed.Mods))
	}
}
