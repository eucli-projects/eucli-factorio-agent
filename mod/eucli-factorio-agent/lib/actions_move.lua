-- lib/actions_move.lua: zero-cheat movement with real surface.request_path,
-- coarse-to-fine resolution fallback (0 -> 4), Space Age mech flight mask detection,
-- and progress-based stuck watchdog (never teleports).

local util = require("lib.util")
local proto = require("lib.protocol")

local M = {}

local STUCK_CHECK_INTERVAL = 30
local STUCK_TICKS_NORMAL = 120
local STUCK_TICKS_COMBAT = 30
local MAX_REPATHS = 2

function M.ensure_storage()
  storage.path_requests = storage.path_requests or {}
end

local function select_walk_collision_mask(char, walk)
  local char_proto = prototypes.entity["character"]
  local mask = char_proto.collision_mask
  if walk.ground_only then
    return mask
  end
  local armor_inv = char.get_inventory(defines.inventory.character_armor)
  local armor = armor_inv and armor_inv[1]
  if armor and armor.valid_for_read then
    local ok_fl, flies = pcall(function() return armor.prototype.provides_flight end)
    local ok_bat, avail = pcall(function() return armor.grid and armor.grid.available_in_batteries or 0 end)
    local ok_fmask, fmask = pcall(function() return char_proto.flying_collision_mask end)
    if ok_fl and flies and ok_bat and avail > 0 and ok_fmask and fmask then
      return fmask
    end
  end
  return mask
end

function M.request_path_for(rec, walk)
  M.ensure_storage()
  local char = rec.character
  if not (char and char.valid) then
    return
  end
  local char_proto = prototypes.entity["character"]
  walk.path = nil
  walk.index = 1
  local mask = select_walk_collision_mask(char, walk)
  local req_id = char.surface.request_path({
    bounding_box = char_proto.collision_box,
    collision_mask = mask,
    start = char.position,
    goal = walk.target,
    force = char.force,
    radius = math.max((walk.radius or 1.2) - 0.3, 0.4),
    entity_to_ignore = char,
    can_open_gates = true,
    path_resolution_modifier = walk.resolution or 0,
    pathfind_flags = { cache = false }
  })
  walk.request_id = req_id
  storage.path_requests[req_id] = rec.actor_id
end

function M.on_path_finished(event)
  M.ensure_storage()
  local actor_id = storage.path_requests[event.id]
  storage.path_requests[event.id] = nil
  if not actor_id then
    return
  end
  local rec = storage.agents and storage.agents[actor_id]
  local task = rec and rec.active_task
  local walk = task and task.state and task.state.walk
  if not (walk and walk.request_id == event.id) then
    return
  end
  walk.request_id = nil
  if event.path and #event.path > 0 then
    walk.path = event.path
    walk.index = 1
    walk.retry_at = nil
    return
  end
  if event.try_again_later then
    walk.retry_at = game.tick + 15
    return
  end
  if (walk.resolution or 0) < 4 then
    walk.resolution = 4
    walk.retry_at = game.tick + 1
    return
  end
  walk.no_path = true
end

local function has_nearby_enemies(char)
  local enemies = char.surface.find_entities_filtered({
    position = char.position,
    radius = 30,
    force = "enemy",
    limit = 1
  })
  return #enemies > 0
end

--- Step a walk state machine. Returns: "arrived" | nil (still walking) | error_code.
function M.step_walk(rec, walk, tick)
  local char = rec.character
  if not (char and char.valid) then
    return "ACTOR_NOT_FOUND", "character no longer valid"
  end
  local radius = walk.radius or 1.2
  if util.distance(char.position, walk.target) <= radius then
    char.walking_state = { walking = false, direction = defines.direction.north }
    return "arrived", nil
  end
  if walk.no_path then
    char.walking_state = { walking = false, direction = defines.direction.north }
    return "NO_PATH", "pathfinder found no reachable path to target"
  end
  if not walk.path then
    char.walking_state = { walking = false, direction = defines.direction.north }
    if not walk.request_id and tick >= (walk.retry_at or 0) then
      M.request_path_for(rec, walk)
    end
    return nil, nil
  end

  local wp = walk.path[walk.index]
  while wp and util.distance(char.position, wp.position) < 0.55 do
    walk.index = walk.index + 1
    wp = walk.path[walk.index]
  end
  local goal = (wp and wp.position) or walk.target
  char.walking_state = {
    walking = true,
    direction = util.direction_to(char.position, goal)
  }

  walk.last_check_tick = walk.last_check_tick or tick
  if tick - walk.last_check_tick >= STUCK_CHECK_INTERVAL then
    walk.last_check_tick = tick
    local d = util.distance(char.position, goal)
    if walk.best_index ~= walk.index or walk.best_d == nil or d < walk.best_d - 0.25 then
      walk.best_index = walk.index
      walk.best_d = d
      walk.best_tick = tick
    end
    local moved = walk.last_pos and util.distance(walk.last_pos, char.position) or 1
    walk.last_pos = util.pos_table(char.position)
    if moved < 0.15 or (tick - (walk.best_tick or tick)) >= STUCK_TICKS_NORMAL then
      walk.stuck_ticks = (walk.stuck_ticks or 0) + STUCK_CHECK_INTERVAL
    else
      walk.stuck_ticks = 0
    end
    local limit = has_nearby_enemies(char) and STUCK_TICKS_COMBAT or STUCK_TICKS_NORMAL
    if (walk.stuck_ticks or 0) >= limit then
      walk.ground_only = true
      walk.resolution = 4
      walk.stuck_ticks = 0
      walk.best_d = nil
      walk.repaths = (walk.repaths or 0) + 1
      if walk.repaths > MAX_REPATHS then
        char.walking_state = { walking = false, direction = defines.direction.north }
        return "NO_PATH", "actor became stuck without progress after repath retries"
      end
      walk.path = nil
    end
  end
  return nil, nil
end

function M.start_move(rid, rec, args, start_task_fn)
  local target = util.pos_table(args.position or args.target)
  if not target then
    return proto.make_err(rid, "INVALID_ARGUMENT", "actor_move requires position {x, y}", "not_happened", false)
  end
  local char = rec.character
  if not (char and char.valid) then
    return proto.make_err(rid, "ACTOR_NOT_FOUND", "actor has no living character", "not_happened", false)
  end
  local radius = math.max(0.5, math.min(10, type(args.radius) == "number" and args.radius or 1.2))
  local start_pos = util.pos_table(char.position)
  if util.distance(start_pos, target) <= radius then
    return proto.make_ok(rid, {
      status = "completed",
      arrived = true,
      position = util.round_pos(start_pos, 2),
      distance = util.round_num(util.distance(start_pos, target), 3)
    })
  end

  local walk = {
    target = target,
    radius = radius,
    resolution = 0,
    repaths = 0,
    started_tick = game.tick
  }
  local receipt = start_task_fn(rec, rid, "actor_move", { walk = walk, start_pos = start_pos })
  M.request_path_for(rec, walk)
  return proto.make_ok(rid, receipt)
end

function M.tick_move(rec, task, tick, finish_task_fn)
  local walk = task.state.walk
  local status, err_msg = M.step_walk(rec, walk, tick)
  local char = rec.character
  if char and char.valid then
    task.observed_progress = {
      position = util.round_pos(char.position, 2),
      distance_remaining = util.round_num(util.distance(char.position, walk.target), 3),
      waypoint_index = walk.index or 0,
      waypoint_total = walk.path and #walk.path or 0,
      repaths = walk.repaths or 0
    }
  end
  if status == "arrived" then
    finish_task_fn(rec, "completed", {
      arrived = true,
      position = util.round_pos(char.position, 2),
      ticks = tick - task.started_tick
    }, nil)
  elseif status ~= nil then
    local moved = char and char.valid and util.distance(task.state.start_pos, char.position) > 0.25
    finish_task_fn(rec, "failed", nil, {
      code = status,
      message = err_msg or "movement failed",
      effect = moved and "partial" or "not_happened",
      retriable = true
    })
  end
end

return M
