-- lib/planning_occupancy.lua: read-only spatial advisors for blueprint_plan:
-- get_occupancy (ASCII grid marking 'd' inserter/drill drop slots) and
-- find_buildable (spiral site search via native Factorio 2.1 can_place_entity).

local util = require("lib.util")
local proto = require("lib.protocol")

local M = {}

local MAX_OCCUPANCY_DIM = 64
local MAX_OCCUPANCY_TILES = 4096

local OCCUPANCY_LEGEND = {
  ["."] = "empty buildable tile",
  ["~"] = "unbuildable terrain (water/lava/oil/void)",
  ["R"] = "mineable resource",
  ["T"] = "natural obstacle (tree/rock/cliff)",
  ["d"] = "reserved inserter pickup/drop or mining-drill drop slot",
  ["g"] = "entity-ghost",
  ["b"] = "belt / underground-belt / splitter / loader",
  ["i"] = "inserter",
  ["p"] = "pipe / pump / storage-tank",
  ["e"] = "electric-pole",
  ["="] = "rail / train-stop / rail-signal",
  ["C"] = "container / logistic-container",
  ["M"] = "machine / furnace / drill / lab / generator / silo",
  ["#"] = "other solid structure"
}

local function is_box_charted(force, surface, box)
  local cx1, cy1 = math.floor(box.left_top.x / 32), math.floor(box.left_top.y / 32)
  local cx2, cy2 = math.floor(box.right_bottom.x / 32), math.floor(box.right_bottom.y / 32)
  for cx = cx1, cx2 do
    for cy = cy1, cy2 do
      if not force.is_chunk_charted(surface, { x = cx, y = cy }) then
        return false
      end
    end
  end
  return true
end

local function classify_char(ent)
  local t = ent.type
  if t == "entity-ghost" then return "g" end
  if t == "tree" or t == "plant" or t == "simple-entity" or t == "cliff" then return "T" end
  if t == "transport-belt" or t == "underground-belt" or t == "splitter" or t == "loader" or t == "loader-1x1" then return "b" end
  if t == "inserter" then return "i" end
  if t == "pipe" or t == "pipe-to-ground" or t == "pump" or t == "storage-tank" or t == "offshore-pump" then return "p" end
  if t == "electric-pole" then return "e" end
  if string.find(t, "rail", 1, true) or t == "train-stop" then return "=" end
  if t == "container" or t == "logistic-container" then return "C" end
  if t == "assembling-machine" or t == "furnace" or t == "mining-drill" or t == "lab"
    or t == "boiler" or t == "generator" or t == "solar-panel" or t == "accumulator"
    or t == "reactor" or t == "rocket-silo" or t == "beacon" or t == "roboport" then
    return "M"
  end
  return "#"
end

local function is_tile_unbuildable(tile)
  if not (tile and tile.valid) then return true end
  if tile.prototype and tile.prototype.fluid ~= nil then return true end
  local ok_col, collides = pcall(function() return tile.collides_with("object") end)
  return ok_col and collides == true
end

function M.handle_get_occupancy(rid, surface, force, args)
  local x1, y1, x2, y2
  local box = util.normalize_box(args.area)
  if box then
    x1, y1 = math.floor(box.left_top.x), math.floor(box.left_top.y)
    x2, y2 = math.ceil(box.right_bottom.x) - 1, math.ceil(box.right_bottom.y) - 1
  else
    local center = util.pos_table(args.center or args.position)
    if not center then
      return proto.make_err(rid, "INVALID_ARGUMENT", "get_occupancy requires area or center", "not_happened", false)
    end
    local hw = math.max(1, math.floor((args.width or (args.radius and args.radius * 2) or 16) / 2))
    local hh = math.max(1, math.floor((args.height or (args.radius and args.radius * 2) or 16) / 2))
    x1, y1 = math.floor(center.x) - hw, math.floor(center.y) - hh
    x2, y2 = x1 + hw * 2 - 1, y1 + hh * 2 - 1
  end

  local w, h = x2 - x1 + 1, y2 - y1 + 1
  if w < 1 or h < 1 or w > MAX_OCCUPANCY_DIM or h > MAX_OCCUPANCY_DIM or (w * h) > MAX_OCCUPANCY_TILES then
    return proto.make_err(rid, "INVALID_ARGUMENT", "get_occupancy area must be between 1x1 and 64x64 tiles", "not_happened", false)
  end

  local query_box = { left_top = { x = x1, y = y1 }, right_bottom = { x = x2 + 1, y = y2 + 1 } }
  if not is_box_charted(force, surface, query_box) then
    return proto.make_err(rid, "NOT_CHARTED", "get_occupancy area includes uncharted chunks", "not_happened", false)
  end

  local grid = {}
  for ry = 1, h do
    local row, ty = {}, y1 + ry - 1
    for rx = 1, w do
      row[rx] = is_tile_unbuildable(surface.get_tile(x1 + rx - 1, ty)) and "~" or "."
    end
    grid[ry] = row
  end

  local function set_cell(tx, ty, ch, only_if_empty)
    local rx, ry = tx - x1 + 1, ty - y1 + 1
    if rx < 1 or rx > w or ry < 1 or ry > h then return end
    local cur = grid[ry][rx]
    if only_if_empty and cur ~= "." and cur ~= "R" then return end
    grid[ry][rx] = ch
  end

  local resources = surface.find_entities_filtered({ area = query_box, type = "resource" })
  for i = 1, #resources do
    if resources[i].valid then
      set_cell(math.floor(resources[i].position.x), math.floor(resources[i].position.y), "R", true)
    end
  end

  local ents = surface.find_entities_filtered({ area = query_box })
  for i = 1, #ents do
    local e = ents[i]
    if e.valid and e.type ~= "resource" and e.type ~= "corpse" and e.type ~= "character"
      and e.type ~= "item-entity" and e.type ~= "construction-robot" and e.type ~= "logistic-robot" then
      local ch = classify_char(e)
      local eb = e.bounding_box
      local ex1, ey1 = math.floor(eb.left_top.x), math.floor(eb.left_top.y)
      local ex2 = math.max(ex1, math.floor(eb.right_bottom.x - 0.001))
      local ey2 = math.max(ey1, math.floor(eb.right_bottom.y - 0.001))
      for ty = ey1, ey2 do
        for tx = ex1, ex2 do set_cell(tx, ty, ch, false) end
      end
    end
  end

  local pad_box = { left_top = { x = x1 - 3, y = y1 - 3 }, right_bottom = { x = x2 + 4, y = y2 + 4 } }
  local movers = surface.find_entities_filtered({ area = pad_box, type = { "inserter", "mining-drill" }, force = force })
  local reserved = {}
  local function mark_reserved(m, pt, kind)
    if not pt then return end
    local tx, ty = math.floor(pt.x), math.floor(pt.y)
    set_cell(tx, ty, "d", true)
    if tx >= x1 and tx <= x2 and ty >= y1 and ty <= y2 then
      reserved[#reserved + 1] = { x = tx, y = ty, kind = kind, by_unit = m.unit_number, by_name = m.name }
    end
  end
  for i = 1, #movers do
    local m = movers[i]
    if m.valid then
      local ok_dp, dp = pcall(function() return m.drop_position end)
      if ok_dp then mark_reserved(m, dp, "drop") end
      if m.type == "inserter" then
        local ok_pp, pp = pcall(function() return m.pickup_position end)
        if ok_pp then mark_reserved(m, pp, "pickup") end
      end
    end
  end

  local rows = {}
  for ry = 1, h do rows[ry] = table.concat(grid[ry]) end
  return proto.make_ok(rid, {
    op = "get_occupancy",
    surface = surface.name,
    origin = { x = x1, y = y1 },
    width = w,
    height = h,
    rows = rows,
    reserved_slots = reserved,
    legend = OCCUPANCY_LEGEND,
    as_of_tick = game.tick
  })
end

-- Op: find_buildable (read-only spiral site search) --------------------------

local function rect_is_buildable(surface, force, x0, y0, w, h, entity_name, dir)
  local box = { left_top = { x = x0, y = y0 }, right_bottom = { x = x0 + w, y = y0 + h } }
  if not is_box_charted(force, surface, box) then return false end
  if entity_name then
    return surface.can_place_entity({
      name = entity_name,
      position = { x = x0 + w / 2, y = y0 + h / 2 },
      direction = dir,
      force = force,
      build_check_type = defines.build_check_type.manual
    })
  end
  for dy = 0, h - 1 do
    for dx = 0, w - 1 do
      if not surface.can_place_entity({
        name = "transport-belt",
        position = { x = x0 + dx + 0.5, y = y0 + dy + 0.5 },
        force = force,
        build_check_type = defines.build_check_type.manual
      }) then
        return false
      end
    end
  end
  return true
end

function M.handle_find_buildable(rid, surface, force, args)
  local center = util.pos_table(args.center or args.position) or { x = 0, y = 0 }
  local entity_name = (type(args.entity_name) == "string" and args.entity_name ~= "" and args.entity_name)
    or (type(args.name) == "string" and args.name ~= "" and args.name)
    or nil
  local dir = util.parse_direction(args.direction) or defines.direction.north
  local size_w, size_h = nil, nil
  if type(args.size) == "number" then
    size_w, size_h = args.size, args.size
  elseif type(args.size) == "table" then
    size_w = args.size.width or args.size.w or args.size.x or args.size[1]
    size_h = args.size.height or args.size.h or args.size.y or args.size[2]
  end
  local w = math.max(1, math.min(32, math.floor(args.width or size_w or 4)))
  local h = math.max(1, math.min(32, math.floor(args.height or size_h or 4)))
  if entity_name then
    local ep = prototypes.entity[entity_name]
    if not ep then
      return proto.make_err(rid, "INVALID_ARGUMENT", "unknown entity_name: " .. entity_name, "not_happened", false)
    end
    w, h = math.max(1, ep.tile_width or w), math.max(1, ep.tile_height or h)
  end

  local max_r = math.max(2, math.min(96, math.floor(args.max_radius or 32)))
  local step = math.max(1, math.min(8, math.floor(args.step or 2)))
  local limit = math.max(1, math.min(20, math.floor(args.limit or 5)))
  local cx, cy = math.floor(center.x), math.floor(center.y)
  local candidates, checked, max_checks = {}, 0, 600

  local function try_site(ox, oy)
    if checked >= max_checks or #candidates >= limit then return end
    checked = checked + 1
    local x0, y0 = cx + ox - math.floor(w / 2), cy + oy - math.floor(h / 2)
    if rect_is_buildable(surface, force, x0, y0, w, h, entity_name, dir) then
      local sc = { x = x0 + w / 2, y = y0 + h / 2 }
      candidates[#candidates + 1] = {
        center = util.round_pos(sc, 2),
        left_top = { x = x0, y = y0 },
        right_bottom = { x = x0 + w, y = y0 + h },
        distance = util.round_num(util.distance(center, sc), 2)
      }
    end
  end

  try_site(0, 0)
  for ring = step, max_r, step do
    if checked >= max_checks or #candidates >= limit then break end
    for dx = -ring, ring, step do try_site(dx, -ring); try_site(dx, ring) end
    for dy = -ring + step, ring - step, step do try_site(-ring, dy); try_site(ring, dy) end
  end

  return proto.make_ok(rid, {
    op = "find_buildable",
    surface = surface.name,
    entity_name = entity_name,
    width = w,
    height = h,
    checked = checked,
    count = #candidates,
    candidates = candidates,
    as_of_tick = game.tick
  })
end

return M
