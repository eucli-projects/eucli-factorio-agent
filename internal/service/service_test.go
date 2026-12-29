package service

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"eucli-factorio-agent/internal/datadir"
	"eucli-factorio-agent/internal/exitcode"
	"eucli-factorio-agent/internal/ledger"
	"eucli-factorio-agent/internal/protocol"
)

type stubTransport struct {
	mu           sync.Mutex
	callFn       func(ctx context.Context, req protocol.Request) (protocol.Response, error)
	readFn       func(ctx context.Context, req protocol.Request) (protocol.Response, error)
	callCount    int
	readCount    int
	lastCallReq  protocol.Request
	lastReadReqs []protocol.Request
}

func (s *stubTransport) Call(ctx context.Context, req protocol.Request) (protocol.Response, error) {
	s.mu.Lock()
	s.callCount++
	s.lastCallReq = req
	fn := s.callFn
	s.mu.Unlock()
	return fn(ctx, req)
}

func (s *stubTransport) Read(ctx context.Context, req protocol.Request) (protocol.Response, error) {
	s.mu.Lock()
	s.readCount++
	s.lastReadReqs = append(s.lastReadReqs, req)
	fn := s.readFn
	s.mu.Unlock()
	return fn(ctx, req)
}

func (s *stubTransport) Ping(ctx context.Context) error {
	_, err := s.Read(ctx, protocol.Request{Action: protocol.ActionPing})
	return err
}

func (s *stubTransport) Close() error { return nil }

func openTestService(t *testing.T, tr *stubTransport) *Client {
	t.Helper()
	resolved, err := datadir.Resolve(true, filepath.Join(t.TempDir(), "data"))
	if err != nil {
		t.Fatal(err)
	}
	c, err := Open(Options{
		DataDir:      resolved,
		Transport:    tr,
		PollInterval: 5 * time.Millisecond,
		MaxWaitMs:    500,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func TestServiceClaimSubmitBoundedWaitAndIdempotency(t *testing.T) {
	var polls int
	tr := &stubTransport{
		callFn: func(_ context.Context, req protocol.Request) (protocol.Response, error) {
			switch req.Action {
			case protocol.ActionActorClaim:
				return protocol.Response{
					Version: 1, RID: req.RID, OK: true, Tick: 10,
					Data: json.RawMessage(`{"actor_id":"alpha","epoch":3,"created":true}`),
				}, nil
			case protocol.ActionActorMove:
				return protocol.Response{
					Version: 1, RID: req.RID, OK: true, Tick: 11,
					Data: json.RawMessage(`{"task_id":"task-11-1","rid":"` + req.RID + `","actor_id":"alpha","action":"actor_move","status":"running"}`),
				}, nil
			case protocol.ActionTaskCancel:
				return protocol.Response{
					Version: 1, RID: req.RID, OK: true, Tick: 15,
					Data: json.RawMessage(`{"actor_id":"alpha","cancelled":true}`),
				}, nil
			default:
				return protocol.Response{Version: 1, RID: req.RID, OK: true, Tick: 12, Data: json.RawMessage(`{}`)}, nil
			}
		},
		readFn: func(_ context.Context, req protocol.Request) (protocol.Response, error) {
			polls++
			if polls < 3 {
				return protocol.Response{
					Version: 1, RID: req.RID, OK: true, Tick: 12,
					Data: json.RawMessage(`{"task_id":"task-11-1","actor_id":"alpha","action":"actor_move","status":"running","observed_progress":{"distance_remaining":3.5}}`),
				}, nil
			}
			return protocol.Response{
				Version: 1, RID: req.RID, OK: true, Tick: 14,
				Data: json.RawMessage(`{"task_id":"task-11-1","actor_id":"alpha","action":"actor_move","status":"completed","result":{"arrived":true}}`),
			}, nil
		},
	}

	svc := openTestService(t, tr)
	if _, err := svc.ClaimActor(context.Background(), "alpha", nil); err != nil {
		t.Fatalf("ClaimActor failed: %v", err)
	}
	lease := svc.ActiveLease()
	if lease.ActorID != "alpha" || lease.Epoch != 3 {
		t.Fatalf("unexpected lease after claim: %+v", lease)
	}

	res, err := svc.Submit(context.Background(), protocol.Request{
		RID:    "move-1",
		Action: protocol.ActionActorMove,
		Args:   map[string]any{"position": map[string]any{"x": 10, "y": 5}},
	}, 200)
	if err != nil {
		t.Fatalf("Submit move failed: %v", err)
	}
	if !res.Completed || res.TaskID != "task-11-1" || res.Receipt == nil || res.Receipt.Status != "completed" {
		t.Fatalf("expected completed async task via bounded wait, got %+v", res)
	}

	// Duplicate submit with same RID + same payload hits WAL directly without hitting RCON again!
	callsBefore := tr.callCount
	dup, err := svc.Submit(context.Background(), protocol.Request{
		RID:    "move-1",
		Action: protocol.ActionActorMove,
		Args:   map[string]any{"position": map[string]any{"x": 10, "y": 5}},
	}, 200)
	if err != nil || !dup.Duplicate || !dup.Completed {
		t.Fatalf("expected WAL duplicate hit, got dup=%+v err=%v", dup, err)
	}
	if tr.callCount != callsBefore {
		t.Fatalf("duplicate completed request must not hit RCON again")
	}

	// Same RID with different payload MUST fail with Conflict!
	_, clashErr := svc.Submit(context.Background(), protocol.Request{
		RID:    "move-1",
		Action: protocol.ActionActorMove,
		Args:   map[string]any{"position": map[string]any{"x": 99, "y": 99}},
	}, 0)
	if exitcode.FromError(clashErr).ExitCode != exitcode.Conflict {
		t.Fatalf("expected Conflict on idempotency clash, got %v", clashErr)
	}
}

func TestServiceUncertainWriteAndReadOnlyResume(t *testing.T) {
	tr := &stubTransport{
		callFn: func(_ context.Context, req protocol.Request) (protocol.Response, error) {
			rpcErr := &protocol.RPCError{
				Code:    protocol.ErrUncertain,
				Message: "connection dropped after send",
				Effect:  protocol.EffectUnknown,
			}
			appErr := rpcErr.ToAppError()
			appErr.Cause = rpcErr
			return protocol.Response{}, appErr
		},
		readFn: func(_ context.Context, req protocol.Request) (protocol.Response, error) {
			return protocol.Response{
				Version: 1, RID: req.RID, OK: true, Tick: 99,
				Data: json.RawMessage(`{"found":false,"status":"not_happened"}`),
			}, nil
		},
	}

	svc := openTestService(t, tr)
	svc.SetLease("alpha", 1)

	_, err := svc.Submit(context.Background(), protocol.Request{
		RID:    "place-uncertain-1",
		Action: protocol.ActionActorPlace,
		Args:   map[string]any{"name": "wooden-chest"},
	}, 0)
	if exitcode.FromError(err).Code != protocol.ErrUncertain {
		t.Fatalf("expected ErrUncertain, got %v", err)
	}

	uncertain, err := svc.ListUncertain("alpha")
	if err != nil || len(uncertain) != 1 || uncertain[0].RequestID != "place-uncertain-1" {
		t.Fatalf("expected 1 uncertain WAL entry, got %+v err=%v", uncertain, err)
	}

	reconciled, err := svc.ResumeTask(context.Background(), "place-uncertain-1")
	if err != nil || reconciled.Outcome != ledger.OutcomeNotHappened {
		t.Fatalf("expected not_happened reconciliation, got %+v err=%v", reconciled, err)
	}

	remaining, err := svc.ListUncertain("alpha")
	if err != nil || len(remaining) != 0 {
		t.Fatalf("expected 0 uncertain entries after resume, got %+v err=%v", remaining, err)
	}
}
