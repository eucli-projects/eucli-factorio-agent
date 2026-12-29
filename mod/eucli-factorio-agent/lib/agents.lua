-- lib/agents.lua: physically isolated multi-character registry, monotonic epoch lease
-- fencing, actor_list/claim/release/status/heartbeat RPC handlers, and tick lifecycle.

local util = require("lib.util")
local proto = require("lib.protocol")
local events = require("lib.events")
local craft_tracker = require("lib.craft_tracker")
local space_travel = require("lib.space_travel")
local body = require("lib.agents_body")
local reflex = require("lib.reflex")
local actor_markers = require("lib.actor_markers")

local M = {}

local SIGHT_PERIOD_TICKS = 60
local MARKER_SYNC_PERIOD_TICKS = 15
local RESPAWN_TICKS = 600

-- Re-export body helpers so callers have a clean single module boundary.
M.is_alive = body.is_alive
M.chart_sight = body.chart_sight
M.spawn_body = body.spawn_body
M.stop_controls = body.stop_controls
M.cancel_crafting_queue = body.cancel_crafting_queue
M.loot_corpse_safe = body.loot_corpse_safe
M.script_repair_tick = body.script_repair_tick
M.find_inventory_stack = body.find_inventory_stack
M.place_entity_with_cost = body.place_entity_with_cost

function M.ensure_storage()
  storage.agents = storage.agents or {}
  storage.agent_next_slot = storage.agent_next_slot or 1
end

function M.require_lease(rid, actor_id, epoch)
  M.ensure_storage()
  if type(actor_id) ~= "string" or actor_id == "" then
    return nil, proto.make_err(rid, "INVALID_ARGUMENT", "actor_id is required", "not_happened", false)
  end
  local rec = storage.agents[actor_id]
  if not rec then
    return nil, proto.make_err(rid, "ACTOR_NOT_FOUND", "unknown actor_id: " .. actor_id, "not_happened", false)
  end
  if type(epoch) ~= "number" or epoch ~= rec.epoch then
    return nil, proto.make_err(
      rid,
      "LEASE_CONFLICT",
      "stale or mismatched lease epoch for actor " .. actor_id,
      "not_happened",
      false,
      { actor_id = actor_id, expected_epoch = rec.epoch, got_epoch = epoch },
      "re-claim the actor via actor_claim to acquire a fresh epoch"
    )
  end
  return rec, nil
end

function M.handle_claim(rid, req)
  M.ensure_storage()
  local args = type(req.args) == "table" and req.args or {}
  local actor_id = (type(args.actor_id) == "string" and args.actor_id ~= "" and args.actor_id)
    or (type(req.actor_id) == "string" and req.actor_id ~= "" and req.actor_id)
    or ""
  if actor_id == "" or #actor_id > 32 or not string.match(actor_id, "^[a-zA-Z0-9_%-]+$") then
    return proto.make_err(rid, "INVALID_ARGUMENT", "actor_id must match [a-zA-Z0-9_-]{1,32}", "not_happened", false)
  end

  local _, prof_code, prof_err = actor_markers.validate_profile_args(args, false)
  if prof_err then
    return proto.make_err(rid, prof_code or "INVALID_ARGUMENT", prof_err, "not_happened", false)
  end

  local rec = storage.agents[actor_id]
  local created = false
  if not rec then
    local force_name = type(args.force) == "string" and args.force or "player"
    local force = game.forces[force_name]
    if not force or force_name == "enemy" or force_name == "neutral" then
      return proto.make_err(rid, "INVALID_ARGUMENT", "invalid player force: " .. tostring(force_name), "not_happened", false)
    end
    local surface_name = type(args.surface) == "string" and args.surface or "nauvis"
    local surface = game.get_surface(surface_name)
    if not (surface and surface.valid) then
      return proto.make_err(rid, "INVALID_ARGUMENT", "unknown surface: " .. tostring(surface_name), "not_happened", false)
    end
    local slot = storage.agent_next_slot
    storage.agent_next_slot = slot + 1
    rec = {
      actor_id = actor_id,
      slot = slot,
      epoch = 1,
      force = force_name,
      surface = surface_name,
      planet = surface_name,
      position = nil,
      character = nil,
      built = {},
      corpses = {},
      spots = {},
      deaths = 0,
      created_tick = game.tick,
      last_heartbeat_tick = game.tick,
      heartbeat_timeout_ticks = type(args.heartbeat_timeout_ticks) == "number" and math.max(0, math.floor(args.heartbeat_timeout_ticks)) or 0
    }
    local char, err_msg = body.spawn_body(rec, args.position)
    if not char then
      return proto.make_err(rid, "INTERNAL_ERROR", err_msg or "failed to spawn character", "not_happened", false)
    end
    storage.agents[actor_id] = rec
    created = true
  else
    rec.epoch = (rec.epoch or 0) + 1
    rec.last_heartbeat_tick = game.tick
    if type(args.heartbeat_timeout_ticks) == "number" then
      rec.heartbeat_timeout_ticks = math.max(0, math.floor(args.heartbeat_timeout_ticks))
    end
    if body.is_alive(rec) then
      body.chart_sight(rec.character)
    end
  end
  reflex.configure(rec, args)
  actor_markers.apply_profile(rec, args, false)
  actor_markers.attach_actor(rec)

  local mstat = actor_markers.status(rec)
  events.push_actor(actor_id, "actor_claimed", { epoch = rec.epoch, created = created })
  return proto.make_ok(rid, {
    actor_id = actor_id,
    display_name = mstat.display_name,
    label = mstat.label,
    show_ai_tag = mstat.show_ai_tag,
    epoch = rec.epoch,
    created = created,
    alive = body.is_alive(rec),
    unit_number = body.is_alive(rec) and rec.character.unit_number or nil,
    force = rec.force,
    surface = rec.surface,
    position = body.is_alive(rec) and util.round_pos(rec.character.position, 2) or util.round_pos(rec.position, 2),
    reflex = reflex.status(rec),
    markers = mstat
  })
end

function M.handle_release(rid, req, cancel_task_fn)
  local args = type(req.args) == "table" and req.args or {}
  local actor_id = (type(args.actor_id) == "string" and args.actor_id ~= "" and args.actor_id) or req.actor_id
  local epoch = type(args.epoch) == "number" and args.epoch or req.epoch
  local rec, err_resp = M.require_lease(rid, actor_id, epoch)
  if err_resp then
    return err_resp
  end
  if type(cancel_task_fn) == "function" then
    cancel_task_fn(rec, "actor_released")
  end
  body.stop_controls(rec)
  rec.epoch = rec.epoch + 1
  local destroyed = false
  if args.destroy == true then
    actor_markers.clear_actor(rec)
    if body.is_alive(rec) then
      rec.character.destroy()
    end
    if rec.travel and rec.travel.kit and rec.travel.kit.valid then
      rec.travel.kit.destroy()
    end
    craft_tracker.forget(actor_id)
    storage.agents[actor_id] = nil
    destroyed = true
  end
  return proto.make_ok(rid, {
    actor_id = actor_id,
    released = true,
    destroyed = destroyed,
    next_epoch = destroyed and nil or rec.epoch
  })
end

function M.handle_list(rid)
  M.ensure_storage()
  local list = {}
  local ids = util.sorted_keys(storage.agents)
  for i = 1, #ids do
    local rec = storage.agents[ids[i]]
    list[#list + 1] = {
      actor_id = rec.actor_id,
      display_name = actor_markers.resolve_display_name(rec),
      label = actor_markers.format_label(rec),
      show_ai_tag = actor_markers.show_ai_tag(rec),
      epoch = rec.epoch,
      force = rec.force,
      surface = body.is_alive(rec) and rec.character.surface.name or rec.surface,
      alive = body.is_alive(rec),
      unit_number = body.is_alive(rec) and rec.character.unit_number or nil,
      position = body.is_alive(rec) and util.round_pos(rec.character.position, 2) or util.round_pos(rec.position, 2),
      active_task = rec.active_task and rec.active_task.task_id or nil,
      travel_state = rec.travel and rec.travel.state or "grounded"
    }
  end
  return proto.make_ok(rid, { count = #list, actors = list })
end

local function summarize_inventory(char)
  local inv = char.get_main_inventory()
  local counts = {}
  if inv then
    for i = 1, #inv do
      local st = inv[i]
      if st.valid_for_read then
        counts[st.name] = (counts[st.name] or 0) + st.count
      end
    end
  end
  local items = {}
  local names = util.sorted_keys(counts)
  for i = 1, #names do
    items[#items + 1] = { name = names[i], count = counts[names[i]] }
  end
  return items, counts
end

function M.handle_status(rid, req)
  M.ensure_storage()
  local args = type(req.args) == "table" and req.args or {}
  local actor_id = (type(args.actor_id) == "string" and args.actor_id ~= "" and args.actor_id) or req.actor_id
  if type(actor_id) ~= "string" or actor_id == "" then
    return proto.make_err(rid, "INVALID_ARGUMENT", "actor_id is required", "not_happened", false)
  end
  local rec = storage.agents[actor_id]
  if not rec then
    return proto.make_err(rid, "ACTOR_NOT_FOUND", "unknown actor_id: " .. actor_id, "not_happened", false)
  end
  local alive = body.is_alive(rec)
  local c = alive and rec.character or nil
  local inv_list, inv_map = {}, {}
  local crafting = {}
  if c then
    inv_list, inv_map = summarize_inventory(c)
    for _, entry in ipairs(c.crafting_queue or {}) do
      crafting[#crafting + 1] = { recipe = entry.recipe, count = entry.count, prerequisite = entry.prerequisite == true }
    end
  end
  local mstat = actor_markers.status(rec)
  return proto.make_ok(rid, {
    actor_id = rec.actor_id,
    display_name = mstat.display_name,
    label = mstat.label,
    show_ai_tag = mstat.show_ai_tag,
    epoch = rec.epoch,
    alive = alive,
    force = rec.force,
    surface = c and c.surface.name or rec.surface,
    planet = rec.planet,
    unit_number = c and c.unit_number or nil,
    position = c and util.round_pos(c.position, 2) or util.round_pos(rec.position, 2),
    health = c and util.round_num(c.health, 1) or 0,
    max_health = c and util.round_num(c.max_health, 1) or 0,
    driving = c and c.driving == true or false,
    reach_distance = c and c.reach_distance or nil,
    build_distance = c and c.build_distance or nil,
    resource_reach_distance = c and c.resource_reach_distance or nil,
    inventory = inv_list,
    inventory_counts = inv_map,
    crafting_queue = crafting,
    deaths = rec.deaths or 0,
    dead_until_tick = rec.dead_until_tick,
    corpses = rec.corpses or {},
    last_heartbeat_tick = rec.last_heartbeat_tick,
    heartbeat_timeout_ticks = rec.heartbeat_timeout_ticks or 0,
    reflex = reflex.status(rec),
    markers = mstat,
    travel = space_travel.status(rec),
    active_task = rec.active_task and {
      task_id = rec.active_task.task_id,
      action = rec.active_task.action,
      status = rec.active_task.status,
      started_tick = rec.active_task.started_tick,
      observed_progress = rec.active_task.observed_progress
    } or nil
  })
end

function M.handle_heartbeat(rid, req)
  local args = type(req.args) == "table" and req.args or {}
  local actor_id = (type(args.actor_id) == "string" and args.actor_id ~= "" and args.actor_id) or req.actor_id
  local epoch = type(args.epoch) == "number" and args.epoch or req.epoch
  local rec, err_resp = M.require_lease(rid, actor_id, epoch)
  if err_resp then
    return err_resp
  end
  rec.last_heartbeat_tick = game.tick
  if type(args.timeout_ticks) == "number" then
    rec.heartbeat_timeout_ticks = math.max(0, math.floor(args.timeout_ticks))
  end
  return proto.make_ok(rid, {
    actor_id = actor_id,
    epoch = rec.epoch,
    tick = game.tick,
    heartbeat_timeout_ticks = rec.heartbeat_timeout_ticks or 0
  })
end

function M.tick_actor(rec, tick, cancel_task_fn)
  if rec.travel then
    space_travel.tick_travel(rec, tick, body.spawn_body)
    return
  end
  if body.is_alive(rec) then
    local c = rec.character
    if tick % 30 == 0 then
      rec.position = util.pos_table(c.position)
      if c.surface.name ~= rec.surface then
        rec.surface = c.surface.name
      end
      if c.surface.planet then
        rec.planet = c.surface.name
        rec.spots = rec.spots or {}
        rec.spots[c.surface.name] = rec.position
      end
    end
    if (tick + (rec.slot or 0)) % SIGHT_PERIOD_TICKS == 0 then
      body.chart_sight(c)
    end
    if (tick + (rec.slot or 0)) % MARKER_SYNC_PERIOD_TICKS == 0 then
      actor_markers.sync_actor(rec, tick)
    end
    craft_tracker.tick_actor(rec.actor_id, rec, tick)

    local timeout = rec.heartbeat_timeout_ticks or 0
    if timeout > 0 and (tick - (rec.last_heartbeat_tick or tick)) > timeout then
      if rec.active_task and type(cancel_task_fn) == "function" then
        cancel_task_fn(rec, "heartbeat_timeout")
      end
      body.stop_controls(rec)
      body.cancel_crafting_queue(rec)
      rec.last_heartbeat_tick = tick
      events.push_actor(rec.actor_id, "heartbeat_timeout", { timeout_ticks = timeout })
    end
  elseif not rec.dead_until_tick then
    actor_markers.clear_actor(rec)
    rec.character = nil
    rec.dead_until_tick = tick + RESPAWN_TICKS
    rec.deaths = (rec.deaths or 0) + 1
    pcall(body.record_corpse, rec, tick)
    craft_tracker.forget(rec.actor_id)
    if rec.active_task and type(cancel_task_fn) == "function" then
      cancel_task_fn(rec, "actor_died")
    end
    events.record_actor_death(rec.actor_id, rec.surface, rec.position, "died")
  elseif tick >= rec.dead_until_tick then
    local char = body.spawn_body(rec, nil)
    if char then
      actor_markers.attach_actor(rec)
      events.push_actor(rec.actor_id, "actor_respawned", {
        surface = rec.surface,
        position = util.round_pos(char.position, 2)
      })
    end
  end
end

return M
