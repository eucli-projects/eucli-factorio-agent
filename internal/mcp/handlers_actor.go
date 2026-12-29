package mcp

import (
	"context"
	"encoding/json"
	"fmt"

	"eucli-factorio-agent/internal/protocol"
)

func (s *Server) handleActorList(ctx context.Context, _ map[string]any) ToolCallResult {
	resp, err := s.svc.Read(ctx, protocol.ActionActorList, "", nil)
	if err != nil {
		return s.errResult(err)
	}
	return s.okResult(resp.Data, resp.Tick, false)
}

func (s *Server) handleActorClaim(ctx context.Context, args map[string]any) ToolCallResult {
	actorID, err := s.resolveActorForWrite(argString(args, "actor_id"))
	if err != nil {
		return s.errResult(err)
	}
	if actorID == "" {
		return s.errResult(invalidArgRPCError("actor_claim 需要提供 actor_id（或启动时通过 --actor 绑定）"))
	}

	release, _, err := argBool(args, "release")
	if err != nil {
		return s.errResult(err)
	}
	if release {
		destroy, _, derr := argBool(args, "destroy")
		if derr != nil {
			return s.errResult(derr)
		}
		resp, rerr := s.svc.ReleaseActor(ctx, actorID, 0, destroy)
		if rerr != nil {
			return s.errResult(rerr)
		}
		return s.okResult(resp.Data, resp.Tick, true)
	}

	modArgs := copyKeys(args, "force", "surface", "position", "heartbeat_timeout_ticks", "reflex_enabled", "display_name", "color", "show_ai_tag")
	resp, err := s.svc.ClaimActor(ctx, actorID, modArgs)
	if err != nil {
		return s.errResult(err)
	}
	lease := s.svc.ActiveLease()
	if lease.ActorID != "" && lease.Epoch > 0 {
		// Best-effort heartbeat activation when backed by a live RCON client.
		_ = s.svc.StartHeartbeat(s.lifeCtx, lease.ActorID, lease.Epoch)
	}
	return s.okResult(resp.Data, resp.Tick, true)
}

func (s *Server) handleActorStatus(ctx context.Context, args map[string]any) ToolCallResult {
	actorID := s.resolveActorForRead(argString(args, "actor_id"))
	if actorID == "" {
		return s.errResult(invalidArgRPCError("actor_status 需要提供 actor_id 或先通过 actor_claim 绑定角色"))
	}
	resp, err := s.svc.Read(ctx, protocol.ActionActorStatus, actorID, map[string]any{"actor_id": actorID})
	if err != nil {
		return s.errResult(err)
	}

	incEvents, _, err := argBool(args, "include_events")
	if err != nil {
		return s.errResult(err)
	}
	uncertain, _ := s.svc.ListUncertain(actorID)
	if !incEvents && len(uncertain) == 0 {
		return s.okResult(resp.Data, resp.Tick, false)
	}

	merged := map[string]any{}
	if len(resp.Data) > 0 {
		_ = json.Unmarshal(resp.Data, &merged)
	}
	if len(uncertain) > 0 {
		merged["uncertain_requests"] = uncertain
	}
	if incEvents {
		if evResp, evErr := s.svc.Read(ctx, protocol.ActionEventsSum, actorID, map[string]any{"actor_id": actorID}); evErr == nil {
			merged["events_summary"] = evResp.Data
		}
	}
	return s.okResult(merged, resp.Tick, false)
}

func (s *Server) handleActorMove(ctx context.Context, args map[string]any) ToolCallResult {
	actorID, err := s.resolveActorForWrite(argString(args, "actor_id"))
	if err != nil {
		return s.errResult(err)
	}
	pos, hasPos, err := extractPosition(args)
	if err != nil {
		return s.errResult(err)
	}
	if !hasPos {
		return s.errResult(invalidArgRPCError("actor_move 需要坐标 x/y 或 position {x, y}"))
	}
	waitMs, err := resolveWaitMs(args, DefaultActionWaitMs)
	if err != nil {
		return s.errResult(err)
	}
	modArgs := map[string]any{"position": pos}
	if r, ok, rerr := argFloat(args, "radius"); rerr != nil {
		return s.errResult(rerr)
	} else if ok {
		modArgs["radius"] = r
	}
	return s.submitAction(ctx, actorID, argString(args, "request_id"), protocol.ActionActorMove, modArgs, waitMs)
}

func (s *Server) handleActorMine(ctx context.Context, args map[string]any) ToolCallResult {
	actorID, err := s.resolveActorForWrite(argString(args, "actor_id"))
	if err != nil {
		return s.errResult(err)
	}
	modArgs := copyKeys(args, "position", "unit_number", "name", "type", "radius", "count", "allow_foreign_building")
	if len(modArgs) == 0 {
		return s.errResult(invalidArgRPCError("actor_mine 至少需要提供 position、unit_number、name 或 type 之一"))
	}
	waitMs, err := resolveWaitMs(args, DefaultActionWaitMs)
	if err != nil {
		return s.errResult(err)
	}
	return s.submitAction(ctx, actorID, argString(args, "request_id"), protocol.ActionActorMine, modArgs, waitMs)
}

func (s *Server) handleActorCraft(ctx context.Context, args map[string]any) ToolCallResult {
	actorID, err := s.resolveActorForWrite(argString(args, "actor_id"))
	if err != nil {
		return s.errResult(err)
	}
	recipe := argString(args, "recipe")
	if recipe == "" {
		return s.errResult(invalidArgRPCError("actor_craft 需要非空 recipe"))
	}
	count := 1
	if c, ok, cerr := argInt(args, "count"); cerr != nil {
		return s.errResult(cerr)
	} else if ok {
		if c < 1 {
			return s.errResult(invalidArgRPCError("actor_craft 的 count 必须 >= 1"))
		}
		count = c
	}
	waitMs, err := resolveWaitMs(args, DefaultActionWaitMs)
	if err != nil {
		return s.errResult(err)
	}
	modArgs := map[string]any{"recipe": recipe, "count": count}
	return s.submitAction(ctx, actorID, argString(args, "request_id"), protocol.ActionActorCraft, modArgs, waitMs)
}

func (s *Server) handleActorPlace(ctx context.Context, args map[string]any) ToolCallResult {
	actorID, err := s.resolveActorForWrite(argString(args, "actor_id"))
	if err != nil {
		return s.errResult(err)
	}
	name := argString(args, "name")
	if name == "" {
		return s.errResult(invalidArgRPCError("actor_place 需要非空实体名 name"))
	}
	pos, hasPos, err := extractPosition(args)
	if err != nil {
		return s.errResult(err)
	}
	if !hasPos {
		return s.errResult(invalidArgRPCError("actor_place 需要 position {x, y}"))
	}
	modArgs := copyKeys(args, "direction", "mode", "count", "step", "line_direction", "fast_replace", "quality", "as_of_tick")
	modArgs["name"] = name
	modArgs["position"] = pos
	return s.submitAction(ctx, actorID, argString(args, "request_id"), protocol.ActionActorPlace, modArgs, 0)
}

func (s *Server) handleActorTransfer(ctx context.Context, args map[string]any) ToolCallResult {
	actorID, err := s.resolveActorForWrite(argString(args, "actor_id"))
	if err != nil {
		return s.errResult(err)
	}
	op := argString(args, "op")
	if op == "" {
		op = argString(args, "direction")
	}
	if op != "put" && op != "take" {
		return s.errResult(invalidArgRPCError("actor_transfer 的 op 必须为 put 或 take"))
	}
	item := argString(args, "item")
	if item == "" {
		return s.errResult(invalidArgRPCError("actor_transfer 需要非空 item"))
	}
	count, hasCount, err := argInt(args, "count")
	if err != nil {
		return s.errResult(err)
	}
	if !hasCount || count < 1 {
		return s.errResult(invalidArgRPCError("actor_transfer 需要整数 count >= 1"))
	}
	modArgs := copyKeys(args, "unit_number", "position", "name", "inventory", "quality", "allow_base_supply")
	modArgs["direction"] = op
	modArgs["item"] = item
	modArgs["count"] = count
	return s.submitAction(ctx, actorID, argString(args, "request_id"), protocol.ActionActorTransfer, modArgs, 0)
}

func (s *Server) handleActorConfigure(ctx context.Context, args map[string]any) ToolCallResult {
	op := argString(args, "op")
	if op == "" {
		return s.errResult(invalidArgRPCError("actor_configure 需要非空 op"))
	}
	if op == "emergency_stop" || op == "emergency_reset" {
		return s.handleEmergencySwitch(ctx, op, args)
	}
	actorID, err := s.resolveActorForWrite(argString(args, "actor_id"))
	if err != nil {
		return s.errResult(err)
	}
	reqID := argString(args, "request_id")
	action, modArgs, defaultWait, err := routeConfigureOp(op, args)
	if err != nil {
		return s.errResult(err)
	}
	waitMs := 0
	if defaultWait > 0 {
		waitMs, err = resolveWaitMs(args, defaultWait)
		if err != nil {
			return s.errResult(err)
		}
	}
	return s.submitAction(ctx, actorID, reqID, action, modArgs, waitMs)
}

func (s *Server) handleEmergencySwitch(ctx context.Context, op string, args map[string]any) ToolCallResult {
	if reqActor := argString(args, "actor_id"); reqActor != "" {
		if _, err := s.resolveActorForWrite(reqActor); err != nil {
			return s.errResult(err)
		}
	}
	action := protocol.ActionEmergStop
	if op == "emergency_reset" {
		action = protocol.ActionEmergReset
	}
	modArgs := copyKeys(args, "reason")
	return s.submitAction(ctx, "", argString(args, "request_id"), action, modArgs, 0)
}

func routeConfigureOp(op string, args map[string]any) (string, map[string]any, int, error) {
	switch op {
	case "set_recipe", "rotate", "set_filter", "wire_connect", "wire_disconnect", "deconstruct", "research_queue", "set_reflex", "set_profile":
		modArgs := copyKeys(args,
			"op", "unit_number", "position", "name", "surface", "recipe", "quality",
			"reverse", "index", "filter", "wire", "target_unit_number", "target_position", "target_name",
			"technology", "cancel", "reflex_enabled", "display_name", "clear_display_name", "color", "show_ai_tag", "allow_foreign_building",
		)
		return protocol.ActionActorConfigure, modArgs, 0, nil
	case "construct":
		return protocol.ActionActorConstruct, copyKeys(args, "position", "radius"), DefaultActionWaitMs, nil
	case "repair":
		return protocol.ActionActorRepair, copyKeys(args, "unit_number", "position", "name"), DefaultActionWaitMs, nil
	case "vehicle_enter":
		modArgs := copyKeys(args, "unit_number", "position", "name")
		modArgs["op"] = "enter"
		return protocol.ActionActorVehicle, modArgs, 0, nil
	case "vehicle_exit":
		return protocol.ActionActorVehicle, map[string]any{"op": "exit"}, 0, nil
	case "vehicle_drive":
		modArgs := copyKeys(args, "acceleration", "steering", "ticks")
		modArgs["op"] = "drive"
		return protocol.ActionActorVehicle, modArgs, DefaultActionWaitMs, nil
	case "space_travel":
		modArgs := copyKeys(args, "position", "silo_position", "platform", "platform_index")
		travelOp := argString(args, "travel_op")
		if travelOp == "" {
			travelOp = "status"
		}
		modArgs["op"] = travelOp
		return protocol.ActionSpaceTravel, modArgs, 0, nil
	default:
		return "", nil, 0, invalidArgRPCError(fmt.Sprintf("不支持的 actor_configure op=%q", op))
	}
}

func (s *Server) handleTaskWait(ctx context.Context, args map[string]any) ToolCallResult {
	taskID := argString(args, "task_id")
	if taskID == "" {
		return s.errResult(invalidArgRPCError("task_wait 需要非空 task_id"))
	}
	waitMs, err := resolveWaitMs(args, DefaultActionWaitMs)
	if err != nil {
		return s.errResult(err)
	}
	receipt, err := s.svc.WaitTask(ctx, taskID, waitMs)
	if err != nil {
		return s.errResult(err)
	}
	return s.okResult(receipt, receipt.UpdatedTick, false)
}

func (s *Server) handleTaskCancel(ctx context.Context, args map[string]any) ToolCallResult {
	emergStop, _, err := argBool(args, "emergency_stop")
	if err != nil {
		return s.errResult(err)
	}
	if emergStop {
		return s.handleEmergencySwitch(ctx, "emergency_stop", args)
	}
	emergReset, _, err := argBool(args, "emergency_reset")
	if err != nil {
		return s.errResult(err)
	}
	if emergReset {
		return s.handleEmergencySwitch(ctx, "emergency_reset", args)
	}

	actorID, err := s.resolveActorForWrite(argString(args, "actor_id"))
	if err != nil {
		return s.errResult(err)
	}
	if actorID == "" {
		return s.errResult(invalidArgRPCError("task_cancel 需要 actor_id 或已绑定会话角色"))
	}
	cancelCrafting, _, err := argBool(args, "cancel_crafting")
	if err != nil {
		return s.errResult(err)
	}
	reason := argString(args, "reason")
	if reason == "" {
		reason = "mcp_task_cancel"
	}
	resp, err := s.svc.CancelTask(ctx, actorID, 0, reason, cancelCrafting)
	if err != nil {
		return s.errResult(err)
	}
	return s.okResult(resp.Data, resp.Tick, true)
}

func (s *Server) handleTaskResume(ctx context.Context, args map[string]any) ToolCallResult {
	reqID := argString(args, "request_id")
	if reqID == "" {
		actorFilter := argString(args, "actor_id")
		entries, err := s.svc.ListUncertain(actorFilter)
		if err != nil {
			return s.errResult(err)
		}
		return s.okResult(map[string]any{
			"count":   len(entries),
			"entries": entries,
		}, 0, false)
	}
	res, err := s.svc.ResumeTask(ctx, reqID)
	if err != nil {
		return s.errResult(err)
	}
	return s.okResult(res, 0, false)
}

func (s *Server) submitAction(
	ctx context.Context,
	actorID, reqID, action string,
	modArgs map[string]any,
	waitMs int,
) ToolCallResult {
	res, err := s.svc.Submit(ctx, protocol.Request{
		RID:     reqID,
		ActorID: actorID,
		Action:  action,
		Args:    modArgs,
	}, waitMs)
	if err != nil {
		return s.errResult(err)
	}
	return s.okResult(res, res.Tick, true)
}
