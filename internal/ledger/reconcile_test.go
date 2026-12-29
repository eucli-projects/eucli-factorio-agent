package ledger

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"eucli-factorio-agent/internal/exitcode"
	"eucli-factorio-agent/internal/protocol"
)

type spyTransport struct {
	callCount int
	readCount int
	lastRead  protocol.Request
	readFn    func(ctx context.Context, req protocol.Request) (protocol.Response, error)
}

func (s *spyTransport) Call(_ context.Context, _ protocol.Request) (protocol.Response, error) {
	s.callCount++
	return protocol.Response{}, errors.New("Reconcile MUST NEVER call write transport.Call")
}

func (s *spyTransport) Read(ctx context.Context, req protocol.Request) (protocol.Response, error) {
	s.readCount++
	s.lastRead = req
	return s.readFn(ctx, req)
}

func (s *spyTransport) Ping(_ context.Context) error { return nil }
func (s *spyTransport) Close() error                 { return nil }

func TestReconcileAllBranchesNeverReplaysWrites(t *testing.T) {
	baseEntry := Entry{
		RequestID:   "req-unc-100",
		PayloadHash: strings.Repeat("a", 64),
		ActorID:     "eng-1",
		Epoch:       5,
		Action:      protocol.ActionActorPlace,
		State:       StateUncertain,
		ErrorCode:   protocol.ErrUncertain,
	}

	cases := []struct {
		name        string
		resp        protocol.Response
		readErr     error
		wantErr     bool
		wantOutcome ReconcileOutcome
		wantState   State
		wantTaskID  string
		wantErrCode string
	}{
		{
			name: "completed",
			resp: protocol.Response{
				Version: 1, RID: "reconcile-req-unc-100", OK: true, Tick: 200,
				Data: json.RawMessage(`{"task_id":"t-100","rid":"req-unc-100","actor_id":"eng-1","action":"actor_place","status":"completed","result":{"unit_number":42}}`),
			},
			wantOutcome: OutcomeCompleted,
			wantState:   StateCompleted,
			wantTaskID:  "t-100",
		},
		{
			name: "failed",
			resp: protocol.Response{
				Version: 1, RID: "reconcile-req-unc-100", OK: true, Tick: 201,
				Data: json.RawMessage(`{"task_id":"t-101","rid":"req-unc-100","actor_id":"eng-1","action":"actor_place","status":"failed","error":{"code":"COLLISION","message":"blocked","effect":"not_happened"}}`),
			},
			wantOutcome: OutcomeFailed,
			wantState:   StateFailed,
			wantTaskID:  "t-101",
			wantErrCode: protocol.ErrCollision,
		},
		{
			name: "cancelled",
			resp: protocol.Response{
				Version: 1, RID: "reconcile-req-unc-100", OK: true, Tick: 202,
				Data: json.RawMessage(`{"task_id":"t-102","rid":"req-unc-100","actor_id":"eng-1","action":"actor_place","status":"cancelled"}`),
			},
			wantOutcome: OutcomeCancelled,
			wantState:   StateCancelled,
			wantTaskID:  "t-102",
		},
		{
			name: "not_happened_found_false",
			resp: protocol.Response{
				Version: 1, RID: "reconcile-req-unc-100", OK: true, Tick: 203,
				Data: json.RawMessage(`{"found":false}`),
			},
			wantOutcome: OutcomeNotHappened,
			wantState:   StateNotHappened,
			wantErrCode: string(protocol.EffectNotHappened),
		},
		{
			name: "not_happened_rpc_not_found",
			resp: protocol.Response{
				Version: 1, RID: "reconcile-req-unc-100", OK: false, Tick: 204,
				Error: &protocol.RPCError{Code: "TASK_NOT_FOUND", Message: "no such task", Effect: protocol.EffectNotHappened},
			},
			wantOutcome: OutcomeNotHappened,
			wantState:   StateNotHappened,
			wantErrCode: string(protocol.EffectNotHappened),
		},
		{
			name: "still_running_converges_to_submitted",
			resp: protocol.Response{
				Version: 1, RID: "reconcile-req-unc-100", OK: true, Tick: 205,
				Data: json.RawMessage(`{"task_id":"t-105","rid":"req-unc-100","actor_id":"eng-1","action":"actor_place","status":"running"}`),
			},
			wantOutcome: OutcomeInProgress,
			wantState:   StateSubmitted,
			wantTaskID:  "t-105",
		},
		{
			name:    "transport_error_keeps_uncertain",
			readErr: errors.New("rcon unreachable"),
			wantErr: true,
		},
		{
			name: "mod_lease_conflict_error_keeps_uncertain",
			resp: protocol.Response{
				Version: 1, RID: "reconcile-req-unc-100", OK: false, Tick: 206,
				Error: &protocol.RPCError{Code: protocol.ErrLeaseConflict, Message: "stale epoch", Effect: protocol.EffectNotHappened},
			},
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spy := &spyTransport{
				readFn: func(_ context.Context, _ protocol.Request) (protocol.Response, error) {
					return tc.resp, tc.readErr
				},
			}
			res, err := Reconcile(context.Background(), spy, baseEntry)
			if spy.callCount != 0 {
				t.Fatalf("Reconcile MUST NEVER call write transport.Call, got %d calls", spy.callCount)
			}
			if spy.readCount != 1 || spy.lastRead.Action != protocol.ActionTaskStatus {
				t.Fatalf("expected exactly 1 Read(task_status), got count=%d action=%q", spy.readCount, spy.lastRead.Action)
			}
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected Reconcile error: %v", err)
			}
			if res.Outcome != tc.wantOutcome || res.Entry.State != tc.wantState || res.Entry.TaskID != tc.wantTaskID || res.Entry.ErrorCode != tc.wantErrCode {
				t.Fatalf("unexpected Reconcile result: got %+v (want outcome=%s state=%s task=%s err=%s)", res, tc.wantOutcome, tc.wantState, tc.wantTaskID, tc.wantErrCode)
			}
		})
	}
}

func TestReconcileIdempotentTerminalAndRejectsPrepared(t *testing.T) {
	spy := &spyTransport{
		readFn: func(_ context.Context, _ protocol.Request) (protocol.Response, error) {
			return protocol.Response{}, errors.New("should not invoke transport")
		},
	}
	res, err := Reconcile(context.Background(), spy, Entry{
		RequestID: "done-1",
		Action:    protocol.ActionActorPlace,
		State:     StateCompleted,
	})
	if err != nil || res.Outcome != OutcomeCompleted || spy.readCount != 0 {
		t.Fatalf("expected idempotent terminal return without RCON call: res=%+v err=%v reads=%d", res, err, spy.readCount)
	}

	_, err = Reconcile(context.Background(), spy, Entry{
		RequestID: "prep-1",
		Action:    protocol.ActionActorPlace,
		State:     StatePrepared,
	})
	if err == nil || exitcode.FromError(err).ExitCode != exitcode.InvalidArgument {
		t.Fatalf("expected InvalidArgument when reconciling StatePrepared, got %v", err)
	}
}

func TestWALReconcilePersistsConvergenceAcrossRestart(t *testing.T) {
	dir := newTestDataDir(t)
	wal, err := NewWAL(dir)
	if err != nil {
		t.Fatal(err)
	}

	// Case 1: Converge to not_happened
	h1, _ := HashPayload("eng-1", 3, protocol.ActionActorPlace, map[string]any{"x": 5})
	if _, _, err := wal.Prepare(Entry{RequestID: "req-rec-1", PayloadHash: h1, ActorID: "eng-1", Epoch: 3, Action: protocol.ActionActorPlace}); err != nil {
		t.Fatal(err)
	}
	if err := wal.MarkFinished("req-rec-1", StateUncertain, nil, protocol.ErrUncertain); err != nil {
		t.Fatal(err)
	}
	spyNotFound := &spyTransport{
		readFn: func(_ context.Context, _ protocol.Request) (protocol.Response, error) {
			return protocol.Response{
				Version: 1, RID: "reconcile-req-rec-1", OK: true, Tick: 300,
				Data: json.RawMessage(`{"found":false}`),
			}, nil
		},
	}
	res1, err := ReconcileAndPersist(context.Background(), wal, spyNotFound, "req-rec-1")
	if err != nil || res1.Outcome != OutcomeNotHappened || res1.Entry.State != StateNotHappened {
		t.Fatalf("unexpected persisted not_happened result: %+v err=%v", res1, err)
	}

	// Case 2: Converge to completed with newly learned task_id & result
	h2, _ := HashPayload("eng-1", 3, protocol.ActionActorMine, map[string]any{"x": 8})
	if _, _, err := wal.Prepare(Entry{RequestID: "req-rec-2", PayloadHash: h2, ActorID: "eng-1", Epoch: 3, Action: protocol.ActionActorMine}); err != nil {
		t.Fatal(err)
	}
	if err := wal.MarkFinished("req-rec-2", StateUncertain, nil, protocol.ErrUncertain); err != nil {
		t.Fatal(err)
	}
	spyCompleted := &spyTransport{
		readFn: func(_ context.Context, _ protocol.Request) (protocol.Response, error) {
			return protocol.Response{
				Version: 1, RID: "reconcile-req-rec-2", OK: true, Tick: 310,
				Data: json.RawMessage(`{"task_id":"t-888","rid":"req-rec-2","actor_id":"eng-1","action":"actor_mine","status":"completed","result":{"mined":12}}`),
			}, nil
		},
	}
	res2, err := ReconcileAndPersist(context.Background(), wal, spyCompleted, "req-rec-2")
	if err != nil || res2.Outcome != OutcomeCompleted || res2.Entry.TaskID != "t-888" {
		t.Fatalf("unexpected persisted completed result: %+v err=%v", res2, err)
	}

	// Reload fresh WAL and verify both converged entries persisted cleanly.
	walReloaded, err := NewWAL(dir)
	if err != nil {
		t.Fatal(err)
	}
	got1, ok1, err := walReloaded.Lookup("req-rec-1")
	if err != nil || !ok1 || got1.State != StateNotHappened {
		t.Fatalf("req-rec-1 mismatch after reload: got=%+v ok=%v err=%v", got1, ok1, err)
	}
	got2, ok2, err := walReloaded.Lookup("req-rec-2")
	if err != nil || !ok2 || got2.State != StateCompleted || got2.TaskID != "t-888" || string(got2.Result) != `{"mined":12}` {
		t.Fatalf("req-rec-2 mismatch after reload: got=%+v ok=%v err=%v", got2, ok2, err)
	}
	unc, err := walReloaded.ListUncertain("")
	if err != nil || len(unc) != 0 {
		t.Fatalf("expected 0 uncertain entries after convergence, got %+v err=%v", unc, err)
	}
}
