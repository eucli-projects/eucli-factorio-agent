package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strconv"
)

const (
	minLiveSnapshotDim    = 400
	minLiveDistinctColors = 4
)

type snapshotMetadata struct {
	OutPath     string `json:"out_path"`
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
}

func cliCheckVisualSnapshot(ctx context.Context, cfg tier2CLIConfig, out *tier2CLIOutcome) error {
	outPath := filepath.Join(cfg.dataDir, "cli-snap.png")
	env, err := execCLIOK(ctx, cfg, "world", "snapshot",
		"--actor", "alpha",
		"--mode", "auto",
		"--width", "24",
		"--height", "24",
		"--out", outPath,
		"--json",
	)
	if err != nil {
		return fmt.Errorf("world snapshot auto: %w", err)
	}
	var meta snapshotMetadata
	if err := json.Unmarshal(env.Data, &meta); err != nil {
		return fmt.Errorf("decode world snapshot metadata (%s): %w", string(env.Data), err)
	}
	if meta.ModeUsed != "schematic" || !meta.Grid || !meta.Coords || meta.AsOfTick == 0 {
		return fmt.Errorf("unexpected CLI snapshot metadata: %+v", meta)
	}
	rawPNG, err := os.ReadFile(outPath)
	if err != nil {
		return fmt.Errorf("read CLI snapshot PNG %q: %w", outPath, err)
	}
	imgW, imgH, colors, err := verifyRealPNGBytes(rawPNG)
	if err != nil {
		return fmt.Errorf("verify CLI snapshot PNG: %w", err)
	}
	if imgW != meta.ImageWidth || imgH != meta.ImageHeight {
		return fmt.Errorf("CLI snapshot dims mismatch: file=%dx%d meta=%dx%d", imgW, imgH, meta.ImageWidth, meta.ImageHeight)
	}
	recordPass(cfg.stdout, &out.passed, "cli_world_snapshot_auto",
		fmt.Sprintf("mode=%s %dx%d bytes=%d colors=%d grid=%v coords=%v", meta.ModeUsed, imgW, imgH, len(rawPNG), colors, meta.Grid, meta.Coords))

	nativeRes := execCLIRaw(ctx, cfg, "world", "snapshot", "--actor", "alpha", "--mode", "native", "--json")
	if err := assertCLIError(nativeRes, 0, "NATIVE_SCREENSHOT_UNAVAILABLE", "not_happened"); err != nil {
		return fmt.Errorf("world snapshot native headless error: %w", err)
	}
	recordPass(cfg.stdout, &out.passed, "cli_world_snapshot_native_headless_err",
		fmt.Sprintf("exit=%d code=NATIVE_SCREENSHOT_UNAVAILABLE effect=not_happened", nativeRes.exitCode))
	return nil
}

func cliCheckActorSay(ctx context.Context, cfg tier2CLIConfig, out *tier2CLIOutcome) error {
	saySub, err := execCLISubmit(ctx, cfg, "actor", "say",
		"--actor", "alpha",
		"--epoch", strconv.FormatInt(out.alphaEpoch, 10),
		"--message", "CLI chat ok",
		"--json",
	)
	if err != nil {
		return fmt.Errorf("actor say: %w", err)
	}
	if !saySub.Completed {
		return fmt.Errorf("actor say expected completed=true")
	}
	var payload struct {
		ActorID     string  `json:"actor_id"`
		Scope       string  `json:"scope"`
		Message     string  `json:"message"`
		BubbleShown bool    `json:"bubble_shown"`
		BubbleID    *uint64 `json:"bubble_id"`
	}
	if err := json.Unmarshal(saySub.Data, &payload); err != nil {
		return fmt.Errorf("decode actor say payload (%s): %w", string(saySub.Data), err)
	}
	if payload.ActorID != "alpha" || payload.Scope != "force" || payload.Message != "CLI chat ok" || !payload.BubbleShown || payload.BubbleID == nil {
		return fmt.Errorf("unexpected actor say payload: %+v", payload)
	}
	recordPass(cfg.stdout, &out.passed, "cli_actor_say",
		fmt.Sprintf("scope=%s bubble_shown=true bubble_id=%d", payload.Scope, *payload.BubbleID))
	return nil
}

func verifyMCPVisualSnapshot(res mcpToolCallResult, env mcpToolEnvelope, passName string, stdout io.Writer, passed *int) error {
	if len(res.Content) != 2 {
		return fmt.Errorf("%s expected 2 content blocks (text + image), got %d", passName, len(res.Content))
	}
	if res.Content[0].Type != "text" || res.Content[0].Text == "" {
		return fmt.Errorf("%s content[0] must be non-empty text JSON, got type=%q", passName, res.Content[0].Type)
	}
	if res.Content[1].Type != "image" || res.Content[1].MimeType != "image/png" || res.Content[1].Data == "" {
		return fmt.Errorf("%s content[1] must be image/png base64, got type=%q mime=%q dataLen=%d",
			passName, res.Content[1].Type, res.Content[1].MimeType, len(res.Content[1].Data))
	}

	var meta snapshotMetadata
	if err := json.Unmarshal(env.Data, &meta); err != nil {
		return fmt.Errorf("%s decode metadata (%s): %w", passName, string(env.Data), err)
	}
	if meta.ModeUsed != "schematic" || !meta.Grid || !meta.Coords || meta.AsOfTick == 0 {
		return fmt.Errorf("%s unexpected metadata: %+v", passName, meta)
	}

	pngBytes, err := base64.StdEncoding.DecodeString(res.Content[1].Data)
	if err != nil {
		return fmt.Errorf("%s base64 decode failed: %w", passName, err)
	}
	imgW, imgH, colors, err := verifyRealPNGBytes(pngBytes)
	if err != nil {
		return fmt.Errorf("%s verify PNG: %w", passName, err)
	}
	if imgW != meta.ImageWidth || imgH != meta.ImageHeight {
		return fmt.Errorf("%s PNG dims mismatch: decoded=%dx%d meta=%dx%d", passName, imgW, imgH, meta.ImageWidth, meta.ImageHeight)
	}
	recordPass(stdout, passed, passName,
		fmt.Sprintf("mode=%s %dx%d bytes=%d colors=%d grid=%v coords=%v", meta.ModeUsed, imgW, imgH, len(pngBytes), colors, meta.Grid, meta.Coords))
	return nil
}

func verifyRealPNGBytes(raw []byte) (int, int, int, error) {
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return 0, 0, 0, fmt.Errorf("png.Decode failed: %w", err)
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= minLiveSnapshotDim || h <= minLiveSnapshotDim {
		return w, h, 0, fmt.Errorf("PNG dimensions %dx%d must exceed %dx%d", w, h, minLiveSnapshotDim, minLiveSnapshotDim)
	}
	colors := sampleDistinctColors(img, 4)
	if colors < minLiveDistinctColors {
		return w, h, colors, fmt.Errorf("PNG appears blank/flat (distinct sampled colors=%d < %d)", colors, minLiveDistinctColors)
	}
	return w, h, colors, nil
}

func sampleDistinctColors(img image.Image, stride int) int {
	b := img.Bounds()
	seen := make(map[uint32]struct{}, 32)
	for y := b.Min.Y; y < b.Max.Y; y += stride {
		for x := b.Min.X; x < b.Max.X; x += stride {
			r, g, bl, a := img.At(x, y).RGBA()
			key := ((r >> 8) << 24) | ((g >> 8) << 16) | ((bl >> 8) << 8) | (a >> 8)
			seen[key] = struct{}{}
			if len(seen) >= 32 {
				return len(seen)
			}
		}
	}
	return len(seen)
}
