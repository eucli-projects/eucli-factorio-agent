package main

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestWriteServerSettingsContract(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "server-settings.json")
	if err := writeServerSettings(path, ""); err != nil {
		t.Fatalf("writeServerSettings failed: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read server settings: %v", err)
	}
	var cfg struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Visibility  struct {
			Public bool `json:"public"`
			LAN    bool `json:"lan"`
		} `json:"visibility"`
		RequireUserVerification bool   `json:"require_user_verification"`
		AutoPause               bool   `json:"auto_pause"`
		AutosaveInterval        int    `json:"autosave_interval"`
		AllowCommands           string `json:"allow_commands"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("unmarshal server settings: %v", err)
	}
	if cfg.Name != "eucli-factorio-agent-e2e" || cfg.Description == "" {
		t.Fatalf("unexpected server name/description: name=%q desc=%q", cfg.Name, cfg.Description)
	}
	if cfg.Visibility.Public || cfg.Visibility.LAN {
		t.Fatalf("visibility must disable public and lan: %+v", cfg.Visibility)
	}
	if cfg.RequireUserVerification {
		t.Fatal("require_user_verification must be false")
	}
	if cfg.AutoPause {
		t.Fatal("auto_pause must be false so ticks advance without human players")
	}
	if cfg.AutosaveInterval != 0 {
		t.Fatalf("autosave_interval must be 0, got %d", cfg.AutosaveInterval)
	}
	if cfg.AllowCommands != "admins-only" {
		t.Fatalf("allow_commands must be admins-only, got %q", cfg.AllowCommands)
	}

	// Verify merging from Factorio data/server-settings.example.json preserves extra engine keys.
	readDir := filepath.Join(tmp, "data")
	if err := os.MkdirAll(readDir, 0o755); err != nil {
		t.Fatal(err)
	}
	example := `{"name":"default","description":"desc","future_factorio_21_key":true,"auto_pause":true}`
	if err := os.WriteFile(filepath.Join(readDir, "server-settings.example.json"), []byte(example), 0o644); err != nil {
		t.Fatal(err)
	}
	mergedPath := filepath.Join(tmp, "merged-settings.json")
	if err := writeServerSettings(mergedPath, readDir); err != nil {
		t.Fatalf("writeServerSettings merged failed: %v", err)
	}
	mergedRaw, err := os.ReadFile(mergedPath)
	if err != nil {
		t.Fatal(err)
	}
	var merged map[string]any
	if err := json.Unmarshal(mergedRaw, &merged); err != nil {
		t.Fatal(err)
	}
	if merged["future_factorio_21_key"] != true {
		t.Fatalf("expected extra key from server-settings.example.json to be preserved, got %+v", merged)
	}
	if merged["auto_pause"] != false {
		t.Fatalf("expected auto_pause override to false, got %v", merged["auto_pause"])
	}
}

func TestLuaSliceDecodesEmptyObjectAndArray(t *testing.T) {
	var emptyPayload struct {
		Candidates luaSlice[buildableCandidate] `json:"candidates"`
	}
	if err := json.Unmarshal([]byte(`{"candidates":{}}`), &emptyPayload); err != nil {
		t.Fatalf("empty Lua table {} must decode cleanly: %v", err)
	}
	if len(emptyPayload.Candidates) != 0 {
		t.Fatalf("expected 0 candidates, got %d", len(emptyPayload.Candidates))
	}

	var filledPayload struct {
		Candidates luaSlice[buildableCandidate] `json:"candidates"`
	}
	if err := json.Unmarshal([]byte(`{"candidates":[{"center":{"x":4,"y":-2},"distance":4.5}]}`), &filledPayload); err != nil {
		t.Fatalf("array payload decode failed: %v", err)
	}
	if len(filledPayload.Candidates) != 1 || filledPayload.Candidates[0].Center.X != 4 {
		t.Fatalf("unexpected decoded candidates: %+v", filledPayload.Candidates)
	}
}

func TestManagedProcessStopAfterExitDoesNotDeadlock(t *testing.T) {
	cmd := exec.Command("go", "version")
	proc, err := startManagedProcess(cmd)
	if err != nil {
		t.Fatalf("startManagedProcess: %v", err)
	}
	// First observer consumes exit completion via Done().
	select {
	case <-proc.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for short child process")
	}
	// Subsequent Stop() calls must return immediately without blocking.
	done := make(chan struct{})
	go func() {
		_ = proc.Stop()
		_ = proc.Stop()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("managedProcess.Stop deadlocked after process already exited")
	}
}

func TestEncodeSampleBlueprintValidFormat(t *testing.T) {
	bp, err := encodeSampleBlueprint()
	if err != nil {
		t.Fatalf("encodeSampleBlueprint failed: %v", err)
	}
	if !strings.HasPrefix(bp, "0") {
		t.Fatalf("expected version prefix '0', got %q", bp)
	}
	compressed, err := base64.StdEncoding.DecodeString(bp[1:])
	if err != nil {
		t.Fatalf("base64 decode failed: %v", err)
	}
	zr, err := zlib.NewReader(bytes.NewReader(compressed))
	if err != nil {
		t.Fatalf("zlib open failed: %v", err)
	}
	defer func() { _ = zr.Close() }()
	inflated, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("zlib read failed: %v", err)
	}
	var parsed struct {
		Blueprint struct {
			Entities []struct {
				Name string `json:"name"`
			} `json:"entities"`
		} `json:"blueprint"`
	}
	if err := json.Unmarshal(inflated, &parsed); err != nil {
		t.Fatalf("json unmarshal failed: %v", err)
	}
	if len(parsed.Blueprint.Entities) != 1 || parsed.Blueprint.Entities[0].Name != "stone-furnace" {
		t.Fatalf("unexpected blueprint entities: %+v", parsed.Blueprint.Entities)
	}
}

func TestParseBenchmarkOutputAndLuaErrorDetection(t *testing.T) {
	sample := `   0.123 Info MainLoop.cpp:123: Running update 3600 ticks
Performed 3600 updates in 240.500 ms
  avg: 0.067 ms, min: 0.041 ms, max: 1.210 ms
`
	m, err := parseBenchmarkOutput(sample)
	if err != nil {
		t.Fatalf("parseBenchmarkOutput failed: %v", err)
	}
	if m.Ticks != 3600 {
		t.Fatalf("expected 3600 ticks, got %d", m.Ticks)
	}
	if m.TotalMs < 240.49 || m.TotalMs > 240.51 {
		t.Fatalf("unexpected TotalMs=%f", m.TotalMs)
	}
	if m.MsPerTick <= 0 || m.UPS <= 0 {
		t.Fatalf("expected positive ms/tick and UPS, got %+v", m)
	}
	if _, err := parseBenchmarkOutput("no summary here"); err == nil {
		t.Fatal("expected error on missing benchmark summary")
	}
	if msg := hasLuaBenchmarkError(sample); msg != "" {
		t.Fatalf("unexpected lua error on clean output: %q", msg)
	}
	if msg := hasLuaBenchmarkError("1.234 Error MainLoop.cpp: Error while running event eucli-factorio-agent::on_tick"); msg == "" {
		t.Fatal("expected lua error detection")
	}
}

func TestRCONProbeSingleMultiPacketEFAAndLuaRetry(t *testing.T) {
	const testPass = "ephemeral-probe-secret"

	var mu sync.Mutex
	scAttempts := 0

	startMockRCON := func(multiPacket bool) (int, func()) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen mock rcon: %v", err)
		}
		go func() {
			for {
				conn, aerr := ln.Accept()
				if aerr != nil {
					return
				}
				go serveMockRCONConn(conn, testPass, multiPacket, &mu, &scAttempts)
			}
		}()
		port := ln.Addr().(*net.TCPAddr).Port
		return port, func() { _ = ln.Close() }
	}

	// Single-packet Factorio mode + /efa + /sc achievement confirmation retry.
	port1, stop1 := startMockRCON(false)
	defer stop1()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	client1, err := dialRCONProbe(ctx, "127.0.0.1", port1, testPass, false)
	if err != nil {
		t.Fatalf("dial single-packet probe: %v", err)
	}
	defer func() { _ = client1.Close() }()

	efaResp, err := client1.ExecEFA(ctx, map[string]any{"v": 1, "rid": "probe-ping-1", "action": "ping"})
	if err != nil {
		t.Fatalf("ExecEFA failed: %v", err)
	}
	if !efaResp.OK || efaResp.RID != "probe-ping-1" {
		t.Fatalf("unexpected EFA response: %+v", efaResp)
	}

	var luaOut struct {
		Tick uint64 `json:"tick"`
	}
	if err := client1.ExecLuaJSON(ctx, `rcon.print(helpers.table_to_json({tick=777}))`, &luaOut); err != nil {
		t.Fatalf("ExecLuaJSON failed: %v", err)
	}
	if luaOut.Tick != 777 {
		t.Fatalf("expected tick=777 after auto-retry, got %d", luaOut.Tick)
	}

	// Wrong password must fail auth.
	if badClient, err := dialRCONProbe(ctx, "127.0.0.1", port1, "wrong-password", false); err == nil {
		_ = badClient.Close()
		t.Fatal("expected auth failure on wrong password")
	}

	// Multi-packet Source RCON mode.
	port2, stop2 := startMockRCON(true)
	defer stop2()

	client2, err := dialRCONProbe(ctx, "127.0.0.1", port2, testPass, true)
	if err != nil {
		t.Fatalf("dial multi-packet probe: %v", err)
	}
	defer func() { _ = client2.Close() }()

	body, err := client2.Exec(ctx, "/multi")
	if err != nil {
		t.Fatalf("multi-packet Exec failed: %v", err)
	}
	if body != "part-one::part-two" {
		t.Fatalf("unexpected reassembled body: %q", body)
	}
}

func TestCLIFlagValidationForTiersAndBenchmarkTicks(t *testing.T) {
	t.Setenv(envFactorioBin, "")
	t.Setenv(envFactorioRequire, "")

	for _, tier := range []string{"2", "3"} {
		var out, errBuf bytes.Buffer
		if code := run([]string{"--root", t.TempDir(), "--tier", tier}, &out, &errBuf); code != 0 {
			t.Fatalf("tier %s expected clean skip exit 0 when env unset, got %d err=%s", tier, code, errBuf.String())
		}
		if !strings.Contains(out.String(), "SKIP") {
			t.Fatalf("tier %s expected SKIP notice, got %q", tier, out.String())
		}
	}

	var out, errBuf bytes.Buffer
	if code := run([]string{"--root", t.TempDir(), "--tier", "3", "--benchmark-ticks", "0"}, &out, &errBuf); code != 2 {
		t.Fatalf("expected exit 2 on invalid --benchmark-ticks=0, got %d", code)
	}
	if code := run([]string{"--root", t.TempDir(), "--tier", "99"}, &out, &errBuf); code != 2 {
		t.Fatalf("expected exit 2 on invalid --tier=99, got %d", code)
	}
}

func serveMockRCONConn(conn net.Conn, password string, multiPacket bool, mu *sync.Mutex, scAttempts *int) {
	defer func() { _ = conn.Close() }()
	for {
		pkt, err := readMockRCONPacket(conn)
		if err != nil {
			return
		}
		switch pkt.pktType {
		case rconTypeAuth:
			// Emit standard leading empty response packet before auth ack.
			_ = writeMockRCONPacket(conn, pkt.id, rconTypeResponse, "")
			if pkt.body == password {
				_ = writeMockRCONPacket(conn, pkt.id, rconTypeAuthResp, "")
			} else {
				_ = writeMockRCONPacket(conn, rconAuthFailedID, rconTypeAuthResp, "")
				return
			}
		case rconTypeResponse:
			if multiPacket {
				_ = writeMockRCONPacket(conn, pkt.id, rconTypeResponse, "")
			}
		case rconTypeExec:
			handleMockExec(conn, pkt, multiPacket, mu, scAttempts)
		}
	}
}

func handleMockExec(conn net.Conn, pkt mockRCONPacket, multiPacket bool, mu *sync.Mutex, scAttempts *int) {
	if multiPacket && pkt.body == "/multi" {
		_ = writeMockRCONPacket(conn, pkt.id, rconTypeResponse, "part-one::")
		_ = writeMockRCONPacket(conn, pkt.id, rconTypeResponse, "part-two")
		return
	}
	if strings.HasPrefix(pkt.body, "/efa ") {
		raw := strings.TrimPrefix(pkt.body, "/efa ")
		var req map[string]any
		_ = json.Unmarshal([]byte(raw), &req)
		rid, _ := req["rid"].(string)
		resp := "server noise\nEUCLI_RPC:" + rid + `:{"v":1,"rid":"` + rid + `","ok":true,"tick":42,"data":{"pong":true}}` + "\n"
		_ = writeMockRCONPacket(conn, pkt.id, rconTypeResponse, resp)
		return
	}
	if strings.HasPrefix(pkt.body, "/sc ") {
		mu.Lock()
		*scAttempts++
		attempt := *scAttempts
		mu.Unlock()
		if attempt == 1 {
			// Match real Factorio 2.1 headless RCON: first /sc emits warning to server stdout and empty RCON body.
			_ = writeMockRCONPacket(conn, pkt.id, rconTypeResponse, "")
			return
		}
		_ = writeMockRCONPacket(conn, pkt.id, rconTypeResponse, `{"tick":777}`+"\n")
		return
	}
	_ = writeMockRCONPacket(conn, pkt.id, rconTypeResponse, "ok")
}

type mockRCONPacket struct {
	id      int32
	pktType int32
	body    string
}

func readMockRCONPacket(r io.Reader) (mockRCONPacket, error) {
	var lenBuf [4]byte
	if _, err := io.ReadFull(r, lenBuf[:]); err != nil {
		return mockRCONPacket{}, err
	}
	size := int(int32(binary.LittleEndian.Uint32(lenBuf[:])))
	buf := make([]byte, size)
	if _, err := io.ReadFull(r, buf); err != nil {
		return mockRCONPacket{}, err
	}
	return mockRCONPacket{
		id:      int32(binary.LittleEndian.Uint32(buf[0:4])),
		pktType: int32(binary.LittleEndian.Uint32(buf[4:8])),
		body:    string(buf[8 : size-2]),
	}, nil
}

func writeMockRCONPacket(w io.Writer, id, pktType int32, body string) error {
	size := 10 + len(body)
	frame := make([]byte, 4+size)
	binary.LittleEndian.PutUint32(frame[0:4], uint32(size))
	binary.LittleEndian.PutUint32(frame[4:8], uint32(id))
	binary.LittleEndian.PutUint32(frame[8:12], uint32(pktType))
	copy(frame[12:12+len(body)], body)
	_, err := w.Write(frame)
	return err
}

func TestVerifyRealPNGBytesAndMCPSnapshotHelper(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 420, 420))
	palette := []color.RGBA{
		{R: 20, G: 30, B: 40, A: 255},
		{R: 200, G: 120, B: 40, A: 255},
		{R: 40, G: 180, B: 120, A: 255},
		{R: 240, G: 220, B: 60, A: 255},
	}
	for y := 0; y < 420; y++ {
		for x := 0; x < 420; x++ {
			img.SetRGBA(x, y, palette[(x/20+y/20)%len(palette)])
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	w, h, colors, err := verifyRealPNGBytes(buf.Bytes())
	if err != nil || w != 420 || h != 420 || colors < 4 {
		t.Fatalf("expected valid PNG, got %dx%d colors=%d err=%v", w, h, colors, err)
	}

	// Flat/blank image must fail variance check.
	flat := image.NewRGBA(image.Rect(0, 0, 420, 420))
	var flatBuf bytes.Buffer
	if err := png.Encode(&flatBuf, flat); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := verifyRealPNGBytes(flatBuf.Bytes()); err == nil {
		t.Fatal("expected blank/flat PNG to fail verifyRealPNGBytes")
	}

	// Verify MCP dual-content verification helper.
	res := mcpToolCallResult{
		Content: []mcpContentItem{
			{Type: "text", Text: `{"ok":true}`},
			{Type: "image", MimeType: "image/png", Data: base64.StdEncoding.EncodeToString(buf.Bytes())},
		},
	}
	env := mcpToolEnvelope{
		OK:   true,
		Tick: 100,
		Data: json.RawMessage(`{"mode_used":"schematic","image_width":420,"image_height":420,"grid":true,"coords":true,"as_of_tick":100}`),
	}
	var passed int
	if err := verifyMCPVisualSnapshot(res, env, "unit_snap", io.Discard, &passed); err != nil || passed != 1 {
		t.Fatalf("verifyMCPVisualSnapshot failed: passed=%d err=%v", passed, err)
	}
}
