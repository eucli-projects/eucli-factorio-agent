package mcp

import (
	"context"
	"fmt"

	"eucli-factorio-agent/internal/calc"
	"eucli-factorio-agent/internal/protocol"
	"eucli-factorio-agent/internal/render"
	"eucli-factorio-agent/internal/service"
)

func (s *Server) handleWorldOverview(ctx context.Context, args map[string]any) ToolCallResult {
	actorID := s.resolveActorForRead(argString(args, "actor_id"))
	modArgs := copyKeys(args,
		"surface", "position", "center", "radius", "cell_size", "max_cells",
		"include_planet_profile", "include_buildings", "include_production", "include_events",
	)
	resp, err := s.svc.Read(ctx, protocol.ActionWorldOverview, actorID, modArgs)
	if err != nil {
		return s.errResult(err)
	}
	return s.okResult(resp.Data, resp.Tick, false)
}

func (s *Server) handleWorldObserve(ctx context.Context, args map[string]any) ToolCallResult {
	actorID := s.resolveActorForRead(argString(args, "actor_id"))
	modArgs := copyKeys(args,
		"surface", "position", "center", "radius", "area",
		"name", "names", "type", "types", "force", "entity_force", "fields",
		"limit", "cursor", "max_bytes", "max_depth", "saturation_limit",
	)
	resp, err := s.svc.Read(ctx, protocol.ActionWorldObserve, actorID, modArgs)
	if err != nil {
		return s.errResult(err)
	}
	return s.okResult(resp.Data, resp.Tick, false)
}

func (s *Server) handleEntityInspect(ctx context.Context, args map[string]any) ToolCallResult {
	_, hasUnit, err := argInt(args, "unit_number")
	if err != nil {
		return s.errResult(err)
	}
	pos, hasPos, err := extractPosition(args)
	if err != nil {
		return s.errResult(err)
	}
	if !hasUnit && !hasPos {
		return s.errResult(invalidArgRPCError("entity_inspect 需要提供 unit_number 或 position {x, y}"))
	}
	actorID := s.resolveActorForRead(argString(args, "actor_id"))
	modArgs := copyKeys(args, "surface", "unit_number", "name", "radius", "fields")
	if hasPos {
		modArgs["position"] = pos
	}
	resp, err := s.svc.Read(ctx, protocol.ActionEntityInspect, actorID, modArgs)
	if err != nil {
		return s.errResult(err)
	}
	return s.okResult(resp.Data, resp.Tick, false)
}

func (s *Server) handleWorldSnapshot(ctx context.Context, args map[string]any) ToolCallResult {
	opts, err := s.parseVisualSnapshotArgs(args)
	if err != nil {
		return s.errResult(err)
	}
	res, err := s.svc.CaptureVisualSnapshot(ctx, opts)
	if err != nil {
		return s.errResult(err)
	}

	meta := map[string]any{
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
		meta["fallback_reason"] = res.FallbackReason
	}
	if res.Origin != nil {
		meta["origin"] = res.Origin
	}
	if res.WidthTiles > 0 {
		meta["width_tiles"] = res.WidthTiles
		meta["height_tiles"] = res.HeightTiles
		meta["entity_count"] = res.EntityCount
		meta["actor_count"] = res.ActorCount
		meta["fog_tiles"] = res.FogTiles
	}
	if res.NativeRelPath != "" {
		meta["native_rel_path"] = res.NativeRelPath
	}
	return buildImageToolResult(meta, res.AsOfTick, res.PNGBytes, DefaultMaxImageResultSize)
}

func (s *Server) parseVisualSnapshotArgs(args map[string]any) (service.VisualSnapshotOptions, error) {
	opts := service.VisualSnapshotOptions{
		ActorID:         s.resolveActorForRead(argString(args, "actor_id")),
		Mode:            argString(args, "mode"),
		Surface:         argString(args, "surface"),
		ScriptOutputDir: argString(args, "script_output_dir"),
	}
	pos, err := extractOptionalSnapshotPos(args)
	if err != nil {
		return opts, err
	}
	opts.Position = pos

	if area, ok, err := argMap(args, "area"); err != nil {
		return opts, err
	} else if ok {
		opts.Area = area
	}
	if err := applySnapshotNumericArgs(&opts, args); err != nil {
		return opts, err
	}
	if err := applySnapshotBoolArgs(&opts, args); err != nil {
		return opts, err
	}
	return opts, nil
}

func extractOptionalSnapshotPos(args map[string]any) (*render.Point, error) {
	if _, hasPos := args["position"]; hasPos {
		m, ok, err := extractPosition(args)
		if err != nil || !ok {
			return nil, err
		}
		return &render.Point{X: m["x"].(float64), Y: m["y"].(float64)}, nil
	}
	if c, ok, err := argMap(args, "center"); err != nil {
		return nil, err
	} else if ok {
		m, okPos, errPos := extractPosition(map[string]any{"position": c})
		if errPos != nil || !okPos {
			return nil, errPos
		}
		return &render.Point{X: m["x"].(float64), Y: m["y"].(float64)}, nil
	}
	m, ok, err := extractPosition(args)
	if err != nil || !ok {
		return nil, err
	}
	return &render.Point{X: m["x"].(float64), Y: m["y"].(float64)}, nil
}

func applySnapshotNumericArgs(opts *service.VisualSnapshotOptions, args map[string]any) error {
	intTargets := []struct {
		key string
		dst *int
	}{
		{"width", &opts.Width},
		{"height", &opts.Height},
		{"tile_px", &opts.TilePixels},
		{"resolution_x", &opts.ResolutionX},
		{"resolution_y", &opts.ResolutionY},
	}
	for _, item := range intTargets {
		v, ok, err := argInt(args, item.key)
		if err != nil {
			return err
		}
		if ok {
			if v <= 0 {
				return invalidArgRPCError(fmt.Sprintf("参数 %q 必须是正整数", item.key))
			}
			*item.dst = v
		}
	}
	if r, ok, err := argFloat(args, "radius"); err != nil {
		return err
	} else if ok {
		if r <= 0 {
			return invalidArgRPCError("参数 \"radius\" 必须是正数")
		}
		opts.Radius = r
	}
	if z, ok, err := argFloat(args, "zoom"); err != nil {
		return err
	} else if ok {
		if z <= 0 {
			return invalidArgRPCError("参数 \"zoom\" 必须是正数")
		}
		opts.Zoom = z
	}
	return nil
}

func applySnapshotBoolArgs(opts *service.VisualSnapshotOptions, args map[string]any) error {
	boolTargets := []struct {
		key string
		dst **bool
	}{
		{"grid", &opts.ShowGrid},
		{"coords", &opts.ShowCoords},
		{"legend", &opts.ShowLegend},
		{"show_entity_info", &opts.ShowAltMode},
	}
	for _, item := range boolTargets {
		v, ok, err := argBool(args, item.key)
		if err != nil {
			return err
		}
		if ok {
			*item.dst = render.BoolPtr(v)
		}
	}
	return nil
}

func (s *Server) handleBlueprintPlan(ctx context.Context, args map[string]any) ToolCallResult {
	op := argString(args, "op")
	if op == "" {
		return s.errResult(invalidArgRPCError("blueprint_plan 需要非空 op"))
	}
	switch op {
	case "decode":
		return s.handleBlueprintDecode(ctx, args)
	case "encode":
		return s.handleBlueprintEncode(args)
	case "get_occupancy", "trace_belt", "check_train_stop", "find_buildable":
		actorID := s.resolveActorForRead(argString(args, "actor_id"))
		modArgs := copyKeys(args,
			"op", "position", "area", "radius", "direction",
			"surface", "entity_name", "unit_number",
			"width", "height", "size",
		)
		resp, err := s.svc.Read(ctx, protocol.ActionBlueprintPlan, actorID, modArgs)
		if err != nil {
			return s.errResult(err)
		}
		return s.okResult(resp.Data, resp.Tick, false)
	case "annotate":
		actorID, err := s.resolveActorForWrite(argString(args, "actor_id"))
		if err != nil {
			return s.errResult(err)
		}
		modArgs := copyKeys(args,
			"op", "position", "area", "shape", "unit_number", "target_unit_number",
			"surface", "text", "tag", "clear", "all", "ttl_ticks", "radius",
			"color", "width", "filled", "scale",
		)
		if _, hasTarget := modArgs["target_unit_number"]; !hasTarget {
			if unitNum, ok := modArgs["unit_number"]; ok {
				modArgs["target_unit_number"] = unitNum
			}
		}
		return s.submitAction(ctx, actorID, argString(args, "request_id"), protocol.ActionWorldAnnotate, modArgs, 0)
	case "queue_submit":
		actorID, err := s.resolveActorForWrite(argString(args, "actor_id"))
		if err != nil {
			return s.errResult(err)
		}
		modArgs := copyKeys(args, "steps", "expected_revision", "guards", "as_of_tick")
		return s.submitAction(ctx, actorID, argString(args, "request_id"), protocol.ActionQueueSubmit, modArgs, 0)
	case "place_ghosts", "remove_ghosts", "mark_deconstruction":
		actorID, err := s.resolveActorForWrite(argString(args, "actor_id"))
		if err != nil {
			return s.errResult(err)
		}
		modArgs := copyKeys(args,
			"op", "blueprint", "entities", "ghosts", "dry_run",
			"plan_id", "names", "positions", "position", "area",
			"radius", "direction", "surface", "as_of_tick",
		)
		return s.submitAction(ctx, actorID, argString(args, "request_id"), protocol.ActionBlueprintPlan, modArgs, 0)
	default:
		return s.errResult(invalidArgRPCError(fmt.Sprintf("不支持的 blueprint_plan op=%q", op)))
	}
}

func (s *Server) handleBlueprintDecode(ctx context.Context, args map[string]any) ToolCallResult {
	bp := argString(args, "blueprint")
	if bp == "" {
		return s.errResult(invalidArgRPCError("blueprint_plan(decode) 需要非空 blueprint 字符串"))
	}
	includeRaw, _, err := argBool(args, "include_raw")
	if err != nil {
		return s.errResult(err)
	}
	if eng, loadErr := s.tryLoadCalcEngine(ctx); loadErr == nil && eng != nil {
		summary, decErr := eng.DecodeBlueprint(bp, includeRaw)
		if decErr != nil {
			return s.errResult(invalidArgRPCError(decErr.Error()))
		}
		return s.okResult(summary, 0, false)
	}
	summary, decErr := calc.DecodeBlueprint(bp, includeRaw)
	if decErr != nil {
		return s.errResult(invalidArgRPCError(decErr.Error()))
	}
	return s.okResult(summary, 0, false)
}

func (s *Server) handleBlueprintEncode(args map[string]any) ToolCallResult {
	raw, ok, err := argMap(args, "raw")
	if err != nil {
		return s.errResult(err)
	}
	if !ok || len(raw) == 0 {
		return s.errResult(invalidArgRPCError("blueprint_plan(encode) 需要非空对象 raw"))
	}
	encoded, err := calc.EncodeBlueprint(raw)
	if err != nil {
		return s.errResult(invalidArgRPCError(err.Error()))
	}
	return s.okResult(map[string]any{"blueprint": encoded}, 0, false)
}
