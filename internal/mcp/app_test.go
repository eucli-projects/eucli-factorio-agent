package mcp

import (
	"bytes"
	"strings"
	"testing"

	euclifactorioagent "eucli-factorio-agent"
	"eucli-factorio-agent/internal/exitcode"
	"eucli-factorio-agent/internal/identity"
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

	out.Reset()
	errBuf.Reset()
	code = Run(nil, strings.NewReader(""), &out, &errBuf)
	if code != exitcode.InvalidArgument {
		t.Fatalf("expected InvalidArgument without transport args, got %d", code)
	}
}
