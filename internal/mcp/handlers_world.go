package mcp

import (
	"context"
	"fmt"

	"eucli-factorio-agent/internal/calc"
	"eucli-factorio-agent/internal/protocol"
)

func (s *Server) handleWorldOverview(ctx context.Context, args map[string]any) ToolCallResult {
	actorID := s.resolveActorForRead(argString(args, "actor_id"))
	modArgs := copyKeys(args,
		"surface", "position", "radius", "cell_size",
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
		"name", "names", "type", "types", "force", "fields",
		"limit", "cursor", "max_bytes", "max_depth",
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
			"op", "position", "unit_number", "surface", "text",
			"tag", "clear", "ttl_ticks", "radius", "color",
		)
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
