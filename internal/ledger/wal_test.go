package ledger

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"eucli-factorio-agent/internal/datadir"
	"eucli-factorio-agent/internal/exitcode"
	"eucli-factorio-agent/internal/identity"
	"eucli-factorio-agent/internal/protocol"
)

func newTestDataDir(t *testing.T) datadir.Resolved {
	t.Helper()
	dir, err := datadir.Resolve(true, filepath.Join(t.TempDir(), "wal-data"))
	if err != nil {
		t.Fatalf("Resolve temp dir failed: %v", err)
	}
	return dir
}

func TestHashPayloadCanonicalDeterministic(t *testing.T) {
	h1, err := HashPayload("eng-1", 2, protocol.ActionActorPlace, map[string]any{
		"entity": "stone-furnace",
		"pos":    map[string]any{"x": 10, "y": 20},
		"tags":   []any{"a", "b"},
	})
	if err != nil {
		t.Fatalf("HashPayload failed: %v", err)
	}
	h2, err := HashPayload("eng-1", 2, protocol.ActionActorPlace, map[string]any{
		"tags":   []any{"a", "b"},
		"pos":    map[string]any{"y": float64(20), "x": int64(10)},
		"entity": "stone-furnace",
	})
	if err != nil {
		t.Fatalf("HashPayload 2 failed: %v", err)
	}
	if h1 != h2 || len(h1) != 64 {
		t.Fatalf("expected identical 64-char sha256 hash, got h1=%q h2=%q", h1, h2)
	}

	h3, err := HashPayload("eng-1", 2, protocol.ActionActorPlace, map[string]any{
		"entity": "steel-furnace",
		"pos":    map[string]any{"x": 10, "y": 20},
		"tags":   []any{"a", "b"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if h1 == h3 {
		t.Fatal("different payload must produce different hash")
	}

	// Nil args and empty map args must canonicalize identically.
	hNil, err := HashPayload("eng-1", 1, protocol.ActionActorMove, nil)
	if err != nil {
		t.Fatal(err)
	}
	hEmpty, err := HashPayload("eng-1", 1, protocol.ActionActorMove, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if hNil != hEmpty {
		t.Fatalf("nil and empty args should share hash: %q vs %q", hNil, hEmpty)
	}
}

func TestWALLifecycleIdempotencyAndConflict(t *testing.T) {
	dir := newTestDataDir(t)
	wal, err := NewWAL(dir)
	if err != nil {
		t.Fatalf("NewWAL failed: %v", err)
	}

	req := protocol.Request{
		RID:     "req-place-001",
		ActorID: "eng-1",
		Epoch:   4,
		Action:  protocol.ActionActorPlace,
		Args:    map[string]any{"entity": "burner-mining-drill", "x": 3, "y": 4},
	}

	// 1. Fresh PrepareRequest
	entry, dup, err := wal.PrepareRequest(req)
	if err != nil || dup || entry == nil || entry.State != StatePrepared {
		t.Fatalf("expected fresh prepared entry, got entry=%+v dup=%v err=%v", entry, dup, err)
	}

	// 2. Duplicate resend with identical RequestID + payload -> returns existing (dup=true)
	dupEntry, dup, err := wal.PrepareRequest(req)
	if err != nil || !dup || dupEntry == nil || dupEntry.RequestID != req.RID || dupEntry.PayloadHash != entry.PayloadHash {
		t.Fatalf("expected idempotent duplicate hit, got entry=%+v dup=%v err=%v", dupEntry, dup, err)
	}

	// 3. Same RequestID + different payload -> MUST fail fast with ErrIdempotencyClash (exitcode.Conflict)
	clashReq := req
	clashReq.Args = map[string]any{"entity": "wooden-chest", "x": 9, "y": 9}
	_, _, err = wal.PrepareRequest(clashReq)
	if err == nil {
		t.Fatal("expected ErrIdempotencyClash on conflicting payload hash")
	}
	var rpcErr *protocol.RPCError
	if !errors.As(err, &rpcErr) || rpcErr.Code != protocol.ErrIdempotencyClash {
		t.Fatalf("expected ErrIdempotencyClash RPCError, got %v", err)
	}
	if exitcode.FromError(err).ExitCode != exitcode.Conflict {
		t.Fatalf("expected exitcode.Conflict, got %d", exitcode.FromError(err).ExitCode)
	}

	// 4. MarkSubmitted -> MarkFinished(StateCompleted) -> Lookup
	if err := wal.MarkSubmitted(req.RID, "task-77"); err != nil {
		t.Fatalf("MarkSubmitted failed: %v", err)
	}
	resJSON := json.RawMessage(`{"unit_number":1234}`)
	if err := wal.MarkFinished(req.RID, StateCompleted, resJSON, ""); err != nil {
		t.Fatalf("MarkFinished failed: %v", err)
	}

	got, ok, err := wal.Lookup(req.RID)
	if err != nil || !ok || got.State != StateCompleted || got.TaskID != "task-77" || string(got.Result) != `{"unit_number":1234}` {
		t.Fatalf("unexpected Lookup result: got=%+v ok=%v err=%v", got, ok, err)
	}

	// 5. Restart recovery + dual-instance cross-process consistency
	wal2, err := NewWAL(dir)
	if err != nil {
		t.Fatalf("reopen NewWAL failed: %v", err)
	}
	got2, ok, err := wal2.Lookup(req.RID)
	if err != nil || !ok || got2.State != StateCompleted || got2.TaskID != "task-77" || got2.PayloadHash != entry.PayloadHash {
		t.Fatalf("reloaded WAL mismatch: got=%+v ok=%v err=%v", got2, ok, err)
	}

	// Write via wal2 and verify wal1 immediately observes it via shared lock reload.
	req2 := protocol.Request{RID: "req-peer-002", ActorID: "eng-2", Epoch: 1, Action: protocol.ActionActorMine}
	if _, _, err := wal2.PrepareRequest(req2); err != nil {
		t.Fatalf("wal2 PrepareRequest failed: %v", err)
	}
	peerSeen, ok, err := wal.Lookup("req-peer-002")
	if err != nil || !ok || peerSeen.ActorID != "eng-2" {
		t.Fatalf("wal1 failed to observe peer WAL write: got=%+v ok=%v err=%v", peerSeen, ok, err)
	}
}

func TestWALRecoveryTruncatedTailHealsButCorruptionFailsFast(t *testing.T) {
	// Case A: Truncated trailing line (simulated crash mid-write) MUST recover & self-heal!
	dirA := newTestDataDir(t)
	walA, err := NewWAL(dirA)
	if err != nil {
		t.Fatal(err)
	}
	h1, _ := HashPayload("eng-1", 1, protocol.ActionActorMine, map[string]any{"x": 1})
	if _, _, err := walA.Prepare(Entry{RequestID: "r-ok-1", PayloadHash: h1, ActorID: "eng-1", Epoch: 1, Action: protocol.ActionActorMine}); err != nil {
		t.Fatal(err)
	}
	if err := walA.MarkSubmitted("r-ok-1", "task-1"); err != nil {
		t.Fatal(err)
	}

	ledgerPathA := filepath.Join(dirA.Path, identity.LedgerFileName)
	rawA, err := os.ReadFile(ledgerPathA)
	if err != nil {
		t.Fatal(err)
	}
	truncated := append(rawA, []byte(`{"request_id":"r-crash","action":"actor_place","sta`)...)
	if err := os.WriteFile(ledgerPathA, truncated, 0o644); err != nil {
		t.Fatal(err)
	}

	recovered, err := NewWAL(dirA)
	if err != nil {
		t.Fatalf("expected truncated last line to self-heal, got error: %v", err)
	}
	got, ok, err := recovered.Lookup("r-ok-1")
	if err != nil || !ok || got.State != StateSubmitted || got.TaskID != "task-1" {
		t.Fatalf("expected prior valid entry preserved after tail healing, got=%+v ok=%v err=%v", got, ok, err)
	}
	if _, exists, err := recovered.Lookup("r-crash"); err != nil || exists {
		t.Fatalf("truncated partial entry must not appear in recovered WAL: exists=%v err=%v", exists, err)
	}
	h2, _ := HashPayload("eng-1", 1, protocol.ActionActorCraft, map[string]any{"recipe": "iron-gear-wheel"})
	if _, _, err := recovered.Prepare(Entry{RequestID: "r-after-heal", PayloadHash: h2, ActorID: "eng-1", Epoch: 1, Action: protocol.ActionActorCraft}); err != nil {
		t.Fatalf("write after tail healing failed: %v", err)
	}
	if _, err := NewWAL(dirA); err != nil {
		t.Fatalf("reopen after healing + write failed: %v", err)
	}

	// Case B: Middle-line JSON corruption MUST fail fast!
	dirB := newTestDataDir(t)
	if err := dirB.EnsureDir(); err != nil {
		t.Fatal(err)
	}
	valid1, _ := json.Marshal(Entry{RequestID: "r1", PayloadHash: h1, Action: protocol.ActionActorMine, State: StatePrepared})
	valid2, _ := json.Marshal(Entry{RequestID: "r2", PayloadHash: h2, Action: protocol.ActionActorCraft, State: StatePrepared})
	corruptMiddle := string(valid1) + "\n" + `{"request_id":"broken", CORRUPT_JSON` + "\n" + string(valid2) + "\n"
	if err := os.WriteFile(filepath.Join(dirB.Path, identity.LedgerFileName), []byte(corruptMiddle), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := NewWAL(dirB); err == nil {
		t.Fatal("expected middle-line JSON corruption to fail fast")
	}

	// Case C: Non-JSON garbage or schema-corrupt entry MUST fail fast!
	dirC := newTestDataDir(t)
	if err := dirC.EnsureDir(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirC.Path, identity.LedgerFileName), []byte("not-json-at-all\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := NewWAL(dirC); err == nil {
		t.Fatal("expected non-JSON file to fail fast")
	}
	if err := os.WriteFile(filepath.Join(dirC.Path, identity.LedgerFileName), []byte(`{"request_id":"","action":"x","state":"prepared"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := NewWAL(dirC); err == nil {
		t.Fatal("expected schema-invalid entry to fail fast")
	}
}

func TestWALAutoCompactionAndListUncertain(t *testing.T) {
	dir := newTestDataDir(t)
	wal, err := NewWAL(dir)
	if err != nil {
		t.Fatal(err)
	}

	for i := 0; i < 40; i++ {
		rid := "compact-req-" + string(rune('0'+i/10)) + string(rune('0'+i%10))
		h, _ := HashPayload("eng-1", 1, protocol.ActionActorCraft, map[string]any{"i": i})
		if _, _, err := wal.Prepare(Entry{RequestID: rid, PayloadHash: h, ActorID: "eng-1", Epoch: 1, Action: protocol.ActionActorCraft}); err != nil {
			t.Fatal(err)
		}
		if err := wal.MarkSubmitted(rid, "task-"+rid); err != nil {
			t.Fatal(err)
		}
		if err := wal.MarkFinished(rid, StateCompleted, json.RawMessage(`{"ok":true}`), ""); err != nil {
			t.Fatal(err)
		}
	}

	hu1, _ := HashPayload("eng-a", 1, protocol.ActionActorPlace, map[string]any{"x": 1})
	hu2, _ := HashPayload("eng-b", 2, protocol.ActionActorPlace, map[string]any{"x": 2})
	_, _, _ = wal.Prepare(Entry{RequestID: "unc-a", PayloadHash: hu1, ActorID: "eng-a", Epoch: 1, Action: protocol.ActionActorPlace})
	_ = wal.MarkFinished("unc-a", StateUncertain, nil, protocol.ErrUncertain)
	_, _, _ = wal.Prepare(Entry{RequestID: "unc-b", PayloadHash: hu2, ActorID: "eng-b", Epoch: 2, Action: protocol.ActionActorPlace})
	_ = wal.MarkFinished("unc-b", StateUncertain, nil, protocol.ErrUncertain)

	raw, err := os.ReadFile(filepath.Join(dir.Path, identity.LedgerFileName))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) > 85 {
		t.Fatalf("expected auto-compaction to shrink WAL lines well below 124, got %d lines", len(lines))
	}

	uncA, err := wal.ListUncertain("eng-a")
	if err != nil || len(uncA) != 1 || uncA[0].RequestID != "unc-a" {
		t.Fatalf("unexpected ListUncertain(eng-a): %+v err=%v", uncA, err)
	}
	uncAll, err := wal.ListUncertain("")
	if err != nil || len(uncAll) != 2 {
		t.Fatalf("unexpected ListUncertain(all): %+v err=%v", uncAll, err)
	}
}
