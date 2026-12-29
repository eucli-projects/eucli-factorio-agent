-- lib/actions_interact.lua: zero-cheat item transfer with base_supply protection,
-- entity configuration (recipe/rotate/filter/wires/research/deconstruct),
-- scripted repair, and vehicle entry/exit/driving.

local util = require("lib.util")
local proto = require("lib.protocol")
local events = require("lib.events")
local guards = require("lib.guards")
local agents = require("lib.agents")
local reflex = require("lib.reflex")
local actor_markers = require("lib.actor_markers")

local M = {}

local function find_target_entity(surface, char, args)
  if type(args.unit_number) == "number" then
    local center = (char and char.valid and char.position) or util.pos_table(args.position) or { x = 0, y = 0 }
    local radius = char and char.valid and math.max((char.reach_distance or 10) + 12, 32) or 64
    local list = surface.find_entities_filtered({ position = center, radius = radius })
    for i = 1, #list do
      if list[i].unit_number == args.unit_number then
        return list[i]
      end
    end
    return nil
  end
  local pos = util.pos_table(args.position)
  if not pos then
    return nil
  end
  local filter = { position = pos, radius = math.max(0.5, math.min(4, args.radius or 1.5)) }
  if type(args.name) == "string" and args.name ~= "" then
    filter.name = args.name
  end
  local found = surface.find_entities_filtered(filter)
  local best, best_d
  for i = 1, #found do
    local e = found[i]
    if e.valid and e ~= char and e.type ~= "character" then
      local d = util.distance_sq(e.position, pos)
      if not best_d or d < best_d then
        best, best_d = e, d
      end
    end
  end
  return best
end

-- Action: actor_transfer -----------------------------------------------------

local function resolve_target_inventories(entity, inv_hint)
  local list = {}
  local function add_inv(inv)
    if inv and inv.valid then
      list[#list + 1] = inv
    end
  end
  if inv_hint == "fuel" then
    add_inv(entity.get_fuel_inventory())
  elseif inv_hint == "input" then
    add_inv(entity.get_inventory(defines.inventory.crafter_input))
    add_inv(entity.get_inventory(defines.inventory.lab_input))
  elseif inv_hint == "output" then
    add_inv(entity.get_output_inventory())
  elseif inv_hint == "chest" then
    add_inv(entity.get_inventory(defines.inventory.chest))
  elseif inv_hint == "ammo" then
    add_inv(entity.get_inventory(defines.inventory.turret_ammo))
    add_inv(entity.get_inventory(defines.inventory.car_ammo))
  else
    add_inv(entity.get_inventory(defines.inventory.chest))
    add_inv(entity.get_output_inventory())
    add_inv(entity.get_fuel_inventory())
    add_inv(entity.get_inventory(defines.inventory.crafter_input))
    add_inv(entity.get_inventory(defines.inventory.car_trunk))
    add_inv(entity.get_inventory(defines.inventory.cargo_wagon))
    add_inv(entity.get_inventory(defines.inventory.turret_ammo))
  end
  return list
end

function M.handle_transfer(rid, rec, args)
  local char = rec.character
  if not (char and char.valid) then
    return proto.make_err(rid, "ACTOR_NOT_FOUND", "actor has no living character", "not_happened", false)
  end
  local dir = type(args.direction) == "string" and args.direction or ""
  local item = type(args.item) == "string" and args.item or ""
  local count = math.floor(args.count or 1)
  if (dir ~= "put" and dir ~= "take") or item == "" or count < 1 then
    return proto.make_err(rid, "INVALID_ARGUMENT", "actor_transfer requires direction (put|take), item, and count>=1", "not_happened", false)
  end
  local target = find_target_entity(char.surface, char, args)
  if not (target and target.valid) then
    return proto.make_err(rid, "INVALID_ARGUMENT", "transfer target entity not found", "not_happened", false)
  end
  if not char.can_reach_entity(target) then
    return proto.make_err(rid, "OUT_OF_REACH", "transfer target is outside reach distance", "not_happened", false)
  end

  local quality = type(args.quality) == "string" and args.quality or "normal"
  if dir == "put" then
    local have = char.get_item_count({ name = item, quality = quality })
    if have < 1 then
      return proto.make_err(rid, "NO_ITEMS", "character does not hold item: " .. item, "not_happened", false)
    end
    local to_move = math.min(have, count)
    local moved = 0
    if type(args.inventory) == "string" and args.inventory ~= "" and args.inventory ~= "auto" then
      local invs = resolve_target_inventories(target, args.inventory)
      for i = 1, #invs do
        if moved >= to_move then break end
        moved = moved + invs[i].insert({ name = item, count = to_move - moved, quality = quality })
      end
    else
      moved = target.insert({ name = item, count = to_move, quality = quality })
    end
    if moved > 0 then
      char.remove_item({ name = item, count = moved, quality = quality })
    end
    return proto.make_ok(rid, {
      direction = "put",
      item = item,
      quality = quality,
      requested = count,
      transferred = moved,
      target_unit_number = target.unit_number
    })
  end

  local ok_sup, sup_reason = guards.check_supply_take_allowed(target, rec, args)
  if not ok_sup then
    return proto.make_err(rid, "FORBIDDEN_TARGET", sup_reason, "not_happened", false)
  end
  local invs = resolve_target_inventories(target, args.inventory)
  local moved = 0
  for i = 1, #invs do
    if moved >= count then break end
    local inv = invs[i]
    local avail = inv.get_item_count({ name = item, quality = quality })
    if avail > 0 then
      local want = math.min(avail, count - moved)
      local inserted = char.insert({ name = item, count = want, quality = quality })
      if inserted > 0 then
        inv.remove({ name = item, count = inserted, quality = quality })
        moved = moved + inserted
      end
    end
  end
  if moved == 0 then
    return proto.make_err(rid, "NO_ITEMS", "no transferable " .. item .. " found in target", "not_happened", false)
  end
  return proto.make_ok(rid, {
    direction = "take",
    item = item,
    quality = quality,
    requested = count,
    transferred = moved,
    target_unit_number = target.unit_number
  })
end

-- Action: actor_configure ----------------------------------------------------

function M.handle_configure(rid, rec, args, allow_remote)
  local op = type(args.op) == "string" and args.op or ""
  local force = game.forces[rec.force or "player"]
  if op == "set_profile" then
    local ok_prof, err_code, err_msg = actor_markers.apply_profile(rec, args, true)
    if not ok_prof then
      return proto.make_err(rid, err_code or "INVALID_ARGUMENT", err_msg, "not_happened", false)
    end
    actor_markers.sync_actor(rec, game.tick)
    local mstat = actor_markers.status(rec)
    events.push_actor(rec.actor_id, "actor_profile_updated", {
      actor_id = rec.actor_id,
      display_name = mstat.display_name,
      label = mstat.label,
      show_ai_tag = mstat.show_ai_tag,
      color = mstat.color
    })
    return proto.make_ok(rid, {
      op = op,
      actor_id = rec.actor_id,
      display_name = mstat.display_name,
      label = mstat.label,
      show_ai_tag = mstat.show_ai_tag,
      color = mstat.color,
      markers = mstat
    })
  end
  if op == "set_reflex" then
    return proto.make_ok(rid, { op = op, actor_id = rec.actor_id, reflex = reflex.configure(rec, args) })
  end
  if op == "research_queue" then
    if args.cancel == true then
      force.cancel_current_research()
      return proto.make_ok(rid, { op = op, cancelled = true })
    end
    local tech = type(args.technology) == "string" and args.technology or ""
    if tech == "" or not force.technologies[tech] then
      return proto.make_err(rid, "INVALID_ARGUMENT", "unknown technology: " .. tostring(tech), "not_happened", false)
    end
    local ok_add = force.add_research(tech)
    return proto.make_ok(rid, { op = op, technology = tech, queued = ok_add == true })
  end

  local char = agents.is_alive(rec) and rec.character or nil
  local surface = (type(args.surface) == "string" and game.get_surface(args.surface))
    or (char and char.surface)
    or game.get_surface(rec.surface or "nauvis")
  if not (surface and surface.valid) then
    return proto.make_err(rid, "INVALID_ARGUMENT", "invalid target surface", "not_happened", false)
  end
  local target = find_target_entity(surface, char, args)
  if not (target and target.valid) then
    return proto.make_err(rid, "INVALID_ARGUMENT", "target entity not found", "not_happened", false)
  end
  if not allow_remote then
    if not (char and char.valid) then
      return proto.make_err(rid, "ACTOR_NOT_FOUND", "actor has no living character", "not_happened", false)
    end
    if not char.can_reach_entity(target) then
      return proto.make_err(rid, "OUT_OF_REACH", "target entity is outside reach distance", "not_happened", false)
    end
  end

  if op == "set_recipe" then
    local ok_set, err_set = pcall(function() target.set_recipe(args.recipe, args.quality) end)
    if not ok_set then
      return proto.make_err(rid, "INVALID_ARGUMENT", "set_recipe failed: " .. tostring(err_set), "not_happened", false)
    end
    local cur = target.get_recipe()
    return proto.make_ok(rid, { op = op, unit_number = target.unit_number, recipe = cur and cur.name or nil })
  elseif op == "rotate" then
    local before = target.direction
    local ok_rot = target.rotate({ reverse = args.reverse == true })
    guards.mark_dirty(surface, target.bounding_box)
    return proto.make_ok(rid, { op = op, rotated = ok_rot == true, before = before, after = target.direction })
  elseif op == "set_filter" then
    local idx = math.max(1, math.floor(args.index or 1))
    local ok_f, err_f = pcall(function() target.set_filter(idx, args.filter) end)
    if not ok_f then
      return proto.make_err(rid, "INVALID_ARGUMENT", "set_filter failed: " .. tostring(err_f), "not_happened", false)
    end
    return proto.make_ok(rid, { op = op, index = idx, filter = args.filter })
  elseif op == "wire_connect" or op == "wire_disconnect" then
    local wire_name = type(args.wire) == "string" and args.wire or "circuit_red"
    local wid = defines.wire_connector_id[wire_name]
    if wid == nil then
      return proto.make_err(rid, "INVALID_ARGUMENT", "invalid wire_connector_id: " .. wire_name, "not_happened", false)
    end
    local peer = find_target_entity(surface, char, {
      unit_number = args.target_unit_number,
      position = args.target_position,
      name = args.target_name
    })
    if not (peer and peer.valid) then
      return proto.make_err(rid, "INVALID_ARGUMENT", "wire peer entity not found", "not_happened", false)
    end
    local c1 = target.get_wire_connector(wid, true)
    local c2 = peer.get_wire_connector(wid, true)
    local ok_w = (op == "wire_connect")
      and c1.connect_to(c2, false, defines.wire_origin.player)
      or c1.disconnect_from(c2, defines.wire_origin.player)
    return proto.make_ok(rid, { op = op, wire = wire_name, changed = ok_w == true })
  elseif op == "deconstruct" then
    local ok_g, gcode, gmsg = guards.check_deconstruct_allowed(target, rec, args)
    if not ok_g then
      return proto.make_err(rid, gcode, gmsg, "not_happened", false)
    end
    local marked = target.order_deconstruction(force)
    guards.mark_dirty(surface, target.bounding_box)
    return proto.make_ok(rid, { op = op, unit_number = target.unit_number, marked = marked == true })
  end
  return proto.make_err(rid, "INVALID_ARGUMENT", "unsupported configure op: " .. tostring(op), "not_happened", false)
end

-- Action: actor_repair & actor_vehicle ---------------------------------------

function M.start_repair(rid, rec, args, start_task_fn)
  local char = rec.character
  if not (char and char.valid) then
    return proto.make_err(rid, "ACTOR_NOT_FOUND", "actor has no living character", "not_happened", false)
  end
  local target = find_target_entity(char.surface, char, args)
  if not (target and target.valid) then
    return proto.make_err(rid, "INVALID_ARGUMENT", "repair target entity not found", "not_happened", false)
  end
  if not char.can_reach_entity(target) then
    return proto.make_err(rid, "OUT_OF_REACH", "repair target is outside reach distance", "not_happened", false)
  end
  if target.health >= target.max_health then
    return proto.make_ok(rid, { status = "completed", already_full = true, health = target.health })
  end
  local receipt = start_task_fn(rec, rid, "actor_repair", {
    target = target,
    start_health = target.health
  })
  return proto.make_ok(rid, receipt)
end

function M.tick_repair(rec, task, tick, finish_task_fn)
  local char = rec.character
  local target = task.state.target
  if not (char and char.valid and target and target.valid) then
    finish_task_fn(rec, "failed", nil, { code = "INVALID_ARGUMENT", message = "character or target invalidated", effect = "partial", retriable = false })
    return
  end
  if not char.can_reach_entity(target) then
    finish_task_fn(rec, "failed", nil, { code = "OUT_OF_REACH", message = "target out of reach", effect = "partial", retriable = false })
    return
  end
  local done, reason = agents.script_repair_tick(char, target)
  task.observed_progress = { health = util.round_num(target.health, 1), max_health = util.round_num(target.max_health, 1) }
  if done then
    finish_task_fn(rec, "completed", {
      repaired_from = util.round_num(task.state.start_health, 1),
      health = util.round_num(target.health, 1),
      ticks = tick - task.started_tick
    }, nil)
  elseif reason == "no_repair_pack" or reason == "no_durability" then
    finish_task_fn(rec, "failed", nil, {
      code = "NO_ITEMS",
      message = "no usable repair pack in inventory",
      effect = target.health > task.state.start_health and "partial" or "not_happened",
      retriable = false
    })
  end
end

function M.handle_vehicle(rid, rec, args, start_task_fn)
  local char = rec.character
  if not (char and char.valid) then
    return proto.make_err(rid, "ACTOR_NOT_FOUND", "actor has no living character", "not_happened", false)
  end
  local op = type(args.op) == "string" and args.op or ""
  if op == "enter" then
    local veh = find_target_entity(char.surface, char, args)
    if not (veh and veh.valid) then
      return proto.make_err(rid, "INVALID_ARGUMENT", "vehicle not found", "not_happened", false)
    end
    if not char.can_reach_entity(veh) then
      return proto.make_err(rid, "OUT_OF_REACH", "vehicle is outside reach distance", "not_happened", false)
    end
    local ok_drv = pcall(function() veh.set_driver(char) end)
    if not ok_drv or not char.driving then
      return proto.make_err(rid, "INVALID_ARGUMENT", "could not enter vehicle as driver", "not_happened", false)
    end
    return proto.make_ok(rid, { op = "enter", driving = true, vehicle = veh.name, unit_number = veh.unit_number })
  elseif op == "exit" then
    char.driving = false
    return proto.make_ok(rid, { op = "exit", driving = char.driving == true })
  elseif op == "drive" then
    if not char.driving then
      return proto.make_err(rid, "INVALID_ARGUMENT", "character is not inside a vehicle", "not_happened", false)
    end
    local acc = defines.riding.acceleration[args.acceleration or "accelerating"] or defines.riding.acceleration.accelerating
    local dir = defines.riding.direction[args.steering or "straight"] or defines.riding.direction.straight
    local dur = math.max(1, math.min(600, math.floor(args.ticks or 60)))
    local receipt = start_task_fn(rec, rid, "actor_vehicle", {
      acceleration = acc,
      direction = dir,
      end_tick = game.tick + dur
    })
    return proto.make_ok(rid, receipt)
  end
  return proto.make_err(rid, "INVALID_ARGUMENT", "unsupported vehicle op: " .. tostring(op), "not_happened", false)
end

function M.tick_vehicle(rec, task, tick, finish_task_fn)
  local char = rec.character
  if not (char and char.valid and char.driving) then
    finish_task_fn(rec, "failed", nil, { code = "INVALID_ARGUMENT", message = "character left vehicle", effect = "partial", retriable = false })
    return
  end
  if tick >= task.state.end_tick then
    char.riding_state = {
      acceleration = defines.riding.acceleration.braking,
      direction = defines.riding.direction.straight
    }
    finish_task_fn(rec, "completed", { position = util.round_pos(char.position, 2), ticks = tick - task.started_tick }, nil)
    return
  end
  char.riding_state = {
    acceleration = task.state.acceleration,
    direction = task.state.direction
  }
  task.observed_progress = { position = util.round_pos(char.position, 2), ticks_left = task.state.end_tick - tick }
end

return M
