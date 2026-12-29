package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func setupTempModRepo(t *testing.T, controlLua string) string {
	t.Helper()
	root := t.TempDir()
	modDir := filepath.Join(root, "mod", "eucli-factorio-agent")
	if err := os.MkdirAll(modDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "version.json"), []byte(`{"version":"0.1.0"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	info := `{"name":"eucli-factorio-agent","version":"0.1.0","factorio_version":"2.1"}`
	if err := os.WriteFile(filepath.Join(modDir, "info.json"), []byte(info), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modDir, "control.lua"), []byte(controlLua), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestVerifyModStaticPassesCleanLua52(t *testing.T) {
	lua := "-- comment with // and .teleport() and & | ~ must be ignored\nlocal s = \"string with // and .teleport()\"\nlocal ok = (1 ~= 2) and math.floor(5 / 2)\n"
	root := setupTempModRepo(t, lua)
	var out, errBuf bytes.Buffer
	if code := run([]string{"--root", root}, &out, &errBuf); code != 0 {
		t.Fatalf("expected clean Lua 5.2 to pass, got code=%d out=%s err=%s", code, out.String(), errBuf.String())
	}
}

func TestVerifyModStaticNegativeProofLua53AndCheats(t *testing.T) {
	lua := "local a = 5 // 2\nlocal b = 1 << 3\nlocal c = ~a\nchar.teleport({0, 0})\n"
	root := setupTempModRepo(t, lua)
	var out, errBuf bytes.Buffer
	code := run([]string{"--root", root}, &out, &errBuf)
	if code == 0 {
		t.Fatal("expected Lua 5.3 operators and .teleport() to fail")
	}
	msg := errBuf.String()
	for _, rule := range []string{"LUA52-01", "LUA52-02", "LUA52-03", "MOD-CHEAT-01"} {
		if !strings.Contains(msg, rule) {
			t.Fatalf("expected rule %s in findings, got:\n%s", rule, msg)
		}
	}
}

func TestVerifyModStaticNegativeProofVersionAndAssets(t *testing.T) {
	root := setupTempModRepo(t, "local x = 1\n")
	if err := os.WriteFile(filepath.Join(root, "version.json"), []byte(`{"version":"0.2.0"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "mod", "eucli-factorio-agent", "sprite.png"), []byte("fake"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errBuf bytes.Buffer
	code := run([]string{"--root", root}, &out, &errBuf)
	if code == 0 {
		t.Fatal("expected version mismatch and .png asset to fail")
	}
	msg := errBuf.String()
	if !strings.Contains(msg, "MOD-SSOT") || !strings.Contains(msg, "MOD-ASSET-01") {
		t.Fatalf("expected MOD-SSOT and MOD-ASSET-01, got:\n%s", msg)
	}
}
