-- lib/scheduler.lua: A3b-style declarative short-plan queue (1..32 steps).
-- Supports expected_revision optimistic locking, per-step on_fail (abort|skip),
-- wait_ticks, conditional guards (low health / emergency_stop), and delegates
-- every physical step strictly to actions.dispatch_action (zero-cheat, no brain).

local util = require("lib.util")
local proto = require("lib.protocol")
local events = require("lib.events")
local guards = require("lib.guards")
local agents = require("lib.agents")
local actions = require("lib.actions")

local M = {}

local MAX_STEPS = 32
local MAX_WAIT_TICKS = 3600
local MAX_SYNC_STEPS_PER_TICK = 4

local ALLOWED_STEP_ACTIONS = {
  wait_ticks = true,
  actor_move = true,
  actor_mine = true,
  actor_craft = true,
  actor_place = true,
  actor_transfer = true,
  actor_configure = true,
  actor_construct = true,
  actor_repair = true,
  actor_vehicle = true,
  space_travel = true
}

function M.ensure_storage()
  storage.queues = storage.queues or {
    seq = 0,
    by_actor = {}
  }
  storage.queues.by_actor = storage.queues.by_actor or {}
end

local function actor_queue_slot(actor_id)
  M.ensure_storage()
  local slot = storage.queues.by_actor[actor_id]
  if not slot then
    slot = { revision = 0, active = nil, last = nil }
    storage.queues.by_actor[actor_id] = slot
  end
  return slot
end

function M.get_revision(actor_id)
  M.ensure_storage()
  local slot = storage.queues.by_actor[actor_id]
  return slot and slot.revision or 0
end

function M.forget_actor(actor_id)
  M.ensure_storage()
  storage.queues.by_actor[actor_id] = nil
end

local function summarize_queue(q, revision)
  if not q then
    return nil
  end
  return {
    queue_id = q.queue_id,
    rid = q.rid,
    actor_id = q.actor_id,
    revision = revision or q.revision,
    status = q.status,
    step_index = q.index,
    step_count = #q.steps,
    completed_steps = q.completed_steps or 0,
    skipped_steps = q.skipped_steps or 0,
    started_tick = q.started_tick,
    updated_tick = q.updated_tick,
    abort_reason = q.abort_reason,
    error = q.error,
    step_results = q.step_results
  }
end

local function finish_queue(rec, slot, status, abort_reason, err_obj)
  local q = slot.active
  if not q then
    return nil
  end
  q.status = status
  q.updated_tick = game and game.tick or 0
  q.abort_reason = abort_reason
  q.error = err_obj
  slot.active = nil
  local receipt = summarize_queue(q, slot.revision)
  slot.last = receipt

  local ev_kind = "queue_" .. status
  events.push_actor(rec.actor_id, ev_kind, {
    queue_id = q.queue_id,
    revision = slot.revision,
    status = status,
    completed_steps = q.completed_steps or 0,
    skipped_steps = q.skipped_steps or 0,
    abort_reason = abort_reason,
    error = err_obj
  })
  return receipt
end

function M.cancel_actor_queue(rec, reason)
  if not rec then return nil end
  M.ensure_storage()
  local slot = storage.queues.by_actor[rec.actor_id]
  if not (slot and slot.active) then
    return nil
  end
  slot.revision = slot.revision + 1
  return finish_queue(rec, slot, "cancelled", reason or "cancelled", nil)
end

local function validate_steps(raw_steps)
  if type(raw_steps) ~= "table" or #raw_steps < 1 or #raw_steps > MAX_STEPS then
    return nil, "queue_submit requires steps array with 1.." .. tostring(MAX_STEPS) .. " entries"
  end
  local steps = {}
  for i = 1, #raw_steps do
    local s = raw_steps[i]
    if type(s) ~= "table" then
      return nil, "step " .. tostring(i) .. " must be an object"
    end
    local act = type(s.action) == "string" and s.action or ""
    if not ALLOWED_STEP_ACTIONS[act] then
      return nil, "step " .. tostring(i) .. " has disallowed action: " .. tostring(act)
    end
    local on_fail = s.on_fail == nil and "abort" or s.on_fail
    if on_fail ~= "abort" and on_fail ~= "skip" then
      return nil, "step " .. tostring(i) .. " on_fail must be 'abort' or 'skip'"
    end
    local sargs = type(s.args) == "table" and s.args or {}
    local wait_t = nil
    if act == "wait_ticks" then
      local t = type(sargs.ticks) == "number" and sargs.ticks or (type(s.ticks) == "number" and s.ticks or nil)
      if type(t) ~= "number" or t < 1 then
        return nil, "step " .. tostring(i) .. " wait_ticks requires ticks >= 1"
      end
      wait_t = math.max(1, math.min(MAX_WAIT_TICKS, math.floor(t)))
    end
    steps[i] = {
      action = act,
      args = sargs,
      on_fail = on_fail,
      ticks = wait_t,
      label = type(s.label) == "string" and s.label or nil
    }
  end
  return steps, nil
end

local function validate_guards(raw_guards)
  local g = { abort_on_emergency_stop = true }
  if type(raw_guards) ~= "table" then
    return g, nil
  end
  if raw_guards.min_health ~= nil then
    if type(raw_guards.min_health) ~= "number" or raw_guards.min_health < 0 then
      return nil, "guards.min_health must be a non-negative number"
    end
    g.min_health = raw_guards.min_health
  end
  if raw_guards.min_health_ratio ~= nil then
    if type(raw_guards.min_health_ratio) ~= "number" or raw_guards.min_health_ratio <= 0 or raw_guards.min_health_ratio > 1 then
      return nil, "guards.min_health_ratio must be in (0, 1]"
    end
    g.min_health_ratio = raw_guards.min_health_ratio
  end
  if raw_guards.abort_on_emergency_stop ~= nil then
    g.abort_on_emergency_stop = raw_guards.abort_on_emergency_stop ~= false
  end
  return g, nil
end

function M.handle_submit(rid, req, rec)
  M.ensure_storage()
  local args = type(req.args) == "table" and req.args or {}
  local slot = actor_queue_slot(rec.actor_id)

  if args.expected_revision ~= nil then
    if type(args.expected_revision) ~= "number" or math.floor(args.expected_revision) ~= slot.revision then
      return proto.make_err(
        rid,
        "REVISION_CONFLICT",
        "queue expected_revision mismatch for actor " .. rec.actor_id,
        "not_happened",
        true,
        { expected_revision = args.expected_revision, current_revision = slot.revision },
        "read queue_status and re-submit with the current revision"
      )
    end
  end

  local steps, serr = validate_steps(args.steps)
  if not steps then
    return proto.make_err(rid, "INVALID_ARGUMENT", serr, "not_happened", false)
  end
  local qguards, gerr = validate_guards(args.guards)
  if not qguards then
    return proto.make_err(rid, "INVALID_ARGUMENT", gerr, "not_happened", false)
  end

  if slot.active then
    finish_queue(rec, slot, "cancelled", "replaced_by_queue_submit", nil)
  end
  if rec.active_task then
    actions.cancel_active_task(rec, "replaced_by_queue_submit")
  end

  storage.queues.seq = (storage.queues.seq or 0) + 1
  slot.revision = slot.revision + 1
  local qid = "queue-" .. tostring(game.tick) .. "-" .. tostring(storage.queues.seq)
  slot.active = {
    queue_id = qid,
    rid = rid,
    actor_id = rec.actor_id,
    revision = slot.revision,
    steps = steps,
    index = 1,
    completed_steps = 0,
    skipped_steps = 0,
    status = "running",
    started_tick = game.tick,
    updated_tick = game.tick,
    guards = qguards,
    step_results = {},
    wait_until_tick = nil,
    waiting_task_id = nil
  }
  return proto.make_ok(rid, summarize_queue(slot.active, slot.revision))
end

function M.handle_status(rid, req)
  M.ensure_storage()
  local args = type(req.args) == "table" and req.args or {}
  local actor_id = (type(args.actor_id) == "string" and args.actor_id ~= "" and args.actor_id) or req.actor_id
  if type(actor_id) ~= "string" or actor_id == "" or not (storage.agents and storage.agents[actor_id]) then
    return proto.make_err(rid, "ACTOR_NOT_FOUND", "unknown actor_id: " .. tostring(actor_id), "not_happened", false)
  end
  local slot = actor_queue_slot(actor_id)
  if slot.active then
    return proto.make_ok(rid, summarize_queue(slot.active, slot.revision))
  end
  if slot.last then
    local out = {}
    for _, k in ipairs(util.sorted_keys(slot.last)) do out[k] = slot.last[k] end
    out.revision = slot.revision
    return proto.make_ok(rid, out)
  end
  return proto.make_ok(rid, { actor_id = actor_id, revision = slot.revision, status = "idle" })
end

function M.handle_cancel(rid, req, rec)
  M.ensure_storage()
  local args = type(req.args) == "table" and req.args or {}
  local cancelled = M.cancel_actor_queue(rec, args.reason or "queue_cancel")
  if cancelled then
    actions.cancel_active_task(rec, "queue_cancel")
    agents.stop_controls(rec)
  end
  return proto.make_ok(rid, {
    actor_id = rec.actor_id,
    cancelled = cancelled ~= nil,
    revision = M.get_revision(rec.actor_id),
    queue = cancelled
  })
end

local function check_queue_guards(rec, q)
  if guards.is_stopped() then
    return "emergency_stop"
  end
  local qg = q.guards
  if not qg then return nil end
  if agents.is_alive(rec) then
    local c = rec.character
    local hp = c.health or 0
    local mhp = c.max_health or 1
    if qg.min_health ~= nil and hp < qg.min_health then
      return "min_health"
    end
    if qg.min_health_ratio ~= nil and mhp > 0 and (hp / mhp) < qg.min_health_ratio then
      return "min_health_ratio"
    end
  else
    return "actor_not_alive"
  end
  return nil
end

function M.tick_actor(rec, tick)
  local store = storage.queues
  local slot = store and store.by_actor and store.by_actor[rec.actor_id]
  local q = slot and slot.active
  if not q or q.status ~= "running" then
    return false
  end
  q.updated_tick = tick

  local triggered = check_queue_guards(rec, q)
  if triggered then
    actions.cancel_active_task(rec, "queue_guard_" .. triggered)
    agents.stop_controls(rec)
    finish_queue(rec, slot, "aborted", triggered, {
      code = triggered == "emergency_stop" and "EMERGENCY_STOPPED" or "GUARD_TRIGGERED",
      message = "queue aborted by guard: " .. triggered,
      effect = (q.completed_steps or 0) > 0 and "partial" or "not_happened",
      retriable = false
    })
    return true
  end

  if q.wait_until_tick ~= nil then
    if tick < q.wait_until_tick then
      return true
    end
    q.wait_until_tick = nil
    q.step_results[#q.step_results + 1] = { index = q.index, action = "wait_ticks", ok = true }
    q.completed_steps = (q.completed_steps or 0) + 1
    q.index = q.index + 1
  end

  if q.waiting_task_id ~= nil then
    if rec.active_task and rec.active_task.task_id == q.waiting_task_id then
      return true
    end
    local tid = q.waiting_task_id
    q.waiting_task_id = nil
    local receipt = (storage.tasks and storage.tasks.by_id and storage.tasks.by_id[tid]) or rec.last_task
    local step = q.steps[q.index]
    if receipt and receipt.status == "completed" then
      q.step_results[#q.step_results + 1] = { index = q.index, action = step.action, ok = true, task_id = tid }
      q.completed_steps = (q.completed_steps or 0) + 1
      q.index = q.index + 1
    else
      local err_obj = (receipt and receipt.error) or { code = "INTERNAL_ERROR", message = "queued task did not complete", effect = "partial", retriable = false }
      q.step_results[#q.step_results + 1] = { index = q.index, action = step.action, ok = false, skipped = step.on_fail == "skip", error = err_obj }
      if step.on_fail == "skip" then
        q.skipped_steps = (q.skipped_steps or 0) + 1
        q.index = q.index + 1
      else
        finish_queue(rec, slot, "failed", "step_" .. tostring(q.index) .. "_failed", err_obj)
        return true
      end
    end
  end

  local ran = 0
  while q.index <= #q.steps and ran < MAX_SYNC_STEPS_PER_TICK do
    local step = q.steps[q.index]
    ran = ran + 1
    if step.action == "wait_ticks" then
      q.wait_until_tick = tick + step.ticks
      return true
    end
    local step_rid = q.queue_id .. "-s" .. tostring(q.index)
    local resp = actions.dispatch_action(step_rid, {
      v = proto.PROTOCOL_VERSION,
      rid = step_rid,
      actor_id = rec.actor_id,
      epoch = rec.epoch,
      action = step.action,
      args = step.args
    }, rec)
    if resp and resp.ok == true then
      local started_tid = resp.data and resp.data.task_id
      if started_tid and rec.active_task and rec.active_task.task_id == started_tid then
        q.waiting_task_id = started_tid
        return true
      end
      q.step_results[#q.step_results + 1] = { index = q.index, action = step.action, ok = true }
      q.completed_steps = (q.completed_steps or 0) + 1
      q.index = q.index + 1
    else
      local err_obj = (resp and resp.error) or { code = "INTERNAL_ERROR", message = "step failed", effect = "not_happened", retriable = false }
      q.step_results[#q.step_results + 1] = { index = q.index, action = step.action, ok = false, skipped = step.on_fail == "skip", error = err_obj }
      if step.on_fail == "skip" then
        q.skipped_steps = (q.skipped_steps or 0) + 1
        q.index = q.index + 1
      else
        finish_queue(rec, slot, "failed", "step_" .. tostring(q.index) .. "_failed", err_obj)
        return true
      end
    end
  end

  if q.index > #q.steps then
    finish_queue(rec, slot, "completed", nil, nil)
  end
  return true
end

return M
