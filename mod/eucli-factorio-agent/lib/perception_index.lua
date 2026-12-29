-- lib/perception_index.lua: zero-idle incremental building index (excludes
-- connectors/clutter/nature/ghosts) and zero-hardcode planet adaptive profile.

local util = require("lib.util")
local guards = require("lib.guards")

local M = {}

local MAX_BOOTSTRAP_CHUNKS = 256

local EXCLUDED_INDEX_TYPES = {
  ["transport-belt"] = true,
  ["underground-belt"] = true,
  ["splitter"] = true,
  ["loader"] = true,
  ["loader-1x1"] = true,
  ["linked-belt"] = true,
  ["pipe"] = true,
  ["pipe-to-ground"] = true,
  ["heat-pipe"] = true,
  ["electric-pole"] = true,
  ["straight-rail"] = true,
  ["curved-rail"] = true,
  ["curved-rail-a"] = true,
  ["curved-rail-b"] = true,
  ["half-diagonal-rail"] = true,
  ["elevated-straight-rail"] = true,
  ["elevated-curved-rail-a"] = true,
  ["elevated-curved-rail-b"] = true,
  ["elevated-half-diagonal-rail"] = true,
  ["rail-support"] = true,
  ["rail-ramp"] = true,
  ["rail-signal"] = true,
  ["rail-chain-signal"] = true,
  ["inserter"] = true,
  ["wall"] = true,
  ["gate"] = true,
  ["lamp"] = true,
  ["land-mine"] = true,
  ["entity-ghost"] = true,
  ["tile-ghost"] = true,
  ["tree"] = true,
  ["plant"] = true,
  ["simple-entity"] = true,
  ["simple-entity-with-owner"] = true,
  ["resource"] = true,
  ["fish"] = true,
  ["cliff"] = true,
  ["corpse"] = true,
  ["character-corpse"] = true,
  ["character"] = true,
  ["item-entity"] = true,
  ["construction-robot"] = true,
  ["logistic-robot"] = true,
  ["combat-robot"] = true,
  ["unit"] = true,
  ["unit-spawner"] = true,
  ["spider-leg"] = true,
  ["cargo-pod"] = true
}

function M.ensure_storage()
  storage.perception = storage.perception or {
    world_rev = {},
    building_index = {}
  }
  storage.perception.world_rev = storage.perception.world_rev or {}
  storage.perception.building_index = storage.perception.building_index or {}
end

function M.bump_world_rev(surface_or_index)
  M.ensure_storage()
  local sidx = type(surface_or_index) == "number" and surface_or_index
    or (surface_or_index and surface_or_index.valid and surface_or_index.index)
    or 0
  local next_rev = (storage.perception.world_rev[sidx] or 0) + 1
  storage.perception.world_rev[sidx] = next_rev
  return next_rev
end

function M.get_world_rev(surface_index)
  M.ensure_storage()
  return storage.perception.world_rev[surface_index] or 0
end

local function is_indexable_building(ent)
  if not (ent and ent.valid and ent.unit_number ~= nil) then
    return false
  end
  if EXCLUDED_INDEX_TYPES[ent.type] then
    return false
  end
  local fname = ent.force and ent.force.name or "neutral"
  return fname ~= "neutral" and fname ~= "enemy"
end

local function surface_bucket(sidx)
  M.ensure_storage()
  local bucket = storage.perception.building_index[sidx]
  if not bucket then
    bucket = { bootstrapped = false, by_unit = {}, count = 0 }
    storage.perception.building_index[sidx] = bucket
  end
  return bucket
end

local function record_entry(bucket, ent)
  local uid = ent.unit_number
  local existed = bucket.by_unit[uid] ~= nil
  local ok_rec, rec = pcall(function() return ent.get_recipe() end)
  bucket.by_unit[uid] = {
    unit_number = uid,
    name = ent.name,
    type = ent.type,
    force = ent.force and ent.force.name or "player",
    position = util.round_pos(ent.position, 2),
    recipe = ok_rec and rec and rec.name or nil
  }
  if not existed then
    bucket.count = bucket.count + 1
  end
end

function M.on_entity_built(ent)
  if not (ent and ent.valid) then return end
  local sidx = ent.surface.index
  M.bump_world_rev(sidx)
  if is_indexable_building(ent) then
    record_entry(surface_bucket(sidx), ent)
  end
end

function M.on_entity_removed(ent)
  if not (ent and ent.valid) then return end
  local sidx = ent.surface.index
  M.bump_world_rev(sidx)
  local uid = ent.unit_number
  if uid == nil then return end
  local bucket = storage.perception.building_index[sidx]
  if bucket and bucket.by_unit[uid] ~= nil then
    bucket.by_unit[uid] = nil
    bucket.count = math.max(0, bucket.count - 1)
  end
end

--- Lazy one-shot bootstrap of charted chunks (zero periodic on_tick full scans).
function M.ensure_surface_indexed(surface, force)
  local bucket = surface_bucket(surface.index)
  if bucket.bootstrapped then
    return bucket
  end
  local chunks = {}
  for chunk in surface.get_chunks() do
    if guards.is_chunk_charted(force, surface, { x = chunk.x, y = chunk.y }) then
      chunks[#chunks + 1] = { x = chunk.x, y = chunk.y }
    end
  end
  table.sort(chunks, function(a, b)
    if a.x ~= b.x then return a.x < b.x end
    return a.y < b.y
  end)
  for i = 1, math.min(#chunks, MAX_BOOTSTRAP_CHUNKS) do
    local c = chunks[i]
    local area = {
      left_top = { x = c.x * 32, y = c.y * 32 },
      right_bottom = { x = (c.x + 1) * 32, y = (c.y + 1) * 32 }
    }
    local ents = surface.find_entities_filtered({ area = area, force = force })
    for j = 1, #ents do
      if is_indexable_building(ents[j]) then
        record_entry(bucket, ents[j])
      end
    end
  end
  bucket.bootstrapped = true
  return bucket
end

function M.summarize_building_index(surface, force)
  local bucket = M.ensure_surface_indexed(surface, force)
  local by_type, by_name = {}, {}
  local total = 0
  local fname = force.name
  local uids = util.sorted_keys(bucket.by_unit)
  for i = 1, #uids do
    local entry = bucket.by_unit[uids[i]]
    if entry and entry.force == fname then
      total = total + 1
      by_type[entry.type] = (by_type[entry.type] or 0) + 1
      by_name[entry.name] = (by_name[entry.name] or 0) + 1
    end
  end
  return {
    indexed_count = total,
    by_type = by_type,
    by_name = by_name,
    bootstrapped = bucket.bootstrapped == true
  }
end

function M.lookup_indexed_position(surface_index, unit_number)
  M.ensure_storage()
  local bucket = storage.perception.building_index[surface_index]
  local entry = bucket and bucket.by_unit[unit_number]
  return entry and entry.position or nil
end

-- Zero-hardcode planet adaptive profile --------------------------------------

function M.build_planet_profile(surface)
  local planet = surface.planet
  local pproto = planet and planet.valid and planet.prototype or nil
  local is_platform = surface.platform ~= nil
  local mgs = surface.map_gen_settings
  local pmgs = pproto and pproto.map_gen_settings or nil

  local res_seen, resource_cats, resources = {}, {}, {}
  local function consider_entity_name(ename)
    if res_seen[ename] then return end
    local ep = prototypes.entity[ename]
    if ep and ep.type == "resource" then
      res_seen[ename] = true
      local cat = ep.resource_category or "basic-solid"
      resource_cats[cat] = true
      local mp = ep.mineable_properties
      resources[#resources + 1] = {
        name = ename,
        category = cat,
        required_fluid = mp and mp.required_fluid or nil
      }
    end
  end
  for _, src in ipairs({ pmgs, mgs }) do
    local ecfg = src and src.autoplace_settings and src.autoplace_settings.entity and src.autoplace_settings.entity.settings
    if type(ecfg) == "table" then
      for _, ename in ipairs(util.sorted_keys(ecfg)) do consider_entity_name(ename) end
    end
    local ctrls = src and src.autoplace_controls
    if type(ctrls) == "table" then
      for _, cname in ipairs(util.sorted_keys(ctrls)) do consider_entity_name(cname) end
    end
  end

  local tile_seen, fluid_tiles = {}, {}
  local function consider_tile_name(tname)
    if tile_seen[tname] then return end
    local tp = prototypes.tile[tname]
    if tp and tp.fluid then
      tile_seen[tname] = true
      fluid_tiles[#fluid_tiles + 1] = { tile = tname, fluid = tp.fluid.name }
    end
  end
  local tile_treat_default = false
  for _, src in ipairs({ pmgs, mgs }) do
    local tauto = src and src.autoplace_settings and src.autoplace_settings.tile
    if tauto and tauto.treat_missing_as_default == true then tile_treat_default = true end
    local tcfg = tauto and tauto.settings
    if type(tcfg) == "table" then
      for _, tname in ipairs(util.sorted_keys(tcfg)) do consider_tile_name(tname) end
    end
  end
  if #fluid_tiles == 0 and tile_treat_default and not is_platform then
    local tnames = {}
    for tname in pairs(prototypes.tile) do tnames[#tnames + 1] = tname end
    table.sort(tnames)
    for i = 1, #tnames do
      local tp = prototypes.tile[tnames[i]]
      if tp and tp.fluid and tp.autoplace_specification ~= nil then
        consider_tile_name(tnames[i])
      end
    end
  end

  local props = {}
  if pproto and type(pproto.surface_properties) == "table" then
    for _, pk in ipairs(util.sorted_keys(pproto.surface_properties)) do
      props[pk] = util.round_num(pproto.surface_properties[pk], 3)
    end
  end

  local req_heating = false
  if pproto then
    local ok_h, hval = pcall(function() return pproto.entities_require_heating end)
    req_heating = ok_h and hval == true
  end

  local traits = {}
  if is_platform then traits[#traits + 1] = "space_platform" end
  if req_heating then traits[#traits + 1] = "requires_heating" end
  if #fluid_tiles > 0 then traits[#traits + 1] = "has_fluid_tiles" end
  if surface.pollutant_type ~= nil then traits[#traits + 1] = "has_pollutant" end
  if surface.has_global_electric_network then traits[#traits + 1] = "global_electric_network" end

  return {
    surface = surface.name,
    planet = planet and planet.valid and planet.name or nil,
    is_space_platform = is_platform,
    solar_power_multiplier = util.round_num(surface.solar_power_multiplier or 1, 3),
    requires_heating = req_heating,
    pollutant = surface.pollutant_type and surface.pollutant_type.name or nil,
    surface_properties = props,
    resource_categories = util.sorted_keys(resource_cats),
    mineable_resources = resources,
    fluid_tiles = fluid_tiles,
    traits = traits,
    world_rev = M.get_world_rev(surface.index)
  }
end

return M
