package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	euclifactorioagent "eucli-factorio-agent"
	"eucli-factorio-agent/internal/datadir"
	"eucli-factorio-agent/internal/exitcode"
	"eucli-factorio-agent/internal/identity"
	"eucli-factorio-agent/internal/store"
)

func TestMCPStandaloneVersionAndHelp(t *testing.T) {
	var out, errBuf bytes.Buffer
	code := Run([]string{"--version"}, strings.NewReader(""), &out, &errBuf)
	if code != exitcode.OK || strings.TrimSpace(out.String()) != euclifactorioagent.Version() {
		t.Fatalf("--version failed: code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}

	out.Reset()
	errBuf.Reset()
	code = Run([]string{"--help"}, strings.NewReader(""), &out, &errBuf)
	if code != exitcode.OK || !strings.Contains(out.String(), identity.MCPBinName) {
		t.Fatalf("--help failed: code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}
	for _, want := range []string{"--transport", "--listen", "--allow-remote-listen", "--actor", "--lock-actor", "--data-file", "--factorio-bin"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("--help missing option %q:\n%s", want, out.String())
		}
	}
}

func TestMCPCLIFlagValidationAndSafetyGuards(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "data")

	// Unknown transport fails fast with InvalidArgument.
	var out, errBuf bytes.Buffer
	code := Run([]string{"--data-dir", dataDir, "--transport", "websocket"}, strings.NewReader(""), &out, &errBuf)
	if code != exitcode.InvalidArgument {
		t.Fatalf("expected InvalidArgument for invalid transport, got %d (err=%q)", code, errBuf.String())
	}

	// Non-loopback HTTP listen address rejected without --allow-remote-listen.
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"--data-dir", dataDir, "--transport", "http", "--listen", "0.0.0.0:8765"}, strings.NewReader(""), &out, &errBuf)
	if code != exitcode.InvalidArgument {
		t.Fatalf("expected InvalidArgument for non-loopback listen, got %d (err=%q)", code, errBuf.String())
	}

	// Empty explicit --data-dir fails fast with ConfigInvalid.
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"--data-dir", "", "--transport", "stdio"}, strings.NewReader(""), &out, &errBuf)
	if code != exitcode.ConfigInvalid {
		t.Fatalf("expected ConfigInvalid for empty --data-dir, got %d (err=%q)", code, errBuf.String())
	}

	// --lock-actor without bound actor fails fast with InvalidArgument.
	t.Setenv(identity.ActorEnvVar, "")
	_ = os.Unsetenv(identity.ActorEnvVar)
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"--data-dir", dataDir, "--transport", "stdio", "--lock-actor"}, strings.NewReader(""), &out, &errBuf)
	if code != exitcode.InvalidArgument {
		t.Fatalf("expected InvalidArgument for --lock-actor without actor, got %d (err=%q)", code, errBuf.String())
	}

	// Multi-server config without --server fails fast with InvalidArgument.
	resolved, err := datadir.Resolve(true, dataDir)
	if err != nil {
		t.Fatal(err)
	}
	st := store.New(resolved)
	if _, err := st.UpsertServer("s1", store.ServerProfile{Host: "127.0.0.1", RCONPort: 27015, RCONPassword: "p1"}, nil, false); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertServer("s2", store.ServerProfile{Host: "127.0.0.1", RCONPort: 27016, RCONPassword: "p2"}, nil, false); err != nil {
		t.Fatal(err)
	}
	t.Setenv(identity.ServerEnvVar, "")
	_ = os.Unsetenv(identity.ServerEnvVar)
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"--data-dir", dataDir, "--transport", "stdio"}, strings.NewReader(""), &out, &errBuf)
	if code != exitcode.InvalidArgument {
		t.Fatalf("expected InvalidArgument for multi-server ambiguity, got %d (err=%q)", code, errBuf.String())
	}

	// Explicit missing server fails fast with NotFound.
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"--data-dir", dataDir, "--transport", "stdio", "--server", "missing"}, strings.NewReader(""), &out, &errBuf)
	if code != exitcode.NotFound {
		t.Fatalf("expected NotFound for missing server, got %d (err=%q)", code, errBuf.String())
	}
}

func TestMCPRunHTTPDynamicPortReadyAndShutdown(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "http-data")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	pr, pw := io.Pipe()
	var errBuf bytes.Buffer
	exitCh := make(chan int, 1)
	go func() {
		exitCh <- RunWithContext(ctx, []string{
			"--data-dir", dataDir,
			"--transport", "http",
			"--listen", "127.0.0.1:0",
			"--data-file", sampleDataRawPath(t),
		}, strings.NewReader(""), pw, &errBuf)
		_ = pw.Close()
	}()

	reader := bufio.NewReader(pr)
	line, err := reader.ReadString('\n')
	if err != nil {
		t.Fatalf("failed reading ready line: %v (stderr=%q)", err, errBuf.String())
	}
	line = strings.TrimSpace(line)
	const prefix = "EFACTORIO_MCP_READY addr="
	if !strings.HasPrefix(line, prefix) {
		t.Fatalf("unexpected ready line: %q", line)
	}
	addr := strings.TrimPrefix(line, prefix)

	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get("http://" + addr + "/healthz")
	if err != nil {
		t.Fatalf("GET /healthz failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on /healthz, got %d", resp.StatusCode)
	}
	var health struct {
		OK        bool   `json:"ok"`
		Version   string `json:"version"`
		Transport string `json:"transport"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&health); err != nil {
		t.Fatalf("decode /healthz failed: %v", err)
	}
	if !health.OK || health.Version != euclifactorioagent.Version() || health.Transport != "http" {
		t.Fatalf("unexpected /healthz body: %+v", health)
	}

	cancel()
	select {
	case code := <-exitCh:
		if code != exitcode.OK {
			t.Fatalf("expected exit 0 after graceful shutdown, got %d (stderr=%q)", code, errBuf.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for HTTP server shutdown")
	}
}
