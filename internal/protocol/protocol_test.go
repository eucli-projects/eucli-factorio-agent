package protocol

import (
	"strings"
	"testing"

	"eucli-factorio-agent/internal/exitcode"
)

func TestFormatCommandAndExtractResponse(t *testing.T) {
	cmd, err := FormatCommand(Request{
		RID:     "req-001",
		ActorID: "alpha",
		Epoch:   2,
		Action:  ActionPing,
	})
	if err != nil {
		t.Fatalf("FormatCommand failed: %v", err)
	}
	if !strings.HasPrefix(cmd, "/efa ") {
		t.Fatalf("expected /efa prefix, got %q", cmd)
	}
	if strings.Contains(cmd, "\n") {
		t.Fatalf("command must be single-line, got %q", cmd)
	}

	noisy := "Some other mod printed debug info\nEUCLI_RPC:req-001:{\"v\":1,\"rid\":\"req-001\",\"ok\":true,\"tick\":42,\"data\":{\"pong\":true}}\ntrailing noise\n"
	resp, err := ExtractResponse(noisy, "req-001")
	if err != nil {
		t.Fatalf("ExtractResponse failed: %v", err)
	}
	if !resp.OK || resp.Tick != 42 || resp.RID != "req-001" {
		t.Fatalf("unexpected response: %+v", resp)
	}
}

func TestExtractResponseRejectsMissingOrMismatchedRID(t *testing.T) {
	if _, err := ExtractResponse("no marker here", "req-missing"); err == nil {
		t.Fatal("expected error when marker missing")
	}
	bad := "EUCLI_RPC:req-1:{\"v\":1,\"rid\":\"req-2\",\"ok\":true,\"tick\":1}"
	if _, err := ExtractResponse(bad, "req-1"); err == nil {
		t.Fatal("expected error on rid mismatch")
	}
}

func TestFormatCommandRejectsInvalidRID(t *testing.T) {
	if _, err := FormatCommand(Request{RID: "bad:rid", Action: ActionPing}); err == nil {
		t.Fatal("expected error for rid containing colon")
	}
	if _, err := FormatCommand(Request{RID: "ok", Action: ""}); err == nil {
		t.Fatal("expected error for empty action")
	}
}

func TestRPCErrorMapping(t *testing.T) {
	err := &RPCError{
		Code:    ErrLeaseConflict,
		Message: "stale epoch",
		Effect:  EffectNotHappened,
	}
	appErr := err.ToAppError()
	if appErr.ExitCode != exitcode.Conflict {
		t.Fatalf("expected conflict exit code %d, got %d", exitcode.Conflict, appErr.ExitCode)
	}
	if appErr.Details["effect"] != string(EffectNotHappened) {
		t.Fatalf("expected effect detail not_happened, got %v", appErr.Details["effect"])
	}
}
