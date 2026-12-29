-- eucli-factorio-agent: passive multi-character zero-cheat Factorio 2.1 + Space Age mod.
-- Slim top-level router, staggered tick scheduler with per-tick deterministic budget,
-- engine-side filtered events, /efa & /ai-stop & /ai-reset commands, and remote interface.

pcall(collectgarbage, "generational")

local util = require("lib.util")
local proto = require("lib.protocol")
local events = require("lib.events")
local guards = require("lib.guards")
local craft_tracker = require("lib.craft_tracker")
local agents = require("lib.agents")
local actions = require("lib.actions")
local move = require("lib.actions_move")
local perception = require("lib.perception")
local visual = require("lib.perception_visual")
local planning = require("lib.planning")
local scheduler = require("lib.scheduler")
local reflex = require("lib.reflex")
local chat = require("lib.chat")

local TICK_BUDGET_UNITS = 24
local GC_PERIOD_TICKS = 600

local WRITE_ACTIONS = {
  actor_claim = true, actor_release = true, actor_move = true, actor_mine = true,
  actor_craft = true, actor_place = true, actor_transfer = true, actor_configure = true,
  actor_construct = true, actor_repair = true, actor_vehicle = true, space_travel = true,
  actor_say = true, task_cancel = true, queue_submit = true, queue_cancel = true
}

local LEASED_ACTIONS = {
  actor_move = true, actor_mine = true, actor_craft = true, actor_place = true,
  actor_transfer = true, actor_configure = true, actor_construct = true, actor_repair = true,
  actor_vehicle = true, space_travel = true, actor_say = true, queue_submit = true, queue_cancel = true
}

local IDEMPOTENT_ACTIONS = {
  actor_claim = true, actor_release = true, actor_move = true, actor_mine = true,
  actor_craft = true, actor_place = true, actor_transfer = true, actor_configure = true,
  actor_construct = true, actor_repair = true, actor_vehicle = true, space_travel = true,
  actor_say = true, task_cancel = true, queue_submit = true, queue_cancel = true,
  emergency_stop = true, emergency_reset = true
}

local MUTATING_PLAN_OPS = {
  place_ghosts = true,
  remove_ghosts = true,
  mark_deconstruction = true,
  annotate = true
}

local function is_idempotent_action(action, args)
  if IDEMPOTENT_ACTIONS[action] then
    return true
  end
  if action == "blueprint_plan" then
    local op = type(args.op) == "string" and args.op or ""
    if op == "place_ghosts" and args.dry_run == true then
      return false
    end
    return MUTATING_PLAN_OPS[op] == true
  end
  if action == "world_annotate" then
    local op = (args.clear == true) and "clear" or (type(args.op) == "string" and args.op or "add")
    return op ~= "list"
  end
  return false
end

local function ensure_all_storage(rebuild_triggers)
  proto.ensure_storage()
  events.ensure_storage()
  guards.ensure_storage()
  craft_tracker.ensure_storage(rebuild_triggers == true)
  agents.ensure_storage()
  actions.ensure_storage()
  perception.ensure_storage()
  planning.ensure_storage()
  scheduler.ensure_storage()
  storage.tick_budget = storage.tick_budget or TICK_BUDGET_UNITS
  storage.decision_turn = storage.decision_turn or 0
  storage.error_log = storage.error_log or {}
end

local function record_internal_error(where, err_msg)
  local log_ring = storage.error_log
  if not log_ring then return end
  log_ring[#log_ring + 1] = { tick = game and game.tick or 0, where = where, message = tostring(err_msg) }
  while #log_ring > 64 do table.remove(log_ring, 1) end
end

local function stop_all_actors(reason)
  local stopped = {}
  local ids = util.sorted_keys(storage.agents)
  for i = 1, #ids do
    local rec = storage.agents[ids[i]]
    scheduler.cancel_actor_queue(rec, reason)
    actions.cancel_active_task(rec, reason)
    agents.stop_controls(rec)
    agents.cancel_crafting_queue(rec)
    stopped[#stopped + 1] = rec.actor_id
  end
  return stopped
end

local function dispatch_request(req, caller_key)
  ensure_all_storage(false)
  if type(req) ~= "table" then
    return proto.make_err("", "INVALID_ARGUMENT", "request payload must decode to a JSON object", "not_happened", false)
  end
  local rid = type(req.rid) == "string" and req.rid or ""
  if rid == "" then
    return proto.make_err("", "INVALID_ARGUMENT", "request rid must be a non-empty string", "not_happened", false)
  end
  local action = type(req.action) == "string" and req.action or ""
  if action == "" then
    return proto.make_err(rid, "INVALID_ARGUMENT", "request action must be a non-empty string", "not_happened", false)
  end

  local args = type(req.args) == "table" and req.args or {}
  local actor_id = (type(req.actor_id) == "string" and req.actor_id ~= "" and req.actor_id)
    or (type(args.actor_id) == "string" and args.actor_id ~= "" and args.actor_id)
    or nil

  if caller_key ~= "remote" then
    local rl_err = guards.check_rate_limit(caller_key, actor_id, rid)
    if rl_err then return rl_err end
  end

  local p_hash = nil
  if is_idempotent_action(action, args) then
    p_hash = proto.payload_hash(req)
    local cached, clash_err = proto.idempotency_lookup(rid, p_hash)
    if clash_err then return clash_err end
    if cached then return cached end
  end

  local resp
  if action == "ping" then
    resp = proto.make_ok(rid, {
      pong = true, mod_version = proto.MOD_VERSION, protocol_version = proto.PROTOCOL_VERSION,
      space_age = script.active_mods["space-age"] ~= nil, emergency_stopped = guards.is_stopped()
    })
  elseif action == "version" then
    resp = proto.make_ok(rid, {
      mod_version = proto.MOD_VERSION, protocol_version = proto.PROTOCOL_VERSION, active_mods = script.active_mods
    })
  elseif action == "chunk_put" then resp = proto.handle_chunk_put(rid, args)
  elseif action == "chunk_commit" then
    resp = proto.handle_chunk_commit(rid, args, function(inner) return dispatch_request(inner, caller_key) end)
  elseif action == "chunk_get" then resp = proto.handle_chunk_get(rid, args)
  elseif action == "events_summary" then resp = proto.make_ok(rid, events.summary(actor_id, args))
  elseif action == "events_poll" then resp = proto.make_ok(rid, events.poll(actor_id, args))
  elseif action == "emergency_stop" then resp = proto.make_ok(rid, guards.emergency_stop(args.reason, stop_all_actors))
  elseif action == "emergency_reset" then resp = proto.make_ok(rid, guards.emergency_reset(args.reason))
  elseif action == "actor_list" then resp = agents.handle_list(rid)
  elseif action == "actor_status" then resp = agents.handle_status(rid, req)
  elseif action == "heartbeat" then resp = agents.handle_heartbeat(rid, req)
  elseif action == "task_status" then resp = actions.handle_task_status(rid, req)
  elseif action == "queue_status" then resp = scheduler.handle_status(rid, req)
  elseif action == "world_overview" then resp = perception.handle_world_overview(rid, req)
  elseif action == "world_observe" then resp = perception.handle_world_observe(rid, req)
  elseif action == "world_visual_scene" then resp = visual.handle_world_visual_scene(rid, req)
  elseif action == "world_screenshot" then resp = visual.handle_world_screenshot(rid, req)
  elseif action == "entity_inspect" then resp = perception.handle_entity_inspect(rid, req)
  elseif action == "blueprint_plan" then resp = planning.handle_blueprint_plan(rid, req)
  elseif action == "world_annotate" then resp = planning.handle_world_annotate(rid, req)
  else
    if WRITE_ACTIONS[action] then
      local stop_err = guards.check_not_stopped(rid)
      if stop_err then return stop_err end
    end
    if action == "actor_claim" then
      resp = agents.handle_claim(rid, req)
    elseif action == "actor_release" then
      resp = agents.handle_release(rid, req, function(rec, reason)
        scheduler.cancel_actor_queue(rec, reason)
        actions.cancel_active_task(rec, reason)
        if args.destroy == true then scheduler.forget_actor(rec.actor_id) end
      end)
    elseif action == "task_cancel" then
      resp = actions.handle_task_cancel(rid, req)
    elseif LEASED_ACTIONS[action] then
      local epoch = type(req.epoch) == "number" and req.epoch or args.epoch
      local rec, lease_err = agents.require_lease(rid, actor_id, epoch)
      if lease_err then
        resp = lease_err
      elseif action == "queue_submit" then
        resp = scheduler.handle_submit(rid, req, rec)
      elseif action == "queue_cancel" then
        resp = scheduler.handle_cancel(rid, req, rec)
      elseif action == "actor_say" then
        resp = chat.handle_say(rid, req, rec)
      else
        resp = actions.dispatch_action(rid, req, rec)
      end
    else
      resp = proto.make_err(rid, "UNKNOWN_ACTION", "unknown action: " .. action, "not_happened", false)
    end
  end

  if p_hash and resp then proto.idempotency_store(rid, p_hash, resp) end
  return resp
end

local function dispatch_json(raw_json, caller_key)
  if type(raw_json) ~= "string" or raw_json == "" then
    return proto.frame_response(proto.make_err("", "INVALID_ARGUMENT", "missing JSON payload", "not_happened", false))
  end
  local req, parse_err = util.safe_json_decode(raw_json)
  if type(req) ~= "table" then
    return proto.frame_response(proto.make_err("", "INVALID_ARGUMENT", "invalid JSON payload: " .. tostring(parse_err), "not_happened", false))
  end
  local ok_exec, resp = pcall(dispatch_request, req, caller_key)
  if not ok_exec then
    record_internal_error("dispatch", resp)
    local rid = type(req.rid) == "string" and req.rid or ""
    return proto.frame_response(proto.make_err(rid, "INTERNAL_ERROR", tostring(resp), "unknown", false))
  end
  local act = type(req.action) == "string" and req.action or ""
  if act ~= "chunk_get" and act ~= "chunk_put" then
    local req_args = type(req.args) == "table" and req.args or nil
    local force_chunk = req_args ~= nil and req_args.chunk_response == true and act ~= "chunk_commit"
    resp = proto.maybe_chunk_response(resp, force_chunk, req_args and req_args.chunk_size)
  end
  return proto.frame_response(resp)
end

-- Lifecycle & tick scheduler -------------------------------------------------

script.on_init(function() ensure_all_storage(true) end)
script.on_configuration_changed(function() ensure_all_storage(true) end)

script.on_event(defines.events.on_tick, function(event)
  local tick = event.tick
  if tick % GC_PERIOD_TICKS == 0 then
    pcall(proto.gc_chunks, tick)
    pcall(events.gc, tick)
    pcall(planning.gc_annotations, tick)
  end
  local agent_map = storage.agents
  if not agent_map or next(agent_map) == nil then return end

  local ids = util.sorted_keys(agent_map)
  local count = #ids
  if count == 0 then return end
  storage.tick_budget = TICK_BUDGET_UNITS
  local start_idx = (storage.decision_turn or 0) % count
  storage.decision_turn = (start_idx + 1) % count

  for offset = 0, count - 1 do
    if storage.tick_budget <= 0 then break end
    local rec = agent_map[ids[((start_idx + offset) % count) + 1]]
    if rec then
      local ok_ag, err_ag = pcall(agents.tick_actor, rec, tick, actions.cancel_active_task)
      if not ok_ag then record_internal_error("agents.tick:" .. tostring(rec.actor_id), err_ag) end

      local ok_rf, err_rf = pcall(reflex.tick_actor, rec, tick)
      if not ok_rf then record_internal_error("reflex.tick:" .. tostring(rec.actor_id), err_rf) end

      if not guards.is_stopped() then
        local ok_q, ran_q = pcall(scheduler.tick_actor, rec, tick)
        if not ok_q then
          record_internal_error("scheduler.tick:" .. tostring(rec.actor_id), ran_q)
        elseif ran_q then
          storage.tick_budget = storage.tick_budget - 1
        end
      end

      if rec.active_task and not guards.is_stopped() then
        storage.tick_budget = storage.tick_budget - 1
        local ok_ac, err_ac = pcall(actions.tick_actor, rec, tick)
        if not ok_ac then
          record_internal_error("actions.tick:" .. tostring(rec.actor_id), err_ac)
          pcall(actions.finish_task, rec, "failed", nil, {
            code = "INTERNAL_ERROR", message = tostring(err_ac), effect = "unknown", retriable = false
          })
        end
      end
    end
  end
end)

-- Engine-side filtered events ------------------------------------------------

script.on_event(defines.events.on_script_path_request_finished, function(event)
  local ok, err = pcall(move.on_path_finished, event)
  if not ok then record_internal_error("on_script_path_request_finished", err) end
end)

script.on_event(
  defines.events.on_entity_damaged,
  function(event) pcall(events.record_damage, event.entity, event.final_damage_amount, event.cause) end,
  { { filter = "final-damage-amount", comparison = ">", value = 0 } }
)

local function on_built_mutated(event)
  local ent = event.entity or event.created_entity
  if ent and ent.valid then
    pcall(guards.mark_dirty, ent.surface, ent.bounding_box)
    pcall(perception.on_entity_built, ent)
  end
end

local function on_removed_mutated(event)
  local ent = event.entity
  if ent and ent.valid then
    pcall(guards.mark_dirty, ent.surface, ent.bounding_box)
    pcall(perception.on_entity_removed, ent)
  end
end

local function on_rotated_mutated(event)
  local ent = event.entity
  if ent and ent.valid then
    pcall(guards.mark_dirty, ent.surface, ent.bounding_box)
    pcall(perception.bump_world_rev, ent.surface)
  end
end

local BUILT_EVENTS = {
  defines.events.on_built_entity,
  defines.events.on_robot_built_entity,
  defines.events.script_raised_built,
  defines.events.script_raised_revive,
  defines.events.on_space_platform_built_entity
}
for i = 1, #BUILT_EVENTS do
  if BUILT_EVENTS[i] ~= nil then script.on_event(BUILT_EVENTS[i], on_built_mutated) end
end

local REMOVED_EVENTS = {
  defines.events.on_player_mined_entity,
  defines.events.on_robot_mined_entity,
  defines.events.on_entity_died,
  defines.events.script_raised_destroy,
  defines.events.on_space_platform_mined_entity
}
for i = 1, #REMOVED_EVENTS do
  if REMOVED_EVENTS[i] ~= nil then script.on_event(REMOVED_EVENTS[i], on_removed_mutated) end
end

if defines.events.on_player_rotated_entity ~= nil then
  script.on_event(defines.events.on_player_rotated_entity, on_rotated_mutated)
end

script.on_event(defines.events.on_research_finished, function(event)
  local tech = event.research
  if tech and tech.valid then
    pcall(perception.bump_world_rev, 0)
    pcall(events.push_global, tech.force.name, "research_finished", { technology = tech.name })
  end
end)

script.on_event(defines.events.on_console_chat, function(event)
  local ok, err = pcall(chat.on_console_chat, event)
  if not ok then record_internal_error("on_console_chat", err) end
end)

-- Commands & remote interface ------------------------------------------------

commands.add_command("efa", "Eucli Factorio Agent JSON-RPC entrypoint (RCON/Admin only)", function(cmd)
  local ok_auth, caller_key = guards.check_command_auth(cmd)
  if not ok_auth then
    local denied = proto.frame_response(proto.make_err("", "UNAUTHORIZED", "non-admin players cannot invoke /efa", "not_happened", false))
    local p = cmd.player_index and game.get_player(cmd.player_index)
    if p then p.print(denied) end
    return
  end
  local out = dispatch_json(cmd.parameter or "", caller_key)
  if rcon and cmd.player_index == nil then
    rcon.print(out)
  elseif cmd.player_index ~= nil then
    local p = game.get_player(cmd.player_index)
    if p then p.print(out) end
  end
end)

commands.add_command("ai-stop", "Emergency stop all Eucli Factorio Agent actors", function(cmd)
  ensure_all_storage(false)
  local who = cmd.player_index and ("player:" .. tostring(cmd.player_index)) or "rcon"
  local res = guards.emergency_stop("command /ai-stop by " .. who, stop_all_actors)
  local msg = "[eucli-factorio-agent] EMERGENCY STOP activated (" .. tostring(#res.stopped_actors) .. " actors halted)"
  if rcon and cmd.player_index == nil then rcon.print(msg)
  elseif cmd.player_index ~= nil then
    local p = game.get_player(cmd.player_index)
    if p then p.print(msg) end
  end
end)

commands.add_command("ai-reset", "Reset emergency stop (RCON/Admin only)", function(cmd)
  local ok_auth = guards.check_command_auth(cmd)
  if not ok_auth then
    local p = cmd.player_index and game.get_player(cmd.player_index)
    if p then p.print("[eucli-factorio-agent] UNAUTHORIZED: only admins can run /ai-reset") end
    return
  end
  ensure_all_storage(false)
  guards.emergency_reset("command /ai-reset")
  local msg = "[eucli-factorio-agent] emergency stop cleared"
  if rcon and cmd.player_index == nil then rcon.print(msg)
  elseif cmd.player_index ~= nil then
    local p = game.get_player(cmd.player_index)
    if p then p.print(msg) end
  end
end)

remote.add_interface("eucli_factorio_agent", {
  dispatch = function(raw_json) return dispatch_json(raw_json, "remote") end,
  on_console_chat = function(ev) chat.on_console_chat(ev) end
})
