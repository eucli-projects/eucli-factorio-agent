package service

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"eucli-factorio-agent/internal/exitcode"
	"eucli-factorio-agent/internal/protocol"
	"eucli-factorio-agent/internal/render"
)

func sampleVisualSceneJSON() json.RawMessage {
	scene := map[string]any{
		"surface":       "nauvis",
		"force":         "player",
		"as_of_tick":    777,
		"world_rev":     12,
		"center":        map[string]any{"x": 2, "y": -1},
		"origin":        map[string]any{"x": -6, "y": -9},
		"width":         16,
		"height":        16,
		"charted_tiles": 240,
		"fog_tiles":     16,
		"tiles": []string{
			"..............??", "..............??", "..............??", "..............??",
			"..............??", "..............??", "..............??", "..............??",
			"................", "................", "................", "................",
			"................", "................", "................", "................",
		},
		"entities": []any{
			map[string]any{
				"name": "stone-furnace", "type": "furnace", "category": "machine",
				"position":  map[string]any{"x": 0, "y": 0},
				"box":       map[string]any{"x1": -1, "y1": -1, "x2": 1, "y2": 1},
				"direction": 0, "force": "player",
			},
		},
		"reserved_slots": map[string]any{},
		"actors": []any{
			map[string]any{"actor_id": "alpha", "position": map[string]any{"x": 2, "y": -1}, "unit_number": 42},
		},
	}
	raw, _ := json.Marshal(scene)
	return raw
}

func makeValidTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 30, G: 120, B: 200, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestVisualSnapshotSchematicAndDefaults(t *testing.T) {
	tr := &stubTransport{
		readFn: func(_ context.Context, req protocol.Request) (protocol.Response, error) {
			if req.Action != protocol.ActionWorldVisualScene {
				t.Fatalf("expected action %q, got %q", protocol.ActionWorldVisualScene, req.Action)
			}
			return protocol.Response{Version: 1, RID: req.RID, OK: true, Tick: 777, Data: sampleVisualSceneJSON()}, nil
		},
	}
	svc := openTestService(t, tr)

	res, err := svc.CaptureVisualSnapshot(context.Background(), VisualSnapshotOptions{
		Mode:   "schematic",
		Width:  16,
		Height: 16,
	})
	if err != nil {
		t.Fatalf("CaptureVisualSnapshot schematic failed: %v", err)
	}
	if res.ModeRequested != "schematic" || res.ModeUsed != "schematic" || res.FallbackReason != "" {
		t.Fatalf("unexpected mode metadata: %+v", res)
	}
	if !res.Grid || !res.Coords || !res.Legend {
		t.Fatalf("expected grid/coords/legend enabled by default, got grid=%v coords=%v legend=%v", res.Grid, res.Coords, res.Legend)
	}
	if res.AsOfTick != 777 || res.EntityCount != 1 || res.ActorCount != 1 || res.FogTiles != 16 {
		t.Fatalf("unexpected scene stats: %+v", res)
	}
	img, err := png.Decode(bytes.NewReader(res.PNGBytes))
	if err != nil {
		t.Fatalf("decoded PNG invalid: %v", err)
	}
	if img.Bounds().Dx() != res.ImageWidth || img.Bounds().Dy() != res.ImageHeight {
		t.Fatalf("image dims mismatch: %+v vs %dx%d", img.Bounds(), res.ImageWidth, res.ImageHeight)
	}
}

func TestVisualSnapshotNativeAsyncArrival(t *testing.T) {
	scriptOutDir := t.TempDir()
	relPath := "eucli-snapshots/native-ok.png"
	pngBytes := makeValidTestPNG(t, 320, 240)

	tr := &stubTransport{
		readFn: func(_ context.Context, req protocol.Request) (protocol.Response, error) {
			if req.Action != protocol.ActionWorldScreenshot {
				t.Fatalf("expected world_screenshot, got %q", req.Action)
			}
			// Simulate Factorio writing screenshot asynchronously on next frame.
			go func() {
				time.Sleep(35 * time.Millisecond)
				dst := filepath.Join(scriptOutDir, filepath.FromSlash(relPath))
				_ = os.MkdirAll(filepath.Dir(dst), 0o755)
				_ = os.WriteFile(dst, pngBytes, 0o644)
			}()
			raw, _ := json.Marshal(map[string]any{
				"mode":             "native",
				"surface":          "nauvis",
				"position":         map[string]any{"x": 10, "y": -5},
				"resolution":       map[string]any{"x": 320, "y": 240},
				"zoom":             1.0,
				"show_entity_info": true,
				"relative_path":    relPath,
				"as_of_tick":       900,
			})
			return protocol.Response{Version: 1, RID: req.RID, OK: true, Tick: 900, Data: raw}, nil
		},
	}
	svc := openTestService(t, tr)

	res, err := svc.CaptureVisualSnapshot(context.Background(), VisualSnapshotOptions{
		Mode:             "native",
		ScriptOutputDir:  scriptOutDir,
		NativeWaitBudget: 1500 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("native snapshot failed: %v", err)
	}
	if res.ModeUsed != "native" || res.ImageWidth != 320 || res.ImageHeight != 240 || res.NativeRelPath != relPath {
		t.Fatalf("unexpected native snapshot result: %+v", res)
	}
	if !bytes.Equal(res.PNGBytes, pngBytes) {
		t.Fatalf("native PNG bytes mismatch")
	}
}

func TestVisualSnapshotNativeUnavailableAndSecurity(t *testing.T) {
	// 1. Unconfigured ScriptOutputDir -> fast fail with NATIVE_SCREENSHOT_UNAVAILABLE.
	trNoDir := &stubTransport{
		readFn: func(_ context.Context, req protocol.Request) (protocol.Response, error) {
			t.Fatalf("unexpected mod call when ScriptOutputDir is empty: %+v", req)
			return protocol.Response{}, nil
		},
	}
	svc1 := openTestService(t, trNoDir)
	_, err := svc1.CaptureVisualSnapshot(context.Background(), VisualSnapshotOptions{Mode: "native"})
	appErr := exitcode.FromError(err)
	if appErr.Code != protocol.ErrNativeUnavailable || appErr.ExitCode != exitcode.SourceFailed {
		t.Fatalf("expected NATIVE_SCREENSHOT_UNAVAILABLE, got %+v", appErr)
	}

	// 2. Headless server never writes file -> bounded timeout -> NATIVE_SCREENSHOT_UNAVAILABLE.
	scriptOutDir := t.TempDir()
	trHeadless := &stubTransport{
		readFn: func(_ context.Context, req protocol.Request) (protocol.Response, error) {
			raw, _ := json.Marshal(map[string]any{
				"mode":          "native",
				"surface":       "nauvis",
				"position":      map[string]any{"x": 0, "y": 0},
				"relative_path": "eucli-snapshots/missing.png",
				"as_of_tick":    901,
			})
			return protocol.Response{Version: 1, RID: req.RID, OK: true, Tick: 901, Data: raw}, nil
		},
	}
	svc2 := openTestService(t, trHeadless)
	_, err = svc2.CaptureVisualSnapshot(context.Background(), VisualSnapshotOptions{
		Mode:             "native",
		ScriptOutputDir:  scriptOutDir,
		NativeWaitBudget: 180 * time.Millisecond,
	})
	if exitcode.FromError(err).Code != protocol.ErrNativeUnavailable {
		t.Fatalf("expected NATIVE_SCREENSHOT_UNAVAILABLE on headless timeout, got %v", err)
	}

	// 3. Path traversal from malicious response must be rejected cleanly.
	trEvil := &stubTransport{
		readFn: func(_ context.Context, req protocol.Request) (protocol.Response, error) {
			raw, _ := json.Marshal(map[string]any{
				"mode":          "native",
				"surface":       "nauvis",
				"relative_path": "../../outside.png",
				"as_of_tick":    902,
			})
			return protocol.Response{Version: 1, RID: req.RID, OK: true, Tick: 902, Data: raw}, nil
		},
	}
	svc3 := openTestService(t, trEvil)
	_, err = svc3.CaptureVisualSnapshot(context.Background(), VisualSnapshotOptions{
		Mode:             "native",
		ScriptOutputDir:  scriptOutDir,
		NativeWaitBudget: 150 * time.Millisecond,
	})
	if err == nil {
		t.Fatal("expected error rejecting path traversal relative_path")
	}
}

func TestVisualSnapshotAutoFallbackDirectAndNotChartedPropagation(t *testing.T) {
	// 1. Auto without ScriptOutputDir -> skips world_screenshot completely (direct schematic).
	var actions []string
	trDirect := &stubTransport{
		readFn: func(_ context.Context, req protocol.Request) (protocol.Response, error) {
			actions = append(actions, req.Action)
			return protocol.Response{Version: 1, RID: req.RID, OK: true, Tick: 777, Data: sampleVisualSceneJSON()}, nil
		},
	}
	svcDirect := openTestService(t, trDirect)
	res, err := svcDirect.CaptureVisualSnapshot(context.Background(), VisualSnapshotOptions{
		ShowGrid: render.BoolPtr(true),
	})
	if err != nil {
		t.Fatalf("auto direct schematic failed: %v", err)
	}
	if res.ModeRequested != "auto" || res.ModeUsed != "schematic" || res.FallbackReason != "" {
		t.Fatalf("unexpected auto-direct result: %+v", res)
	}
	if len(actions) != 1 || actions[0] != protocol.ActionWorldVisualScene {
		t.Fatalf("auto without ScriptOutputDir must skip world_screenshot, got actions=%v", actions)
	}

	// 2. Auto WITH ScriptOutputDir on headless server -> tries native, falls back seamlessly to schematic.
	actions = nil
	trFallback := &stubTransport{
		readFn: func(_ context.Context, req protocol.Request) (protocol.Response, error) {
			actions = append(actions, req.Action)
			if req.Action == protocol.ActionWorldScreenshot {
				raw, _ := json.Marshal(map[string]any{
					"mode":          "native",
					"surface":       "nauvis",
					"relative_path": "eucli-snapshots/never-written.png",
					"as_of_tick":    777,
				})
				return protocol.Response{Version: 1, RID: req.RID, OK: true, Tick: 777, Data: raw}, nil
			}
			return protocol.Response{Version: 1, RID: req.RID, OK: true, Tick: 777, Data: sampleVisualSceneJSON()}, nil
		},
	}
	svcFallback := openTestService(t, trFallback)
	res, err = svcFallback.CaptureVisualSnapshot(context.Background(), VisualSnapshotOptions{
		Mode:             "auto",
		ScriptOutputDir:  t.TempDir(),
		NativeWaitBudget: 150 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("auto fallback failed: %v", err)
	}
	if res.ModeRequested != "auto" || res.ModeUsed != "schematic" || res.FallbackReason != "native_unavailable_fallback" {
		t.Fatalf("unexpected auto fallback result: %+v", res)
	}
	if len(actions) != 2 || actions[0] != protocol.ActionWorldScreenshot || actions[1] != protocol.ActionWorldVisualScene {
		t.Fatalf("expected screenshot -> visual_scene fallback sequence, got %v", actions)
	}

	// 3. NOT_CHARTED must propagate cleanly without masking.
	trFog := &stubTransport{
		readFn: func(_ context.Context, req protocol.Request) (protocol.Response, error) {
			return protocol.Response{
				Version: 1, RID: req.RID, OK: false, Tick: 777,
				Error: &protocol.RPCError{
					Code:    protocol.ErrNotCharted,
					Message: "uncharted chunk",
					Effect:  protocol.EffectNotHappened,
				},
			}, nil
		},
	}
	svcFog := openTestService(t, trFog)
	_, err = svcFog.CaptureVisualSnapshot(context.Background(), VisualSnapshotOptions{
		Mode:             "auto",
		ScriptOutputDir:  t.TempDir(),
		NativeWaitBudget: 150 * time.Millisecond,
	})
	if exitcode.FromError(err).Code != protocol.ErrNotCharted {
		t.Fatalf("expected NOT_CHARTED to propagate, got %v", err)
	}

	// 4. Invalid mode fails fast.
	_, err = svcDirect.CaptureVisualSnapshot(context.Background(), VisualSnapshotOptions{Mode: "bogus"})
	if exitcode.FromError(err).ExitCode != exitcode.InvalidArgument {
		t.Fatalf("expected InvalidArgument for bogus mode, got %v", err)
	}
}
