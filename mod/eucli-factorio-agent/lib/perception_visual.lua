-- lib/perception_visual.lua: fog-of-war-safe visual scene extraction and
-- native graphical screenshot dispatch for dual-mode visual snapshots.

local util = require("lib.util")
local proto = require("lib.protocol")
local guards = require("lib.guards")
local pindex = require("lib.perception_index")
local pinspect = require("lib.perception_inspect")
local actor_markers = require("lib.actor_markers")

local M = {}

local MIN_DIM, MAX_DIM, DEFAULT_DIM, MAX_ENTITIES = 8, 64, 32, 512
local DEFAULT_RES, MIN_RES, MAX_RES = 1024, 256, 2048
local DEFAULT_ZOOM, MIN_ZOOM, MAX_ZOOM = 1.0, 0.25, 4.0

local IGNORED_TYPES = {
  ["resource"] = true, ["corpse"] = true, ["character-corpse"] = true, ["particle"] = true,
  ["optimized-particle"] = true, ["trivial-smoke"] = true, ["smoke-with-trigger"] = true,
  ["item-entity"] = true, ["construction-robot"] = true, ["logistic-robot"] = true,
  ["character"] = true, ["fish"] = true, ["projectile"] = true, ["beam"] = true,
  ["stream"] = true, ["fire"] = true
}

local NATURAL_TYPES = { ["tree"] = true, ["plant"] = true, ["simple-entity"] = true, ["cliff"] = true }
local BELT_TYPES = { ["transport-belt"] = true, ["underground-belt"] = true, ["splitter"] = true, ["loader"] = true, ["loader-1x1"] = true }
local PIPE_TYPES = { ["pipe"] = true, ["pipe-to-ground"] = true, ["pump"] = true, ["storage-tank"] = true, ["offshore-pump"] = true }
local MACHINE_TYPES = {
  ["assembling-machine"] = true, ["furnace"] = true, ["mining-drill"] = true, ["lab"] = true,
  ["boiler"] = true, ["generator"] = true, ["solar-panel"] = true, ["accumulator"] = true,
  ["reactor"] = true, ["rocket-silo"] = true, ["beacon"] = true, ["roboport"] = true,
  ["fusion-reactor"] = true, ["fusion-generator"] = true, ["agricultural-tower"] = true,
  ["biochamber"] = true, ["foundry"] = true, ["electromagnetic-plant"] = true,
  ["cryogenic-plant"] = true, ["crusher"] = true, ["recycler"] = true,
  ["chemical-plant"] = true, ["oil-refinery"] = true, ["centrifuge"] = true
}
local TURRET_TYPES = {
  ["ammo-turret"] = true, ["electric-turret"] = true, ["fluid-turret"] = true,
  ["artillery-turret"] = true, ["radar"] = true, ["wall"] = true, ["gate"] = true
}

local function clamp_num(v, lo, hi)
  return v < lo and lo or (v > hi and hi or v)
end

local function resolve_context(rid, req)
  pindex.ensure_storage()
  local args = type(req.args) == "table" and req.args or {}
  local actor_id = (type(req.actor_id) == "string" and req.actor_id ~= "" and req.actor_id)
    or (type(args.actor_id) == "string" and args.actor_id ~= "" and args.actor_id) or nil
  local rec = actor_id and storage.agents and storage.agents[actor_id] or nil
  local force_name = (type(args.force) == "string" and args.force ~= "" and args.force) or (rec and rec.force) or "player"
  local surface_name = (type(args.surface) == "string" and args.surface ~= "" and args.surface)
    or (rec and rec.character and rec.character.valid and rec.character.surface.name)
    or (rec and rec.surface) or "nauvis"
  local surface, force = game.get_surface(surface_name), game.forces[force_name]
  if not (surface and surface.valid) then
    return nil, nil, nil, nil, proto.make_err(rid, "INVALID_ARGUMENT", "unknown or invalid surface", "not_happened", false)
  end
  if not (force and force.valid) then
    return nil, nil, nil, nil, proto.make_err(rid, "INVALID_ARGUMENT", "unknown or invalid force", "not_happened", false)
  end
  return surface, force, rec, args, nil
end

local function classify_category(ent)
  local t = ent.type
  if t == "entity-ghost" then return "ghost" end
  if NATURAL_TYPES[t] then return "natural" end
  if BELT_TYPES[t] then return "belt" end
  if t == "inserter" then return "inserter" end
  if PIPE_TYPES[t] then return "pipe" end
  if t == "electric-pole" then return "pole" end
  if string.find(t, "rail", 1, true) or t == "train-stop" then return "rail" end
  if t == "container" or t == "logistic-container" then return "container" end
  if MACHINE_TYPES[t] then return "machine" end
  if TURRET_TYPES[t] then return "turret" end
  return "other"
end

local function is_tile_unbuildable(tile)
  if not (tile and tile.valid) then return true end
  if tile.prototype and tile.prototype.fluid ~= nil then return true end
  local ok_col, collides = pcall(function() return tile.collides_with("object") end)
  return ok_col and collides == true
end

local function resolve_scene_bounds(args, rec)
  local box = util.normalize_box(args.area)
  if box then
    local x1, y1 = math.floor(box.left_top.x), math.floor(box.left_top.y)
    local w = clamp_num(math.ceil(box.right_bottom.x) - x1, MIN_DIM, MAX_DIM)
    local h = clamp_num(math.ceil(box.right_bottom.y) - y1, MIN_DIM, MAX_DIM)
    return { x = x1 + w / 2, y = y1 + h / 2 }, x1, y1, w, h
  end
  local center = util.pos_table(args.center or args.position)
    or (rec and rec.character and rec.character.valid and util.pos_table(rec.character.position))
    or { x = 0, y = 0 }
  local def_dim = type(args.radius) == "number" and math.floor(args.radius * 2) or DEFAULT_DIM
  local w = clamp_num(math.floor(type(args.width) == "number" and args.width or def_dim), MIN_DIM, MAX_DIM)
  local h = clamp_num(math.floor(type(args.height) == "number" and args.height or def_dim), MIN_DIM, MAX_DIM)
  return center, math.floor(center.x) - math.floor(w / 2), math.floor(center.y) - math.floor(h / 2), w, h
end

local function compare_entities(a, b)
  local ax, bx = math.floor(a.position.x * 100 + 0.5), math.floor(b.position.x * 100 + 0.5)
  if ax ~= bx then return ax < bx end
  local ay, by = math.floor(a.position.y * 100 + 0.5), math.floor(b.position.y * 100 + 0.5)
  if ay ~= by then return ay < by end
  if a.name ~= b.name then return a.name < b.name end
  return (a.unit_number or 0) < (b.unit_number or 0)
end

local function make_chunk_checker(force, surface)
  local cache = {}
  return function(tx, ty)
    local cx, cy = math.floor(tx / 32), math.floor(ty / 32)
    local key = tostring(cx) .. "," .. tostring(cy)
    local cached = cache[key]
    if cached ~= nil then return cached end
    local ok = guards.is_chunk_charted(force, surface, { x = cx, y = cy }) == true
    cache[key] = ok
    return ok
  end
end

local function collect_entities(surface, query_box, is_tile_charted, mark_natural)
  local raw, visible = surface.find_entities_filtered({ area = query_box }), {}
  for i = 1, #raw do
    local e = raw[i]
    if e.valid and not IGNORED_TYPES[e.type] then
      local tx, ty = math.floor(e.position.x), math.floor(e.position.y)
      if is_tile_charted(tx, ty) then
        visible[#visible + 1] = e
        if NATURAL_TYPES[e.type] then mark_natural(tx, ty) end
      end
    end
  end
  table.sort(visible, compare_entities)
  local rows = {}
  for i = 1, math.min(#visible, MAX_ENTITIES) do
    local e, eb = visible[i], visible[i].bounding_box
    local entry = {
      name = e.name, type = e.type, category = classify_category(e),
      position = util.round_pos(e.position, 2),
      box = { x1 = util.round_num(eb.left_top.x, 2), y1 = util.round_num(eb.left_top.y, 2), x2 = util.round_num(eb.right_bottom.x, 2), y2 = util.round_num(eb.right_bottom.y, 2) },
      direction = e.direction or 0, force = e.force and e.force.name or nil
    }
    if e.type == "entity-ghost" then
      entry.ghost_name = e.ghost_name
    else
      local sname = pinspect.status_name(e.status)
      if sname and pinspect.PROBLEM_STATUS_NAMES[sname] then entry.status = sname end
      local ok_r, rec = pcall(function() return e.get_recipe() end)
      if ok_r and rec then entry.recipe = rec.name end
    end
    rows[#rows + 1] = entry
  end
  return rows
end

local function collect_reserved_slots(surface, force, x1, y1, x2, y2, is_tile_charted)
  local movers = surface.find_entities_filtered({
    area = { left_top = { x = x1 - 3, y = y1 - 3 }, right_bottom = { x = x2 + 4, y = y2 + 4 } },
    type = { "inserter", "mining-drill" }, force = force
  })
  local seen, slots = {}, {}
  local function add_slot(pt, kind)
    if not pt then return end
    local tx, ty = math.floor(pt.x), math.floor(pt.y)
    if tx < x1 or tx > x2 or ty < y1 or ty > y2 or not is_tile_charted(tx, ty) then return end
    local key = tostring(tx) .. "," .. tostring(ty) .. "," .. kind
    if not seen[key] then seen[key] = true; slots[#slots + 1] = { x = tx, y = ty, kind = kind } end
  end
  for i = 1, #movers do
    local m = movers[i]
    if m.valid and is_tile_charted(math.floor(m.position.x), math.floor(m.position.y)) then
      local ok_dp, dp = pcall(function() return m.drop_position end)
      if ok_dp then add_slot(dp, "drop") end
      if m.type == "inserter" then
        local ok_pp, pp = pcall(function() return m.pickup_position end)
        if ok_pp then add_slot(pp, "pickup") end
      end
    end
  end
  table.sort(slots, function(a, b) return a.y ~= b.y and a.y < b.y or (a.x ~= b.x and a.x < b.x or a.kind < b.kind) end)
  return slots
end

local function collect_actors(surface, force, x1, y1, x2, y2)
  local actors, agent_map = {}, storage.agents
  if type(agent_map) ~= "table" then return actors end
  local ids = util.sorted_keys(agent_map)
  for i = 1, #ids do
    local rec = agent_map[ids[i]]
    local ch = rec and rec.character
    if ch and ch.valid and ch.surface == surface then
      local p = ch.position
      if p.x >= x1 and p.x < x2 + 1 and p.y >= y1 and p.y < y2 + 1 and guards.is_pos_charted(force, surface, p) then
        actors[#actors + 1] = {
          actor_id = rec.actor_id,
          display_name = actor_markers.resolve_display_name(rec),
          label = actor_markers.format_label(rec),
          position = util.round_pos(p, 2),
          unit_number = ch.unit_number
        }
      end
    end
  end
  return actors
end

function M.handle_world_visual_scene(rid, req)
  local surface, force, rec, args, ctx_err = resolve_context(rid, req)
  if ctx_err then return ctx_err end
  local center, x1, y1, w, h = resolve_scene_bounds(args, rec)
  if not guards.is_pos_charted(force, surface, center) then
    return proto.make_err(rid, "NOT_CHARTED", "visual scene center is in an uncharted chunk", "not_happened", false)
  end

  local x2, y2 = x1 + w - 1, y1 + h - 1
  local is_tile_charted = make_chunk_checker(force, surface)
  local grid, charted_tiles, fog_tiles = {}, 0, 0
  for ry = 1, h do
    local row, ty = {}, y1 + ry - 1
    for rx = 1, w do
      local tx = x1 + rx - 1
      if not is_tile_charted(tx, ty) then row[rx], fog_tiles = "?", fog_tiles + 1
      else charted_tiles, row[rx] = charted_tiles + 1, is_tile_unbuildable(surface.get_tile(tx, ty)) and "~" or "." end
    end
    grid[ry] = row
  end
  local function set_tile(tx, ty, ch)
    local rx, ry = tx - x1 + 1, ty - y1 + 1
    if rx >= 1 and rx <= w and ry >= 1 and ry <= h then
      local cur = grid[ry][rx]
      if cur == "." or (ch == "T" and cur == "R") then grid[ry][rx] = ch end
    end
  end
  local query_box = { left_top = { x = x1, y = y1 }, right_bottom = { x = x2 + 1, y = y2 + 1 } }
  local resources = surface.find_entities_filtered({ area = query_box, type = "resource" })
  for i = 1, #resources do
    local r = resources[i]
    if r.valid then
      local tx, ty = math.floor(r.position.x), math.floor(r.position.y)
      if is_tile_charted(tx, ty) then set_tile(tx, ty, "R") end
    end
  end
  local entities = collect_entities(surface, query_box, is_tile_charted, function(tx, ty) set_tile(tx, ty, "T") end)
  local reserved = collect_reserved_slots(surface, force, x1, y1, x2, y2, is_tile_charted)
  local actors = collect_actors(surface, force, x1, y1, x2, y2)
  local rows = {}
  for ry = 1, h do rows[ry] = table.concat(grid[ry]) end

  return proto.make_ok(rid, {
    surface = surface.name, force = force.name, as_of_tick = game.tick,
    world_rev = pindex.get_world_rev(surface.index), center = util.round_pos(center, 2),
    origin = { x = x1, y = y1 }, width = w, height = h,
    charted_tiles = charted_tiles, fog_tiles = fog_tiles,
    tiles = rows, entities = entities, reserved_slots = reserved, actors = actors
  })
end

local function sanitize_shot_name(raw_name, rid)
  local cleaned = type(raw_name) == "string" and string.gsub(raw_name, "[^A-Za-z0-9_%-]", "") or ""
  if cleaned == "" then
    cleaned = "snap-" .. tostring(game and game.tick or 0) .. "-" .. string.sub(util.hash_string(rid), 1, 8)
  end
  return #cleaned > 64 and string.sub(cleaned, 1, 64) or cleaned
end

function M.handle_world_screenshot(rid, req)
  local surface, force, rec, args, ctx_err = resolve_context(rid, req)
  if ctx_err then return ctx_err end
  local pos = util.pos_table(args.position or args.center)
    or (rec and rec.character and rec.character.valid and util.pos_table(rec.character.position))
    or { x = 0, y = 0 }
  if not guards.is_pos_charted(force, surface, pos) then
    return proto.make_err(rid, "NOT_CHARTED", "screenshot position is in an uncharted chunk", "not_happened", false)
  end

  local res_tbl = type(args.resolution) == "table" and args.resolution or nil
  local raw_w = (res_tbl and (res_tbl.x or res_tbl.width or res_tbl[1])) or args.width or DEFAULT_RES
  local raw_h = (res_tbl and (res_tbl.y or res_tbl.height or res_tbl[2])) or args.height or DEFAULT_RES
  local rw = clamp_num(math.floor(type(raw_w) == "number" and raw_w or DEFAULT_RES), MIN_RES, MAX_RES)
  local rh = clamp_num(math.floor(type(raw_h) == "number" and raw_h or DEFAULT_RES), MIN_RES, MAX_RES)
  local zoom = clamp_num(type(args.zoom) == "number" and args.zoom or DEFAULT_ZOOM, MIN_ZOOM, MAX_ZOOM)
  local show_alt = args.show_entity_info ~= false
  local rel_path = "eucli-snapshots/" .. sanitize_shot_name(args.filename, rid) .. ".png"
  local ok_shot, shot_err = pcall(game.take_screenshot, {
    surface = surface, position = pos, resolution = { x = rw, y = rh },
    zoom = zoom, show_entity_info = show_alt, path = rel_path, force = force
  })
  if not ok_shot then
    return proto.make_err(rid, "NATIVE_SCREENSHOT_UNAVAILABLE", "game.take_screenshot failed: " .. tostring(shot_err), "not_happened", false)
  end
  return proto.make_ok(rid, {
    mode = "native", surface = surface.name, position = util.round_pos(pos, 2),
    resolution = { x = rw, y = rh }, zoom = zoom, show_entity_info = show_alt,
    relative_path = rel_path, as_of_tick = game.tick
  })
end

return M
