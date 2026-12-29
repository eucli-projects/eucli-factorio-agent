package cli

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"eucli-factorio-agent/internal/datadir"
	"eucli-factorio-agent/internal/exitcode"
	"eucli-factorio-agent/internal/render"
	"eucli-factorio-agent/internal/service"
)

type worldSnapshotFlags struct {
	pos             posFlags
	mode            string
	surface         string
	width           int
	height          int
	radius          float64
	tilePx          int
	grid            *bool
	coords          *bool
	legend          *bool
	zoom            float64
	resW            int
	resH            int
	altMode         *bool
	scriptOutputDir string
	outPath         string
	includeBase64   bool
}

func (f *worldSnapshotFlags) consume(rest []string, i *int, name, inline string, hasInline bool) (bool, error) {
	if ok, err := f.pos.consume(rest, i, name, inline, hasInline); ok || err != nil {
		return ok, err
	}
	if ok, err := f.consumeStringFlags(rest, i, name, inline, hasInline); ok || err != nil {
		return ok, err
	}
	if ok, err := f.consumeNumericFlags(rest, i, name, inline, hasInline); ok || err != nil {
		return ok, err
	}
	return f.consumeBoolFlags(name, inline, hasInline)
}

func (f *worldSnapshotFlags) consumeStringFlags(rest []string, i *int, name, inline string, hasInline bool) (bool, error) {
	switch name {
	case "--mode":
		v, err := consumeFlagValue(rest, i, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		f.mode = strings.TrimSpace(v)
		return true, nil
	case "--surface":
		v, err := consumeFlagValue(rest, i, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		f.surface = strings.TrimSpace(v)
		return true, nil
	case "--script-output-dir":
		v, err := consumeFlagValue(rest, i, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		f.scriptOutputDir = strings.TrimSpace(v)
		return true, nil
	case "--out":
		v, err := consumeFlagValue(rest, i, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		f.outPath = strings.TrimSpace(v)
		return true, nil
	default:
		return false, nil
	}
}

func (f *worldSnapshotFlags) consumeNumericFlags(rest []string, i *int, name, inline string, hasInline bool) (bool, error) {
	switch name {
	case "--width", "--height", "--tile-px", "--res-w", "--res-h":
		v, err := consumeFlagValue(rest, i, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		n, err := parsePosInt(v, name)
		if err != nil {
			return false, err
		}
		switch name {
		case "--width":
			f.width = n
		case "--height":
			f.height = n
		case "--tile-px":
			f.tilePx = n
		case "--res-w":
			f.resW = n
		case "--res-h":
			f.resH = n
		}
		return true, nil
	case "--radius", "--zoom":
		v, err := consumeFlagValue(rest, i, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		val, err := parsePosFloat(v, name)
		if err != nil {
			return false, err
		}
		if name == "--radius" {
			f.radius = val
		} else {
			f.zoom = val
		}
		return true, nil
	default:
		return false, nil
	}
}

func (f *worldSnapshotFlags) consumeBoolFlags(name, inline string, hasInline bool) (bool, error) {
	switch name {
	case "--grid":
		val, err := parseBoolFlag(name, inline, hasInline)
		if err != nil {
			return false, err
		}
		f.grid = render.BoolPtr(val)
		return true, nil
	case "--coords":
		val, err := parseBoolFlag(name, inline, hasInline)
		if err != nil {
			return false, err
		}
		f.coords = render.BoolPtr(val)
		return true, nil
	case "--legend":
		val, err := parseBoolFlag(name, inline, hasInline)
		if err != nil {
			return false, err
		}
		f.legend = render.BoolPtr(val)
		return true, nil
	case "--alt-mode":
		val, err := parseBoolFlag(name, inline, hasInline)
		if err != nil {
			return false, err
		}
		f.altMode = render.BoolPtr(val)
		return true, nil
	case "--include-base64":
		val, err := parseBoolFlag(name, inline, hasInline)
		if err != nil {
			return false, err
		}
		f.includeBase64 = val
		return true, nil
	default:
		return false, nil
	}
}

func (f *worldSnapshotFlags) toOptions(actorID string) (service.VisualSnapshotOptions, error) {
	var pos *render.Point
	if f.pos.xSet != f.pos.ySet {
		return service.VisualSnapshotOptions{}, exitcode.InvalidArg("--x 与 --y 必须成对提供")
	}
	if f.pos.xSet {
		pos = &render.Point{X: f.pos.xVal, Y: f.pos.yVal}
	}
	return service.VisualSnapshotOptions{
		ActorID:         actorID,
		Mode:            f.mode,
		Surface:         f.surface,
		Position:        pos,
		Width:           f.width,
		Height:          f.height,
		Radius:          f.radius,
		TilePixels:      f.tilePx,
		ShowGrid:        f.grid,
		ShowCoords:      f.coords,
		ShowLegend:      f.legend,
		Zoom:            f.zoom,
		ResolutionX:     f.resW,
		ResolutionY:     f.resH,
		ShowAltMode:     f.altMode,
		ScriptOutputDir: f.scriptOutputDir,
	}, nil
}

func (a *appContext) cmdWorldSnapshot(rest []string) error {
	var f worldSnapshotFlags
	wantHelp, err := a.parseFlagLoop(rest, "world snapshot", nil, func(i *int, name, inline string, hasInline bool) (bool, error) {
		return f.consume(rest, i, name, inline, hasInline)
	})
	if err != nil {
		return err
	}
	if wantHelp {
		return printSubcommandHelp(a.stdout, "world")
	}

	opts, err := f.toOptions(a.resolveActorID())
	if err != nil {
		return err
	}

	resolvedDir, err := datadir.Resolve(a.dataDirProvided, a.dataDirValue)
	if err != nil {
		return err
	}

	svc, err := a.openService()
	if err != nil {
		return err
	}
	defer func() { _ = svc.Close() }()

	res, err := svc.CaptureVisualSnapshot(context.Background(), opts)
	if err != nil {
		return err
	}

	outPath, err := writeSnapshotPNG(f.outPath, resolvedDir.Path, res.AsOfTick, res.PNGBytes)
	if err != nil {
		return err
	}

	return a.renderSnapshotOutput(outPath, res, f.includeBase64)
}

func writeSnapshotPNG(explicitOut, dataDirPath string, tick uint64, pngBytes []byte) (string, error) {
	target := strings.TrimSpace(explicitOut)
	if target == "" {
		target = filepath.Join(dataDirPath, "snapshots", fmt.Sprintf("snapshot-%d.png", tick))
	} else {
		absTarget, err := filepath.Abs(target)
		if err != nil {
			return "", exitcode.InvalidArg(fmt.Sprintf("无法解析输出路径 %q: %v", target, err))
		}
		target = absTarget
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return "", exitcode.SourceErr("SNAPSHOT_WRITE_FAILED", fmt.Sprintf("无法创建快照目录 %q: %v", filepath.Dir(target), err), err)
	}
	if err := os.WriteFile(target, pngBytes, 0o644); err != nil {
		return "", exitcode.SourceErr("SNAPSHOT_WRITE_FAILED", fmt.Sprintf("写入快照 PNG %q 失败: %v", target, err), err)
	}
	return target, nil
}

func (a *appContext) renderSnapshotOutput(outPath string, res service.VisualSnapshotResult, includeBase64 bool) error {
	if a.jsonMode {
		payload := map[string]any{
			"out_path":       outPath,
			"mode_requested": res.ModeRequested,
			"mode_used":      res.ModeUsed,
			"surface":        res.Surface,
			"center":         res.Center,
			"image_width":    res.ImageWidth,
			"image_height":   res.ImageHeight,
			"png_bytes":      len(res.PNGBytes),
			"grid":           res.Grid,
			"coords":         res.Coords,
			"legend":         res.Legend,
			"as_of_tick":     res.AsOfTick,
		}
		if res.FallbackReason != "" {
			payload["fallback_reason"] = res.FallbackReason
		}
		if res.Origin != nil {
			payload["origin"] = res.Origin
		}
		if res.WidthTiles > 0 {
			payload["width_tiles"] = res.WidthTiles
			payload["height_tiles"] = res.HeightTiles
			payload["entity_count"] = res.EntityCount
			payload["actor_count"] = res.ActorCount
			payload["fog_tiles"] = res.FogTiles
		}
		if res.NativeRelPath != "" {
			payload["native_rel_path"] = res.NativeRelPath
		}
		if includeBase64 {
			payload["image_base64"] = base64.StdEncoding.EncodeToString(res.PNGBytes)
		}
		return a.writeJSON(payload)
	}

	_, _ = fmt.Fprintf(a.stdout, "[world snapshot] mode=%s surface=%s tick=%d image=%dx%d bytes=%d grid=%v coords=%v out=%s\n",
		res.ModeUsed, res.Surface, res.AsOfTick, res.ImageWidth, res.ImageHeight, len(res.PNGBytes), res.Grid, res.Coords, outPath)
	return nil
}
