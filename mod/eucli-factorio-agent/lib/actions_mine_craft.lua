-- lib/actions_mine_craft.lua: real timed mining (mining_state + resource reach +
-- Space Age plant maturity + safe corpse looting) and native hand crafting.

local util = require("lib.util")
local proto = require("lib.protocol")
local guards = require("lib.guards")
local agents = require("lib.agents")
local craft_tracker = require("lib.craft_tracker")

local M = {}

local MINING_STALL_TICKS = 180

-- Action: actor_mine ---------------------------------------------------------

local function find_mine_target(char, args)
  if type(args.unit_number) == "number" then
    local search_r = math.max(char.reach_distance or 10, char.resource_reach_distance or 3) + 12
    local near = char.surface.find_entities_filtered({ position = char.position, radius = search_r })
    for i = 1, #near do
      if near[i].unit_number == args.unit_number then
        return near[i]
      end
    end
    return nil
  end
  local pos = util.pos_table(args.position)
  local radius = math.max(0.5, math.min(16, type(args.radius) == "number" and args.radius or 2.5))
  local filter = { position = pos or char.position, radius = radius }
  if type(args.name) == "string" and args.name ~= "" then
    filter.name = args.name
  elseif type(args.type) == "string" and args.type ~= "" then
    filter.type = args.type
  end
  local candidates = char.surface.find_entities_filtered(filter)
  local best, best_d
  local ref_pos = pos or char.position
  for i = 1, #candidates do
    local e = candidates[i]
    if e.valid and e ~= char and e.type ~= "character" and e.minable then
      local d = util.distance_sq(e.position, ref_pos)
      if not best_d or d < best_d then
        best, best_d = e, d
      end
    end
  end
  return best
end

local function can_reach_for_mining(char, target)
  if target.type == "resource" then
    local limit = (char.resource_reach_distance or 2.7) + 0.35
    return util.distance_to_box(char.position, target.bounding_box) <= limit
  end
  return char.can_reach_entity(target)
end

function M.start_mine(rid, rec, args, start_task_fn)
  local char = rec.character
  if not (char and char.valid) then
    return proto.make_err(rid, "ACTOR_NOT_FOUND", "actor has no living character", "not_happened", false)
  end
  local target = find_mine_target(char, args)
  if not (target and target.valid) then
    return proto.make_err(rid, "INVALID_ARGUMENT", "no minable target found at specified criteria", "not_happened", false)
  end
  if not can_reach_for_mining(char, target) then
    return proto.make_err(
      rid,
      "OUT_OF_REACH",
      "mining target is outside character reach distance",
      "not_happened",
      false,
      { target = target.name, distance = util.round_num(util.distance(char.position, target.position), 2) }
    )
  end

  -- Safe playerless corpse recovery (NEVER calls mine_entity on character-corpse).
  if target.type == "character-corpse" then
    local emptied, moved = agents.loot_corpse_safe(char, target)
    return proto.make_ok(rid, {
      status = "completed",
      corpse_looted = true,
      corpse_emptied = emptied,
      items_moved = moved
    })
  end

  -- Check Space Age plant maturity before harvesting.
  if target.type == "plant" then
    local ok_tg, tg = pcall(function() return target.tick_grown end)
    if ok_tg and type(tg) == "number" and game.tick < tg then
      return proto.make_err(
        rid,
        "FORBIDDEN_TARGET",
        "plant is not yet mature; wait until tick_grown",
        "not_happened",
        true,
        { tick_grown = tg, remaining_ticks = tg - game.tick }
      )
    end
  end

  local ok_guard, err_code, err_msg = guards.check_deconstruct_allowed(target, rec, args)
  if not ok_guard then
    return proto.make_err(rid, err_code, err_msg, "not_happened", false)
  end

  local wanted = math.max(1, math.floor(args.count or 1))
  local is_resource = target.type == "resource"
  local initial_amount = is_resource and (target.amount or 0) or 1
  local state = {
    target = target,
    target_name = target.name,
    target_type = target.type,
    target_pos = util.pos_table(target.position),
    is_resource = is_resource,
    wanted = wanted,
    initial_amount = initial_amount,
    mined = 0,
    last_progress_val = 0,
    last_progress_tick = game.tick
  }
  local receipt = start_task_fn(rec, rid, "actor_mine", state)
  char.selected = target
  char.mining_state = { mining = true, position = target.position }
  return proto.make_ok(rid, receipt)
end

function M.tick_mine(rec, task, tick, finish_task_fn)
  local char = rec.character
  local st = task.state
  if not (char and char.valid) then
    finish_task_fn(rec, "failed", nil, { code = "ACTOR_NOT_FOUND", message = "character invalid", effect = "partial", retriable = false })
    return
  end
  local target = st.target
  if not (target and target.valid) then
    char.mining_state = { mining = false }
    char.selected = nil
    local mined = st.is_resource and math.max(st.mined, st.initial_amount) or 1
    finish_task_fn(rec, "completed", {
      target = st.target_name,
      mined = mined,
      depleted = true,
      ticks = tick - task.started_tick
    }, nil)
    return
  end

  if st.is_resource then
    local now_amt = target.amount or 0
    local delta = math.max(0, st.initial_amount - now_amt)
    if delta > st.mined then
      st.mined = delta
      st.last_progress_tick = tick
    end
    if st.mined >= st.wanted then
      char.mining_state = { mining = false }
      char.selected = nil
      finish_task_fn(rec, "completed", {
        target = st.target_name,
        mined = st.mined,
        remaining_amount = now_amt,
        ticks = tick - task.started_tick
      }, nil)
      return
    end
  end

  if not can_reach_for_mining(char, target) then
    char.mining_state = { mining = false }
    char.selected = nil
    finish_task_fn(rec, "failed", nil, {
      code = "OUT_OF_REACH",
      message = "target moved out of mining reach",
      effect = st.mined > 0 and "partial" or "not_happened",
      retriable = false
    })
    return
  end

  local prog = char.character_mining_progress or 0
  if prog ~= st.last_progress_val then
    st.last_progress_val = prog
    st.last_progress_tick = tick
  end
  if tick - st.last_progress_tick > MINING_STALL_TICKS then
    char.mining_state = { mining = false }
    char.selected = nil
    finish_task_fn(rec, "failed", nil, {
      code = "INTERNAL_ERROR",
      message = "mining made no progress for " .. tostring(MINING_STALL_TICKS) .. " ticks",
      effect = st.mined > 0 and "partial" or "not_happened",
      retriable = true
    })
    return
  end

  char.selected = target
  char.mining_state = { mining = true, position = target.position }
  task.observed_progress = {
    target = st.target_name,
    mined = st.mined,
    wanted = st.wanted,
    mining_progress = util.round_num(prog, 3)
  }
end

-- Action: actor_craft --------------------------------------------------------

function M.start_craft(rid, rec, args, start_task_fn)
  local char = rec.character
  if not (char and char.valid) then
    return proto.make_err(rid, "ACTOR_NOT_FOUND", "actor has no living character", "not_happened", false)
  end
  local recipe_name = type(args.recipe) == "string" and args.recipe or ""
  local count = math.floor(args.count or 1)
  if recipe_name == "" or count < 1 then
    return proto.make_err(rid, "INVALID_ARGUMENT", "actor_craft requires recipe name and count >= 1", "not_happened", false)
  end
  local force_recipe = char.force.recipes[recipe_name]
  if not (force_recipe and force_recipe.valid and force_recipe.enabled) then
    return proto.make_err(rid, "INVALID_ARGUMENT", "recipe is unknown or not unlocked: " .. recipe_name, "not_happened", false)
  end

  local char_cats = prototypes.entity["character"].crafting_categories or {}
  local rec_cats = util.get_recipe_categories(force_recipe.prototype)
  local can_hand_craft = false
  for _, cat in ipairs(util.sorted_keys(rec_cats)) do
    if char_cats[cat] then
      can_hand_craft = true
      break
    end
  end
  if not can_hand_craft then
    return proto.make_err(rid, "INVALID_ARGUMENT", "recipe cannot be hand-crafted: " .. recipe_name, "not_happened", false)
  end

  local craftable = char.get_craftable_count(recipe_name)
  if craftable < count then
    return proto.make_err(
      rid,
      "NO_ITEMS",
      "insufficient ingredients to craft " .. tostring(count) .. "x " .. recipe_name,
      "not_happened",
      false,
      { recipe = recipe_name, requested = count, craftable = craftable }
    )
  end

  craft_tracker.flush(rec.actor_id, char)
  local queued = char.begin_crafting({ count = count, recipe = recipe_name, silent = true })
  craft_tracker.snapshot(rec.actor_id, char)
  if (queued or 0) < 1 then
    return proto.make_err(rid, "NO_ITEMS", "engine could not queue crafting for " .. recipe_name, "not_happened", false)
  end

  local receipt = start_task_fn(rec, rid, "actor_craft", {
    recipe = recipe_name,
    queued = queued,
    last_progress_tick = game.tick
  })
  return proto.make_ok(rid, receipt)
end

function M.tick_craft(rec, task, tick, finish_task_fn)
  local char = rec.character
  local st = task.state
  if not (char and char.valid) then
    finish_task_fn(rec, "failed", nil, { code = "ACTOR_NOT_FOUND", message = "character invalid", effect = "partial", retriable = false })
    return
  end
  local qsize = char.crafting_queue_size or 0
  task.observed_progress = {
    recipe = st.recipe,
    queued = st.queued,
    remaining_queue_size = qsize,
    queue_progress = util.round_num(char.crafting_queue_progress or 0, 3)
  }
  if qsize == 0 then
    craft_tracker.flush(rec.actor_id, char)
    finish_task_fn(rec, "completed", {
      recipe = st.recipe,
      crafted = st.queued,
      ticks = tick - task.started_tick
    }, nil)
  end
end

return M
