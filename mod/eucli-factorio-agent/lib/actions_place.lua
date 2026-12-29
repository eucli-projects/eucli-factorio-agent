-- lib/actions_place.lua: zero-cheat entity placement (single + line + fast_replace),
-- collision blocker diagnostics, and zero-cheat ghost construction.

local util = require("lib.util")
local proto = require("lib.protocol")
local guards = require("lib.guards")
local agents = require("lib.agents")
local move = require("lib.actions_move")

local M = {}

local MAX_LINE_COUNT = 64
local MAX_GHOST_REVIVE_PER_TICK = 4

local function collect_blockers(surface, entity_name, pos)
  local ep = prototypes.entity[entity_name]
  local box = ep and ep.collision_box
  local area
  if box then
    area = {
      left_top = { x = pos.x + box.left_top.x - 0.1, y = pos.y + box.left_top.y - 0.1 },
      right_bottom = { x = pos.x + box.right_bottom.x + 0.1, y = pos.y + box.right_bottom.y + 0.1 }
    }
  else
    area = {
      left_top = { x = pos.x - 0.6, y = pos.y - 0.6 },
      right_bottom = { x = pos.x + 0.6, y = pos.y + 0.6 }
    }
  end
  local hits = surface.find_entities_filtered({ area = area, limit = 8 })
  local out = {}
  for i = 1, #hits do
    local e = hits[i]
    if e.valid and e.type ~= "resource" and e.type ~= "corpse" then
      out[#out + 1] = {
        name = e.name,
        type = e.type,
        unit_number = e.unit_number,
        position = util.round_pos(e.position, 2)
      }
    end
  end
  return out
end

local function within_build_distance(char, entity_name, pos)
  local ep = prototypes.entity[entity_name]
  local half = 0.5
  if ep and ep.collision_box then
    local cb = ep.collision_box
    local hw = math.max(math.abs(cb.left_top.x), math.abs(cb.right_bottom.x))
    local hh = math.max(math.abs(cb.left_top.y), math.abs(cb.right_bottom.y))
    half = math.max(hw, hh)
  end
  local dist = util.distance(char.position, pos)
  local max_reach = (char.build_distance or 10) + half
  return dist <= max_reach, dist, max_reach
end

local function place_single_checked(rec, entity_name, pos, dir, args)
  local char = rec.character
  local surface = char.surface

  local chunk_pos = { x = math.floor(pos.x / 32), y = math.floor(pos.y / 32) }
  if not char.force.is_chunk_charted(surface, chunk_pos) then
    return nil, "NOT_CHARTED", "target chunk is not charted", nil
  end
  local ok_fresh, stale_info = guards.check_not_stale(surface, pos, args.as_of_tick)
  if not ok_fresh then
    return nil, "STALE_STATE", "target cell changed after as_of_tick", stale_info
  end
  local ok_reach, dist, max_reach = within_build_distance(char, entity_name, pos)
  if not ok_reach then
    return nil, "OUT_OF_REACH", "placement position exceeds character build_distance", {
      distance = util.round_num(dist, 2),
      max_build_distance = util.round_num(max_reach, 2)
    }
  end

  local item_name, item_count = util.get_entity_item_to_place(entity_name)
  if not item_name then
    return nil, "INVALID_ARGUMENT", "entity cannot be placed by item: " .. tostring(entity_name), nil
  end
  local stack = agents.find_inventory_stack(char, item_name, args.quality)
  if not stack or char.get_item_count({ name = item_name, quality = stack.quality.name }) < item_count then
    return nil, "NO_ITEMS", "missing required item in character inventory: " .. item_name, {
      item = item_name,
      required = item_count
    }
  end

  local can_place = surface.can_place_entity({
    name = entity_name,
    position = pos,
    direction = dir,
    force = char.force,
    build_check_type = defines.build_check_type.manual
  })
  local fast_replace = args.fast_replace == true
  if not can_place and not fast_replace then
    return nil, "COLLISION", "cannot place " .. entity_name .. " at target position", {
      blockers = collect_blockers(surface, entity_name, pos)
    }
  end
  if fast_replace then
    local ep = prototypes.entity[entity_name]
    local frg = ep and ep.fast_replaceable_group
    local existing = surface.find_entities_filtered({ position = pos, radius = 0.6, force = char.force })
    local replaceable = nil
    for i = 1, #existing do
      local ex = existing[i]
      if ex.valid and ex.prototype.fast_replaceable_group and ex.prototype.fast_replaceable_group == frg then
        replaceable = ex
        break
      end
    end
    if not replaceable and not can_place then
      return nil, "COLLISION", "no fast-replaceable entity and spot is blocked", {
        blockers = collect_blockers(surface, entity_name, pos)
      }
    end
    if replaceable then
      local ok_g, gcode, gmsg = guards.check_deconstruct_allowed(replaceable, rec, {
        respect_last_user = args.respect_last_user,
        allow_foreign_building = args.allow_foreign_building
      })
      if not ok_g then
        return nil, gcode, gmsg, nil
      end
    end
  end

  local spec = { name = entity_name, position = pos, direction = dir, force = char.force }
  local placed, quality_name, place_err = agents.place_entity_with_cost(rec, spec, item_name, item_count, {
    fast_replace = fast_replace,
    quality = args.quality
  })
  if not placed then
    local code = place_err or "COLLISION"
    return nil, code, "engine refused entity placement", { blockers = collect_blockers(surface, entity_name, pos) }
  end
  guards.mark_dirty(surface, placed.bounding_box)
  return {
    name = placed.name,
    unit_number = placed.unit_number,
    position = util.round_pos(placed.position, 2),
    direction = placed.direction,
    quality = quality_name,
    item_consumed = item_name
  }, nil, nil, nil
end

function M.handle_place(rid, rec, args)
  local char = rec.character
  if not (char and char.valid) then
    return proto.make_err(rid, "ACTOR_NOT_FOUND", "actor has no living character", "not_happened", false)
  end
  local entity_name = type(args.name) == "string" and args.name or ""
  if entity_name == "" or not prototypes.entity[entity_name] then
    return proto.make_err(rid, "INVALID_ARGUMENT", "unknown entity name: " .. tostring(entity_name), "not_happened", false)
  end
  local dir = util.parse_direction(args.direction)
  if dir == nil then
    return proto.make_err(rid, "INVALID_ARGUMENT", "invalid direction: " .. tostring(args.direction), "not_happened", false)
  end

  local mode = type(args.mode) == "string" and args.mode or "single"
  if mode == "line" then
    local start_pos = util.pos_table(args.from or args.position)
    if not start_pos then
      return proto.make_err(rid, "INVALID_ARGUMENT", "line placement requires from/position", "not_happened", false)
    end
    local count = math.max(1, math.min(MAX_LINE_COUNT, math.floor(args.count or 1)))
    local step = type(args.step) == "number" and args.step or 1
    local vec = util.direction_vector(args.line_direction or dir)
    local placed_list = {}
    for i = 0, count - 1 do
      local pos = { x = start_pos.x + vec.x * step * i, y = start_pos.y + vec.y * step * i }
      local item, err_code, err_msg, details = place_single_checked(rec, entity_name, pos, dir, args)
      if not item then
        local eff = #placed_list > 0 and "partial" or "not_happened"
        local det = type(details) == "table" and details or {}
        det.placed_count = #placed_list
        det.failed_index = i + 1
        return proto.make_err(rid, err_code, err_msg, eff, false, det)
      end
      placed_list[#placed_list + 1] = item
    end
    return proto.make_ok(rid, { mode = "line", placed_count = #placed_list, placed = placed_list })
  end

  local pos = util.pos_table(args.position)
  if not pos then
    return proto.make_err(rid, "INVALID_ARGUMENT", "actor_place requires position {x, y}", "not_happened", false)
  end
  local placed, err_code, err_msg, details = place_single_checked(rec, entity_name, pos, dir, args)
  if not placed then
    return proto.make_err(rid, err_code, err_msg, "not_happened", false, details)
  end
  return proto.make_ok(rid, placed)
end

-- Action: actor_construct (zero-cheat ghost revival) -------------------------

local function choose_stand_spot(char, ghost, ghosts)
  local gp = ghost.position
  local offsets = {
    { x = 0, y = -2 }, { x = 2, y = 0 }, { x = 0, y = 2 }, { x = -2, y = 0 },
    { x = 2, y = -2 }, { x = 2, y = 2 }, { x = -2, y = 2 }, { x = -2, y = -2 }
  }
  local best_pos, best_score = nil, -1
  local reach = (char.build_distance or 10) - 0.5
  for i = 1, #offsets do
    local cand = { x = gp.x + offsets[i].x, y = gp.y + offsets[i].y }
    local clear = char.surface.find_non_colliding_position("character", cand, 2.5, 0.5)
    if clear then
      local on_ghost = false
      local covered = 0
      for j = 1, #ghosts do
        local g = ghosts[j]
        if g.valid then
          if util.point_in_box(clear, g.bounding_box, 0.35) then
            on_ghost = true
            break
          end
          if util.distance(clear, g.position) <= reach then
            covered = covered + 1
          end
        end
      end
      if not on_ghost and covered > best_score then
        best_score = covered
        best_pos = clear
      end
    end
  end
  return best_pos or { x = gp.x + 2, y = gp.y }
end

function M.start_construct(rid, rec, args, start_task_fn)
  local char = rec.character
  if not (char and char.valid) then
    return proto.make_err(rid, "ACTOR_NOT_FOUND", "actor has no living character", "not_happened", false)
  end
  local center = util.pos_table(args.position) or util.pos_table(char.position)
  local radius = math.max(1, math.min(64, type(args.radius) == "number" and args.radius or 24))
  local receipt = start_task_fn(rec, rid, "actor_construct", {
    center = center,
    radius = radius,
    built_count = 0,
    walk = nil
  })
  return proto.make_ok(rid, receipt)
end

local function ghost_quality_name(ghost)
  local ok_q, q = pcall(function() return ghost.quality end)
  if ok_q and q ~= nil then
    if type(q) == "string" then
      return q
    end
    if q.name then
      return q.name
    end
  end
  return "normal"
end

function M.tick_construct(rec, task, tick, finish_task_fn)
  local char = rec.character
  local st = task.state
  if not (char and char.valid) then
    finish_task_fn(rec, "failed", nil, { code = "ACTOR_NOT_FOUND", message = "character invalid", effect = "partial", retriable = false })
    return
  end
  local ghosts = char.surface.find_entities_filtered({
    position = st.center,
    radius = st.radius,
    type = "entity-ghost",
    force = char.force
  })
  local buildable = {}
  for i = 1, #ghosts do
    local g = ghosts[i]
    if g.valid then
      local iname, icnt = util.get_entity_item_to_place(g.ghost_name)
      local qname = ghost_quality_name(g)
      if iname and char.get_item_count({ name = iname, quality = qname }) >= (icnt or 1) then
        buildable[#buildable + 1] = { ghost = g, item = iname, count = icnt or 1, quality = qname }
      end
    end
  end
  if #buildable == 0 then
    agents.stop_controls(rec)
    finish_task_fn(rec, "completed", { built_count = st.built_count, ticks = tick - task.started_tick }, nil)
    return
  end

  local revived_now = 0
  local main_inv = char.get_main_inventory()
  for i = 1, #buildable do
    if revived_now >= MAX_GHOST_REVIVE_PER_TICK then break end
    local entry = buildable[i]
    local g = entry.ghost
    if g.valid and within_build_distance(char, g.ghost_name, g.position) then
      if char.get_item_count({ name = entry.item, quality = entry.quality }) >= entry.count then
        local _, revived = g.revive({ raise_revive = true, overflow = main_inv })
        if revived and revived.valid then
          local removed = char.remove_item({ name = entry.item, count = entry.count, quality = entry.quality })
          if removed < entry.count then
            revived.destroy()
          else
            if revived.unit_number then
              rec.built = rec.built or {}
              rec.built[revived.unit_number] = true
            end
            guards.mark_dirty(char.surface, revived.bounding_box)
            st.built_count = st.built_count + 1
            revived_now = revived_now + 1
            st.walk = nil
          end
        end
      end
    end
  end
  task.observed_progress = { built_count = st.built_count, remaining_buildable = math.max(0, #buildable - revived_now) }
  if revived_now > 0 then
    return
  end

  table.sort(buildable, function(a, b)
    return util.distance_sq(char.position, a.ghost.position) < util.distance_sq(char.position, b.ghost.position)
  end)
  if not st.walk then
    local spot = choose_stand_spot(char, buildable[1].ghost, ghosts)
    st.walk = { target = spot, radius = 1.4, resolution = 0, repaths = 0, started_tick = tick }
    move.request_path_for(rec, st.walk)
  end
  local wst, werr = move.step_walk(rec, st.walk, tick)
  if wst == "arrived" then
    st.walk = nil
  elseif wst ~= nil then
    finish_task_fn(rec, "failed", nil, {
      code = wst,
      message = werr or "could not reach ghost",
      effect = st.built_count > 0 and "partial" or "not_happened",
      retriable = true
    })
  end
end

return M
