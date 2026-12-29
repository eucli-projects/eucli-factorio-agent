-- lib/events.lua: bounded per-actor and global event rings with 64x64 regional
-- debouncing (30s under_attack merge) and 5-minute repeated death folding.

local util = require("lib.util")

local M = {}

local MAX_ACTOR_EVENTS = 100
local MAX_GLOBAL_EVENTS = 200
local ATTACK_DEBOUNCE_TICKS = 1800 -- 30 seconds at 60 UPS
local DEATH_FOLD_TICKS = 18000     -- 5 minutes at 60 UPS
local REGION_CELL_SIZE = 64

local function new_ring()
  return {
    items = {},
    next_seq = 1,
    overflow = 0
  }
end

function M.ensure_storage()
  storage.events = storage.events or {
    by_actor = {},
    global = new_ring(),
    attack_debounce = {},
    death_fold = {}
  }
  storage.events.by_actor = storage.events.by_actor or {}
  storage.events.global = storage.events.global or new_ring()
  storage.events.attack_debounce = storage.events.attack_debounce or {}
  storage.events.death_fold = storage.events.death_fold or {}
end

local function actor_ring(actor_id)
  M.ensure_storage()
  local r = storage.events.by_actor[actor_id]
  if not r then
    r = new_ring()
    storage.events.by_actor[actor_id] = r
  end
  return r
end

local function push_ring(ring, max_len, kind, payload)
  local seq = ring.next_seq
  ring.next_seq = seq + 1
  local ev = {
    seq = seq,
    tick = game and game.tick or 0,
    kind = kind,
    data = payload or {}
  }
  ring.items[#ring.items + 1] = ev
  while #ring.items > max_len do
    table.remove(ring.items, 1)
    ring.overflow = (ring.overflow or 0) + 1
  end
  return ev
end

function M.push_actor(actor_id, kind, payload)
  if type(actor_id) ~= "string" or actor_id == "" then
    return nil
  end
  return push_ring(actor_ring(actor_id), MAX_ACTOR_EVENTS, kind, payload)
end

function M.push_global(force_name, kind, payload)
  M.ensure_storage()
  local body = {}
  if type(payload) == "table" then
    for _, k in ipairs(util.sorted_keys(payload)) do
      body[k] = payload[k]
    end
  end
  if force_name ~= nil then
    body.force = force_name
  end
  return push_ring(storage.events.global, MAX_GLOBAL_EVENTS, kind, body)
end

--- Record damage with 64x64 tile regional 30s debouncing to avoid attack event storms.
function M.record_damage(entity, damage_amount, cause)
  if not (entity and entity.valid and damage_amount and damage_amount > 0) then
    return
  end
  M.ensure_storage()
  local tick = game and game.tick or 0
  local pos = entity.position
  local surface_name = entity.surface and entity.surface.name or "unknown"
  local force_name = entity.force and entity.force.name or "neutral"
  local cx = math.floor(pos.x / REGION_CELL_SIZE)
  local cy = math.floor(pos.y / REGION_CELL_SIZE)
  local key = force_name .. "|" .. surface_name .. "|" .. tostring(cx) .. "," .. tostring(cy)

  local existing = storage.events.attack_debounce[key]
  if existing and (tick - existing.first_tick) < ATTACK_DEBOUNCE_TICKS then
    existing.total_damage = util.round_num((existing.total_damage or 0) + damage_amount, 2)
    existing.hit_count = (existing.hit_count or 1) + 1
    existing.last_tick = tick
    existing.last_entity = entity.name
    existing.position = util.round_pos(pos, 1)
    if existing.event_ref and existing.event_ref.data then
      existing.event_ref.data.total_damage = existing.total_damage
      existing.event_ref.data.hit_count = existing.hit_count
      existing.event_ref.data.last_tick = tick
      existing.event_ref.data.last_entity = entity.name
    end
    return
  end

  local ev = M.push_global(force_name, "under_attack", {
    surface = surface_name,
    cell = { x = cx, y = cy },
    position = util.round_pos(pos, 1),
    entity = entity.name,
    cause = cause and cause.valid and cause.name or nil,
    total_damage = util.round_num(damage_amount, 2),
    hit_count = 1,
    last_tick = tick
  })
  storage.events.attack_debounce[key] = {
    first_tick = tick,
    last_tick = tick,
    total_damage = util.round_num(damage_amount, 2),
    hit_count = 1,
    last_entity = entity.name,
    position = util.round_pos(pos, 1),
    event_ref = ev
  }
end

--- Record actor death with 5-minute streak folding to prevent wake-up loops.
function M.record_actor_death(actor_id, surface_name, pos, cause_name)
  M.ensure_storage()
  local tick = game and game.tick or 0
  local fold = storage.events.death_fold[actor_id]
  if fold and (tick - fold.first_tick) < DEATH_FOLD_TICKS then
    fold.count = fold.count + 1
    fold.last_tick = tick
    if fold.event_ref and fold.event_ref.data then
      fold.event_ref.data.death_streak = fold.count
      fold.event_ref.data.last_tick = tick
      fold.event_ref.data.last_position = util.round_pos(pos, 1)
    end
    return
  end
  local ev = M.push_actor(actor_id, "actor_died", {
    actor_id = actor_id,
    surface = surface_name,
    position = util.round_pos(pos, 1),
    cause = cause_name,
    death_streak = 1,
    last_tick = tick
  })
  storage.events.death_fold[actor_id] = {
    first_tick = tick,
    last_tick = tick,
    count = 1,
    event_ref = ev
  }
end

--- Periodic GC for expired debounce and death fold entries.
function M.gc(tick)
  M.ensure_storage()
  for _, k in ipairs(util.sorted_keys(storage.events.attack_debounce)) do
    local e = storage.events.attack_debounce[k]
    if tick - (e.last_tick or e.first_tick or 0) >= ATTACK_DEBOUNCE_TICKS then
      storage.events.attack_debounce[k] = nil
    end
  end
  for _, k in ipairs(util.sorted_keys(storage.events.death_fold)) do
    local f = storage.events.death_fold[k]
    if tick - (f.last_tick or f.first_tick or 0) >= DEATH_FOLD_TICKS then
      storage.events.death_fold[k] = nil
    end
  end
end

local function summarize_ring(ring, since_seq)
  local pending = 0
  local by_kind = {}
  local latest_seq = ring.next_seq - 1
  for i = 1, #ring.items do
    local ev = ring.items[i]
    if ev.seq > since_seq then
      pending = pending + 1
      by_kind[ev.kind] = (by_kind[ev.kind] or 0) + 1
    end
  end
  return {
    latest_seq = latest_seq,
    pending = pending,
    buffered = #ring.items,
    overflow = ring.overflow or 0,
    by_kind = by_kind
  }
end

function M.summary(actor_id, args)
  M.ensure_storage()
  args = type(args) == "table" and args or {}
  local since_global = type(args.since_global_seq) == "number" and args.since_global_seq or (type(args.since_seq) == "number" and args.since_seq or 0)
  local since_actor = type(args.since_actor_seq) == "number" and args.since_actor_seq or (type(args.since_seq) == "number" and args.since_seq or 0)
  local res = {
    global = summarize_ring(storage.events.global, since_global)
  }
  if type(actor_id) == "string" and actor_id ~= "" then
    res.actor_id = actor_id
    res.actor = summarize_ring(actor_ring(actor_id), since_actor)
  end
  return res
end

local function poll_ring(ring, since_seq, limit)
  local out = {}
  local last_seq = since_seq
  for i = 1, #ring.items do
    local ev = ring.items[i]
    if ev.seq > since_seq then
      out[#out + 1] = ev
      last_seq = ev.seq
      if #out >= limit then
        break
      end
    end
  end
  return {
    events = out,
    count = #out,
    next_seq = last_seq,
    latest_seq = ring.next_seq - 1,
    overflow = ring.overflow or 0
  }
end

function M.poll(actor_id, args)
  M.ensure_storage()
  args = type(args) == "table" and args or {}
  local scope = type(args.scope) == "string" and args.scope or "both"
  local limit = math.max(1, math.min(100, math.floor(args.limit or 50)))
  local since_global = type(args.since_global_seq) == "number" and args.since_global_seq or (type(args.since_seq) == "number" and args.since_seq or 0)
  local since_actor = type(args.since_actor_seq) == "number" and args.since_actor_seq or (type(args.since_seq) == "number" and args.since_seq or 0)

  local out = { scope = scope }
  if scope == "global" or scope == "both" then
    out.global = poll_ring(storage.events.global, since_global, limit)
  end
  if (scope == "actor" or scope == "both") and type(actor_id) == "string" and actor_id ~= "" then
    out.actor_id = actor_id
    out.actor = poll_ring(actor_ring(actor_id), since_actor, limit)
  end
  return out
end

return M
