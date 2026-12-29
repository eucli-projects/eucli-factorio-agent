-- lib/planning_topology.lua: read-only belt topology tracing (trace_belt)
-- and train-stop wagon slot & fluid-pump alignment verification (check_train_stop).

local util = require("lib.util")
local proto = require("lib.protocol")

local M = {}

local BELT_TYPES = { "transport-belt", "underground-belt", "splitter", "loader", "loader-1x1" }

local function is_pos_charted(force, surface, pos)
  return force.is_chunk_charted(surface, { x = math.floor(pos.x / 32), y = math.floor(pos.y / 32) })
end

-- Op: trace_belt -------------------------------------------------------------

local function summarize_lane(ent, line_idx)
  local ok_l, line = pcall(function() return ent.get_transport_line(line_idx) end)
  if not (ok_l and line and line.valid) then return {} end
  local ok_c, contents = pcall(function() return line.get_contents() end)
  if not (ok_c and type(contents) == "table") then return {} end
  local out = {}
  for i = 1, #contents do
    local c = contents[i]
    if type(c) == "table" and c.name then
      out[#out + 1] = { name = c.name, count = c.count or 0 }
    end
  end
  return out
end

local function belt_node_info(ent)
  local ok_bs, bshape = pcall(function() return ent.belt_shape end)
  local ok_ugt, ugt = pcall(function() return ent.belt_to_ground_type end)
  return {
    unit_number = ent.unit_number,
    name = ent.name,
    type = ent.type,
    position = util.round_pos(ent.position, 2),
    direction = ent.direction,
    belt_shape = ok_bs and bshape or nil,
    belt_to_ground_type = ok_ugt and ugt or nil,
    lanes = {
      left = summarize_lane(ent, 1),
      right = summarize_lane(ent, 2)
    }
  }
end

local function walk_belt_dir(start_ent, mode, max_steps)
  local visited = {}
  if start_ent.unit_number then visited[start_ent.unit_number] = true end
  local queue, qhead, nodes, loops = { start_ent }, 1, {}, false
  while qhead <= #queue and #nodes < max_steps do
    local cur = queue[qhead]
    qhead = qhead + 1
    local nexts = {}
    local ok_bn, bn = pcall(function() return cur.belt_neighbours end)
    if ok_bn and type(bn) == "table" then
      local list = (mode == "upstream") and bn.inputs or bn.outputs
      for i = 1, #(list or {}) do nexts[#nexts + 1] = list[i] end
    end
    local ok_ug, ug = pcall(function() return cur.underground_belt_neighbour end)
    if ok_ug and ug and ug.valid then
      local ok_ugt, ugt = pcall(function() return cur.belt_to_ground_type end)
      if (mode == "downstream" and ok_ugt and ugt == "input")
        or (mode == "upstream" and ok_ugt and ugt == "output") then
        nexts[#nexts + 1] = ug
      end
    end
    for i = 1, #nexts do
      local n = nexts[i]
      if n and n.valid and n.unit_number then
        if visited[n.unit_number] then
          if n ~= start_ent then loops = true end
        else
          visited[n.unit_number] = true
          nodes[#nodes + 1] = belt_node_info(n)
          queue[#queue + 1] = n
          if #nodes >= max_steps then break end
        end
      end
    end
  end
  return nodes, loops
end

function M.handle_trace_belt(rid, surface, force, args)
  local start_ent = nil
  if type(args.unit_number) == "number" then
    local center = util.pos_table(args.position) or { x = 0, y = 0 }
    local list = surface.find_entities_filtered({ position = center, radius = 96, type = BELT_TYPES })
    for i = 1, #list do
      if list[i].unit_number == args.unit_number then start_ent = list[i]; break end
    end
  else
    local pos = util.pos_table(args.position)
    if not pos then
      return proto.make_err(rid, "INVALID_ARGUMENT", "trace_belt requires position or unit_number", "not_happened", false)
    end
    local list = surface.find_entities_filtered({ position = pos, radius = 1.5, type = BELT_TYPES, limit = 1 })
    start_ent = list[1]
  end
  if not (start_ent and start_ent.valid) then
    return proto.make_err(rid, "INVALID_ARGUMENT", "no belt entity found at target", "not_happened", false)
  end
  if not is_pos_charted(force, surface, start_ent.position) then
    return proto.make_err(rid, "NOT_CHARTED", "belt entity is in an uncharted chunk", "not_happened", false)
  end

  local max_steps = math.max(1, math.min(128, math.floor(args.max_steps or 32)))
  local dir_mode = type(args.direction) == "string" and args.direction or "both"
  local upstream, downstream, up_loops, down_loops = {}, {}, false, false
  if dir_mode == "both" or dir_mode == "upstream" then
    upstream, up_loops = walk_belt_dir(start_ent, "upstream", max_steps)
  end
  if dir_mode == "both" or dir_mode == "downstream" then
    downstream, down_loops = walk_belt_dir(start_ent, "downstream", max_steps)
  end
  return proto.make_ok(rid, {
    op = "trace_belt",
    surface = surface.name,
    start = belt_node_info(start_ent),
    upstream = upstream,
    downstream = downstream,
    loops_detected = up_loops or down_loops,
    as_of_tick = game.tick
  })
end

-- Op: check_train_stop -------------------------------------------------------

local function is_pump_aligned(pump, rail_center, axis_vec)
  local dx = pump.position.x - rail_center.x
  local dy = pump.position.y - rail_center.y
  local perp = math.abs(dx * (-axis_vec.y) + dy * axis_vec.x)
  if math.abs(perp - 2.0) > 0.65 then
    return false, "pump_not_2_tiles_from_rail"
  end
  local pv = util.direction_vector(pump.direction)
  if math.abs(pv.x * axis_vec.x + pv.y * axis_vec.y) > 0.2 then
    return false, "pump_not_perpendicular_to_rail"
  end
  return true, "aligned"
end

local function measure_straight_behind(rail, back_vec, wagons)
  if not (rail and rail.valid) then return 0 end
  local straight_tiles = 2
  local chosen_end = nil
  local dirs = { defines.rail_direction.front, defines.rail_direction.back }
  for i = 1, 2 do
    local ok_e, rend = pcall(function() return rail.get_rail_end(dirs[i]) end)
    if ok_e and rend and rend.valid then
      local cp = rend.make_copy()
      local p0 = util.pos_table(cp.rail.position)
      if cp.move_natural() and cp.rail and cp.rail.valid then
        local p1 = util.pos_table(cp.rail.position)
        if (p1.x - p0.x) * back_vec.x + (p1.y - p0.y) * back_vec.y > 0.5 then
          chosen_end = rend
          break
        end
      end
    end
  end
  if chosen_end then
    for _ = 1, wagons * 4 + 4 do
      if not chosen_end.move_natural() then break end
      local cur = chosen_end.rail
      if not (cur and cur.valid and cur.type == "straight-rail") then break end
      straight_tiles = straight_tiles + 2
    end
  end
  return straight_tiles
end

function M.handle_check_train_stop(rid, surface, force, args)
  local stop = nil
  if type(args.unit_number) == "number" then
    local list = surface.find_entities_filtered({ type = "train-stop", force = force })
    for i = 1, #list do
      if list[i].unit_number == args.unit_number then stop = list[i]; break end
    end
  else
    local pos = util.pos_table(args.position)
    if not pos then
      return proto.make_err(rid, "INVALID_ARGUMENT", "check_train_stop requires position or unit_number", "not_happened", false)
    end
    stop = surface.find_entities_filtered({ position = pos, radius = 2.5, type = "train-stop", limit = 1 })[1]
  end
  if not (stop and stop.valid) then
    return proto.make_err(rid, "INVALID_ARGUMENT", "train-stop not found", "not_happened", false)
  end
  if not is_pos_charted(force, surface, stop.position) then
    return proto.make_err(rid, "NOT_CHARTED", "train-stop is in an uncharted chunk", "not_happened", false)
  end

  local wagons = math.max(1, math.min(12, math.floor(args.wagons or 2)))
  local locos = math.max(1, math.min(wagons, math.floor(args.locomotives or 1)))
  local fwd = util.direction_vector(stop.direction)
  local back = { x = -fwd.x, y = -fwd.y }
  local rail = stop.connected_rail
  local straight_tiles = measure_straight_behind(rail, back, wagons)
  local rail_origin = (rail and rail.valid and util.pos_table(rail.position))
    or { x = stop.position.x - fwd.y * 2, y = stop.position.y + fwd.x * 2 }

  local slots, pumps_out = {}, {}
  for idx = 1, wagons do
    local dist_back = 3 + (idx - 1) * 7
    local slot_center = { x = rail_origin.x + back.x * dist_back, y = rail_origin.y + back.y * dist_back }
    local on_straight = (dist_back + 3) <= straight_tiles
    local nearby_pumps = surface.find_entities_filtered({ position = slot_center, radius = 3.5, type = "pump", force = force })
    local slot_pumps = {}
    for j = 1, #nearby_pumps do
      local p = nearby_pumps[j]
      if p.valid then
        local aligned, reason = is_pump_aligned(p, slot_center, back)
        if not on_straight then aligned, reason = false, "wagon_not_on_straight_rail" end
        local pinfo = {
          unit_number = p.unit_number,
          position = util.round_pos(p.position, 2),
          direction = p.direction,
          wagon_index = idx,
          pump_aligned = aligned,
          reason = reason
        }
        slot_pumps[#slot_pumps + 1] = pinfo
        pumps_out[#pumps_out + 1] = pinfo
      end
    end
    slots[#slots + 1] = {
      index = idx,
      role = idx <= locos and "locomotive" or "wagon",
      center = util.round_pos(slot_center, 2),
      on_straight_rail = on_straight,
      pumps = slot_pumps
    }
  end

  return proto.make_ok(rid, {
    op = "check_train_stop",
    surface = surface.name,
    stop = {
      unit_number = stop.unit_number,
      name = stop.name,
      backer_name = stop.backer_name,
      position = util.round_pos(stop.position, 2),
      direction = stop.direction
    },
    has_connected_rail = rail ~= nil and rail.valid,
    valid_straight_length = straight_tiles,
    carriage_slots = slots,
    pumps = pumps_out,
    as_of_tick = game.tick
  })
end

return M
