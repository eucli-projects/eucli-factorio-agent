package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"eucli-factorio-agent/internal/ledger"
	"eucli-factorio-agent/internal/protocol"
)

func TestReservedCancelSlotPenetratesSaturatedInFlightWaiters(t *testing.T) {
	const maxInFlight = DefaultMaxInFlight // 8
	allEntered := make(chan struct{})
	releaseWaiters := make(chan struct{})
	var releaseOnce sync.Once
	releaseAll := func() { releaseOnce.Do(func() { close(releaseWaiters) }) }
	defer releaseAll()

	var enteredCount atomic.Int32
	var activeWaiters atomic.Int32
	var activeAtCancelEntry atomic.Int32
	var cancelled atomic.Bool

	tr := &stubTransport{
		callFn: func(_ context.Context, req protocol.Request) (protocol.Response, error) {
			if req.Action == protocol.ActionTaskCancel {
				activeAtCancelEntry.Store(activeWaiters.Load())
				cancelled.Store(true)
				return protocol.Response{
					Version: 1, RID: req.RID, OK: true, Tick: 200,
					Data: json.RawMessage(`{"actor_id":"alpha","cancelled":true}`),
				}, nil
			}
			return protocol.Response{Version: 1, RID: req.RID, OK: true, Tick: 200, Data: json.RawMessage(`{}`)}, nil
		},
		readFn: func(ctx context.Context, req protocol.Request) (protocol.Response, error) {
			if req.Action == protocol.ActionTaskStatus {
				activeWaiters.Add(1)
				defer activeWaiters.Add(-1)
				if enteredCount.Add(1) == maxInFlight {
					close(allEntered)
				}
				select {
				case <-releaseWaiters:
					return protocol.Response{
						Version: 1, RID: req.RID, OK: true, Tick: 201,
						Data: json.RawMessage(`{"task_id":"task-slow","actor_id":"alpha","action":"actor_move","status":"cancelled"}`),
					}, nil
				case <-ctx.Done():
					return protocol.Response{}, ctx.Err()
				}
			}
			return protocol.Response{Version: 1, RID: req.RID, OK: true, Tick: 200, Data: json.RawMessage(`{}`)}, nil
		},
	}

	srv := newTestServer(t, tr, ServerConfig{
		BoundActor:  "alpha",
		MaxInFlight: maxInFlight,
	})
	srv.svc.SetLease("alpha", 1)

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stdioDone := make(chan error, 1)
	go func() {
		stdioDone <- ServeStdio(ctx, srv, inR, outW, io.Discard)
		_ = outW.Close()
	}()

	// Collect responses by ID asynchronously.
	respCh := make(chan JSONRPCResponse, 32)
	go func() {
		sc := bufio.NewScanner(outR)
		sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for sc.Scan() {
			var r JSONRPCResponse
			if err := json.Unmarshal(sc.Bytes(), &r); err == nil {
				respCh <- r
			}
		}
		close(respCh)
	}()

	// 1. Fill all 8 normal in-flight slots with slow task_wait requests.
	for i := 1; i <= maxInFlight; i++ {
		line := fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"task_wait","arguments":{"task_id":"task-slow","wait_ms":10000}}}`+"\n", i)
		if _, err := io.WriteString(inW, line); err != nil {
			t.Fatal(err)
		}
	}

	// Wait deterministically until ALL 8 normal slots are actively blocked in Read(task_status).
	select {
	case <-allEntered:
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for %d waiters to enter Read (got %d)", maxInFlight, enteredCount.Load())
	}

	// 2. Send an extra normal request while all 8 execution slots are occupied; it queues
	// behind the saturated normal lane without stalling the reader.
	if _, err := io.WriteString(inW, `{"jsonrpc":"2.0","id":99,"method":"tools/call","params":{"name":"actor_list","arguments":{}}}`+"\n"); err != nil {
		t.Fatal(err)
	}

	// 3. Send task_cancel through the reserved priority lane while all 8 normal slots are
	// STILL unreleased. Because releaseWaiters is only closed AFTER response id=100 arrives,
	// receiving id=100 proves causally (independent of host CPU jitter) that the reserved
	// cancel lane bypassed both the saturated normal slots and the queued actor_list.
	if _, err := io.WriteString(inW, `{"jsonrpc":"2.0","id":100,"method":"tools/call","params":{"name":"task_cancel","arguments":{"reason":"urgent-stop"}}}`+"\n"); err != nil {
		t.Fatal(err)
	}

	var gotCancel bool
	var gotQueuedList bool
	received := 0
	deadline := time.After(5 * time.Second)
	for received < maxInFlight+2 {
		select {
		case r, ok := <-respCh:
			if !ok {
				t.Fatalf("response stream closed early after %d responses", received)
			}
			received++
			switch strings.TrimSpace(string(r.ID)) {
			case "100":
				gotCancel = true
				if gotQueuedList {
					t.Fatalf("queued normal actor_list completed before reserved task_cancel")
				}
				if got := activeAtCancelEntry.Load(); got != maxInFlight {
					t.Fatalf("expected all %d normal slots active when task_cancel entered transport, got %d", maxInFlight, got)
				}
				if got := activeWaiters.Load(); got != maxInFlight {
					t.Fatalf("expected all %d normal waiters still blocked when task_cancel returned, got %d", maxInFlight, got)
				}
				res := decodeToolCallResult(t, r)
				if res.IsError || !strings.Contains(res.Content[0].Text, `"cancelled":true`) {
					t.Fatalf("task_cancel failed: %+v", res)
				}
				// Now release the saturated normal waiters so they and queued id=99 drain cleanly.
				releaseAll()
			case "99":
				gotQueuedList = true
				if !gotCancel {
					t.Fatalf("queued normal actor_list bypassed saturated slots before task_cancel")
				}
				if res := decodeToolCallResult(t, r); res.IsError {
					t.Fatalf("queued actor_list failed after waiters drained: %+v", res)
				}
			}
		case <-deadline:
			t.Fatalf("timed out waiting for cancel + drained waiters (gotCancel=%v gotQueuedList=%v received=%d)", gotCancel, gotQueuedList, received)
		}
	}

	if !gotCancel || !gotQueuedList || !cancelled.Load() {
		t.Fatalf("expected cancel and queued actor_list to complete (gotCancel=%v gotQueuedList=%v)", gotCancel, gotQueuedList)
	}

	_ = inW.Close()
	if err := <-stdioDone; err != nil {
		t.Fatalf("ServeStdio shutdown error: %v", err)
	}
}

func TestStreamableHTTPReservedCancelSlotUnderSaturation(t *testing.T) {
	const maxInFlight = DefaultMaxInFlight // 8
	allEntered := make(chan struct{})
	releaseWaiters := make(chan struct{})
	var releaseOnce sync.Once
	releaseAll := func() { releaseOnce.Do(func() { close(releaseWaiters) }) }
	defer releaseAll()

	var enteredCount atomic.Int32
	var activeWaiters atomic.Int32
	var activeAtStopEntry atomic.Int32

	tr := &stubTransport{
		callFn: func(_ context.Context, req protocol.Request) (protocol.Response, error) {
			if req.Action == protocol.ActionEmergStop {
				activeAtStopEntry.Store(activeWaiters.Load())
				return protocol.Response{
					Version: 1, RID: req.RID, OK: true, Tick: 400,
					Data: json.RawMessage(`{"stopped":true}`),
				}, nil
			}
			return protocol.Response{Version: 1, RID: req.RID, OK: true, Tick: 400, Data: json.RawMessage(`{}`)}, nil
		},
		readFn: func(ctx context.Context, req protocol.Request) (protocol.Response, error) {
			if req.Action == protocol.ActionTaskStatus {
				activeWaiters.Add(1)
				defer activeWaiters.Add(-1)
				if enteredCount.Add(1) == maxInFlight {
					close(allEntered)
				}
				select {
				case <-releaseWaiters:
					return protocol.Response{
						Version: 1, RID: req.RID, OK: true, Tick: 401,
						Data: json.RawMessage(`{"task_id":"task-http-slow","actor_id":"alpha","action":"actor_move","status":"cancelled"}`),
					}, nil
				case <-ctx.Done():
					return protocol.Response{}, ctx.Err()
				}
			}
			return protocol.Response{Version: 1, RID: req.RID, OK: true, Tick: 400, Data: json.RawMessage(`{}`)}, nil
		},
	}

	srv := newTestServer(t, tr, ServerConfig{BoundActor: "alpha", MaxInFlight: maxInFlight})
	srv.svc.SetLease("alpha", 1)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pr, pw := io.Pipe()
	errCh := make(chan error, 1)
	go func() {
		errCh <- ServeHTTP(ctx, srv, HTTPConfig{ListenAddr: "127.0.0.1:0", ReadyWriter: pw})
		_ = pw.Close()
	}()
	readyLine, err := bufio.NewReader(pr).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	mcpURL := "http://" + strings.TrimPrefix(strings.TrimSpace(readyLine), ReadySignalPrefix) + "/mcp"
	client := &http.Client{Timeout: 5 * time.Second}

	var wg sync.WaitGroup
	for i := 1; i <= maxInFlight; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			body := fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"task_wait","arguments":{"task_id":"task-http-slow","wait_ms":10000}}}`, id)
			postMCP(t, client, mcpURL, "s1", body)
		}(i)
	}

	select {
	case <-allEntered:
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for %d HTTP waiters (got %d)", maxInFlight, enteredCount.Load())
	}

	// Send emergency_stop via actor_configure over HTTP while ALL 8 normal slots are
	// held on the unreleased releaseWaiters barrier. Completing the HTTP roundtrip before
	// releaseAll() causally proves non-blocking reserved-slot bypass without wall-clock flakes.
	stopResp, _ := postMCP(t, client, mcpURL, "s1", `{"jsonrpc":"2.0","id":999,"method":"tools/call","params":{"name":"actor_configure","arguments":{"op":"emergency_stop","reason":"http-panic"}}}`)
	res := decodeToolCallResult(t, stopResp)
	if res.IsError || !strings.Contains(res.Content[0].Text, `"stopped":true`) {
		t.Fatalf("HTTP emergency_stop failed: %+v", res)
	}
	if got := activeAtStopEntry.Load(); got != maxInFlight {
		t.Fatalf("expected all %d HTTP normal slots active at emergency_stop entry, got %d", maxInFlight, got)
	}
	if got := activeWaiters.Load(); got != maxInFlight {
		t.Fatalf("expected all %d HTTP normal waiters still blocked after emergency_stop returned, got %d", maxInFlight, got)
	}

	releaseAll()
	wg.Wait()
	cancel()
	if err := <-errCh; err != nil {
		t.Fatalf("ServeHTTP shutdown error: %v", err)
	}
}

func TestLockedActorLeaseIsolation(t *testing.T) {
	tr := &stubTransport{
		callFn: func(_ context.Context, req protocol.Request) (protocol.Response, error) {
			return protocol.Response{
				Version: 1, RID: req.RID, OK: true, Tick: 10,
				Data: json.RawMessage(`{"actor_id":"` + req.ActorID + `","epoch":1}`),
			}, nil
		},
	}

	srv := newTestServer(t, tr, ServerConfig{
		BoundActor: "alpha",
		LockActor:  true,
	})
	srv.svc.SetLease("alpha", 1)

	// Allowed: implicit default actor and explicit bound actor "alpha".
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{name: "actor_claim", args: map[string]any{}},
		{name: "actor_place", args: map[string]any{"name": "wooden-chest", "position": map[string]any{"x": 1, "y": 1}}},
		{name: "actor_place", args: map[string]any{"actor_id": "alpha", "name": "wooden-chest", "position": map[string]any{"x": 2, "y": 1}}},
		{name: "actor_say", args: map[string]any{"message": "bound actor hello"}},
		{name: "actor_say", args: map[string]any{"actor_id": "alpha", "message": "explicit bound hello"}},
		{name: "task_cancel", args: map[string]any{"actor_id": "alpha", "reason": "self"}},
	} {
		resp := callToolDirect(t, srv, tc.name, tc.args)
		res := decodeToolCallResult(t, resp)
		if res.IsError {
			t.Fatalf("bound actor tool %s unexpectedly failed: %+v", tc.name, res)
		}
	}

	callsBefore := tr.callsCount()

	// Forbidden: attempting to control foreign actor "beta" MUST be rejected BEFORE hitting RCON!
	forbidden := []struct {
		name string
		args map[string]any
	}{
		{name: "actor_claim", args: map[string]any{"actor_id": "beta"}},
		{name: "actor_move", args: map[string]any{"actor_id": "beta", "x": 5, "y": 5}},
		{name: "actor_mine", args: map[string]any{"actor_id": "beta", "position": map[string]any{"x": 1, "y": 1}}},
		{name: "actor_craft", args: map[string]any{"actor_id": "beta", "recipe": "iron-gear-wheel", "count": 1}},
		{name: "actor_place", args: map[string]any{"actor_id": "beta", "name": "wooden-chest", "position": map[string]any{"x": 1, "y": 1}}},
		{name: "actor_transfer", args: map[string]any{"actor_id": "beta", "op": "put", "item": "iron-plate", "count": 1, "unit_number": 9}},
		{name: "actor_configure", args: map[string]any{"actor_id": "beta", "op": "rotate", "unit_number": 9}},
		{name: "actor_say", args: map[string]any{"actor_id": "beta", "message": "spoofed message"}},
		{name: "task_cancel", args: map[string]any{"actor_id": "beta", "reason": "hijack"}},
		{name: "blueprint_plan", args: map[string]any{"actor_id": "beta", "op": "place_ghosts", "position": map[string]any{"x": 0, "y": 0}}},
	}
	for _, tc := range forbidden {
		resp := callToolDirect(t, srv, tc.name, tc.args)
		env := decodeErrorEnvelope(t, decodeToolCallResult(t, resp))
		if env.Error.Code != protocol.ErrUnauthorized {
			t.Fatalf("tool %s for foreign actor beta: got code=%q want=%q", tc.name, env.Error.Code, protocol.ErrUnauthorized)
		}
		if env.Error.Effect != string(protocol.EffectNotHappened) {
			t.Fatalf("tool %s for foreign actor beta: got effect=%q want=%q", tc.name, env.Error.Effect, protocol.EffectNotHappened)
		}
		if env.Error.Retriable {
			t.Fatalf("tool %s for foreign actor beta must not be retriable", tc.name)
		}
	}

	if tr.callsCount() != callsBefore {
		t.Fatalf("forbidden foreign actor calls must never reach RCON transport (before=%d after=%d)", callsBefore, tr.callsCount())
	}
}

func TestUncertainDisconnectAndReadOnlyTaskResume(t *testing.T) {
	var mu sync.Mutex
	statusByRID := map[string]string{
		"req-uncertain-miss": `{"found":false,"status":"not_happened"}`,
		"req-uncertain-done": `{"found":true,"task_id":"task-55","rid":"req-uncertain-done","actor_id":"alpha","action":"actor_place","status":"completed","result":{"unit_number":55}}`,
	}

	tr := &stubTransport{
		callFn: func(_ context.Context, req protocol.Request) (protocol.Response, error) {
			rpcErr := &protocol.RPCError{
				Code:    protocol.ErrUncertain,
				Message: "RCON socket dropped after send",
				Effect:  protocol.EffectUnknown,
			}
			appErr := rpcErr.ToAppError()
			appErr.Cause = rpcErr
			return protocol.Response{}, appErr
		},
		readFn: func(_ context.Context, req protocol.Request) (protocol.Response, error) {
			mu.Lock()
			defer mu.Unlock()
			rid, _ := req.Args["rid"].(string)
			payload := statusByRID[rid]
			return protocol.Response{Version: 1, RID: req.RID, OK: true, Tick: 300, Data: json.RawMessage(payload)}, nil
		},
	}

	srv := newTestServer(t, tr, ServerConfig{BoundActor: "alpha"})
	srv.svc.SetLease("alpha", 1)

	// 1. Two disconnected writes land in WAL as StateUncertain.
	for _, rid := range []string{"req-uncertain-miss", "req-uncertain-done"} {
		resp := callToolDirect(t, srv, "actor_place", map[string]any{
			"name":       "wooden-chest",
			"position":   map[string]any{"x": 3, "y": 4},
			"request_id": rid,
		})
		env := decodeErrorEnvelope(t, decodeToolCallResult(t, resp))
		if env.Error.Code != protocol.ErrUncertain || env.Error.Effect != string(protocol.EffectUnknown) {
			t.Fatalf("expected UNCERTAIN/unknown error for %s, got %+v", rid, env)
		}
	}

	callsBeforeResume := tr.callsCount()

	// 2. task_resume without request_id lists both uncertain records.
	listResp := callToolDirect(t, srv, "task_resume", map[string]any{})
	listRes := decodeToolCallResult(t, listResp)
	if listRes.IsError || !strings.Contains(listRes.Content[0].Text, `"count":2`) {
		t.Fatalf("expected 2 uncertain WAL entries, got %+v", listRes)
	}

	// 3. Reconcile req-uncertain-miss -> not_happened (strictly read-only!).
	rec1 := decodeToolCallResult(t, callToolDirect(t, srv, "task_resume", map[string]any{"request_id": "req-uncertain-miss"}))
	if rec1.IsError || !strings.Contains(rec1.Content[0].Text, string(ledger.OutcomeNotHappened)) {
		t.Fatalf("expected not_happened reconciliation, got %+v", rec1)
	}

	// 4. Reconcile req-uncertain-done -> completed (strictly read-only!).
	rec2 := decodeToolCallResult(t, callToolDirect(t, srv, "task_resume", map[string]any{"request_id": "req-uncertain-done"}))
	if rec2.IsError || !strings.Contains(rec2.Content[0].Text, string(ledger.OutcomeCompleted)) {
		t.Fatalf("expected completed reconciliation, got %+v", rec2)
	}

	// Critical safety invariant: task_resume MUST NEVER invoke transport.Call!
	if tr.callsCount() != callsBeforeResume {
		t.Fatalf("task_resume must be strictly read-only and never invoke transport.Call (before=%d after=%d)", callsBeforeResume, tr.callsCount())
	}
	if tr.readsCount() < 2 {
		t.Fatalf("expected at least 2 read-only task_status probes, got %d", tr.readsCount())
	}

	// 5. After reconciliation, no uncertain WAL entries remain.
	afterList := decodeToolCallResult(t, callToolDirect(t, srv, "task_resume", map[string]any{}))
	if afterList.IsError || !strings.Contains(afterList.Content[0].Text, `"count":0`) {
		t.Fatalf("expected 0 uncertain entries after full reconciliation, got %+v", afterList)
	}
}

func callToolDirect(t *testing.T, srv *Server, name string, args map[string]any) JSONRPCResponse {
	t.Helper()
	params, err := json.Marshal(ToolCallParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	resp, ok := srv.ExecuteWithLane(context.Background(), JSONRPCRequest{
		JSONRPC: JSONRPCVersion,
		ID:      json.RawMessage(`1`),
		Method:  "tools/call",
		Params:  params,
	})
	if !ok {
		t.Fatal("expected response for request with ID")
	}
	return resp
}

func TestNormalQueueOverflowReturnsRateLimitedWhileCancelStillPenetrates(t *testing.T) {
	srv := newTestServer(t, &stubTransport{
		callFn: func(_ context.Context, req protocol.Request) (protocol.Response, error) {
			return protocol.Response{Version: 1, RID: req.RID, OK: true, Tick: 99, Data: json.RawMessage(`{"cancelled":true}`)}, nil
		},
	}, ServerConfig{BoundActor: "alpha", MaxInFlight: 1})
	srv.svc.SetLease("alpha", 1)

	// Fill entire normal queue capacity (MaxInFlight*4 = 4).
	releases := make([]func(), 0, 4)
	for i := 0; i < 4; i++ {
		rel, sat := srv.AdmitNormalQueue()
		if sat {
			t.Fatalf("slot %d unexpectedly saturated", i)
		}
		releases = append(releases, rel)
	}
	defer func() {
		for _, rel := range releases {
			rel()
		}
	}()

	// Next normal tool call MUST immediately fail fast with retriable RATE_LIMITED.
	rateResp := callToolDirect(t, srv, "actor_list", map[string]any{})
	env := decodeErrorEnvelope(t, decodeToolCallResult(t, rateResp))
	if env.Error.Code != protocol.ErrRateLimited || !env.Error.Retriable || env.Error.Effect != string(protocol.EffectNotHappened) {
		t.Fatalf("expected retriable RATE_LIMITED on full queue, got %+v", env)
	}

	// Meanwhile task_cancel MUST bypass normal queue & exec semaphores completely!
	cancelResp := callToolDirect(t, srv, "task_cancel", map[string]any{"reason": "bypass-queue"})
	if res := decodeToolCallResult(t, cancelResp); res.IsError || !strings.Contains(res.Content[0].Text, `"cancelled":true`) {
		t.Fatalf("task_cancel must bypass saturated normal queue: %+v", res)
	}
}
