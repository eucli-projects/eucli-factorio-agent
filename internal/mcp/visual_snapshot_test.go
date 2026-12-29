package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image/png"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"eucli-factorio-agent/internal/protocol"
)

func sampleMCPVisualScenePayload() json.RawMessage {
	raw, _ := json.Marshal(map[string]any{
		"surface":       "nauvis",
		"force":         "player",
		"as_of_tick":    4321,
		"world_rev":     7,
		"center":        map[string]any{"x": 0, "y": 0},
		"origin":        map[string]any{"x": -12, "y": -12},
		"width":         24,
		"height":        24,
		"charted_tiles": 560,
		"fog_tiles":     16,
		"tiles": func() []string {
			rows := make([]string, 24)
			for i := range rows {
				if i < 2 {
					rows[i] = strings.Repeat(".", 16) + strings.Repeat("?", 8)
				} else {
					rows[i] = strings.Repeat(".", 24)
				}
			}
			return rows
		}(),
		"entities": []any{
			map[string]any{
				"name": "assembling-machine-2", "type": "assembling-machine", "category": "machine",
				"position":  map[string]any{"x": 1.5, "y": 1.5},
				"box":       map[string]any{"x1": 0, "y1": 0, "x2": 3, "y2": 3},
				"direction": 4, "force": "player",
			},
		},
		"reserved_slots": map[string]any{},
		"actors": []any{
			map[string]any{"actor_id": "alpha", "position": map[string]any{"x": -2.5, "y": 0.5}, "unit_number": 9},
		},
	})
	return raw
}

func assertSnapshotImageResult(t *testing.T, res ToolCallResult, wantMode string, wantGrid, wantCoords bool) {
	t.Helper()
	if res.IsError {
		t.Fatalf("expected success snapshot result, got error: %+v", res)
	}
	if len(res.Content) != 2 {
		t.Fatalf("expected 2 content items (text + image), got %d: %+v", len(res.Content), res.Content)
	}
	if res.Content[0].Type != "text" || res.Content[0].Text == "" {
		t.Fatalf("expected content[0] text JSON metadata, got %+v", res.Content[0])
	}
	if res.Content[1].Type != "image" || res.Content[1].MimeType != "image/png" || res.Content[1].Data == "" {
		t.Fatalf("expected content[1] image/png base64 block, got type=%q mime=%q dataLen=%d",
			res.Content[1].Type, res.Content[1].MimeType, len(res.Content[1].Data))
	}

	var env struct {
		OK   bool   `json:"ok"`
		Tick uint64 `json:"tick"`
		Data struct {
			ModeUsed    string `json:"mode_used"`
			Surface     string `json:"surface"`
			WidthTiles  int    `json:"width_tiles"`
			HeightTiles int    `json:"height_tiles"`
			ImageWidth  int    `json:"image_width"`
			ImageHeight int    `json:"image_height"`
			PNGBytes    int    `json:"png_bytes"`
			Grid        bool   `json:"grid"`
			Coords      bool   `json:"coords"`
			AsOfTick    uint64 `json:"as_of_tick"`
			EntityCount int    `json:"entity_count"`
			ActorCount  int    `json:"actor_count"`
			FogTiles    int    `json:"fog_tiles"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(res.Content[0].Text), &env); err != nil {
		t.Fatalf("unmarshal text metadata failed: %v (%s)", err, res.Content[0].Text)
	}
	if !env.OK || env.Data.ModeUsed != wantMode || env.Data.Grid != wantGrid || env.Data.Coords != wantCoords {
		t.Fatalf("unexpected snapshot metadata: %+v", env)
	}
	if env.Data.AsOfTick != 4321 || env.Data.EntityCount != 1 || env.Data.ActorCount != 1 || env.Data.FogTiles != 16 {
		t.Fatalf("unexpected scene stats in metadata: %+v", env.Data)
	}

	pngBytes, err := base64.StdEncoding.DecodeString(res.Content[1].Data)
	if err != nil {
		t.Fatalf("base64 decode failed: %v", err)
	}
	if len(pngBytes) != env.Data.PNGBytes {
		t.Fatalf("png_bytes metadata %d != decoded length %d", env.Data.PNGBytes, len(pngBytes))
	}
	img, err := png.Decode(bytes.NewReader(pngBytes))
	if err != nil {
		t.Fatalf("png.Decode failed: %v", err)
	}
	if img.Bounds().Dx() != env.Data.ImageWidth || img.Bounds().Dy() != env.Data.ImageHeight {
		t.Fatalf("decoded PNG size (%dx%d) != metadata (%dx%d)",
			img.Bounds().Dx(), img.Bounds().Dy(), env.Data.ImageWidth, env.Data.ImageHeight)
	}
}

func TestMCPWorldSnapshotStdioAndNativeError(t *testing.T) {
	tr := &stubTransport{
		readFn: func(_ context.Context, req protocol.Request) (protocol.Response, error) {
			if req.Action == protocol.ActionWorldVisualScene {
				return protocol.Response{Version: 1, RID: req.RID, OK: true, Tick: 4321, Data: sampleMCPVisualScenePayload()}, nil
			}
			return protocol.Response{Version: 1, RID: req.RID, OK: true, Tick: 4321, Data: json.RawMessage(`{}`)}, nil
		},
	}
	srv := newTestServer(t, tr, ServerConfig{BoundActor: "alpha"})

	requests := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"world_snapshot","arguments":{"mode":"auto","width":24,"height":24}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"world_snapshot","arguments":{"mode":"schematic","width":24,"height":24,"grid":false,"coords":false}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"world_snapshot","arguments":{"mode":"native"}}}`,
	}, "\n") + "\n"

	var stdout, stderr bytes.Buffer
	if err := ServeStdio(context.Background(), srv, strings.NewReader(requests), &stdout, &stderr); err != nil {
		t.Fatalf("ServeStdio failed: %v", err)
	}
	byID := parseStdioResponses(t, stdout.Bytes())
	if len(byID) != 3 {
		t.Fatalf("expected 3 responses, got %d", len(byID))
	}

	// 1. Default auto -> schematic with grid=true, coords=true + valid image/png.
	assertSnapshotImageResult(t, decodeToolCallResult(t, byID["1"]), "schematic", true, true)

	// 2. Explicit grid=false, coords=false honored cleanly.
	assertSnapshotImageResult(t, decodeToolCallResult(t, byID["2"]), "schematic", false, false)

	// 3. Explicit mode=native without script_output_dir -> NATIVE_SCREENSHOT_UNAVAILABLE structured error.
	nativeErr := decodeErrorEnvelope(t, decodeToolCallResult(t, byID["3"]))
	if nativeErr.Error.Code != protocol.ErrNativeUnavailable || nativeErr.Error.Effect != string(protocol.EffectNotHappened) {
		t.Fatalf("expected NATIVE_SCREENSHOT_UNAVAILABLE, got %+v", nativeErr)
	}
}

func TestMCPWorldSnapshotStreamableHTTPAndImageLimit(t *testing.T) {
	tr := &stubTransport{
		readFn: func(_ context.Context, req protocol.Request) (protocol.Response, error) {
			return protocol.Response{Version: 1, RID: req.RID, OK: true, Tick: 4321, Data: sampleMCPVisualScenePayload()}, nil
		},
	}
	srv := newTestServer(t, tr, ServerConfig{BoundActor: "beta"})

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
		t.Fatalf("read HTTP ready line failed: %v", err)
	}
	mcpURL := "http://" + strings.TrimPrefix(strings.TrimSpace(readyLine), ReadySignalPrefix) + "/mcp"
	client := &http.Client{Timeout: 5 * time.Second}

	resp, _ := postMCP(t, client, mcpURL, "vis-http-1",
		`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"world_snapshot","arguments":{"mode":"auto","width":24,"height":24}}}`)
	assertSnapshotImageResult(t, decodeToolCallResult(t, resp), "schematic", true, true)

	// Also verify buildImageToolResult enforces maxImgBytes cleanly.
	oversized := buildImageToolResult(map[string]any{"mode_used": "schematic"}, 1, make([]byte, 64), 32)
	overErr := decodeErrorEnvelope(t, oversized)
	if overErr.Error.Code != ErrPayloadTooLarge {
		t.Fatalf("expected PAYLOAD_TOO_LARGE for oversized PNG, got %+v", overErr)
	}

	cancel()
	if err := <-errCh; err != nil {
		t.Fatalf("ServeHTTP shutdown error: %v", err)
	}
}
