-- lib/craft_tracker.lua: 10-tick crafting_queue snapshot diff bookkeeping for
-- playerless characters. Updates force item production statistics and advances
-- Factorio 2.1 craft-item trigger technologies deterministically.

local util = require("lib.util")

local M = {}

local CHECK_PERIOD_TICKS = 10

local function item_name_of(x)
  if type(x) == "string" then
    return x
  end
  if type(x) == "table" or type(x) == "userdata" then
    return x.name
  end
  return nil
end

local function build_trigger_index()
  local by_item = {}
  local tech_names = util.sorted_keys(prototypes.technology)
  for i = 1, #tech_names do
    local tname = tech_names[i]
    local tech = prototypes.technology[tname]
    local trig = tech and tech.research_trigger
    if trig and trig.type == "craft-item" then
      local iname = item_name_of(trig.item)
      if iname then
        local list = by_item[iname]
        if not list then
          list = {}
          by_item[iname] = list
        end
        list[#list + 1] = { name = tname, count = trig.count or 1 }
      end
    end
  end
  return by_item
end

function M.ensure_storage(force_rebuild)
  storage.craft_tracker = storage.craft_tracker or {
    queues = {},
    triggers = {},
    trigger_index = nil
  }
  storage.craft_tracker.queues = storage.craft_tracker.queues or {}
  storage.craft_tracker.triggers = storage.craft_tracker.triggers or {}
  if force_rebuild or storage.craft_tracker.trigger_index == nil then
    storage.craft_tracker.trigger_index = build_trigger_index()
  end
end

local function queue_totals(char)
  local totals = {}
  local q = char.crafting_queue
  if type(q) ~= "table" then
    return totals
  end
  for i = 1, #q do
    local entry = q[i]
    local rname = item_name_of(entry.recipe)
    if rname then
      totals[rname] = (totals[rname] or 0) + (entry.count or 0)
    end
  end
  return totals
end

local function is_tech_available(tech)
  if not tech or tech.researched or not tech.enabled then
    return false
  end
  local prereqs = tech.prerequisites
  if prereqs then
    for _, pname in ipairs(util.sorted_keys(prereqs)) do
      local pre = prereqs[pname]
      if pre and not pre.researched then
        return false
      end
    end
  end
  return true
end

function M.advance_craft_triggers(force, item_name, count)
  if not (force and force.valid and type(item_name) == "string" and count > 0) then
    return
  end
  M.ensure_storage(false)
  local candidates = storage.craft_tracker.trigger_index[item_name]
  if not candidates or #candidates == 0 then
    return
  end
  local fname = force.name
  local fprog = storage.craft_tracker.triggers[fname]
  if not fprog then
    fprog = {}
    storage.craft_tracker.triggers[fname] = fprog
  end
  for i = 1, #candidates do
    local spec = candidates[i]
    local tech = force.technologies[spec.name]
    if is_tech_available(tech) then
      local cur = (fprog[spec.name] or 0) + count
      if cur >= spec.count then
        fprog[spec.name] = nil
        tech.researched = true
      else
        fprog[spec.name] = cur
      end
    end
  end
end

function M.record_completed(char, recipe_name, crafts)
  if not (char and char.valid and crafts > 0) then
    return
  end
  local proto = prototypes.recipe[recipe_name]
  if not proto then
    return
  end
  local force = char.force
  local stats = force.get_item_production_statistics(char.surface)
  local products = proto.products or {}
  for idx = 1, #products do
    local p = products[idx]
    if p.type == "item" then
      local avg = util.get_product_amount(proto, idx, 0)
      local produced = math.floor(avg * crafts + 0.5)
      if produced > 0 then
        stats.on_flow(p.name, produced)
        M.advance_craft_triggers(force, p.name, produced)
      end
    end
  end
  local ingredients = proto.ingredients or {}
  for idx = 1, #ingredients do
    local ing = ingredients[idx]
    if ing.type == "item" and (ing.amount or 0) > 0 then
      stats.on_flow(ing.name, -(ing.amount * crafts))
    end
  end
end

function M.snapshot(actor_id, char)
  M.ensure_storage(false)
  if char and char.valid then
    storage.craft_tracker.queues[actor_id] = queue_totals(char)
  else
    storage.craft_tracker.queues[actor_id] = nil
  end
end

--- Diff crafting queue against previous snapshot and record completed crafts.
function M.flush(actor_id, char)
  M.ensure_storage(false)
  local queues = storage.craft_tracker.queues
  if not (char and char.valid) then
    queues[actor_id] = nil
    return
  end
  local before = queues[actor_id]
  local now = queue_totals(char)
  if before then
    local recipes = util.sorted_keys(before)
    for i = 1, #recipes do
      local rname = recipes[i]
      local done = (before[rname] or 0) - (now[rname] or 0)
      if done > 0 then
        M.record_completed(char, rname, done)
      end
    end
  end
  queues[actor_id] = now
end

function M.forget(actor_id)
  M.ensure_storage(false)
  storage.craft_tracker.queues[actor_id] = nil
end

function M.tick_actor(actor_id, rec, tick)
  if not (rec and rec.character and rec.character.valid) then
    return
  end
  if (tick + (rec.slot or 0)) % CHECK_PERIOD_TICKS ~= 0 then
    return
  end
  M.ensure_storage(false)
  local before = storage.craft_tracker.queues[actor_id]
  local qsize = rec.character.crafting_queue_size or 0
  if qsize == 0 and not (before and next(before) ~= nil) then
    return
  end
  M.flush(actor_id, rec.character)
end

return M
