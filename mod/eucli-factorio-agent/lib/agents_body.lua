-- lib/agents_body.lua: playerless character body management and Factorio 2.1 workarounds.
-- Covers safe ring spawn slots, staggered +/-48 charting, safe corpse looting (no mine_entity),
-- scripted repair using drain_durability, quality-preserving fast_replace placement, and control halts.

local util = require("lib.util")
local guards = require("lib.guards")
local craft_tracker = require("lib.craft_tracker")

local M = {}

local SIGHT_RADIUS = 48
local RING_BASE_RADIUS = 4
local RING_SLOTS = 12
local RING_STEP = 3

function M.is_alive(rec)
  return rec ~= nil and rec.character ~= nil and rec.character.valid
end

function M.chart_sight(char)
  if not (char and char.valid) then
    return
  end
  local p = char.position
  local surface = char.surface
  local corners = {
    { math.floor((p.x - SIGHT_RADIUS) / 32), math.floor((p.y - SIGHT_RADIUS) / 32) },
    { math.floor((p.x + SIGHT_RADIUS) / 32), math.floor((p.y - SIGHT_RADIUS) / 32) },
    { math.floor((p.x - SIGHT_RADIUS) / 32), math.floor((p.y + SIGHT_RADIUS) / 32) },
    { math.floor((p.x + SIGHT_RADIUS) / 32), math.floor((p.y + SIGHT_RADIUS) / 32) }
  }
  for i = 1, #corners do
    if not surface.is_chunk_generated(corners[i]) then
      surface.request_to_generate_chunks(p, 2)
      break
    end
  end
  local sight_box = {
    { p.x - SIGHT_RADIUS, p.y - SIGHT_RADIUS },
    { p.x + SIGHT_RADIUS, p.y + SIGHT_RADIUS }
  }
  char.force.chart(surface, sight_box)
  guards.record_charted_area(char.force, surface, sight_box)
end

local function ring_slot_pos(origin, slot)
  local ring = math.floor((slot - 1) / RING_SLOTS)
  local idx = (slot - 1) % RING_SLOTS
  local angle = idx * (2 * math.pi / RING_SLOTS) + ring * (math.pi / RING_SLOTS)
  local r = RING_BASE_RADIUS + ring * RING_STEP
  return {
    x = origin.x + r * math.cos(angle),
    y = origin.y + r * math.sin(angle)
  }
end

local function find_safe_spawn_position(surface, origin, slot, skip_actor_id)
  local fallback = nil
  for k = 0, 35 do
    local candidate = ring_slot_pos(origin, (slot or 1) + k)
    local pos = surface.find_non_colliding_position("character", candidate, 32, 0.5) or candidate
    fallback = fallback or pos
    local clear = true
    for _, aid in ipairs(util.sorted_keys(storage.agents)) do
      if aid ~= skip_actor_id then
        local other = storage.agents[aid]
        if M.is_alive(other) and other.character.surface == surface then
          if util.distance(other.character.position, pos) < 2.0 then
            clear = false
            break
          end
        end
      end
    end
    if clear then
      return pos
    end
  end
  return fallback or origin
end

function M.spawn_body(rec, explicit_pos)
  local force = game.forces[rec.force or "player"]
  local surface = game.get_surface(rec.surface or rec.planet or "nauvis") or game.get_surface(1)
  if not (force and surface and surface.valid) then
    return nil, "invalid force or surface"
  end
  local target_pos = util.pos_table(explicit_pos)
  local anchor = target_pos or force.get_spawn_position(surface)
  pcall(function()
    surface.request_to_generate_chunks(anchor, 2)
    surface.force_generate_chunk_requests()
  end)
  local spawn_pos
  if target_pos then
    spawn_pos = surface.find_non_colliding_position("character", target_pos, 32, 0.5) or target_pos
  else
    spawn_pos = find_safe_spawn_position(surface, anchor, rec.slot, rec.actor_id)
  end

  local char = surface.create_entity({
    name = "character",
    position = spawn_pos,
    force = force
  })
  if not (char and char.valid) then
    return nil, "engine refused to create character entity"
  end

  rec.character = char
  rec.position = util.pos_table(char.position)
  rec.surface = surface.name
  rec.planet = surface.name
  rec.dead_until_tick = nil
  M.chart_sight(char)
  craft_tracker.snapshot(rec.actor_id, char)
  return char, nil
end

function M.stop_controls(rec)
  if not (rec and M.is_alive(rec)) then
    return
  end
  local c = rec.character
  c.walking_state = { walking = false, direction = defines.direction.north }
  c.mining_state = { mining = false }
  c.selected = nil
  if c.driving then
    c.riding_state = {
      acceleration = defines.riding.acceleration.braking,
      direction = defines.riding.direction.straight
    }
  end
end

function M.cancel_crafting_queue(rec)
  if not M.is_alive(rec) then
    return 0
  end
  local c = rec.character
  craft_tracker.flush(rec.actor_id, c)
  local cancelled = 0
  local guard_iter = 0
  while (c.crafting_queue_size or 0) > 0 and guard_iter < 64 do
    guard_iter = guard_iter + 1
    local q = c.crafting_queue
    if not (q and q[1]) then
      break
    end
    local cnt = q[1].count or 1
    c.cancel_crafting({ index = 1, count = cnt })
    cancelled = cancelled + cnt
  end
  craft_tracker.snapshot(rec.actor_id, c)
  return cancelled
end

--- Safe corpse looting for playerless characters (NEVER calls mine_entity on character-corpse).
function M.loot_corpse_safe(char, corpse_entity)
  if not (char and char.valid and corpse_entity and corpse_entity.valid and corpse_entity.type == "character-corpse") then
    return false, 0
  end
  local from_inv = corpse_entity.get_inventory(defines.inventory.character_corpse)
  local to_inv = char.get_main_inventory()
  if not (from_inv and to_inv) then
    return false, 0
  end
  local moved_total = 0
  for i = 1, #from_inv do
    local stack = from_inv[i]
    if stack.valid_for_read then
      local inserted = to_inv.insert(stack)
      if inserted > 0 then
        moved_total = moved_total + inserted
        if inserted >= stack.count then
          stack.clear()
        else
          stack.count = stack.count - inserted
        end
      end
    end
  end
  if from_inv.is_empty() then
    corpse_entity.destroy()
    return true, moved_total
  end
  return false, moved_total
end

--- Scripted repair tick for playerless characters (engine ignores repair_state).
-- Consumes repair-tool durability via drain_durability proportionally to repair speed.
function M.script_repair_tick(char, target)
  if not (char and char.valid and target and target.valid) then
    return false, "invalid character or target"
  end
  if not target.max_health or target.health >= target.max_health then
    return true, "full_health"
  end
  local inv = char.get_main_inventory()
  if not inv then
    return false, "no main inventory"
  end
  local tool = nil
  for i = 1, #inv do
    local st = inv[i]
    if st.valid_for_read and st.is_repair_tool then
      tool = st
      break
    end
  end
  if not tool then
    return false, "no_repair_pack"
  end
  local ok_mod, mod = pcall(function() return target.prototype.repair_speed_modifier end)
  local speed = (tool.prototype.speed or 2) / 2
  local missing = target.max_health - target.health
  local avail = tool.durability or 0
  local heal = math.min(missing, speed * (ok_mod and mod or 1), avail)
  if heal <= 0 then
    return false, "no_durability"
  end
  target.health = target.health + heal
  tool.drain_durability(heal)
  return target.health >= target.max_health, "repaired"
end

--- Find an item stack matching `item_name` (preferring requested quality or normal).
function M.find_inventory_stack(char, item_name, preferred_quality)
  local inv = char and char.valid and char.get_main_inventory()
  if not inv then
    return nil
  end
  local q = type(preferred_quality) == "string" and preferred_quality or "normal"
  local exact = inv.find_item_stack({ name = item_name, quality = q })
  if exact and exact.valid_for_read then
    return exact
  end
  if preferred_quality == nil then
    for i = 1, #inv do
      local st = inv[i]
      if st.valid_for_read and st.name == item_name then
        return st
      end
    end
  end
  return nil
end

--- Unified zero-cheat placement: preserves quality and EXPLICITLY deducts new item on fast_replace.
function M.place_entity_with_cost(rec, spec, item_name, item_count, opts)
  opts = type(opts) == "table" and opts or {}
  local char = rec.character
  local need = item_count or 1
  local stack = M.find_inventory_stack(char, item_name, opts.quality)
  if not stack or char.get_item_count({ name = item_name, quality = stack.quality.name }) < need then
    return nil, nil, "NO_ITEMS"
  end
  local quality_name = stack.quality.name
  local create_spec = {}
  for _, k in ipairs(util.sorted_keys(spec)) do
    create_spec[k] = spec[k]
  end
  create_spec.force = create_spec.force or char.force
  create_spec.quality = quality_name
  create_spec.item = stack
  create_spec.raise_built = true
  if opts.fast_replace then
    create_spec.fast_replace = true
    create_spec.character = char
    create_spec.spill = false
  end

  local placed = char.surface.create_entity(create_spec)
  if not (placed and placed.valid) then
    return nil, nil, "COLLISION"
  end
  -- Factorio 2.1 invariant: fast_replace refunds the replaced entity to character inventory
  -- but does NOT consume the new item; explicitly remove exact count & quality here.
  local removed = char.remove_item({ name = item_name, count = need, quality = quality_name })
  if removed < need then
    placed.destroy()
    return nil, nil, "NO_ITEMS"
  end
  if placed.unit_number then
    rec.built = rec.built or {}
    rec.built[placed.unit_number] = true
  end
  return placed, quality_name, nil
end

--- Record nearest unclaimed playerless corpse when actor dies.
function M.record_corpse(rec, tick)
  local surface = rec.surface and game.get_surface(rec.surface)
  if not (surface and surface.valid and rec.position) then
    return
  end
  local taken = {}
  for _, aid in ipairs(util.sorted_keys(storage.agents)) do
    local o = storage.agents[aid]
    for i = 1, #(o.corpses or {}) do
      local cp = o.corpses[i]
      taken[cp.surface .. "|" .. tostring(cp.position.x) .. "," .. tostring(cp.position.y) .. "|" .. tostring(cp.tick)] = true
    end
  end
  local found = surface.find_entities_filtered({
    type = "character-corpse",
    position = rec.position,
    radius = 32,
    limit = 32
  })
  local best, best_d
  for i = 1, #found do
    local k = found[i]
    local dt = k.character_corpse_tick_of_death
    local key = surface.name .. "|" .. tostring(k.position.x) .. "," .. tostring(k.position.y) .. "|" .. tostring(dt)
    local d = util.distance_sq(k.position, rec.position)
    if dt and tick - dt <= 120 and not taken[key] and (not best_d or d < best_d) then
      best, best_d = k, d
    end
  end
  if best then
    rec.corpses = rec.corpses or {}
    table.insert(rec.corpses, 1, {
      surface = surface.name,
      position = util.pos_table(best.position),
      tick = best.character_corpse_tick_of_death
    })
    while #rec.corpses > 5 do
      table.remove(rec.corpses)
    end
  end
end

return M
