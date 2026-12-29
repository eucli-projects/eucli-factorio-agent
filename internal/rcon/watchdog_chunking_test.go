package rcon

import (
	"context"
	"encoding/json"
	"runtime"
	"strings"
	"testing"
	"time"

	"eucli-factorio-agent/internal/protocol"
)

func TestClientBidirectionalUTF8Chunking(t *testing.T) {
	srv, err := startMockRCONServer(mockBehavior{
		password:          "test-rcon-pass",
		downlinkThreshold: 96,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	client, err := NewClient(Config{
		Host:           srv.host,
		Port:           srv.port,
		Password:       "test-rcon-pass",
		ChunkThreshold: 120,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()

	bigNote := strings.Repeat("蓝图规划-中文多字节🐉🚀-", 35)
	resp, err := client.Call(context.Background(), protocol.Request{
		RID:     "chunk-bidir-1",
		ActorID: "eng-1",
		Epoch:   2,
		Action:  protocol.ActionBlueprintPlan,
		Args:    map[string]any{"blueprint_note": bigNote},
	})
	if err != nil {
		t.Fatalf("bidirectional chunked Call failed: %v", err)
	}
	if !resp.OK || resp.RID != "chunk-bidir-1" {
		t.Fatalf("unexpected chunked resp: %+v", resp)
	}

	var decoded struct {
		EchoAction string         `json:"echo_action"`
		Args       map[string]any `json:"args"`
	}
	if err := json.Unmarshal(resp.Data, &decoded); err != nil {
		t.Fatalf("failed decoding reassembled JSON: %v (raw=%s)", err, string(resp.Data))
	}
	if decoded.Args["blueprint_note"] != bigNote {
		t.Fatalf("chunked UTF-8 payload corrupted: got len=%d want len=%d", len(decoded.Args["blueprint_note"].(string)), len(bigNote))
	}

	cmds := srv.RecordedCommands()
	var sawPut, sawCommit, sawGet bool
	for _, c := range cmds {
		if strings.Contains(c, `"action":"chunk_put"`) {
			sawPut = true
		}
		if strings.Contains(c, `"action":"chunk_commit"`) {
			sawCommit = true
		}
		if strings.Contains(c, `"action":"chunk_get"`) {
			sawGet = true
		}
	}
	if !sawPut || !sawCommit || !sawGet {
		t.Fatalf("expected chunk_put=%v chunk_commit=%v chunk_get=%v to all be true", sawPut, sawCommit, sawGet)
	}
}

func TestClientIdleTimeoutPausedDuringInFlightAndClosesWhenIdle(t *testing.T) {
	inFlightStarted := make(chan struct{})
	inFlightRelease := make(chan struct{})

	srv, err := startMockRCONServer(mockBehavior{
		password: "test-rcon-pass",
		onCommand: func(_ int, cmd string) (string, bool) {
			if strings.Contains(cmd, `"rid":"long-inflight"`) {
				close(inFlightStarted)
				<-inFlightRelease
				return frameResp(okResp("long-inflight", map[string]any{"done": true})), true
			}
			return "", false
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	client, err := NewClient(Config{
		Host:        srv.host,
		Port:        srv.port,
		Password:    "test-rcon-pass",
		IdleTimeout: 80 * time.Millisecond,
		RPCTimeout:  5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()

	// Start an in-flight RPC that runs longer than IdleTimeout (80ms) -> MUST NOT be severed!
	errCh := make(chan error, 1)
	go func() {
		_, callErr := client.Call(context.Background(), protocol.Request{
			RID:    "long-inflight",
			Action: protocol.ActionPing,
		})
		errCh <- callErr
	}()

	<-inFlightStarted
	waitTimer := time.NewTimer(160 * time.Millisecond)
	<-waitTimer.C
	close(inFlightRelease)

	if err := <-errCh; err != nil {
		t.Fatalf("in-flight RPC was wrongly interrupted by idle timeout: %v", err)
	}
	if srv.ConnectionCount() != 1 {
		t.Fatalf("expected 1 connection during in-flight RPC, got %d", srv.ConnectionCount())
	}

	// Sit idle past IdleTimeout -> connection closes, next Ping transparently reconnects.
	idleWait := time.NewTimer(180 * time.Millisecond)
	<-idleWait.C
	if err := client.Ping(context.Background()); err != nil {
		t.Fatalf("Ping after idle disconnect failed to reconnect: %v", err)
	}
	if srv.ConnectionCount() < 2 {
		t.Fatalf("expected transparent reconnect after IdleTimeout (>=2 conns), got %d", srv.ConnectionCount())
	}
}

func TestClientStartHeartbeatTicksAndStopsWithoutLeak(t *testing.T) {
	hbReceived := make(chan struct{}, 10)
	srv, err := startMockRCONServer(mockBehavior{
		password: "test-rcon-pass",
		onCommand: func(_ int, cmd string) (string, bool) {
			if strings.Contains(cmd, `"action":"heartbeat"`) {
				select {
				case hbReceived <- struct{}{}:
				default:
				}
			}
			return "", false
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	baseGoroutines := runtime.NumGoroutine()

	client, err := NewClient(Config{
		Host:            srv.host,
		Port:            srv.port,
		Password:        "test-rcon-pass",
		HeartbeatPeriod: 25 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}

	hbCtx, cancel := context.WithCancel(context.Background())
	handle, err := client.StartHeartbeat(hbCtx, "eng-alpha", 7)
	if err != nil {
		cancel()
		_ = client.Close()
		t.Fatalf("StartHeartbeat failed: %v", err)
	}

	// Because the heartbeat loop is sequential, receiving tick #3 on the server guarantees
	// ticks #1 and #2 have fully completed end-to-end on the client (SentCount >= 2).
	for i := 0; i < 3; i++ {
		select {
		case <-hbReceived:
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for heartbeat tick #%d", i+1)
		}
	}

	cmds := srv.RecordedCommands()
	foundMeta := false
	for _, c := range cmds {
		if strings.Contains(c, `"action":"heartbeat"`) && strings.Contains(c, `"actor_id":"eng-alpha"`) && strings.Contains(c, `"epoch":7`) {
			foundMeta = true
			break
		}
	}
	if !foundMeta {
		t.Fatalf("expected heartbeat with actor_id=eng-alpha and epoch=7, got %v", cmds)
	}

	// Context cancellation MUST stop heartbeat cleanly.
	cancel()
	select {
	case <-handle.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("heartbeat goroutine did not exit after context cancel")
	}
	handle.Stop() // idempotent stop
	if handle.Stats().SentCount < 2 {
		t.Fatalf("expected >=2 sent heartbeats in stats, got %+v", handle.Stats())
	}

	// Client.Close MUST stop any active heartbeat immediately.
	handle2, err := client.StartHeartbeat(context.Background(), "eng-beta", 9)
	if err != nil {
		t.Fatalf("second StartHeartbeat failed: %v", err)
	}
	if err := client.Close(); err != nil {
		t.Fatalf("Client.Close failed: %v", err)
	}
	select {
	case <-handle2.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("heartbeat goroutine did not exit on Client.Close")
	}

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if runtime.NumGoroutine() <= baseGoroutines+2 {
			break
		}
		runtime.Gosched()
	}
	if after := runtime.NumGoroutine(); after > baseGoroutines+2 {
		t.Fatalf("suspected goroutine leak: before=%d after=%d", baseGoroutines, after)
	}
}
