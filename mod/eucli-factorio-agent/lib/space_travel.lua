-- lib/space_travel.lua: Space Age zero-cheat interplanetary travel FSM.
-- Validates empty main inventory / crafting queue / cursor, stashes worn gear in
-- game.create_inventory, rides a real rocket silo launch to platform hub, enforces
-- remote-only aboard mode, and drops via real hub.create_cargo_pod().
-- NEVER writes a pod's force property (Factorio 2.1 SIGSEGV safety invariant).

local util = require("lib.util")
local proto = require("lib.protocol")
local events = require("lib.events")
local craft_tracker = require("lib.craft_tracker")

local M = {}

local MIN_ASCENT_TICKS = 1200
local MIN_DESCENT_TICKS = 600
local MAX_TRAVEL_TICKS = 18000
local LAUNCH_PUSH_TICKS = 300
local FALLBACK_ASCENT_TICKS = 2400

local KIT_INVENTORIES = {
  "character_armor",
  "character_guns",
  "character_ammo"
}

local function find_platform_for_force(force, platform_index, platform_name)
  if not (force and force.valid) then
    return nil
  end
  local ok_p, platforms = pcall(function() return force.platforms end)
  if not ok_p or type(platforms) ~= "table" then
    return nil
  end
  for _, idx in ipairs(util.sorted_keys(platforms)) do
    local pl = platforms[idx]
    if pl and pl.valid then
      if platform_index and pl.index == platform_index then
        return pl
      end
      if not platform_index and platform_name and pl.name == platform_name then
        return pl
      end
    end
  end
  return nil
end

function M.is_in_transit(rec)
  return rec and rec.travel ~= nil and (rec.travel.state == "ascending" or rec.travel.state == "descending")
end

function M.is_aboard(rec)
  return rec and rec.travel ~= nil and rec.travel.state == "aboard"
end

function M.is_bodyless(rec)
  return rec and rec.travel ~= nil
end

function M.status(rec)
  if not (rec and rec.travel) then
    return {
      state = "grounded",
      surface = rec and rec.surface or "nauvis",
      planet = rec and rec.planet or "nauvis",
      space_age = script.active_mods["space-age"] ~= nil
    }
  end
  local t = rec.travel
  return {
    state = t.state,
    platform = t.platform_name,
    platform_index = t.platform_index,
    from = t.from,
    to = t.to,
    since_tick = t.since_tick,
    elapsed_ticks = (game and game.tick or 0) - (t.since_tick or 0),
    remote_only = t.state == "aboard",
    space_age = script.active_mods["space-age"] ~= nil
  }
end

local function stash_worn_gear(char)
  local total_slots = 0
  for i = 1, #KIT_INVENTORIES do
    local inv = char.get_inventory(defines.inventory[KIT_INVENTORIES[i]])
    if inv then
      total_slots = total_slots + #inv
    end
  end
  local kit = game.create_inventory(math.max(1, total_slots))
  local slot_map = {}
  local cursor = 0
  for i = 1, #KIT_INVENTORIES do
    local inv_name = KIT_INVENTORIES[i]
    local inv = char.get_inventory(defines.inventory[inv_name])
    if inv then
      for j = 1, #inv do
        cursor = cursor + 1
        if inv[j].valid_for_read then
          kit[cursor].transfer_stack(inv[j])
          slot_map[#slot_map + 1] = { inv = inv_name, slot = j, kit = cursor }
        end
      end
    end
  end
  return kit, slot_map
end

local function restore_worn_gear(char, kit, slot_map)
  if not (kit and kit.valid) then
    return
  end
  for i = 1, #(slot_map or {}) do
    local entry = slot_map[i]
    local stack = kit[entry.kit]
    if stack and stack.valid_for_read then
      local inv = char.get_inventory(defines.inventory[entry.inv])
      local transferred = inv and inv[entry.slot] and inv[entry.slot].transfer_stack(stack)
      if not transferred then
        char.insert(stack)
        stack.clear()
      end
    end
  end
  kit.destroy()
end

function M.board_rocket(rid, rec, args, stop_controls_fn)
  if script.active_mods["space-age"] == nil then
    return proto.make_err(rid, "INVALID_ARGUMENT", "space_travel requires Space Age mod", "not_happened", false)
  end
  if rec.travel then
    return proto.make_err(rid, "INVALID_ARGUMENT", "actor is already in space travel state: " .. tostring(rec.travel.state), "not_happened", false)
  end
  local char = rec.character
  if not (char and char.valid) then
    return proto.make_err(rid, "ACTOR_NOT_FOUND", "actor has no living character body", "not_happened", false)
  end

  local main_inv = char.get_main_inventory()
  if main_inv and not main_inv.is_empty() then
    return proto.make_err(rid, "INVALID_ARGUMENT", "main inventory must be empty before boarding a rocket", "not_happened", false)
  end
  if (char.crafting_queue_size or 0) > 0 then
    return proto.make_err(rid, "INVALID_ARGUMENT", "crafting queue must be empty before boarding a rocket", "not_happened", false)
  end
  local ok_cur, held = pcall(function() return char.cursor_stack end)
  if ok_cur and held and held.valid_for_read then
    return proto.make_err(rid, "INVALID_ARGUMENT", "cursor stack must be empty before boarding a rocket", "not_happened", false)
  end

  local silo_pos = util.pos_table(args.silo_position or args.position)
  local silo
  if silo_pos then
    local found = char.surface.find_entities_filtered({
      position = silo_pos,
      radius = 3,
      type = "rocket-silo",
      force = char.force,
      limit = 1
    })
    silo = found[1]
  end
  if not (silo and silo.valid) then
    return proto.make_err(rid, "INVALID_ARGUMENT", "valid rocket-silo not found at specified position", "not_happened", false)
  end
  if not char.can_reach_entity(silo) then
    return proto.make_err(rid, "OUT_OF_REACH", "actor cannot reach rocket silo", "not_happened", false)
  end

  local platform = find_platform_for_force(char.force, args.platform_index, args.platform)
  if not (platform and platform.valid and platform.hub and platform.hub.valid) then
    return proto.make_err(rid, "INVALID_ARGUMENT", "target space platform with valid hub not found", "not_happened", false)
  end

  local dest = { type = defines.cargo_destination.station, station = platform.hub }
  local ok_launch, launched = pcall(function() return silo.launch_rocket(dest) end)
  if not ok_launch or not launched then
    return proto.make_err(
      rid,
      "INVALID_ARGUMENT",
      "rocket silo refused launch (check rocket readiness and platform orbit)",
      "not_happened",
      true
    )
  end

  if type(stop_controls_fn) == "function" then
    stop_controls_fn(rec)
  end
  craft_tracker.forget(rec.actor_id)

  local kit, slot_map = stash_worn_gear(char)
  local pod = nil
  local ok_pod, attached = pcall(function() return silo.rocket and silo.rocket.attached_cargo_pod end)
  if ok_pod and attached and attached.valid then
    pod = attached
  end

  rec.position = util.pos_table(char.position)
  rec.planet = char.surface.name
  rec.spots = rec.spots or {}
  rec.spots[char.surface.name] = rec.position
  rec.character = nil
  char.destroy()

  rec.travel = {
    state = "ascending",
    platform_index = platform.index,
    platform_name = platform.name,
    from = rec.planet,
    pod = pod,
    since_tick = game.tick,
    kit = kit,
    slots = slot_map
  }
  events.push_actor(rec.actor_id, "space_travel_ascending", { platform = platform.name, from = rec.planet })
  return proto.make_ok(rid, M.status(rec))
end

function M.land_on_planet(rid, rec)
  if not M.is_aboard(rec) then
    return proto.make_err(rid, "INVALID_ARGUMENT", "actor is not aboard a space platform", "not_happened", false)
  end
  local t = rec.travel
  local force = game.forces[rec.force or "player"]
  local platform = find_platform_for_force(force, t.platform_index, t.platform_name)
  if not (platform and platform.valid and platform.hub and platform.hub.valid) then
    return proto.make_err(rid, "INVALID_ARGUMENT", "space platform or hub is no longer valid", "not_happened", false)
  end
  local loc = platform.space_location
  if not (loc and loc.type == "planet") then
    return proto.make_err(rid, "INVALID_ARGUMENT", "platform is not orbiting a planet", "not_happened", true)
  end
  local planet = game.planets and game.planets[loc.name]
  if not planet then
    return proto.make_err(rid, "INVALID_ARGUMENT", "planet not found: " .. tostring(loc.name), "not_happened", false)
  end
  local target_surface = planet.surface or planet.create_surface()
  local pads = target_surface.find_entities_filtered({ type = "cargo-landing-pad", force = force, limit = 1 })
  local pad = pads[1]
  local drop_pos = (pad and pad.valid and pad.position)
    or (rec.spots and rec.spots[target_surface.name])
    or force.get_spawn_position(target_surface)

  local ok_pod, pod = pcall(function() return platform.hub.create_cargo_pod() end)
  if not ok_pod or not (pod and pod.valid) then
    return proto.make_err(rid, "RATE_LIMITED", "platform hub has no free cargo hatch right now", "not_happened", true)
  end

  -- Set destination ONLY; never mutate pod force (Factorio 2.1 crash rule).
  local dest = { type = defines.cargo_destination.surface, surface = target_surface }
  if not pad then
    dest.position = drop_pos
    dest.land_at_exact_position = true
  end
  local ok_dest = pcall(function() pod.cargo_pod_destination = dest end)
  if not ok_dest then
    dest.land_at_exact_position = nil
    ok_dest = pcall(function() pod.cargo_pod_destination = dest end)
  end
  if not ok_dest then
    pod.destroy()
    return proto.make_err(rid, "INTERNAL_ERROR", "engine refused cargo pod destination", "not_happened", false)
  end

  t.state = "descending"
  t.pod = pod
  t.to = target_surface.name
  t.at = util.pos_table(drop_pos)
  t.since_tick = game.tick
  t.pushed = nil
  events.push_actor(rec.actor_id, "space_travel_descending", { planet = target_surface.name })
  return proto.make_ok(rid, M.status(rec))
end

local function lose_traveler(rec, tick, reason)
  local t = rec.travel
  if t and t.kit and t.kit.valid then
    t.kit.destroy()
  end
  rec.travel = nil
  rec.surface = rec.planet or "nauvis"
  rec.dead_until_tick = tick + 600
  rec.deaths = (rec.deaths or 0) + 1
  events.record_actor_death(rec.actor_id, rec.surface, rec.position, reason)
end

local function finish_landing(rec, tick, spawn_fn)
  local t = rec.travel
  local prev_planet = rec.planet
  rec.planet = t.to or rec.planet
  rec.surface = rec.planet
  local at = (t.last_surface == rec.planet and t.last_position) or t.at
  local ok_sp, char = pcall(spawn_fn, rec, at)
  if not ok_sp or not (char and char.valid) then
    rec.planet = prev_planet
    lose_traveler(rec, tick, "landing spawn failed")
    return
  end
  local kit, slot_map = t.kit, t.slots
  rec.travel = nil
  restore_worn_gear(char, kit, slot_map)
  events.push_actor(rec.actor_id, "space_travel_landed", {
    surface = rec.surface,
    position = util.round_pos(char.position, 2)
  })
end

function M.tick_travel(rec, tick, spawn_fn)
  local t = rec.travel
  if not t then
    return
  end
  local force = game.forces[rec.force or "player"]
  local elapsed = tick - (t.since_tick or tick)

  if t.state == "ascending" then
    local pod = t.pod
    if pod and pod.valid then
      t.last_position = util.pos_table(pod.position)
      t.last_surface = pod.surface.name
      rec.position = t.last_position
      rec.surface = t.last_surface
      local ok_st, pstate = pcall(function() return pod.cargo_pod_state end)
      local parked = (t.last_surface ~= t.from) and ok_st and pstate == "parking"
      if (parked and elapsed >= MIN_ASCENT_TICKS) or elapsed > MAX_TRAVEL_TICKS then
        local pl = find_platform_for_force(force, t.platform_index, t.platform_name)
        if not (pl and pl.surface and pl.surface.valid) then
          lose_traveler(rec, tick, "platform destroyed during ascent")
          return
        end
        t.state = "aboard"
        t.pod = nil
        t.since_tick = tick
        rec.surface = pl.surface.name
        rec.position = pl.hub and pl.hub.valid and util.pos_table(pl.hub.position) or { x = 0, y = 0 }
        events.push_actor(rec.actor_id, "space_travel_aboard", { platform = pl.name })
      end
    elseif (t.pod ~= nil and elapsed >= MIN_ASCENT_TICKS) or elapsed >= FALLBACK_ASCENT_TICKS then
      local pl = find_platform_for_force(force, t.platform_index, t.platform_name)
      if not (pl and pl.surface and pl.surface.valid) then
        lose_traveler(rec, tick, "platform destroyed")
        return
      end
      t.state = "aboard"
      t.pod = nil
      t.since_tick = tick
      rec.surface = pl.surface.name
      rec.position = pl.hub and pl.hub.valid and util.pos_table(pl.hub.position) or { x = 0, y = 0 }
      events.push_actor(rec.actor_id, "space_travel_aboard", { platform = pl.name })
    end
    return
  end

  if t.state == "aboard" then
    local pl = find_platform_for_force(force, t.platform_index, t.platform_name)
    if not (pl and pl.surface and pl.surface.valid) then
      lose_traveler(rec, tick, "platform destroyed while aboard")
      return
    end
    t.platform_name = pl.name
    if tick % 30 == 0 and pl.hub and pl.hub.valid then
      rec.position = util.pos_table(pl.hub.position)
    end
    return
  end

  if t.state == "descending" then
    local pod = t.pod
    if pod and pod.valid then
      t.last_position = util.pos_table(pod.position)
      t.last_surface = pod.surface.name
      rec.position = t.last_position
      rec.surface = t.last_surface
      local ok_st, pstate = pcall(function() return pod.cargo_pod_state end)
      if not t.pushed and elapsed > LAUNCH_PUSH_TICKS and t.last_surface ~= t.to and ok_st and pstate == "awaiting_launch" then
        t.pushed = tick
        pcall(function() pod.force_finish_ascending() end)
      end
      local parked = (t.last_surface == t.to) and ok_st and pstate == "parking"
      if (parked and elapsed >= MIN_DESCENT_TICKS) or elapsed > MAX_TRAVEL_TICKS then
        finish_landing(rec, tick, spawn_fn)
      end
    elseif elapsed >= MIN_DESCENT_TICKS then
      finish_landing(rec, tick, spawn_fn)
    end
  end
end

return M
