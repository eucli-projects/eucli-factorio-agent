package rcon

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"eucli-factorio-agent/internal/exitcode"
	"eucli-factorio-agent/internal/protocol"
)

func TestNewClientRejectsNonLoopbackByDefault(t *testing.T) {
	for _, host := range []string{"192.168.1.50", "example.com", "10.0.0.5", "8.8.8.8"} {
		_, err := NewClient(Config{
			Host:     host,
			Port:     27015,
			Password: "test-rcon-pass",
		})
		if err == nil {
			t.Fatalf("expected non-loopback host %q to fail when AllowRemote=false", host)
		}
		if exitcode.FromError(err).ExitCode != exitcode.InvalidArgument {
			t.Fatalf("expected InvalidArgument for %q, got %v", host, err)
		}
	}

	// Explicit AllowRemote=true must allow remote host configuration.
	c, err := NewClient(Config{
		Host:        "192.168.1.50",
		Port:        27015,
		Password:    "test-rcon-pass",
		AllowRemote: true,
	})
	if err != nil {
		t.Fatalf("expected AllowRemote=true to succeed, got %v", err)
	}
	_ = c.Close()

	// Loopback hosts succeed without AllowRemote.
	for _, host := range []string{"127.0.0.1", "localhost", "::1"} {
		lc, err := NewClient(Config{
			Host:     host,
			Port:     27015,
			Password: "test-rcon-pass",
		})
		if err != nil {
			t.Fatalf("expected loopback host %q to succeed, got %v", host, err)
		}
		_ = lc.Close()
	}
}

func TestClientFragmentedUTF8AndConsoleNoiseAndAuthLeadingEmpty(t *testing.T) {
	srv, err := startMockRCONServer(mockBehavior{
		password:         "test-rcon-pass",
		sendAuthEmptyPre: true,
		fragmentBytes:    3,
		consoleNoisePre:  "[ModX] Loading debug tick=99\nAnother unrelated console print",
		consoleNoisePost: "Trailing server notice: saving map",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	client, err := NewClient(Config{
		Host:     srv.host,
		Port:     srv.port,
		Password: "test-rcon-pass",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()

	ctx := context.Background()
	if err := client.Ping(ctx); err != nil {
		t.Fatalf("Ping failed: %v", err)
	}

	resp, err := client.Call(ctx, protocol.Request{
		RID:     "req-utf8-1",
		ActorID: "eng-1",
		Epoch:   3,
		Action:  protocol.ActionWorldAnnotate,
		Args:    map[string]any{"label": "主基地铁板产线 🐉 Нефть"},
	})
	if err != nil {
		t.Fatalf("Call failed: %v", err)
	}
	if !resp.OK || resp.RID != "req-utf8-1" {
		t.Fatalf("unexpected resp: %+v", resp)
	}
	if !strings.Contains(string(resp.Data), "主基地铁板产线 🐉 Нефть") {
		t.Fatalf("expected UTF-8 payload preserved, got %s", string(resp.Data))
	}
}

func TestClientAuthFailureAndUnreachableBeforeSend(t *testing.T) {
	srv, err := startMockRCONServer(mockBehavior{
		password:         "correct-pass",
		sendAuthEmptyPre: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	badAuthClient, err := NewClient(Config{
		Host:     srv.host,
		Port:     srv.port,
		Password: "wrong-password",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = badAuthClient.Close() }()

	err = badAuthClient.Ping(context.Background())
	if err == nil {
		t.Fatal("expected authentication error for wrong password")
	}
	var rpcErr *protocol.RPCError
	if !errors.As(err, &rpcErr) || rpcErr.Code != protocol.ErrUnauthorized || rpcErr.Effect != protocol.EffectNotHappened {
		t.Fatalf("expected UNAUTHORIZED (not_happened), got %v", err)
	}
	if srv.ConnectionCount() != 1 {
		t.Fatalf("auth failure must not retry connection, got %d connections", srv.ConnectionCount())
	}

	// Closed local port -> write Call MUST return ErrRCONUnreachable with EffectNotHappened (NOT ErrUncertain).
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadPort := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	deadClient, err := NewClient(Config{
		Host:           "127.0.0.1",
		Port:           deadPort,
		Password:       "test-rcon-pass",
		ConnectTimeout: 300 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = deadClient.Close() }()

	_, err = deadClient.Call(context.Background(), protocol.Request{
		RID:    "write-dead-1",
		Action: protocol.ActionActorPlace,
	})
	if err == nil {
		t.Fatal("expected unreachable error on closed port")
	}
	if !errors.As(err, &rpcErr) || rpcErr.Code != protocol.ErrRCONUnreachable || rpcErr.Effect != protocol.EffectNotHappened {
		t.Fatalf("expected RCON_UNREACHABLE (not_happened) before send, got %v", err)
	}
}

func TestClientMultiPacketSentinelMode(t *testing.T) {
	srv, err := startMockRCONServer(mockBehavior{
		password:         "test-rcon-pass",
		sendAuthEmptyPre: true,
		multiPacketChunk: 37,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	client, err := NewClient(Config{
		Host:        srv.host,
		Port:        srv.port,
		Password:    "test-rcon-pass",
		MultiPacket: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()

	resp, err := client.Read(context.Background(), protocol.Request{
		RID:    "req-multi-1",
		Action: protocol.ActionWorldOverview,
		Args:   map[string]any{"note": strings.Repeat("中文多包测试🚀", 10)},
	})
	if err != nil {
		t.Fatalf("multi-packet Read failed: %v", err)
	}
	if !resp.OK || !strings.Contains(string(resp.Data), "中文多包测试🚀") {
		t.Fatalf("unexpected multi-packet response: %+v data=%s", resp, string(resp.Data))
	}
}

func TestClientPacketIDMatchingIgnoresStaleAndLateTimeoutPackets(t *testing.T) {
	releaseLate := make(chan struct{})
	srv, err := startMockRCONServer(mockBehavior{
		password:      "test-rcon-pass",
		injectStaleID: 999999, // unsolicited wrong packet ID sent before every real reply
		onCommand: func(_ int, cmd string) (string, bool) {
			if strings.Contains(cmd, `"rid":"slow-timeout-1"`) {
				<-releaseLate
				return frameResp(okResp("slow-timeout-1", map[string]any{"late": true})), true
			}
			return "", false
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	client, err := NewClient(Config{
		Host:       srv.host,
		Port:       srv.port,
		Password:   "test-rcon-pass",
		RPCTimeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()

	// Request #1 times out on caller context while server still holds its reply.
	shortCtx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	_, err = client.Read(shortCtx, protocol.Request{
		RID:    "slow-timeout-1",
		Action: protocol.ActionWorldOverview,
	})
	if err == nil {
		t.Fatal("expected timeout error for slow-timeout-1")
	}

	// Release request #1's late reply on the exact same persistent TCP connection.
	close(releaseLate)

	// Subsequent requests MUST ignore both the late reply (old Packet ID) and injected stale ID 999999.
	for i := 0; i < 3; i++ {
		resp, err := client.Read(context.Background(), protocol.Request{
			RID:    "fresh-after-late",
			Action: protocol.ActionWorldOverview,
		})
		if err != nil || !resp.OK || resp.RID != "fresh-after-late" {
			t.Fatalf("iteration %d failed after late packet: resp=%+v err=%v", i, resp, err)
		}
	}
}

func TestClientDualLaneIsolationSlowReadDoesNotBlockCancel(t *testing.T) {
	readStarted := make(chan struct{})
	releaseRead := make(chan struct{})
	var cancelDone atomic.Bool

	srv, err := startMockRCONServer(mockBehavior{
		password: "test-rcon-pass",
		onCommand: func(_ int, cmd string) (string, bool) {
			if strings.Contains(cmd, `"action":"world_observe"`) {
				close(readStarted)
				<-releaseRead
				return frameResp(okResp("slow-read-1", map[string]any{"entities": []string{"miner-1"}})), true
			}
			if strings.Contains(cmd, `"action":"task_cancel"`) {
				cancelDone.Store(true)
				return frameResp(okResp("urgent-cancel-1", map[string]any{"cancelled": true})), true
			}
			return "", false
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	client, err := NewClient(Config{
		Host:       srv.host,
		Port:       srv.port,
		Password:   "test-rcon-pass",
		RPCTimeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()

	readErrCh := make(chan error, 1)
	go func() {
		_, rerr := client.Read(context.Background(), protocol.Request{
			RID:    "slow-read-1",
			Action: protocol.ActionWorldObserve,
		})
		readErrCh <- rerr
	}()

	// Wait until the auxiliary lane is actively blocked inside the slow world_observe query.
	<-readStarted

	// Urgent task_cancel on primary lane MUST complete immediately without waiting for slow Read!
	cancelResp, err := client.Call(context.Background(), protocol.Request{
		RID:     "urgent-cancel-1",
		ActorID: "eng-1",
		Epoch:   1,
		Action:  protocol.ActionTaskCancel,
		Args:    map[string]any{"task_id": "t-1"},
	})
	if err != nil {
		close(releaseRead)
		t.Fatalf("urgent task_cancel blocked or failed: %v", err)
	}
	if !cancelResp.OK || !cancelDone.Load() {
		close(releaseRead)
		t.Fatalf("unexpected cancel response: %+v", cancelResp)
	}

	close(releaseRead)
	if err := <-readErrCh; err != nil {
		t.Fatalf("slow Read failed after unblock: %v", err)
	}
	if srv.ConnectionCount() < 2 {
		t.Fatalf("expected at least 2 distinct TCP connections for dual lanes, got %d", srv.ConnectionCount())
	}
}

func TestClientDisconnectRetryPolicyReadIdempotentVsWriteUncertain(t *testing.T) {
	var readCmds []string
	var idempCmds []string
	var writeCount atomic.Int32
	var mu sync.Mutex

	srv, err := startMockRCONServer(mockBehavior{
		password: "test-rcon-pass",
		dropAfterRecvOn: func(_ int, cmd string) bool {
			if strings.Contains(cmd, `"action":"world_overview"`) {
				mu.Lock()
				readCmds = append(readCmds, cmd)
				n := len(readCmds)
				mu.Unlock()
				return n == 1
			}
			if strings.Contains(cmd, `"action":"task_status"`) {
				mu.Lock()
				idempCmds = append(idempCmds, cmd)
				n := len(idempCmds)
				mu.Unlock()
				return n == 1
			}
			if strings.Contains(cmd, `"action":"actor_place"`) {
				writeCount.Add(1)
				return true
			}
			return false
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	client, err := NewClient(Config{
		Host:     srv.host,
		Port:     srv.port,
		Password: "test-rcon-pass",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()

	// 1. Read() disconnects on attempt 1 -> MUST reconnect and retry once with EXACT SAME rid!
	readResp, err := client.Read(context.Background(), protocol.Request{
		RID:    "read-retry-42",
		Action: protocol.ActionWorldOverview,
	})
	if err != nil || !readResp.OK || readResp.RID != "read-retry-42" {
		t.Fatalf("Read should recover on disconnect retry: resp=%+v err=%v", readResp, err)
	}
	mu.Lock()
	if len(readCmds) != 2 || readCmds[0] != readCmds[1] {
		mu.Unlock()
		t.Fatalf("expected 2 identical retried read commands with same rid, got %v", readCmds)
	}
	mu.Unlock()

	// 2. Idempotent Call(task_status) with rid -> MUST reconnect and retry once with EXACT SAME rid!
	statusResp, err := client.Call(context.Background(), protocol.Request{
		RID:    "idemp-status-7",
		Action: protocol.ActionTaskStatus,
		Args:   map[string]any{"task_id": "t-7"},
	})
	if err != nil || !statusResp.OK || statusResp.RID != "idemp-status-7" {
		t.Fatalf("idempotent Call(task_status) should recover on disconnect: resp=%+v err=%v", statusResp, err)
	}
	mu.Lock()
	if len(idempCmds) != 2 || idempCmds[0] != idempCmds[1] {
		mu.Unlock()
		t.Fatalf("expected 2 identical retried idempotent commands, got %v", idempCmds)
	}
	mu.Unlock()

	// 3. Write Call(actor_place) disconnects AFTER send -> MUST return ErrUncertain (EffectUnknown) and NEVER replay!
	_, err = client.Call(context.Background(), protocol.Request{
		RID:     "write-once-99",
		ActorID: "eng-1",
		Epoch:   1,
		Action:  protocol.ActionActorPlace,
		Args:    map[string]any{"entity": "stone-furnace", "x": 10, "y": 5},
	})
	if err == nil {
		t.Fatal("expected ErrUncertain error when write disconnects after send")
	}
	var rpcErr *protocol.RPCError
	if !errors.As(err, &rpcErr) || rpcErr.Code != protocol.ErrUncertain || rpcErr.Effect != protocol.EffectUnknown {
		t.Fatalf("expected UNCERTAIN (unknown), got %v", err)
	}
	if exitcode.FromError(err).ExitCode != exitcode.Conflict {
		t.Fatalf("expected Conflict exit code for ErrUncertain, got %d", exitcode.FromError(err).ExitCode)
	}
	if writeCount.Load() != 1 {
		t.Fatalf("write operation MUST NEVER be replayed on post-send disconnect; server saw %d writes", writeCount.Load())
	}
}
