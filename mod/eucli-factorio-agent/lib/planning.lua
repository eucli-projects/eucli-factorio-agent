-- lib/planning.lua: pure-ghost zero-destruction planning flow (blueprint_plan)
-- and visual annotation facade (world_annotate).
-- Enforces as_of_tick optimistic concurrency lock, charted fog checks, tech unlock
-- checks (excluding -recycling recipes), plan_id idempotent diffs, no bare-radius
-- ghost wipes, and strict natural-only deconstruction whitelist.

local util = require("lib.util")
local proto = require("lib.protocol")
local guards = require("lib.guards")
local occupancy = require("lib.planning_occupancy")
local topology = require("lib.planning_topology")
local annotate = require("lib.planning_annotate")

local M = {}

local MAX_PLAN_GHOSTS = 256

function M.ensure_storage()
  storage.plans = storage.plans or {}
  annotate.ensure_storage()
end

M.gc_annotations = annotate.gc_annotations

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

--- Verify entity is unlocked by an enabled non-recycling recipe (Space Age safe).
local function is_entity_tech_unlocked(force, entity_name)
  local item_name = util.get_entity_item_to_place(entity_name)
  if not item_name then
    return false, "entity cannot be built by an item"
  end
  local recipe_names = {}
  for rname in pairs(force.recipes) do
    recipe_names[#recipe_names + 1] = rname
  end
  table.sort(recipe_names)
  for idx = 1, #recipe_names do
    local rname = recipe_names[idx]
    local recipe = force.recipes[rname]
    if recipe and recipe.valid and recipe.enabled then
      local is_recycling_name = #rname >= 10 and string.sub(rname, -10) == "-recycling"
      if not is_recycling_name then
        local cats = util.get_recipe_categories(recipe.prototype)
        local only_recycling = cats["recycling"] == true and cats["crafting"] ~= true
          and cats["metallurgy"] ~= true and cats["electromagnetics"] ~= true
          and cats["cryogenics"] ~= true and cats["organic"] ~= true
        if not only_recycling then
          local products = recipe.prototype.products or {}
          for i = 1, #products do
            local p = products[i]
            if p.type == "item" and p.name == item_name then
              return true, nil
            end
          end
        end
      end
    end
  end
  return false, "no unlocked non-recycling recipe produces " .. item_name
end

local function entity_box_at(entity_name, pos)
  local ep = prototypes.entity[entity_name]
  local cb = ep and ep.collision_box
  if cb then
    return {
      left_top = { x = pos.x + cb.left_top.x, y = pos.y + cb.left_top.y },
      right_bottom = { x = pos.x + cb.right_bottom.x, y = pos.y + cb.right_bottom.y }
    }
  end
  return { left_top = { x = pos.x - 0.5, y = pos.y - 0.5 }, right_bottom = { x = pos.x + 0.5, y = pos.y + 0.5 } }
end

local function ghost_diff_key(spec, pos, dir)
  return table.concat({
    spec.name,
    tostring(util.round_num(pos.x, 2)),
    tostring(util.round_num(pos.y, 2)),
    tostring(dir),
    tostring(spec.quality or "normal"),
    tostring(spec.recipe or ""),
    tostring(spec.type or "")
  }, "|")
end

-- Op: place_ghosts -----------------------------------------------------------

local function handle_place_ghosts(rid, surface, force, args)
  local dry_run = args.dry_run == true
  if not dry_run then
    local stop_err = guards.check_not_stopped(rid)
    if stop_err then return stop_err end
  end
  if type(args.as_of_tick) ~= "number" then
    return proto.make_err(rid, "INVALID_ARGUMENT", "place_ghosts requires numeric as_of_tick for optimistic concurrency lock", "not_happened", false)
  end
  local raw_entities = type(args.entities) == "table" and args.entities or args.ghosts
  if type(raw_entities) ~= "table" or #raw_entities < 1 or #raw_entities > MAX_PLAN_GHOSTS then
    return proto.make_err(rid, "INVALID_ARGUMENT", "place_ghosts requires 1.." .. tostring(MAX_PLAN_GHOSTS) .. " entities/ghosts", "not_happened", false)
  end

  local plan_id = (type(args.plan_id) == "string" and args.plan_id ~= "" and args.plan_id) or nil
  local existing_plan = plan_id and storage.plans[plan_id] or nil
  if existing_plan and existing_plan.surface ~= surface.name then
    return proto.make_err(rid, "INVALID_ARGUMENT", "plan_id belongs to another surface: " .. tostring(existing_plan.surface), "not_happened", false)
  end

  local desired, desired_keys, unlocked_cache = {}, {}, {}
  for i = 1, #raw_entities do
    local spec = raw_entities[i]
    if type(spec) ~= "table" or type(spec.name) ~= "string" or not prototypes.entity[spec.name] then
      return proto.make_err(rid, "INVALID_ARGUMENT", "invalid entity prototype at index " .. tostring(i), "not_happened", false)
    end
    local pos = util.pos_table(spec.position)
    local dir = util.parse_direction(spec.direction)
    if not pos or dir == nil then
      return proto.make_err(rid, "INVALID_ARGUMENT", "missing position or invalid direction at index " .. tostring(i), "not_happened", false)
    end
    if not is_pos_charted(force, surface, pos) then
      return proto.make_err(rid, "NOT_CHARTED", "ghost position at index " .. tostring(i) .. " is not charted", "not_happened", false)
    end
    local box = entity_box_at(spec.name, pos)
    local ok_fresh, stale_info = guards.check_not_stale(surface, box, args.as_of_tick)
    if not ok_fresh then
      return proto.make_err(rid, "STALE_STATE", "target planning cell changed after as_of_tick; re-observe first", "not_happened", true, stale_info)
    end
    if unlocked_cache[spec.name] == nil then
      local ok_tech, tech_reason = is_entity_tech_unlocked(force, spec.name)
      unlocked_cache[spec.name] = ok_tech and true or tech_reason
    end
    if unlocked_cache[spec.name] ~= true then
      return proto.make_err(rid, "TECH_LOCKED", "technology not unlocked for " .. spec.name .. ": " .. tostring(unlocked_cache[spec.name]), "not_happened", false, { entity = spec.name, index = i })
    end

    local key = ghost_diff_key(spec, pos, dir)
    desired_keys[key] = true
    desired[#desired + 1] = {
      key = key, name = spec.name, position = pos, direction = dir,
      quality = type(spec.quality) == "string" and spec.quality or nil,
      recipe = type(spec.recipe) == "string" and spec.recipe or nil,
      type = type(spec.type) == "string" and spec.type or nil,
      box = box
    }
  end

  local kept_map, to_remove, remove_units = {}, {}, {}
  if existing_plan and type(existing_plan.ghosts) == "table" then
    for _, k in ipairs(util.sorted_keys(existing_plan.ghosts)) do
      local g = existing_plan.ghosts[k]
      if g and g.valid then
        local ok_fresh, stale_info = guards.check_not_stale(surface, g.bounding_box, args.as_of_tick)
        if not ok_fresh then
          return proto.make_err(rid, "STALE_STATE", "existing plan_id cell changed after as_of_tick", "not_happened", true, stale_info)
        end
        if desired_keys[k] then
          kept_map[k] = g
        else
          to_remove[#to_remove + 1] = g
          if g.unit_number then remove_units[g.unit_number] = true end
        end
      end
    end
  end

  local to_place = {}
  for i = 1, #desired do
    local d = desired[i]
    if not kept_map[d.key] then
      local can_place = surface.can_place_entity({
        name = d.name, position = d.position,
        direction = d.direction, force = force, build_check_type = defines.build_check_type.manual_ghost
      })
      if not can_place and next(remove_units) ~= nil then
        local hits = surface.find_entities_filtered({ area = d.box })
        local only_self = #hits > 0
        for j = 1, #hits do
          local h = hits[j]
          if h.valid and h.type ~= "resource" and h.type ~= "corpse" and not remove_units[h.unit_number] then
            only_self = false; break
          end
        end
        can_place = only_self
      end
      if not can_place then
        return proto.make_err(rid, "COLLISION", "ghost cannot be placed at index " .. tostring(i) .. " (" .. d.name .. ")", "not_happened", false, { index = i, name = d.name, position = util.round_pos(d.position, 2) })
      end
      to_place[#to_place + 1] = d
    end
  end

  local kept_count = #util.sorted_keys(kept_map)
  if dry_run then
    return proto.make_ok(rid, {
      op = "place_ghosts", dry_run = true, valid = true, plan_id = plan_id,
      would_place = #to_place, would_keep = kept_count, would_remove = #to_remove, as_of_tick = game.tick
    })
  end

  local removed_count = 0
  for i = 1, #to_remove do
    local g = to_remove[i]
    if g and g.valid then
      local gb = g.bounding_box
      g.destroy()
      guards.mark_dirty(surface, gb)
      removed_count = removed_count + 1
    end
  end

  local new_map, placed_list = {}, {}
  for _, k in ipairs(util.sorted_keys(kept_map)) do new_map[k] = kept_map[k] end
  for i = 1, #to_place do
    local d = to_place[i]
    local create_spec = {
      name = "entity-ghost", inner_name = d.name, position = d.position,
      direction = d.direction, force = force, raise_built = true
    }
    if d.quality then create_spec.quality = d.quality end
    if d.recipe then create_spec.recipe = d.recipe end
    if d.type then create_spec.type = d.type end
    local created = surface.create_entity(create_spec)
    if created and created.valid then
      guards.mark_dirty(surface, created.bounding_box)
      new_map[d.key] = created
      placed_list[#placed_list + 1] = {
        unit_number = created.unit_number, name = d.name,
        position = util.round_pos(created.position, 2), direction = created.direction
      }
    end
  end

  if plan_id then
    storage.plans[plan_id] = {
      plan_id = plan_id, surface = surface.name, force = force.name,
      ghosts = new_map, updated_tick = game.tick
    }
  end
  return proto.make_ok(rid, {
    op = "place_ghosts", dry_run = false, plan_id = plan_id,
    placed_count = #placed_list, kept_count = kept_count, removed_count = removed_count,
    placed = placed_list, as_of_tick = game.tick
  })
end

-- Op: remove_ghosts (strictly forbids bare radius wipe) ----------------------

local function handle_remove_ghosts(rid, surface, force, args)
  local stop_err = guards.check_not_stopped(rid)
  if stop_err then return stop_err end
  local plan_id = type(args.plan_id) == "string" and args.plan_id ~= "" and args.plan_id or nil
  local has_names = type(args.names) == "table" and #args.names > 0
  local has_positions = type(args.positions) == "table" and #args.positions > 0
  if not plan_id and not has_names and not has_positions then
    return proto.make_err(
      rid, "FORBIDDEN_TARGET",
      "bare radius ghost removal is forbidden; provide plan_id, explicit names, or explicit positions",
      "not_happened", false, nil,
      "pass plan_id to remove a managed plan, or specify exact names/positions"
    )
  end

  local name_set = nil
  if has_names then
    name_set = {}
    for i = 1, #args.names do
      if type(args.names[i]) == "string" then name_set[args.names[i]] = true end
    end
  end

  local removed = 0
  if plan_id then
    local plan = storage.plans[plan_id]
    if not plan then
      return proto.make_ok(rid, { op = "remove_ghosts", plan_id = plan_id, removed_count = 0 })
    end
    for _, k in ipairs(util.sorted_keys(plan.ghosts or {})) do
      local g = plan.ghosts[k]
      if g and g.valid then
        if not name_set or name_set[g.ghost_name] then
          local gb, gs = g.bounding_box, g.surface
          g.destroy()
          guards.mark_dirty(gs, gb)
          plan.ghosts[k] = nil
          removed = removed + 1
        end
      else
        plan.ghosts[k] = nil
      end
    end
    if next(plan.ghosts or {}) == nil then storage.plans[plan_id] = nil end
    return proto.make_ok(rid, { op = "remove_ghosts", plan_id = plan_id, removed_count = removed, as_of_tick = game.tick })
  end

  if has_positions then
    for i = 1, #args.positions do
      local p = util.pos_table(args.positions[i])
      if p and is_pos_charted(force, surface, p) then
        local hits = surface.find_entities_filtered({ position = p, radius = 0.65, type = "entity-ghost", force = force })
        for j = 1, #hits do
          local g = hits[j]
          if g.valid and (not name_set or name_set[g.ghost_name]) then
            local gb = g.bounding_box
            g.destroy(); guards.mark_dirty(surface, gb); removed = removed + 1
          end
        end
      end
    end
    return proto.make_ok(rid, { op = "remove_ghosts", removed_count = removed, as_of_tick = game.tick })
  end

  local filter = { type = "entity-ghost", force = force }
  local box = util.normalize_box(args.area)
  if box then
    filter.area = box
  else
    local center = util.pos_table(args.center or args.position)
    if not center then
      return proto.make_err(rid, "INVALID_ARGUMENT", "remove_ghosts with names requires area or center+radius", "not_happened", false)
    end
    filter.position = center
    filter.radius = math.max(1, math.min(64, type(args.radius) == "number" and args.radius or 24))
  end
  local hits = surface.find_entities_filtered(filter)
  for i = 1, #hits do
    local g = hits[i]
    if g.valid and name_set[g.ghost_name] and is_pos_charted(force, surface, g.position) then
      local gb = g.bounding_box
      g.destroy(); guards.mark_dirty(surface, gb); removed = removed + 1
    end
  end
  return proto.make_ok(rid, { op = "remove_ghosts", removed_count = removed, as_of_tick = game.tick })
end

-- Op: mark_deconstruction (strictly NATURAL_DECON_TYPES whitelist) -----------

local function handle_mark_deconstruction(rid, surface, force, args)
  local stop_err = guards.check_not_stopped(rid)
  if stop_err then return stop_err end
  local filter = {}
  local box = util.normalize_box(args.area)
  if box then
    filter.area = box
  else
    local center = util.pos_table(args.center or args.position)
    if not center then
      return proto.make_err(rid, "INVALID_ARGUMENT", "mark_deconstruction requires area or position", "not_happened", false)
    end
    filter.position = center
    filter.radius = math.max(0.5, math.min(32, type(args.radius) == "number" and args.radius or 1.5))
  end

  local found = surface.find_entities_filtered(filter)
  local natural, buildings = {}, {}
  for i = 1, #found do
    local e = found[i]
    if e.valid and e.type ~= "resource" and e.type ~= "corpse" and e.type ~= "character" and e.type ~= "entity-ghost" then
      if not is_pos_charted(force, surface, e.position) then
        return proto.make_err(rid, "NOT_CHARTED", "deconstruction target is in an uncharted chunk", "not_happened", false)
      end
      if guards.NATURAL_DECON_TYPES[e.type] == true then natural[#natural + 1] = e
      else buildings[#buildings + 1] = e end
    end
  end

  if #buildings > 0 and (#natural == 0 or args.strict == true) then
    return proto.make_err(
      rid, "FORBIDDEN_TARGET",
      "mark_deconstruction only permits natural obstacles (tree/simple-entity/item-entity/fish); refused: " .. tostring(buildings[1].name),
      "not_happened", false,
      { forbidden_entity = buildings[1].name, forbidden_type = buildings[1].type },
      "use world_annotate to highlight factory buildings for human review or upgrade in place"
    )
  end

  local marked = 0
  for i = 1, #natural do
    local e = natural[i]
    if e.valid and e.order_deconstruction(force) then
      guards.mark_dirty(surface, e.bounding_box)
      marked = marked + 1
    end
  end
  return proto.make_ok(rid, {
    op = "mark_deconstruction", marked_count = marked, skipped_buildings = #buildings, as_of_tick = game.tick
  })
end

function M.handle_blueprint_plan(rid, req)
  M.ensure_storage()
  local args = type(req.args) == "table" and req.args or {}
  local op = type(args.op) == "string" and args.op or ""
  local surface, force = resolve_surface_and_force(req, args)
  if not (surface and surface.valid) then
    return proto.make_err(rid, "INVALID_ARGUMENT", "unknown or invalid surface", "not_happened", false)
  end
  if not (force and force.valid) then
    return proto.make_err(rid, "INVALID_ARGUMENT", "unknown or invalid force", "not_happened", false)
  end
  if op == "place_ghosts" then return handle_place_ghosts(rid, surface, force, args)
  elseif op == "remove_ghosts" then return handle_remove_ghosts(rid, surface, force, args)
  elseif op == "mark_deconstruction" then return handle_mark_deconstruction(rid, surface, force, args)
  elseif op == "get_occupancy" then return occupancy.handle_get_occupancy(rid, surface, force, args)
  elseif op == "find_buildable" then return occupancy.handle_find_buildable(rid, surface, force, args)
  elseif op == "trace_belt" then return topology.handle_trace_belt(rid, surface, force, args)
  elseif op == "check_train_stop" then return topology.handle_check_train_stop(rid, surface, force, args)
  elseif op == "annotate" then return annotate.handle_world_annotate(rid, req, resolve_surface_and_force)
  end
  return proto.make_err(rid, "INVALID_ARGUMENT", "unsupported blueprint_plan op: " .. tostring(op), "not_happened", false)
end

function M.handle_world_annotate(rid, req)
  return annotate.handle_world_annotate(rid, req, resolve_surface_and_force)
end

return M
