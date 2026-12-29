package calc

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func buildFakeFactorioBinary(t *testing.T, fixturePath, logPath string) string {
	t.Helper()
	srcDir := t.TempDir()
	binName := "fake-factorio"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	binPath := filepath.Join(srcDir, binName)

	stub := `package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func main() {
	args := os.Args[1:]
	logFile := os.Getenv("FAKE_FACTORIO_LOG")
	if logFile != "" {
		f, err := os.OpenFile(logFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err == nil {
			_, _ = fmt.Fprintln(f, strings.Join(args, " "))
			_ = f.Close()
		}
	}

	for _, a := range args {
		if a == "--version" {
			fmt.Println("Version: 2.1.28 (build 84000, headless)")
			return
		}
	}

	var configPath string
	var dumpData bool
	for i := 0; i < len(args); i++ {
		if args[i] == "--config" && i+1 < len(args) {
			configPath = args[i+1]
		}
		if args[i] == "--dump-data" {
			dumpData = true
		}
	}
	if !dumpData || configPath == "" {
		fmt.Fprintln(os.Stderr, "missing --config or --dump-data")
		os.Exit(2)
	}

	cfgBytes, err := os.ReadFile(configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "read config failed: %v\n", err)
		os.Exit(3)
	}
	var writeData string
	for _, line := range strings.Split(string(cfgBytes), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "write-data=") {
			writeData = strings.TrimPrefix(line, "write-data=")
		}
	}
	if writeData == "" {
		fmt.Fprintln(os.Stderr, "config.ini missing write-data")
		os.Exit(4)
	}

	outDir := filepath.Join(writeData, "script-output")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "mkdir failed: %v\n", err)
		os.Exit(5)
	}
	fixture, err := os.ReadFile(os.Getenv("FAKE_FACTORIO_FIXTURE"))
	if err != nil {
		fmt.Fprintf(os.Stderr, "read fixture failed: %v\n", err)
		os.Exit(6)
	}
	if err := os.WriteFile(filepath.Join(outDir, "data-raw-dump.json"), fixture, 0o600); err != nil {
		fmt.Fprintf(os.Stderr, "write dump failed: %v\n", err)
		os.Exit(7)
	}

	fmt.Println("   0.000 Program arguments: --dump-data")
	fmt.Println("   0.010 Factorio 2.1.28 (build 84000, headless)")
	fmt.Println("   0.100 Loading mod core 0.0.0 (data.lua)")
	fmt.Println("   0.120 Loading mod base 2.1.28 (data.lua)")
	fmt.Println("   0.140 Loading mod space-age 2.1.28 (data.lua)")
}
`
	srcFile := filepath.Join(srcDir, "main.go")
	if err := os.WriteFile(srcFile, []byte(stub), 0o600); err != nil {
		t.Fatalf("write stub failed: %v", err)
	}
	cmd := exec.Command("go", "build", "-o", binPath, srcFile)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("build fake factorio failed: %v\n%s", err, string(out))
	}
	t.Setenv("FAKE_FACTORIO_FIXTURE", fixturePath)
	t.Setenv("FAKE_FACTORIO_LOG", logPath)
	return binPath
}

func TestDumpFromFactorio_IsolatedLiveDumpAndCacheLifecycle(t *testing.T) {
	fixturePath, err := filepath.Abs(filepath.Join("testdata", "sample_data_raw.json"))
	if err != nil {
		t.Fatalf("abs fixture path failed: %v", err)
	}
	logPath := filepath.Join(t.TempDir(), "invocations.log")
	fakeBin := buildFakeFactorioBinary(t, fixturePath, logPath)

	modDir := t.TempDir()
	modListPath := filepath.Join(modDir, "mod-list.json")
	if err := os.WriteFile(modListPath, []byte(`{"mods":[{"name":"base","enabled":true},{"name":"space-age","enabled":true}]}`), 0o600); err != nil {
		t.Fatalf("write mod-list.json failed: %v", err)
	}
	cacheDir := t.TempDir()

	// 1. First dump runs --dump-data in isolated config.ini and reports Mode="live_dump".
	eng1, err := DumpFromFactorio(context.Background(), fakeBin, modDir, cacheDir, 30*time.Second)
	if err != nil {
		t.Fatalf("first DumpFromFactorio failed: %v", err)
	}
	src1 := eng1.Source()
	if src1.Mode != "live_dump" || src1.FactorioVersion != "2.1.28" {
		t.Fatalf("unexpected live_dump source: %+v", src1)
	}

	// 2. Second dump with unchanged mod-list.json hits cache and reports Mode="cache".
	eng2, err := DumpFromFactorio(context.Background(), fakeBin, modDir, cacheDir, 30*time.Second)
	if err != nil {
		t.Fatalf("second DumpFromFactorio failed: %v", err)
	}
	src2 := eng2.Source()
	if src2.Mode != "cache" || src2.FactorioVersion != "2.1.28" {
		t.Fatalf("expected cache hit source, got %+v", src2)
	}

	// Verify --dump-data was only invoked once across the two calls.
	logBytes, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read log failed: %v", err)
	}
	if count := strings.Count(string(logBytes), "--dump-data"); count != 1 {
		t.Fatalf("expected exactly 1 --dump-data invocation before mod change, got %d:\n%s", count, string(logBytes))
	}

	// 3. Enabling a third-party mod changes cache key and forces a fresh live_dump.
	if err := os.WriteFile(filepath.Join(modDir, "my-mod_1.2.3.zip"), []byte("zip"), 0o600); err != nil {
		t.Fatalf("write dummy mod zip failed: %v", err)
	}
	if err := os.WriteFile(modListPath, []byte(`{"mods":[{"name":"base","enabled":true},{"name":"space-age","enabled":true},{"name":"my-mod","enabled":true}]}`), 0o600); err != nil {
		t.Fatalf("update mod-list.json failed: %v", err)
	}

	eng3, err := DumpFromFactorio(context.Background(), fakeBin, modDir, cacheDir, 30*time.Second)
	if err != nil {
		t.Fatalf("third DumpFromFactorio failed: %v", err)
	}
	if eng3.Source().Mode != "live_dump" {
		t.Fatalf("expected cache miss -> live_dump after mod-list change, got %+v", eng3.Source())
	}
}

func TestDumpFromFactorio_RejectsEmptyBinaryPath(t *testing.T) {
	_, err := DumpFromFactorio(context.Background(), "", "", "", 5*time.Second)
	if err == nil {
		t.Fatalf("expected error when factorioBin is empty (no auto-scan allowed)")
	}
}

func TestDumpFromFactorio_CancelledContextAndInvalidPayloads(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	fixturePath, err := filepath.Abs(filepath.Join("testdata", "sample_data_raw.json"))
	if err != nil {
		t.Fatalf("abs path failed: %v", err)
	}
	fakeBin := buildFakeFactorioBinary(t, fixturePath, "")
	if _, err := DumpFromFactorio(ctx, fakeBin, "", "", 5*time.Second); err == nil {
		t.Fatalf("expected error for already-cancelled context")
	}

	if _, err := LoadFromBytes(nil, SourceInfo{}); err == nil {
		t.Fatalf("expected error for empty bytes")
	}
	if _, err := LoadFromBytes([]byte(`{}`), SourceInfo{}); err == nil {
		t.Fatalf("expected error for empty JSON object")
	}
	if _, err := LoadFromFile(filepath.Join(t.TempDir(), "does-not-exist.json"), SourceInfo{}); err == nil {
		t.Fatalf("expected error for missing file")
	}
}
