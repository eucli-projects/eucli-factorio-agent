-- lib/guards.lua: five-layer multiplayer safety guards.
-- 1) Hard emergency stop / reset; 2) Natural-only deconstruction & human ownership;
-- 3) Per-surface spatial claims & 16x16 dirty_cells optimistic concurrency lock;
-- 4) Base supply zero-theft topology guard; 5) RBAC & three-bucket rate limiting.

local util = require("lib.util")
local proto = require("lib.protocol")
local events = require("lib.events")

local M = {}

local DIRTY_CELL_SIZE = 16
local RATE_WINDOW_TICKS = 60
local DEFAULT_GLOBAL_LIMIT = 600
local DEFAULT_CALLER_LIMIT = 240
local DEFAULT_ACTOR_LIMIT = 180

-- Strict whitelist for autonomous obstacle clearing / natural-only deconstruction.
M.NATURAL_DECON_TYPES = {
  ["tree"] = true,
  ["simple-entity"] = true,
  ["item-entity"] = true,
  ["fish"] = true
}

function M.ensure_storage()
  storage.guards = storage.guards or {
    emergency_stopped = false,
    stop_reason = nil,
    stopped_tick = nil,
    claims = {},
    dirty_cells = {},
    actor_charted = {},
    rate = {
      window_start = 0,
      global_count = 0,
      by_caller = {},
      by_actor = {}
    }
  }
  storage.emergency_stopped = storage.guards.emergency_stopped == true
  storage.guards.claims = storage.guards.claims or {}
  storage.guards.dirty_cells = storage.guards.dirty_cells or {}
  storage.guards.actor_charted = storage.guards.actor_charted or {}
  storage.guards.rate = storage.guards.rate or {
    window_start = 0,
    global_count = 0,
    by_caller = {},
    by_actor = {}
  }
end

-- Layer 1: Hard emergency stop / reset ---------------------------------------

function M.is_stopped()
  M.ensure_storage()
  return storage.guards.emergency_stopped == true
end

function M.emergency_stop(reason, stop_all_actors_fn)
  M.ensure_storage()
  local why = type(reason) == "string" and reason ~= "" and reason or "operator emergency_stop"
  storage.guards.emergency_stopped = true
  storage.guards.stop_reason = why
  storage.guards.stopped_tick = game and game.tick or 0
  storage.emergency_stopped = true

  local stopped_actors = {}
  if type(stop_all_actors_fn) == "function" then
    stopped_actors = stop_all_actors_fn(why) or {}
  end

  events.push_global(nil, "emergency_stop", {
    reason = why,
    stopped_actors = stopped_actors
  })
  return {
    emergency_stopped = true,
    reason = why,
    stopped_tick = storage.guards.stopped_tick,
    stopped_actors = stopped_actors
  }
end

function M.emergency_reset(reason)
  M.ensure_storage()
  local why = type(reason) == "string" and reason ~= "" and reason or "operator emergency_reset"
  storage.guards.emergency_stopped = false
  storage.guards.stop_reason = nil
  storage.guards.stopped_tick = nil
  storage.emergency_stopped = false

  events.push_global(nil, "emergency_reset", { reason = why })
  return {
    emergency_stopped = false,
    reason = why
  }
end

function M.check_not_stopped(rid)
  if M.is_stopped() then
    return proto.make_err(
      rid,
      "EMERGENCY_STOPPED",
      "all write actions are blocked while emergency stop is active: " .. tostring(storage.guards.stop_reason or ""),
      "not_happened",
      false,
      { stopped_tick = storage.guards.stopped_tick, reason = storage.guards.stop_reason },
      "invoke emergency_reset (or /ai-reset as admin) to resume"
    )
  end
  return nil
end

-- Layer 2: Natural-only deconstruction & human last_user ownership -----------

function M.check_deconstruct_allowed(entity, actor_rec, opts)
  opts = type(opts) == "table" and opts or {}
  if not (entity and entity.valid) then
    return false, "FORBIDDEN_TARGET", "target entity is not valid"
  end
  if entity.type == "character" then
    return false, "FORBIDDEN_TARGET", "cannot deconstruct or mine another character entity"
  end

  -- Resources are handled by mining; here we check natural obstacle / building rules.
  local is_natural = M.NATURAL_DECON_TYPES[entity.type] == true
  if opts.natural_only == true and not is_natural then
    return false, "FORBIDDEN_TARGET", "natural_only deconstruction forbids target type: " .. tostring(entity.type)
  end

  if is_natural or entity.type == "resource" then
    return true, nil, nil
  end

  local unit_no = entity.unit_number
  local owned_by_actor = unit_no ~= nil and actor_rec and actor_rec.built and actor_rec.built[unit_no] == true

  -- Protect human-built entities when respect_last_user is enabled (default true).
  if opts.respect_last_user ~= false and not owned_by_actor then
    local ok_lu, lu = pcall(function() return entity.last_user end)
    if ok_lu and lu ~= nil then
      return false, "FORBIDDEN_TARGET", "target belongs to human player (" .. tostring(lu.name) .. ") and respect_last_user is active"
    end
  end

  -- When not explicitly authorized to deconstruct non-owned player buildings, refuse.
  if not owned_by_actor and opts.allow_foreign_building ~= true then
    return false, "FORBIDDEN_TARGET", "target building was not built by this actor; pass allow_foreign_building=true only with player consent"
  end
  return true, nil, nil
end

-- Layer 3: Spatial claims & 16x16 dirty_cells optimistic concurrency lock ----

local function cell_bounds_for_box(box)
  local b = util.normalize_box(box)
  if not b then
    return nil
  end
  return math.floor(b.left_top.x / DIRTY_CELL_SIZE),
    math.floor(b.left_top.y / DIRTY_CELL_SIZE),
    math.floor(b.right_bottom.x / DIRTY_CELL_SIZE),
    math.floor(b.right_bottom.y / DIRTY_CELL_SIZE)
end

function M.mark_dirty(surface, pos_or_box)
  if not (surface and surface.valid) then
    return
  end
  M.ensure_storage()
  local sidx = surface.index
  local cells = storage.guards.dirty_cells[sidx]
  if not cells then
    cells = {}
    storage.guards.dirty_cells[sidx] = cells
  end
  local tick = game and game.tick or 0
  local box = util.normalize_box(pos_or_box)
  if box then
    local x1, y1, x2, y2 = cell_bounds_for_box(box)
    for cx = x1, x2 do
      for cy = y1, y2 do
        cells[tostring(cx) .. "," .. tostring(cy)] = tick
      end
    end
    return
  end
  local p = util.pos_table(pos_or_box)
  if p then
    local cx = math.floor(p.x / DIRTY_CELL_SIZE)
    local cy = math.floor(p.y / DIRTY_CELL_SIZE)
    cells[tostring(cx) .. "," .. tostring(cy)] = tick
  end
end

function M.check_not_stale(surface, pos_or_box, as_of_tick)
  if type(as_of_tick) ~= "number" or not (surface and surface.valid) then
    return true, nil
  end
  M.ensure_storage()
  local cells = storage.guards.dirty_cells[surface.index]
  if not cells then
    return true, nil
  end
  local box = util.normalize_box(pos_or_box)
  if not box then
    local p = util.pos_table(pos_or_box)
    if not p then
      return true, nil
    end
    box = { left_top = p, right_bottom = p }
  end
  local x1, y1, x2, y2 = cell_bounds_for_box(box)
  for cx = x1, x2 do
    for cy = y1, y2 do
      local key = tostring(cx) .. "," .. tostring(cy)
      local dirty_tick = cells[key]
      if dirty_tick and dirty_tick > as_of_tick then
        return false, { cell = key, dirty_tick = dirty_tick, as_of_tick = as_of_tick }
      end
    end
  end
  return true, nil
end

function M.claim_space(surface_index, claim_id, actor_id, area, ttl_ticks)
  M.ensure_storage()
  local box = util.normalize_box(area)
  if not box then
    return false, "invalid claim area"
  end
  local tick = game and game.tick or 0
  local surf_claims = storage.guards.claims[surface_index]
  if not surf_claims then
    surf_claims = {}
    storage.guards.claims[surface_index] = surf_claims
  end
  for _, cid in ipairs(util.sorted_keys(surf_claims)) do
    local c = surf_claims[cid]
    if c.expires_tick and tick >= c.expires_tick then
      surf_claims[cid] = nil
    elseif cid ~= claim_id and c.actor_id ~= actor_id and util.boxes_overlap(c.area, box) then
      return false, "area overlaps active claim " .. cid .. " owned by " .. tostring(c.actor_id)
    end
  end
  surf_claims[claim_id] = {
    actor_id = actor_id,
    area = box,
    created_tick = tick,
    expires_tick = ttl_ticks and (tick + ttl_ticks) or nil
  }
  return true, nil
end

function M.release_claim(surface_index, claim_id)
  M.ensure_storage()
  local surf_claims = storage.guards.claims[surface_index]
  if surf_claims then
    surf_claims[claim_id] = nil
  end
end

-- Layer 3b: Zero-cheat playerless sight charting SSOT ------------------------
-- Factorio 2.1's C++ Chart::update() skips forces that have 0 connected players
-- (e.g. autonomous dedicated headless servers before any human joins), leaving
-- force.is_chunk_charted() false even after force.chart(). Record only chunks
-- that are actually generated AND within a living actor's physical sight radius.

function M.record_charted_area(force, surface, area)
  if not (force and force.valid and surface and surface.valid) then
    return
  end
  local box = util.normalize_box(area)
  if not box then
    return
  end
  M.ensure_storage()
  local by_force = storage.guards.actor_charted[force.name]
  if not by_force then
    by_force = {}
    storage.guards.actor_charted[force.name] = by_force
  end
  local by_surf = by_force[surface.index]
  if not by_surf then
    by_surf = {}
    by_force[surface.index] = by_surf
  end
  local cx1, cy1 = math.floor(box.left_top.x / 32), math.floor(box.left_top.y / 32)
  local cx2, cy2 = math.floor(box.right_bottom.x / 32), math.floor(box.right_bottom.y / 32)
  for cx = cx1, cx2 do
    for cy = cy1, cy2 do
      if surface.is_chunk_generated({ x = cx, y = cy }) then
        by_surf[tostring(cx) .. "," .. tostring(cy)] = true
      end
    end
  end
end

function M.is_chunk_charted(force, surface, chunk_pos)
  if not (force and force.valid and surface and surface.valid and type(chunk_pos) == "table") then
    return false
  end
  local cx = chunk_pos.x ~= nil and chunk_pos.x or chunk_pos[1]
  local cy = chunk_pos.y ~= nil and chunk_pos.y or chunk_pos[2]
  if type(cx) ~= "number" or type(cy) ~= "number" then
    return false
  end
  local cpos = { x = cx, y = cy }
  if force.is_chunk_charted(surface, cpos) then
    return true
  end
  M.ensure_storage()
  local by_force = storage.guards.actor_charted[force.name]
  local by_surf = by_force and by_force[surface.index]
  if by_surf and by_surf[tostring(cx) .. "," .. tostring(cy)] == true then
    return surface.is_chunk_generated(cpos)
  end
  return false
end

function M.is_pos_charted(force, surface, pos)
  local p = util.pos_table(pos)
  if not p then
    return false
  end
  return M.is_chunk_charted(force, surface, { x = math.floor(p.x / 32), y = math.floor(p.y / 32) })
end

function M.is_box_charted(force, surface, box)
  local b = util.normalize_box(box)
  if not b then
    return false
  end
  local cx1, cy1 = math.floor(b.left_top.x / 32), math.floor(b.left_top.y / 32)
  local cx2, cy2 = math.floor(b.right_bottom.x / 32), math.floor(b.right_bottom.y / 32)
  for cx = cx1, cx2 do
    for cy = cy1, cy2 do
      if not M.is_chunk_charted(force, surface, { x = cx, y = cy }) then
        return false
      end
    end
  end
  return true
end

-- Layer 4: Base supply zero-theft topology guard -----------------------------

function M.check_supply_take_allowed(entity, actor_rec, opts)
  opts = type(opts) == "table" and opts or {}
  if not (entity and entity.valid) then
    return false, "target entity is invalid"
  end
  if entity.type == "character-corpse" then
    return true, nil
  end
  local unit_no = entity.unit_number
  if unit_no ~= nil and actor_rec and actor_rec.built and actor_rec.built[unit_no] == true then
    return true, nil
  end
  if opts.allow_base_supply == true then
    return true, nil
  end

  -- Refuse taking from logistic network containers owned by base unless explicitly allowed.
  if entity.type == "logistic-container" then
    return false, "refusing to take from base logistic container without allow_base_supply=true"
  end

  -- Check if any same-force inserter picks up from this entity (main production line guard).
  local box = entity.bounding_box
  local search_area = {
    left_top = { x = box.left_top.x - 4, y = box.left_top.y - 4 },
    right_bottom = { x = box.right_bottom.x + 4, y = box.right_bottom.y + 4 }
  }
  local inserters = entity.surface.find_entities_filtered({
    area = search_area,
    type = "inserter",
    force = entity.force
  })
  for i = 1, #inserters do
    local ins = inserters[i]
    local ok_pp, pp = pcall(function() return ins.pickup_position end)
    if ok_pp and pp and util.point_in_box(pp, box, 0.25) then
      return false, "target has an output inserter feeding a production line (base_supply protection)"
    end
  end

  local loaders = entity.surface.find_entities_filtered({
    area = {
      left_top = { x = box.left_top.x - 2, y = box.left_top.y - 2 },
      right_bottom = { x = box.right_bottom.x + 2, y = box.right_bottom.y + 2 }
    },
    type = { "loader", "loader-1x1" },
    force = entity.force
  })
  if #loaders > 0 then
    return false, "target is adjacent to a production loader (base_supply protection)"
  end

  return true, nil
end

-- Layer 5: RBAC & three-bucket rate limiting ---------------------------------

function M.check_command_auth(cmd)
  if cmd.player_index == nil then
    return true, "rcon"
  end
  local p = game.get_player(cmd.player_index)
  if p == nil or not p.admin then
    return false, "player:" .. tostring(cmd.player_index)
  end
  return true, "admin:" .. tostring(cmd.player_index)
end

function M.check_rate_limit(caller_key, actor_id, rid)
  M.ensure_storage()
  local tick = game and game.tick or 0
  local rate = storage.guards.rate
  if tick - (rate.window_start or 0) >= RATE_WINDOW_TICKS then
    rate.window_start = tick
    rate.global_count = 0
    rate.by_caller = {}
    rate.by_actor = {}
  end

  rate.global_count = rate.global_count + 1
  if rate.global_count > DEFAULT_GLOBAL_LIMIT then
    return proto.make_err(rid, "RATE_LIMITED", "global RPC rate limit exceeded", "not_happened", true)
  end

  if caller_key and caller_key ~= "" then
    local c = (rate.by_caller[caller_key] or 0) + 1
    rate.by_caller[caller_key] = c
    if c > DEFAULT_CALLER_LIMIT then
      return proto.make_err(rid, "RATE_LIMITED", "caller RPC rate limit exceeded", "not_happened", true)
    end
  end

  if type(actor_id) == "string" and actor_id ~= "" then
    local a = (rate.by_actor[actor_id] or 0) + 1
    rate.by_actor[actor_id] = a
    if a > DEFAULT_ACTOR_LIMIT then
      return proto.make_err(rid, "RATE_LIMITED", "actor RPC rate limit exceeded", "not_happened", true)
    end
  end
  return nil
end

return M
