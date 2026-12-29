-- lib/actions.lua: unified physical action dispatcher, task lifecycle manager,
-- bounded task receipt archive, and tick driver.

local util = require("lib.util")
local proto = require("lib.protocol")
local events = require("lib.events")
local agents = require("lib.agents")
local space_travel = require("lib.space_travel")
local move = require("lib.actions_move")
local mine_craft = require("lib.actions_mine_craft")
local place = require("lib.actions_place")
local interact = require("lib.actions_interact")

local M = {}

local MAX_TASK_ARCHIVE = 256

function M.ensure_storage()
  storage.tasks = storage.tasks or {
    seq = 0,
    by_id = {},
    order = {}
  }
  move.ensure_storage()
end

local function make_receipt(task)
  return {
    task_id = task.task_id,
    rid = task.rid,
    actor_id = task.actor_id,
    action = task.action,
    status = task.status,
    started_tick = task.started_tick,
    updated_tick = task.updated_tick,
    observed_progress = task.observed_progress,
    result = task.result,
    error = task.error
  }
end

local function archive_task(task)
  M.ensure_storage()
  local store = storage.tasks
  store.by_id[task.task_id] = make_receipt(task)
  store.order[#store.order + 1] = task.task_id
  while #store.order > MAX_TASK_ARCHIVE do
    local old_id = table.remove(store.order, 1)
    store.by_id[old_id] = nil
  end
end

function M.finish_task(rec, status, result, err_obj)
  local task = rec and rec.active_task
  if not task then
    return nil
  end
  task.status = status
  task.updated_tick = game and game.tick or 0
  task.result = result
  task.error = err_obj
  rec.active_task = nil
  rec.last_task = make_receipt(task)
  archive_task(task)

  local ev_kind = status == "completed" and "task_completed" or (status == "cancelled" and "task_cancelled" or "task_failed")
  events.push_actor(rec.actor_id, ev_kind, {
    task_id = task.task_id,
    action = task.action,
    status = status,
    error = err_obj
  })
  return rec.last_task
end

function M.cancel_active_task(rec, reason)
  if not (rec and rec.active_task) then
    return nil
  end
  local action = rec.active_task.action
  agents.stop_controls(rec)
  if action == "actor_craft" then
    agents.cancel_crafting_queue(rec)
  end
  return M.finish_task(rec, "cancelled", { reason = reason or "cancelled" }, nil)
end

function M.start_task(rec, rid, action, state)
  M.ensure_storage()
  if rec.active_task then
    M.cancel_active_task(rec, "replaced_by_" .. action)
  end
  storage.tasks.seq = storage.tasks.seq + 1
  local task_id = "task-" .. tostring(game.tick) .. "-" .. tostring(storage.tasks.seq)
  local task = {
    task_id = task_id,
    rid = rid,
    actor_id = rec.actor_id,
    action = action,
    status = "running",
    started_tick = game.tick,
    updated_tick = game.tick,
    observed_progress = {},
    state = state or {}
  }
  rec.active_task = task
  return make_receipt(task)
end

function M.handle_task_status(rid, req)
  M.ensure_storage()
  local args = type(req.args) == "table" and req.args or {}
  local task_id = type(args.task_id) == "string" and args.task_id or ""
  if task_id ~= "" then
    local ids = util.sorted_keys(storage.agents or {})
    for i = 1, #ids do
      local rec = storage.agents[ids[i]]
      if rec and rec.active_task and rec.active_task.task_id == task_id then
        return proto.make_ok(rid, make_receipt(rec.active_task))
      end
    end
    local archived = storage.tasks.by_id[task_id]
    if archived then
      return proto.make_ok(rid, archived)
    end
    return proto.make_err(rid, "INVALID_ARGUMENT", "unknown task_id: " .. task_id, "not_happened", false)
  end

  local actor_id = (type(args.actor_id) == "string" and args.actor_id ~= "" and args.actor_id) or req.actor_id
  local rec = actor_id and storage.agents and storage.agents[actor_id]
  if not rec then
    return proto.make_err(rid, "ACTOR_NOT_FOUND", "unknown actor_id: " .. tostring(actor_id), "not_happened", false)
  end
  if rec.active_task then
    return proto.make_ok(rid, make_receipt(rec.active_task))
  end
  if rec.last_task then
    return proto.make_ok(rid, rec.last_task)
  end
  return proto.make_ok(rid, { actor_id = actor_id, status = "idle" })
end

function M.handle_task_cancel(rid, req)
  local args = type(req.args) == "table" and req.args or {}
  local actor_id = (type(args.actor_id) == "string" and args.actor_id ~= "" and args.actor_id) or req.actor_id
  local epoch = type(args.epoch) == "number" and args.epoch or req.epoch
  local rec, err_resp = agents.require_lease(rid, actor_id, epoch)
  if err_resp then
    return err_resp
  end
  local cancelled = M.cancel_active_task(rec, args.reason or "task_cancel")
  agents.stop_controls(rec)
  if args.cancel_crafting == true then
    agents.cancel_crafting_queue(rec)
  end
  return proto.make_ok(rid, {
    actor_id = actor_id,
    cancelled = cancelled ~= nil,
    task = cancelled
  })
end

function M.dispatch_action(rid, req, rec)
  local action = req.action
  local args = type(req.args) == "table" and req.args or {}

  if action == "space_travel" then
    local op = type(args.op) == "string" and args.op or "status"
    if op == "status" then
      return proto.make_ok(rid, space_travel.status(rec))
    elseif op == "board_rocket" then
      return space_travel.board_rocket(rid, rec, args, function(r)
        M.cancel_active_task(r, "boarded_rocket")
        agents.stop_controls(r)
      end)
    elseif op == "land_on_planet" then
      return space_travel.land_on_planet(rid, rec)
    end
    return proto.make_err(rid, "INVALID_ARGUMENT", "unsupported space_travel op: " .. op, "not_happened", false)
  end

  if space_travel.is_in_transit(rec) then
    return proto.make_err(rid, "INVALID_ARGUMENT", "actor is currently riding a cargo pod (" .. rec.travel.state .. ")", "not_happened", true)
  end
  if space_travel.is_aboard(rec) then
    if action == "actor_configure" then
      return interact.handle_configure(rid, rec, args, true)
    end
    return proto.make_err(rid, "INVALID_ARGUMENT", "actor is aboard platform (remote-only mode); physical action forbidden: " .. action, "not_happened", false)
  end

  if action == "actor_move" then
    return move.start_move(rid, rec, args, M.start_task)
  elseif action == "actor_mine" then
    return mine_craft.start_mine(rid, rec, args, M.start_task)
  elseif action == "actor_craft" then
    return mine_craft.start_craft(rid, rec, args, M.start_task)
  elseif action == "actor_place" then
    return place.handle_place(rid, rec, args)
  elseif action == "actor_transfer" then
    return interact.handle_transfer(rid, rec, args)
  elseif action == "actor_configure" then
    return interact.handle_configure(rid, rec, args, false)
  elseif action == "actor_construct" then
    return place.start_construct(rid, rec, args, M.start_task)
  elseif action == "actor_repair" then
    return interact.start_repair(rid, rec, args, M.start_task)
  elseif action == "actor_vehicle" then
    return interact.handle_vehicle(rid, rec, args, M.start_task)
  end
  return proto.make_err(rid, "UNKNOWN_ACTION", "unknown physical action: " .. tostring(action), "not_happened", false)
end

function M.tick_actor(rec, tick)
  local task = rec and rec.active_task
  if not task or task.status ~= "running" then
    return
  end
  task.updated_tick = tick
  local action = task.action
  if action == "actor_move" then
    move.tick_move(rec, task, tick, M.finish_task)
  elseif action == "actor_mine" then
    mine_craft.tick_mine(rec, task, tick, M.finish_task)
  elseif action == "actor_craft" then
    mine_craft.tick_craft(rec, task, tick, M.finish_task)
  elseif action == "actor_construct" then
    place.tick_construct(rec, task, tick, M.finish_task)
  elseif action == "actor_repair" then
    interact.tick_repair(rec, task, tick, M.finish_task)
  elseif action == "actor_vehicle" then
    interact.tick_vehicle(rec, task, tick, M.finish_task)
  end
end

return M
