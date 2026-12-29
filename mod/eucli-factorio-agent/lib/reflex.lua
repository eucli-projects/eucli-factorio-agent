-- lib/reflex.lua: A6-style minimal pure-physical safety reflex layer.
-- Strictly OFF by default; explicitly toggleable via actor_claim or actor_configure.
-- Emits reflex_triggered events for low-health flee warning and approaching high-speed
-- trains; never performs strategic planning and stays completely silent during emergency_stop.

local util = require("lib.util")
local events = require("lib.events")
local guards = require("lib.guards")

local M = {}

local CHECK_PERIOD_TICKS = 10
local DEFAULT_LOW_HEALTH_RATIO = 0.35
local DEFAULT_TRAIN_SCAN_RADIUS = 24
local DEFAULT_TRAIN_MIN_SPEED = 0.2
local DEFAULT_COOLDOWN_TICKS = 60

local ROLLING_STOCK_TYPES = { "locomotive", "cargo-wagon", "fluid-wagon", "artillery-wagon" }

local function clamp(v, lo, hi)
  return math.max(lo, math.min(hi, v))
end

function M.ensure_actor_config(rec)
  if not rec then return nil end
  rec.reflex = rec.reflex or {
    enabled = false,
    low_health_ratio = DEFAULT_LOW_HEALTH_RATIO,
    train_scan_radius = DEFAULT_TRAIN_SCAN_RADIUS,
    train_min_speed = DEFAULT_TRAIN_MIN_SPEED,
    cooldown_ticks = DEFAULT_COOLDOWN_TICKS,
    last_health_alert_tick = -9999,
    last_train_alert_tick = -9999,
    trigger_count = 0
  }
  return rec.reflex
end

function M.configure(rec, args)
  local cfg = M.ensure_actor_config(rec)
  args = type(args) == "table" and args or {}
  if type(args.reflex_enabled) == "boolean" then
    cfg.enabled = args.reflex_enabled
  elseif type(args.enabled) == "boolean" then
    cfg.enabled = args.enabled
  end
  local sub = type(args.reflex_config) == "table" and args.reflex_config or args
  if type(sub.low_health_ratio) == "number" then
    cfg.low_health_ratio = clamp(sub.low_health_ratio, 0.05, 0.95)
  end
  if type(sub.train_scan_radius) == "number" then
    cfg.train_scan_radius = clamp(sub.train_scan_radius, 6, 48)
  end
  if type(sub.train_min_speed) == "number" then
    cfg.train_min_speed = clamp(sub.train_min_speed, 0.05, 5.0)
  end
  if type(sub.cooldown_ticks) == "number" then
    cfg.cooldown_ticks = math.floor(clamp(sub.cooldown_ticks, 15, 600))
  end
  return M.status(rec)
end

function M.status(rec)
  local cfg = M.ensure_actor_config(rec)
  return {
    enabled = cfg.enabled == true,
    low_health_ratio = cfg.low_health_ratio,
    train_scan_radius = cfg.train_scan_radius,
    train_min_speed = cfg.train_min_speed,
    cooldown_ticks = cfg.cooldown_ticks,
    trigger_count = cfg.trigger_count or 0,
    last_health_alert_tick = cfg.last_health_alert_tick and cfg.last_health_alert_tick >= 0 and cfg.last_health_alert_tick or nil,
    last_train_alert_tick = cfg.last_train_alert_tick and cfg.last_train_alert_tick >= 0 and cfg.last_train_alert_tick or nil
  }
end

local function compute_escape_direction(char)
  local enemies = char.surface.find_entities_filtered({
    position = char.position,
    radius = 24,
    force = "enemy",
    limit = 16
  })
  if #enemies == 0 then
    return nil, 0
  end
  local sx, sy = 0, 0
  for i = 1, #enemies do
    local e = enemies[i]
    if e.valid then
      sx = sx + (char.position.x - e.position.x)
      sy = sy + (char.position.y - e.position.y)
    end
  end
  if sx == 0 and sy == 0 then
    return util.direction_name(defines.direction.north), #enemies
  end
  local dir = util.direction_to({ x = 0, y = 0 }, { x = sx, y = sy })
  return util.direction_name(dir), #enemies
end

local function check_low_health(rec, char, cfg, tick)
  local hp = char.health or 0
  local mhp = char.max_health or 0
  if mhp <= 0 or (hp / mhp) > cfg.low_health_ratio then
    return false
  end
  if tick - (cfg.last_health_alert_tick or -9999) < cfg.cooldown_ticks then
    return false
  end
  local esc_dir, enemy_cnt = compute_escape_direction(char)
  cfg.last_health_alert_tick = tick
  cfg.trigger_count = (cfg.trigger_count or 0) + 1
  events.push_actor(rec.actor_id, "reflex_triggered", {
    kind = "low_health",
    health = util.round_num(hp, 1),
    max_health = util.round_num(mhp, 1),
    ratio = util.round_num(hp / mhp, 3),
    nearby_enemies = enemy_cnt,
    escape_direction = esc_dir,
    position = util.round_pos(char.position, 2)
  })
  return true
end

local function check_approaching_train(rec, char, cfg, tick)
  if tick - (cfg.last_train_alert_tick or -9999) < cfg.cooldown_ticks then
    return false
  end
  local stocks = char.surface.find_entities_filtered({
    position = char.position,
    radius = cfg.train_scan_radius,
    type = ROLLING_STOCK_TYPES,
    limit = 8
  })
  for i = 1, #stocks do
    local s = stocks[i]
    if s.valid then
      local ok_tr, tr = pcall(function() return s.train end)
      local spd = (ok_tr and tr and tr.valid and tr.speed) or s.speed or 0
      if math.abs(spd) >= cfg.train_min_speed then
        local angle = (s.orientation or 0) * 2 * math.pi
        local vx = math.sin(angle)
        local vy = -math.cos(angle)
        if spd < 0 then vx, vy = -vx, -vy end
        local dx = char.position.x - s.position.x
        local dy = char.position.y - s.position.y
        local along = dx * vx + dy * vy
        local perp = dx * (-vy) + dy * vx
        if along > 0 and math.abs(perp) <= 3.5 then
          local side = perp >= 0 and 1 or -1
          local evade_dir = util.direction_to({ x = 0, y = 0 }, { x = -vy * side, y = vx * side })
          cfg.last_train_alert_tick = tick
          cfg.trigger_count = (cfg.trigger_count or 0) + 1
          events.push_actor(rec.actor_id, "reflex_triggered", {
            kind = "approaching_train",
            train_id = (ok_tr and tr and tr.valid) and tr.id or nil,
            speed = util.round_num(math.abs(spd), 3),
            distance = util.round_num(math.sqrt(dx * dx + dy * dy), 2),
            evade_direction = util.direction_name(evade_dir),
            position = util.round_pos(char.position, 2)
          })
          return true
        end
      end
    end
  end
  return false
end

function M.tick_actor(rec, tick)
  -- Hard safety invariant: completely silent while emergency_stop is active.
  if guards.is_stopped() then
    return
  end
  local cfg = rec and rec.reflex
  if not (cfg and cfg.enabled == true) then
    return
  end
  if rec.travel ~= nil then
    return
  end
  local char = rec.character
  if not (char and char.valid) then
    return
  end
  if (tick + (rec.slot or 0)) % CHECK_PERIOD_TICKS ~= 0 then
    return
  end
  check_low_health(rec, char, cfg, tick)
  check_approaching_train(rec, char, cfg, tick)
end

return M
