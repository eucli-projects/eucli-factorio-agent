package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"eucli-factorio-agent/internal/exitcode"
	"eucli-factorio-agent/internal/protocol"
	"eucli-factorio-agent/internal/render"
)

const (
	// SnapshotModeAuto tries native in-game screenshot when script_output_dir is configured,
	// and falls back seamlessly to the top-down schematic PNG renderer on headless servers.
	SnapshotModeAuto = "auto"
	// SnapshotModeSchematic forces the pure-Go top-down engineering PNG renderer.
	SnapshotModeSchematic = "schematic"
	// SnapshotModeNative requires a real Factorio graphical client screenshot PNG.
	SnapshotModeNative = "native"
)

// VisualSnapshotOptions configures dual-mode visual snapshot capture across CLI and MCP.
type VisualSnapshotOptions struct {
	ActorID          string
	Mode             string
	Surface          string
	Position         *render.Point
	Area             map[string]any
	Width            int
	Height           int
	Radius           float64
	TilePixels       int
	ShowGrid         *bool
	ShowCoords       *bool
	ShowLegend       *bool
	Zoom             float64
	ResolutionX      int
	ResolutionY      int
	ShowAltMode      *bool
	ScriptOutputDir  string
	NativeWaitBudget time.Duration
}

// VisualSnapshotResult carries both structured scene metadata and raw PNG bytes.
type VisualSnapshotResult struct {
	ModeRequested  string            `json:"mode_requested"`
	ModeUsed       string            `json:"mode_used"`
	FallbackReason string            `json:"fallback_reason,omitempty"`
	Surface        string            `json:"surface"`
	Center         render.Point      `json:"center"`
	Origin         *render.TileCoord `json:"origin,omitempty"`
	WidthTiles     int               `json:"width_tiles,omitempty"`
	HeightTiles    int               `json:"height_tiles,omitempty"`
	ImageWidth     int               `json:"image_width"`
	ImageHeight    int               `json:"image_height"`
	Grid           bool              `json:"grid"`
	Coords         bool              `json:"coords"`
	Legend         bool              `json:"legend"`
	AsOfTick       uint64            `json:"as_of_tick"`
	EntityCount    int               `json:"entity_count,omitempty"`
	ActorCount     int               `json:"actor_count,omitempty"`
	FogTiles       int               `json:"fog_tiles,omitempty"`
	NativeRelPath  string            `json:"native_rel_path,omitempty"`
	PNGBytes       []byte            `json:"-"`
}

type nativeScreenshotResp struct {
	Mode           string       `json:"mode"`
	Surface        string       `json:"surface"`
	Position       render.Point `json:"position"`
	RelativePath   string       `json:"relative_path"`
	ShowEntityInfo bool         `json:"show_entity_info"`
	AsOfTick       uint64       `json:"as_of_tick"`
}

// CaptureVisualSnapshot executes dual-mode visual capture ("auto" | "schematic" | "native").
func (c *Client) CaptureVisualSnapshot(ctx context.Context, opts VisualSnapshotOptions) (VisualSnapshotResult, error) {
	mode := strings.ToLower(strings.TrimSpace(opts.Mode))
	if mode == "" {
		mode = SnapshotModeAuto
	}
	if mode != SnapshotModeAuto && mode != SnapshotModeSchematic && mode != SnapshotModeNative {
		return VisualSnapshotResult{}, exitcode.InvalidArg(
			fmt.Sprintf("不支持的视觉快照模式 %q（仅支持 auto | schematic | native）", opts.Mode),
		)
	}

	scriptOutDir := strings.TrimSpace(opts.ScriptOutputDir)
	if scriptOutDir == "" {
		scriptOutDir = strings.TrimSpace(c.profile.ScriptOutputDir)
	}

	switch mode {
	case SnapshotModeSchematic:
		return c.captureSchematicSnapshot(ctx, opts, SnapshotModeSchematic, "")
	case SnapshotModeNative:
		if scriptOutDir == "" {
			return VisualSnapshotResult{}, nativeUnavailableErr(
				"未配置 script_output_dir，无法读取 Factorio 原生截图",
				"请通过 --script-output-dir 或 `efactorio config server add --script-output-dir <DIR>` 指定图形客户端的 script-output 目录，或改用 mode=auto / schematic",
			)
		}
		budget := opts.NativeWaitBudget
		if budget <= 0 {
			budget = nativeExplicitWaitBudget
		}
		return c.captureNativeSnapshot(ctx, opts, SnapshotModeNative, scriptOutDir, budget)
	default:
		if scriptOutDir == "" {
			return c.captureSchematicSnapshot(ctx, opts, SnapshotModeAuto, "")
		}
		budget := opts.NativeWaitBudget
		if budget <= 0 {
			budget = nativeAutoWaitBudget
		}
		res, err := c.captureNativeSnapshot(ctx, opts, SnapshotModeAuto, scriptOutDir, budget)
		if err == nil {
			return res, nil
		}
		if !isNativeUnavailableErr(err) {
			return VisualSnapshotResult{}, err
		}
		return c.captureSchematicSnapshot(ctx, opts, SnapshotModeAuto, "native_unavailable_fallback")
	}
}

func (c *Client) captureSchematicSnapshot(
	ctx context.Context,
	opts VisualSnapshotOptions,
	modeRequested string,
	fallbackReason string,
) (VisualSnapshotResult, error) {
	modArgs := buildVisualSceneArgs(opts)
	resp, err := c.Read(ctx, protocol.ActionWorldVisualScene, opts.ActorID, modArgs)
	if err != nil {
		return VisualSnapshotResult{}, err
	}

	var scene render.VisualScene
	if err := json.Unmarshal(resp.Data, &scene); err != nil {
		return VisualSnapshotResult{}, exitcode.InternalErr(fmt.Sprintf("解析 world_visual_scene 载荷失败: %v", err), err)
	}
	if scene.AsOfTick == 0 {
		scene.AsOfTick = resp.Tick
	}

	renderOpts := render.Options{
		TilePixels: opts.TilePixels,
		ShowGrid:   opts.ShowGrid,
		ShowCoords: opts.ShowCoords,
		ShowLegend: opts.ShowLegend,
	}
	resolved := render.ResolveOptions(renderOpts)
	pngBytes, imgW, imgH, err := render.RenderSchematicPNG(scene, renderOpts)
	if err != nil {
		return VisualSnapshotResult{}, exitcode.InternalErr(fmt.Sprintf("渲染工程俯视图失败: %v", err), err)
	}

	origin := scene.Origin
	return VisualSnapshotResult{
		ModeRequested:  modeRequested,
		ModeUsed:       SnapshotModeSchematic,
		FallbackReason: fallbackReason,
		Surface:        scene.Surface,
		Center:         scene.Center,
		Origin:         &origin,
		WidthTiles:     scene.Width,
		HeightTiles:    scene.Height,
		ImageWidth:     imgW,
		ImageHeight:    imgH,
		Grid:           resolved.ShowGrid,
		Coords:         resolved.ShowCoords,
		Legend:         resolved.ShowLegend,
		AsOfTick:       scene.AsOfTick,
		EntityCount:    len(scene.Entities),
		ActorCount:     len(scene.Actors),
		FogTiles:       scene.FogTiles,
		PNGBytes:       pngBytes,
	}, nil
}

func (c *Client) captureNativeSnapshot(
	ctx context.Context,
	opts VisualSnapshotOptions,
	modeRequested string,
	scriptOutDir string,
	waitBudget time.Duration,
) (VisualSnapshotResult, error) {
	modArgs := buildScreenshotArgs(opts)
	resp, err := c.Read(ctx, protocol.ActionWorldScreenshot, opts.ActorID, modArgs)
	if err != nil {
		return VisualSnapshotResult{}, err
	}

	var shot nativeScreenshotResp
	if err := json.Unmarshal(resp.Data, &shot); err != nil {
		return VisualSnapshotResult{}, exitcode.InternalErr(fmt.Sprintf("解析 world_screenshot 载荷失败: %v", err), err)
	}
	if shot.AsOfTick == 0 {
		shot.AsOfTick = resp.Tick
	}
	targetPath, err := resolveConfinedSnapshotPath(scriptOutDir, shot.RelativePath)
	if err != nil {
		return VisualSnapshotResult{}, err
	}

	pngBytes, imgW, imgH, err := waitForValidPNGFile(ctx, targetPath, waitBudget)
	if err != nil {
		return VisualSnapshotResult{}, err
	}

	return VisualSnapshotResult{
		ModeRequested: modeRequested,
		ModeUsed:      SnapshotModeNative,
		Surface:       shot.Surface,
		Center:        shot.Position,
		ImageWidth:    imgW,
		ImageHeight:   imgH,
		AsOfTick:      shot.AsOfTick,
		NativeRelPath: shot.RelativePath,
		PNGBytes:      pngBytes,
	}, nil
}

func buildVisualSceneArgs(opts VisualSnapshotOptions) map[string]any {
	args := map[string]any{}
	if strings.TrimSpace(opts.Surface) != "" {
		args["surface"] = strings.TrimSpace(opts.Surface)
	}
	if opts.Position != nil {
		args["center"] = map[string]any{"x": opts.Position.X, "y": opts.Position.Y}
	}
	if len(opts.Area) > 0 {
		args["area"] = opts.Area
	}
	if opts.Width > 0 {
		args["width"] = opts.Width
	}
	if opts.Height > 0 {
		args["height"] = opts.Height
	}
	if opts.Radius > 0 {
		args["radius"] = opts.Radius
	}
	return args
}

func buildScreenshotArgs(opts VisualSnapshotOptions) map[string]any {
	args := map[string]any{}
	if strings.TrimSpace(opts.Surface) != "" {
		args["surface"] = strings.TrimSpace(opts.Surface)
	}
	if opts.Position != nil {
		args["position"] = map[string]any{"x": opts.Position.X, "y": opts.Position.Y}
	}
	if opts.ResolutionX > 0 {
		args["width"] = opts.ResolutionX
	}
	if opts.ResolutionY > 0 {
		args["height"] = opts.ResolutionY
	}
	if opts.Zoom > 0 {
		args["zoom"] = opts.Zoom
	}
	if opts.ShowAltMode != nil {
		args["show_entity_info"] = *opts.ShowAltMode
	}
	return args
}
