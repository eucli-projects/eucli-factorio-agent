-- lib/perception.lua: orthogonal read-only world perception RPCs.
-- Provides world_overview, world_observe (binary-search byte-budget pagination,
-- four-quadrant anti-saturation, field projection), and entity_inspect.

local util = require("lib.util")
local proto = require("lib.protocol")
local pindex = require("lib.perception_index")
local pinspect = require("lib.perception_inspect")

local M = {}

local DEFAULT_CELL_SIZE = 32
local MAX_OVERVIEW_CHUNKS = 256
local DEFAULT_OBSERVE_RADIUS = 24
local DEFAULT_MAX_BYTES = 3800
local DEFAULT_SATURATION_LIMIT = 512

M.ensure_storage = pindex.ensure_storage
M.on_entity_built = pindex.on_entity_built
M.on_entity_removed = pindex.on_entity_removed
M.bump_world_rev = pindex.bump_world_rev

local function resolve_surface_and_force(req, args)
  local actor_id = (type(req.actor_id) == "string" and req.actor_id ~= "" and req.actor_id)
    or (type(args.actor_id) == "string" and args.actor_id ~= "" and args.actor_id)
    or nil
  local rec = actor_id and storage.agents and storage.agents[actor_id] or nil
  local force_name = (type(args.force) == "string" and args.force ~= "" and args.force)
    or (rec and rec.force)
    or "player"
  local surface_name = (type(args.surface) == "string" and args.surface ~= "" and args.surface)
    or (rec and rec.character and rec.character.valid and rec.character.surface.name)
    or (rec and rec.surface)
    or "nauvis"
  return game.get_surface(surface_name), game.forces[force_name], rec
end

local function is_pos_charted(force, surface, pos)
  return force.is_chunk_charted(surface, { x = math.floor(pos.x / 32), y = math.floor(pos.y / 32) })
end

-- Action: world_overview -----------------------------------------------------

local function summarize_logistics(force, surface)
  local ok_ln, all_nets = pcall(function() return force.logistic_networks end)
  local nets = ok_ln and type(all_nets) == "table" and all_nets[surface.name] or nil
  if type(nets) ~= "table" then
    return { network_count = 0, logistic_robots = 0, construction_robots = 0 }
  end
  local lt, la, ct, ca = 0, 0, 0, 0
  for i = 1, #nets do
    local n = nets[i]
    if n and n.valid then
      lt = lt + (n.all_logistic_robots or 0)
      la = la + (n.available_logistic_robots or 0)
      ct = ct + (n.all_construction_robots or 0)
      ca = ca + (n.available_construction_robots or 0)
    end
  end
  return {
    network_count = #nets,
    logistic_robots = lt,
    available_logistic_robots = la,
    construction_robots = ct,
    available_construction_robots = ca
  }
end

function M.handle_world_overview(rid, req)
  pindex.ensure_storage()
  local args = type(req.args) == "table" and req.args or {}
  local surface, force = resolve_surface_and_force(req, args)
  if not (surface and surface.valid) then
    return proto.make_err(rid, "INVALID_ARGUMENT", "unknown or invalid surface", "not_happened", false)
  end
  if not (force and force.valid) then
    return proto.make_err(rid, "INVALID_ARGUMENT", "unknown or invalid force", "not_happened", false)
  end

  local cell_size = math.max(16, math.min(128, math.floor(args.cell_size or DEFAULT_CELL_SIZE)))
  local max_cells = math.max(1, math.min(256, math.floor(args.max_cells or 64)))
  local fcenter = util.pos_table(args.center or args.position)
  local fradius = type(args.radius) == "number" and math.max(16, args.radius) or nil

  local charted = {}
  local min_cx, max_cx, min_cy, max_cy = nil, nil, nil, nil
  for chunk in surface.get_chunks() do
    local cpos = { x = chunk.x, y = chunk.y }
    if force.is_chunk_charted(surface, cpos) then
      local ok_win = true
      if fcenter and fradius then
        ok_win = util.distance({ x = chunk.x * 32 + 16, y = chunk.y * 32 + 16 }, fcenter) <= fradius + 24
      end
      if ok_win then
        charted[#charted + 1] = cpos
        min_cx = min_cx and math.min(min_cx, chunk.x) or chunk.x
        max_cx = max_cx and math.max(max_cx, chunk.x) or chunk.x
        min_cy = min_cy and math.min(min_cy, chunk.y) or chunk.y
        max_cy = max_cy and math.max(max_cy, chunk.y) or chunk.y
      end
    end
  end
  table.sort(charted, function(a, b)
    if a.x ~= b.x then return a.x < b.x end
    return a.y < b.y
  end)

  local scan_n = math.min(#charted, MAX_OVERVIEW_CHUNKS)
  local cells_map, by_type, by_recipe, resources_total, alerts, power_nets = {}, {}, {}, {}, {}, {}
  local power_generators, power_poles = 0, 0
  local function get_cell(cx, cy)
    local key = tostring(cx) .. "," .. tostring(cy)
    local c = cells_map[key]
    if not c then
      c = { cell = { x = cx, y = cy }, entities = 0, by_type = {}, resources = {}, alerts = 0 }
      cells_map[key] = c
    end
    return c
  end

  for i = 1, scan_n do
    local ch = charted[i]
    local ents = surface.find_entities_filtered({
      area = { left_top = { x = ch.x * 32, y = ch.y * 32 }, right_bottom = { x = (ch.x + 1) * 32, y = (ch.y + 1) * 32 } }
    })
    for j = 1, #ents do
      local e = ents[j]
      if e.valid then
        local gcx, gcy = math.floor(e.position.x / cell_size), math.floor(e.position.y / cell_size)
        if e.type == "resource" then
          local amt = e.amount or 0
          local cell = get_cell(gcx, gcy)
          cell.resources[e.name] = (cell.resources[e.name] or 0) + amt
          resources_total[e.name] = (resources_total[e.name] or 0) + amt
        elseif e.force and e.force == force then
          local cell = get_cell(gcx, gcy)
          cell.entities = cell.entities + 1
          cell.by_type[e.type] = (cell.by_type[e.type] or 0) + 1
          by_type[e.type] = (by_type[e.type] or 0) + 1
          if e.type == "electric-pole" then
            power_poles = power_poles + 1
          elseif e.type == "generator" or e.type == "solar-panel" or e.type == "boiler" or e.type == "reactor" or e.type == "fusion-generator" then
            power_generators = power_generators + 1
          end
          local ok_nid, nid = pcall(function() return e.electric_network_id end)
          if ok_nid and type(nid) == "number" then power_nets[nid] = true end
          local ok_rec, rec = pcall(function() return e.get_recipe() end)
          if ok_rec and rec then by_recipe[rec.name] = (by_recipe[rec.name] or 0) + 1 end
          local sname = pinspect.status_name(e.status)
          if sname and pinspect.PROBLEM_STATUS_NAMES[sname] then
            cell.alerts = cell.alerts + 1
            alerts[sname] = (alerts[sname] or 0) + 1
          end
        end
      end
    end
  end

  local cell_keys = util.sorted_keys(cells_map)
  local cells_out = {}
  for i = 1, math.min(#cell_keys, max_cells) do
    cells_out[#cells_out + 1] = cells_map[cell_keys[i]]
  end

  local profile = pindex.build_planet_profile(surface)
  return proto.make_ok(rid, {
    surface = surface.name,
    force = force.name,
    as_of_tick = game.tick,
    world_rev = profile.world_rev,
    cell_size = cell_size,
    charted_chunks = #charted,
    chunks_scanned = scan_n,
    scan_complete = scan_n == #charted,
    charted_bounds = min_cx and { min_x = min_cx, max_x = max_cx, min_y = min_cy, max_y = max_cy } or nil,
    cells_total = #cell_keys,
    cells = cells_out,
    entities_by_type = by_type,
    entities_by_recipe = by_recipe,
    resources_total = resources_total,
    alerts = alerts,
    power_summary = { network_count = #util.sorted_keys(power_nets), generators = power_generators, electric_poles = power_poles },
    logistics_summary = summarize_logistics(force, surface),
    building_index = pindex.summarize_building_index(surface, force),
    planet_profile = profile
  })
end

-- Action: world_observe ------------------------------------------------------

local function project_entity(ent, field_set)
  if field_set then
    local row = {}
    if field_set["unit_number"] then row.unit_number = ent.unit_number end
    if field_set["name"] then row.name = ent.name end
    if field_set["type"] then row.type = ent.type end
    if field_set["position"] then row.position = util.round_pos(ent.position, 2) end
    if field_set["direction"] then row.direction = ent.direction end
    if field_set["force"] then row.force = ent.force and ent.force.name or nil end
    if field_set["status"] then row.status = pinspect.status_name(ent.status) end
    if field_set["amount"] and ent.type == "resource" then row.amount = ent.amount end
    if field_set["ghost_name"] and ent.type == "entity-ghost" then row.ghost_name = ent.ghost_name end
    if field_set["health"] then
      local ok_h, h = pcall(function() return ent.health end)
      if ok_h and type(h) == "number" then row.health = util.round_num(h, 1) end
    end
    if field_set["recipe"] then
      local ok_r, r = pcall(function() return ent.get_recipe() end)
      if ok_r and r then row.recipe = r.name end
    end
    if field_set["quality"] then
      local ok_q, q = pcall(function() return ent.quality end)
      if ok_q and q then row.quality = type(q) == "string" and q or q.name end
    end
    return row
  end

  local row = { name = ent.name, type = ent.type, position = util.round_pos(ent.position, 2) }
  if ent.unit_number ~= nil then row.unit_number = ent.unit_number end
  if ent.direction ~= nil and ent.direction ~= 0 then row.direction = ent.direction end
  if ent.type == "resource" then
    row.amount = ent.amount
  elseif ent.type == "entity-ghost" then
    row.ghost_name = ent.ghost_name
  else
    local ok_r, r = pcall(function() return ent.get_recipe() end)
    if ok_r and r then row.recipe = r.name end
    local sname = pinspect.status_name(ent.status)
    if sname and pinspect.PROBLEM_STATUS_NAMES[sname] then row.status = sname end
  end
  return row
end

local function compare_entities(a, b)
  local ax, bx = math.floor(a.position.x * 100 + 0.5), math.floor(b.position.x * 100 + 0.5)
  if ax ~= bx then return ax < bx end
  local ay, by = math.floor(a.position.y * 100 + 0.5), math.floor(b.position.y * 100 + 0.5)
  if ay ~= by then return ay < by end
  if a.name ~= b.name then return a.name < b.name end
  return (a.unit_number or 0) < (b.unit_number or 0)
end

local function resample_four_quadrants(entities, center, cap)
  local quads = { {}, {}, {}, {} }
  for i = 1, #entities do
    local e = entities[i]
    local q = 1
    if e.position.x < center.x and e.position.y >= center.y then q = 2
    elseif e.position.x < center.x and e.position.y < center.y then q = 3
    elseif e.position.x >= center.x and e.position.y < center.y then q = 4
    end
    quads[q][#quads[q] + 1] = e
  end
  local per_q = math.max(1, math.floor(cap / 4))
  local out = {}
  for q = 1, 4 do
    table.sort(quads[q], function(a, b)
      local da, db = util.distance_sq(a.position, center), util.distance_sq(b.position, center)
      if math.abs(da - db) > 1e-4 then return da < db end
      return compare_entities(a, b)
    end)
    for i = 1, math.min(#quads[q], per_q) do out[#out + 1] = quads[q][i] end
  end
  table.sort(out, compare_entities)
  return out
end

local function binary_page_rows(rows, start_idx, entity_budget)
  local remaining = #rows - start_idx + 1
  if remaining <= 0 then return {}, 2, nil end
  local function slice_bytes(count)
    local sub = {}
    for i = 1, count do sub[i] = rows[start_idx + i - 1] end
    local enc = util.safe_json_encode(sub)
    return enc and #enc or (entity_budget + 1), sub
  end
  local b1, s1 = slice_bytes(1)
  local best_n, best_bytes, best_sub = 1, b1, s1
  if b1 <= entity_budget and remaining > 1 then
    local lo, hi = 2, remaining
    while lo <= hi do
      local mid = math.floor((lo + hi) / 2)
      local sz, sub = slice_bytes(mid)
      if sz <= entity_budget then
        best_n, best_bytes, best_sub = mid, sz, sub
        lo = mid + 1
      else
        hi = mid - 1
      end
    end
  end
  local next_idx = start_idx + best_n
  return best_sub, best_bytes, (next_idx <= #rows and tostring(next_idx) or nil)
end

function M.handle_world_observe(rid, req)
  pindex.ensure_storage()
  local args = type(req.args) == "table" and req.args or {}
  local surface, force, rec = resolve_surface_and_force(req, args)
  if not (surface and surface.valid) then
    return proto.make_err(rid, "INVALID_ARGUMENT", "unknown or invalid surface", "not_happened", false)
  end
  if not (force and force.valid) then
    return proto.make_err(rid, "INVALID_ARGUMENT", "unknown or invalid force", "not_happened", false)
  end

  local center = util.pos_table(args.center or args.position)
    or (rec and rec.character and rec.character.valid and util.pos_table(rec.character.position))
    or { x = 0, y = 0 }
  local radius = math.max(1, math.min(128, type(args.radius) == "number" and args.radius or DEFAULT_OBSERVE_RADIUS))
  local max_bytes = math.max(256, math.min(40000, math.floor(args.max_bytes or DEFAULT_MAX_BYTES)))
  local sat_limit = math.max(16, math.min(2048, math.floor(args.saturation_limit or DEFAULT_SATURATION_LIMIT)))
  local start_idx = math.max(1, math.floor(tonumber(args.cursor) or 1))

  local filter = { position = center, radius = radius, limit = sat_limit + 1 }
  local types_filter = args.types ~= nil and args.types or args.type
  local names_filter = args.names ~= nil and args.names or args.name
  if types_filter ~= nil then filter.type = types_filter end
  if names_filter ~= nil then filter.name = names_filter end
  if type(args.entity_force) == "string" and args.entity_force ~= "" and args.entity_force ~= "all" then
    filter.force = args.entity_force
  end

  local raw = surface.find_entities_filtered(filter)
  local saturated = #raw > sat_limit
  local visible, uncharted_skipped = {}, 0
  for i = 1, #raw do
    local e = raw[i]
    if e.valid then
      if is_pos_charted(force, surface, e.position) then visible[#visible + 1] = e
      else uncharted_skipped = uncharted_skipped + 1 end
    end
  end
  if saturated then visible = resample_four_quadrants(visible, center, sat_limit)
  else table.sort(visible, compare_entities) end

  local field_set = nil
  if type(args.fields) == "table" and #args.fields > 0 then
    field_set = {}
    for i = 1, #args.fields do
      if type(args.fields[i]) == "string" then field_set[args.fields[i]] = true end
    end
  end
  local rows = {}
  for i = 1, #visible do rows[i] = project_entity(visible[i], field_set) end

  local skeleton = {
    surface = surface.name,
    center = util.round_pos(center, 2),
    radius = radius,
    as_of_tick = game.tick,
    world_rev = pindex.get_world_rev(surface.index),
    count = #rows,
    total_matched = #rows,
    bytes = max_bytes,
    entity_bytes = max_bytes,
    max_bytes = max_bytes,
    selection_complete = false,
    truncated = true,
    saturated = saturated,
    next_cursor = tostring(#rows + 1),
    uncharted_skipped = uncharted_skipped,
    entities = {}
  }
  if saturated then
    skeleton.hint = "entity density exceeded saturation_limit; shrink radius, filter types/names, or use world_overview"
  end
  local skel_enc = util.safe_json_encode(skeleton)
  local overhead = skel_enc and (#skel_enc - 2) or 280
  local entity_budget = math.max(96, max_bytes - overhead)
  local page, entity_bytes, next_cursor = binary_page_rows(rows, start_idx, entity_budget)
  local truncated = (next_cursor ~= nil) or saturated
  local data = {
    surface = surface.name,
    center = util.round_pos(center, 2),
    radius = radius,
    as_of_tick = game.tick,
    world_rev = pindex.get_world_rev(surface.index),
    count = #page,
    total_matched = #rows,
    entity_bytes = entity_bytes,
    max_bytes = max_bytes,
    selection_complete = not truncated,
    truncated = truncated,
    saturated = saturated,
    next_cursor = next_cursor,
    uncharted_skipped = uncharted_skipped,
    entities = page
  }
  if saturated then
    data.hint = skeleton.hint
  end
  local enc = util.safe_json_encode(data)
  data.bytes = enc and (#enc + 14) or (overhead + entity_bytes)
  return proto.make_ok(rid, data)
end

-- Action: entity_inspect -----------------------------------------------------

function M.handle_entity_inspect(rid, req)
  pindex.ensure_storage()
  local args = type(req.args) == "table" and req.args or {}
  local surface, force, rec = resolve_surface_and_force(req, args)
  if not (surface and surface.valid) then
    return proto.make_err(rid, "INVALID_ARGUMENT", "unknown or invalid surface", "not_happened", false)
  end
  if not (force and force.valid) then
    return proto.make_err(rid, "INVALID_ARGUMENT", "unknown or invalid force", "not_happened", false)
  end
  local ent = pinspect.find_entity_for_inspect(surface, rec, args)
  if not (ent and ent.valid) then
    return proto.make_err(rid, "INVALID_ARGUMENT", "entity not found for inspection", "not_happened", false)
  end
  if not is_pos_charted(force, surface, ent.position) then
    return proto.make_err(rid, "NOT_CHARTED", "entity resides in an uncharted chunk", "not_happened", false)
  end
  return proto.make_ok(rid, pinspect.inspect_entity_deep(ent))
end

return M
