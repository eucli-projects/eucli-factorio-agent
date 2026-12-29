-- lib/chat.lua: bidirectional in-game chat and temporary overhead speech bubbles
-- for Factorio 2.1 (Lua 5.2, zero-cheat). Provides UTF-8 safe byte truncation,
-- rich-text bracket neutralization (preserving strict [gps=...] tags), scoped
-- chat printing, non-stacking overhead bubbles, and on_console_chat capture.

local util = require("lib.util")
local proto = require("lib.protocol")
local events = require("lib.events")
local actor_markers = require("lib.actor_markers")

local M = {}

local MAX_CHAT_BYTES, MAX_BUBBLE_BYTES, MAX_INCOMING_BYTES = 400, 96, 512
local DEFAULT_BUBBLE_TICKS, MIN_BUBBLE_TICKS, MAX_BUBBLE_TICKS = 300, 60, 900
local BUBBLE_OFFSET, BUBBLE_SCALE = { 0, -2.85 }, 0.95
local BUBBLE_COLOR = { r = 1, g = 1, b = 1, a = 0.96 }
local GPS_PAT_3 = "^%[gps=(%-?%d+%.?%d*),(%-?%d+%.?%d*),([A-Za-z0-9_%-]+)%]"
local GPS_PAT_2 = "^%[gps=(%-?%d+%.?%d*),(%-?%d+%.?%d*)%]"

local function bad_arg(rid, msg)
  return proto.make_err(rid, "INVALID_ARGUMENT", msg, "not_happened", false)
end

local function normalize_whitespace(raw)
  if type(raw) ~= "string" then return "" end
  local s = string.gsub(string.gsub(raw, "[\r\n\t]+", " "), "[%z\1-\31\127]", "")
  return (string.gsub(string.gsub(s, "^%s+", ""), "%s+$", ""))
end

--- Walk UTF-8 lead bytes cleanly so multi-byte characters are never split mid-sequence.
local function utf8_truncate(str, max_bytes)
  if type(str) ~= "string" or max_bytes <= 0 then return "", false end
  local len = #str
  if len <= max_bytes then return str, false end
  local i, last_ok = 1, 0
  while i <= len do
    local b = string.byte(str, i)
    local clen = (b >= 240 and b < 248 and 4) or (b >= 224 and b < 240 and 3) or (b >= 192 and b < 224 and 2) or 1
    if (i + clen - 1) > max_bytes or (i + clen - 1) > len then break end
    last_ok = i + clen - 1
    i = i + clen
  end
  return string.sub(str, 1, last_ok), true
end

local function match_gps_tag(str, pos)
  local _, e3, x3, y3, surf = string.find(str, GPS_PAT_3, pos)
  if e3 then
    local xn, yn = tonumber(x3), tonumber(y3)
    if xn and yn then return e3, xn, yn, surf end
  end
  local _, e2, x2, y2 = string.find(str, GPS_PAT_2, pos)
  if e2 then
    local xn, yn = tonumber(x2), tonumber(y2)
    if xn and yn then return e2, xn, yn, nil end
  end
  return nil
end

--- Neutralize unsafe Factorio rich-text brackets while preserving strict [gps=...] tags.
local function sanitize_rich_text(str)
  local parts, i, len = {}, 1, #str
  while i <= len do
    local ch = string.sub(str, i, i)
    if ch == "[" then
      local gps_end = match_gps_tag(str, i)
      if gps_end then
        parts[#parts + 1], i = string.sub(str, i, gps_end), gps_end + 1
      else
        parts[#parts + 1], i = "(", i + 1
      end
    elseif ch == "]" then
      parts[#parts + 1], i = ")", i + 1
    else
      local next_br = string.find(str, "[%[%]]", i)
      if next_br then
        parts[#parts + 1], i = string.sub(str, i, next_br - 1), next_br
      else
        parts[#parts + 1] = string.sub(str, i)
        break
      end
    end
  end
  return table.concat(parts)
end

local function sanitize_message(raw, max_bytes)
  local norm = normalize_whitespace(raw)
  if norm == "" then return "" end
  return sanitize_rich_text((string.gsub(utf8_truncate(norm, max_bytes), "%s+$", "")))
end

local function parse_gps_pings(str)
  local pings = {}
  if type(str) ~= "string" or str == "" then return pings end
  local pos, len = 1, #str
  while pos <= len do
    local s = string.find(str, "[gps=", pos, true)
    if not s then break end
    local e, xn, yn, surf = match_gps_tag(str, s)
    if e then
      local entry = { x = util.round_num(xn, 3), y = util.round_num(yn, 3) }
      if surf then entry.surface = surf end
      pings[#pings + 1] = entry
      pos = e + 1
    else
      pos = s + 5
    end
  end
  return pings
end

function M.clear_bubble(rec)
  if type(rec) ~= "table" or rec.speech_bubble_id == nil then return end
  local ok, obj = pcall(rendering.get_object_by_id, rec.speech_bubble_id)
  if ok and obj and obj.valid then pcall(function() obj.destroy() end) end
  rec.speech_bubble_id = nil
end

local function draw_bubble(rec, char, clean_msg, scope, target_p, bubble_ticks)
  M.clear_bubble(rec)
  local bubble_text = clean_msg
  if #bubble_text > MAX_BUBBLE_BYTES then
    local cut = string.gsub(utf8_truncate(clean_msg, MAX_BUBBLE_BYTES - 3), "%s+$", "")
    bubble_text = sanitize_rich_text(cut) .. "..."
  end
  local params = {
    text = bubble_text, surface = char.surface,
    target = { entity = char, offset = BUBBLE_OFFSET },
    color = BUBBLE_COLOR, scale = BUBBLE_SCALE,
    alignment = "center", time_to_live = bubble_ticks
  }
  if scope == "player" then params.players = { target_p }
  elseif scope == "force" then params.forces = { char.force }
  end
  local ok_b, created = pcall(rendering.draw_text, params)
  if ok_b and created and created.valid then
    rec.speech_bubble_id = created.id
    return true, created.id
  end
  return false, nil
end

local function parse_say_args(rid, args)
  local raw_msg = args.message; if raw_msg == nil then raw_msg = args.text end
  if type(raw_msg) ~= "string" then return nil, bad_arg(rid, "message must be a non-empty string") end
  local clean_msg = sanitize_message(raw_msg, MAX_CHAT_BYTES)
  if clean_msg == "" then return nil, bad_arg(rid, "message must not be empty after trimming") end
  local scope = args.scope == nil and "force" or args.scope
  if scope ~= "force" and scope ~= "global" and scope ~= "player" then
    return nil, bad_arg(rid, "scope must be 'force', 'global', or 'player'")
  end
  local target_p = nil
  if scope == "player" then
    local tname = args.target_player; if tname == nil then tname = args.player end
    if type(tname) ~= "string" or tname == "" then return nil, bad_arg(rid, "target_player is required when scope='player'") end
    target_p = game.get_player(tname)
    if not (target_p and target_p.valid) then return nil, bad_arg(rid, "unknown or invalid target_player: " .. tname) end
  end
  if args.bubble ~= nil and type(args.bubble) ~= "boolean" then return nil, bad_arg(rid, "bubble must be a boolean") end
  local bubble_ticks = DEFAULT_BUBBLE_TICKS
  if args.bubble_ticks ~= nil then
    if type(args.bubble_ticks) ~= "number" then return nil, bad_arg(rid, "bubble_ticks must be an integer") end
    bubble_ticks = math.max(MIN_BUBBLE_TICKS, math.min(MAX_BUBBLE_TICKS, math.floor(args.bubble_ticks)))
  end
  return {
    clean_msg = clean_msg, scope = scope, target_p = target_p,
    want_bubble = args.bubble ~= false, bubble_ticks = bubble_ticks
  }, nil
end

function M.handle_say(rid, req, rec)
  local opt, err = parse_say_args(rid, type(req.args) == "table" and req.args or {})
  if err then return err end
  local col = type(rec.color) == "table" and rec.color or actor_markers.default_color(rec.actor_id)
  local display_name = actor_markers.resolve_display_name(rec)
  local label = actor_markers.format_label(rec)
  local formatted = label .. ": " .. opt.clean_msg
  local char = rec.character
  local char_alive = char ~= nil and char.valid
  if opt.scope == "force" then
    local force = (char_alive and char.force) or game.forces[rec.force or "player"]
    if not (force and force.valid) then return bad_arg(rid, "actor force is invalid") end
    force.print(formatted, { color = col })
  elseif opt.scope == "global" then
    game.print(formatted, { color = col })
  else
    opt.target_p.print(formatted, { color = col })
  end

  local bubble_shown, bubble_id = false, nil
  if opt.want_bubble and char_alive and rec.travel == nil then
    bubble_shown, bubble_id = draw_bubble(rec, char, opt.clean_msg, opt.scope, opt.target_p, opt.bubble_ticks)
  end
  local target_out = (opt.scope == "player" and opt.target_p) and opt.target_p.name or nil
  events.push_actor(rec.actor_id, "actor_said", {
    actor_id = rec.actor_id, display_name = display_name, label = label,
    scope = opt.scope, target_player = target_out,
    message = opt.clean_msg, bubble_shown = bubble_shown
  })
  return proto.make_ok(rid, {
    actor_id = rec.actor_id, display_name = display_name, label = label,
    scope = opt.scope, target_player = target_out,
    message = opt.clean_msg, bubble_shown = bubble_shown, bubble_id = bubble_id,
    bubble_ticks = bubble_shown and opt.bubble_ticks or 0, as_of_tick = game.tick
  })
end

function M.on_console_chat(event)
  if type(event) ~= "table" or type(event.message) ~= "string" then return end
  local p_idx = event.player_index
  local p = p_idx and game.get_player(p_idx) or nil
  local player_name, force_name, surface_name, pos = "server", "player", nil, nil
  if p and p.valid then
    player_name = p.name
    if p.force and p.force.valid then force_name = p.force.name end
    if p.character and p.character.valid then
      surface_name = p.character.surface and p.character.surface.name or nil
      pos = util.round_pos(p.character.position, 2)
    elseif p.surface and p.surface.valid then
      surface_name = p.surface.name
    end
  end
  local clean = utf8_truncate(event.message, MAX_INCOMING_BYTES)
  events.push_global(force_name, "player_chat", {
    player_index = p_idx, player = player_name, surface = surface_name,
    position = pos, message = clean, gps_pings = parse_gps_pings(clean)
  })
end

actor_markers.register_clear_hook(M.clear_bubble)

return M
