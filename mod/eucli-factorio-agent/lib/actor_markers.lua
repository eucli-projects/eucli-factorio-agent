-- lib/actor_markers.lua: pure-native Factorio 2.1 visual identity for AI actors.
-- Assigns deterministic suit colors, entity-mounted floating world nameplates
-- (rendering.draw_text), and native map/minimap chart tags (force.add_chart_tag)
-- with lazy headless-safe creation and zero-leak cleanup on death/flight/destroy.

local util = require("lib.util")

local M = {}

local clear_hooks = {}

function M.register_clear_hook(fn)
  if type(fn) == "function" then
    clear_hooks[#clear_hooks + 1] = fn
  end
end

local NAMEPLATE_OFFSET = { 0, -2.1 }
local NAMEPLATE_SCALE = 1.15
local TAG_MOVE_THRESHOLD = 1.5
local TAG_SNAP_TOLERANCE = 0.5
local COLOR_EPS = 0.02
local MAX_DISPLAY_NAME_BYTES = 48

local PALETTE = {
  { name = "cyan",    r = 0.15, g = 0.90, b = 0.95, a = 1.0 },
  { name = "emerald", r = 0.20, g = 0.90, b = 0.45, a = 1.0 },
  { name = "amber",   r = 1.00, g = 0.72, b = 0.15, a = 1.0 },
  { name = "magenta", r = 0.95, g = 0.30, b = 0.85, a = 1.0 },
  { name = "sky",     r = 0.35, g = 0.65, b = 1.00, a = 1.0 },
  { name = "coral",   r = 1.00, g = 0.42, b = 0.35, a = 1.0 },
  { name = "lime",    r = 0.65, g = 0.95, b = 0.20, a = 1.0 },
  { name = "violet",  r = 0.68, g = 0.45, b = 1.00, a = 1.0 }
}

local PALETTE_BY_NAME = {}
local PALETTE_NAMES = {}
for i = 1, #PALETTE do
  PALETTE_BY_NAME[PALETTE[i].name] = PALETTE[i]
  PALETTE_NAMES[i] = PALETTE[i].name
end
local VALID_COLORS_HINT = table.concat(PALETTE_NAMES, "|")

local function is_finite_number(v)
  return type(v) == "number" and v == v and v ~= math.huge and v ~= -math.huge
end

local function trim_whitespace(raw)
  if type(raw) ~= "string" then return "" end
  return (string.gsub(string.gsub(raw, "^%s+", ""), "%s+$", ""))
end

local function utf8_truncate_bytes(str, max_bytes)
  if type(str) ~= "string" or max_bytes <= 0 then return "" end
  local len = #str
  if len <= max_bytes then return str end
  local i, last_ok = 1, 0
  while i <= len do
    local b = string.byte(str, i)
    local clen = (b >= 240 and b < 248 and 4)
      or (b >= 224 and b < 240 and 3)
      or (b >= 192 and b < 224 and 2) or 1
    if (i + clen - 1) > max_bytes or (i + clen - 1) > len then break end
    last_ok = i + clen - 1
    i = i + clen
  end
  return string.sub(str, 1, last_ok)
end

local function clamp01(v)
  if v < 0 then return 0 end
  if v > 1 then return 1 end
  return util.round_num(v, 3)
end

local function copy_color(c)
  if type(c) ~= "table" then return nil end
  return { r = c.r, g = c.g, b = c.b, a = c.a ~= nil and c.a or 1.0 }
end

local function colors_close(a, b)
  if type(a) ~= "table" or type(b) ~= "table" then return false end
  return math.abs((a.r or 0) - (b.r or 0)) <= COLOR_EPS
    and math.abs((a.g or 0) - (b.g or 0)) <= COLOR_EPS
    and math.abs((a.b or 0) - (b.b or 0)) <= COLOR_EPS
end

function M.sanitize_display_name(raw)
  if type(raw) ~= "string" then return "" end
  local collapsed = string.gsub(raw, "[\r\n\t]+", " ")
  local no_ctrl = string.gsub(collapsed, "[%z\1-\31\127]", "")
  local trimmed = trim_whitespace(no_ctrl)
  if trimmed == "" then return "" end
  local safe = string.gsub(string.gsub(trimmed, "%[", "("), "%]", ")")
  local cut = utf8_truncate_bytes(safe, MAX_DISPLAY_NAME_BYTES)
  return (string.gsub(cut, "%s+$", ""))
end

function M.resolve_display_name(rec)
  if type(rec) ~= "table" then return "" end
  if type(rec.display_name) == "string" and rec.display_name ~= "" then
    return rec.display_name
  end
  return tostring(rec.actor_id or "")
end

function M.show_ai_tag(rec)
  if type(rec) ~= "table" then return true end
  return rec.show_ai_tag ~= false
end

function M.format_label(rec)
  local name = M.resolve_display_name(rec)
  if M.show_ai_tag(rec) then
    return "[AI] " .. name
  end
  return name
end

function M.default_color(actor_id)
  local h = util.hash_string(tostring(actor_id or "actor"))
  local n = tonumber(string.sub(h, 1, 8), 16) or 0
  return copy_color(PALETTE[(n % #PALETTE) + 1])
end

function M.resolve_color(color_arg)
  if type(color_arg) == "string" then
    return copy_color(PALETTE_BY_NAME[string.lower(trim_whitespace(color_arg))])
  end
  if type(color_arg) == "table" and is_finite_number(color_arg.r)
    and is_finite_number(color_arg.g) and is_finite_number(color_arg.b) then
    if color_arg.r < 0 or color_arg.g < 0 or color_arg.b < 0
      or color_arg.r > 255 or color_arg.g > 255 or color_arg.b > 255 then
      return nil
    end
    if color_arg.a ~= nil then
      if not is_finite_number(color_arg.a) or color_arg.a < 0 or color_arg.a > 255 then
        return nil
      end
    end
    local scale = (color_arg.r > 1 or color_arg.g > 1 or color_arg.b > 1) and 255 or 1
    local raw_a = color_arg.a ~= nil and color_arg.a or scale
    return {
      r = clamp01(color_arg.r / scale),
      g = clamp01(color_arg.g / scale),
      b = clamp01(color_arg.b / scale),
      a = clamp01(raw_a > 1 and (raw_a / 255) or raw_a)
    }
  end
  return nil
end

function M.validate_profile_args(args, require_any)
  args = type(args) == "table" and args or {}
  local patch = {}
  local any_field = false

  if args.display_name ~= nil then
    if type(args.display_name) ~= "string" then
      return nil, "INVALID_ARGUMENT", "display_name must be a string"
    end
    any_field = true
    if args.display_name == "" then
      patch.clear_display_name = true
    else
      local clean = M.sanitize_display_name(args.display_name)
      if clean == "" then
        return nil, "INVALID_ARGUMENT", "display_name must not be empty after trimming"
      end
      patch.display_name = clean
    end
  end

  if args.clear_display_name ~= nil then
    if type(args.clear_display_name) ~= "boolean" then
      return nil, "INVALID_ARGUMENT", "clear_display_name must be a boolean"
    end
    any_field = true
    if args.clear_display_name == true then
      if patch.display_name ~= nil then
        return nil, "INVALID_ARGUMENT", "display_name and clear_display_name cannot both be set"
      end
      patch.clear_display_name = true
    end
  end

  if args.color ~= nil then
    any_field = true
    local resolved = M.resolve_color(args.color)
    if not resolved then
      return nil, "INVALID_ARGUMENT", "invalid color: expected one of " .. VALID_COLORS_HINT .. " or {r,g,b[,a]}"
    end
    patch.color = resolved
  end

  if args.show_ai_tag ~= nil then
    if type(args.show_ai_tag) ~= "boolean" then
      return nil, "INVALID_ARGUMENT", "show_ai_tag must be a boolean"
    end
    any_field = true
    patch.show_ai_tag = args.show_ai_tag
  end

  if require_any == true and not any_field then
    return nil, "INVALID_ARGUMENT", "set_profile requires at least one of: display_name, clear_display_name, color, show_ai_tag"
  end
  return patch, nil, nil
end

function M.apply_profile(rec, args, require_any)
  if type(rec) ~= "table" then
    return false, "INVALID_ARGUMENT", "actor record is invalid"
  end
  local patch, err_code, err_msg = M.validate_profile_args(args, require_any)
  if err_msg then
    return false, err_code, err_msg
  end
  if patch.clear_display_name then
    rec.display_name = nil
  elseif patch.display_name ~= nil then
    rec.display_name = patch.display_name
  end
  if patch.color ~= nil then
    rec.color = copy_color(patch.color)
  end
  if patch.show_ai_tag ~= nil then
    rec.show_ai_tag = patch.show_ai_tag
  end
  return true, nil, nil
end

local function get_valid_text_obj(markers)
  local tid = type(markers) == "table" and markers.text_id or nil
  if not tid then return nil end
  local ok, obj = pcall(rendering.get_object_by_id, tid)
  return (ok and obj and obj.valid) and obj or nil
end

local function get_valid_chart_tag(markers)
  local tag = type(markers) == "table" and markers.chart_tag or nil
  if tag == nil then return nil end
  local ok, valid = pcall(function() return tag.valid end)
  return (ok and valid == true) and tag or nil
end

local function create_chart_tag(char, label)
  local p = char.position
  local pos = { x = p.x, y = p.y }
  local ok, tag = pcall(char.force.add_chart_tag, char.surface, {
    position = pos, text = label, icon = { type = "entity", name = "character" }
  })
  if ok and tag and tag.valid then return tag end
  local ok2, tag2 = pcall(char.force.add_chart_tag, char.surface, {
    position = pos, text = label
  })
  return (ok2 and tag2 and tag2.valid) and tag2 or nil
end

local function ensure_nameplate(rec, char, label)
  local m = rec.markers
  local obj = get_valid_text_obj(m)
  local ok_s, same_surf = false, false
  if obj then ok_s, same_surf = pcall(function() return obj.surface == char.surface end) end
  local valid_match = obj ~= nil and ok_s and same_surf
    and m.surface == char.surface.name and m.unit_number == char.unit_number

  if valid_match then
    if m.label ~= label then
      local ok_txt = pcall(function() obj.text = label end)
      local ok_rd, cur_txt = pcall(function() return obj.text end)
      if ok_txt and ok_rd and cur_txt == label then
        m.label = label
      else
        valid_match = false
      end
    end
    if valid_match and not colors_close(m.color, rec.color) then
      local ok_col = pcall(function() obj.color = rec.color end)
      if ok_col then
        m.color = copy_color(rec.color)
      else
        valid_match = false
      end
    end
    if valid_match then
      return
    end
  end
  if obj then pcall(function() obj.destroy() end) end
  m.text_id = nil
  m.label = nil
  local ok, created = pcall(rendering.draw_text, {
    text = label, surface = char.surface,
    target = { entity = char, offset = NAMEPLATE_OFFSET },
    color = rec.color, scale = NAMEPLATE_SCALE,
    alignment = "center", forces = { char.force }
  })
  if ok and created and created.valid then
    m.text_id = created.id
    m.surface = char.surface.name
    m.unit_number = char.unit_number
    m.color = copy_color(rec.color)
    m.label = label
  end
end

local function ensure_chart_tag(rec, char, label)
  local m = rec.markers
  local tag = get_valid_chart_tag(m)
  if tag then
    local ok_same, same = pcall(function() return tag.surface == char.surface and tag.force == char.force end)
    if not (ok_same and same) then
      pcall(function() tag.destroy() end)
      tag, m.chart_tag = nil, nil
    end
  else
    m.chart_tag = nil
  end

  local p = char.position
  local cpos = { x = math.floor(p.x / 32), y = math.floor(p.y / 32) }
  local ok_ch, charted = pcall(char.force.is_chunk_charted, char.surface, cpos)
  if not (ok_ch and charted == true) then return end

  if not tag then
    m.chart_tag = create_chart_tag(char, label)
    return
  end
  local ok_t, cur_text = pcall(function() return tag.text end)
  if not (ok_t and cur_text == label) then
    local ok_set = pcall(function() tag.text = label end)
    local ok_chk, after_text = pcall(function() return tag.text end)
    if not (ok_set and ok_chk and after_text == label) then
      if tag.valid then pcall(function() tag.destroy() end) end
      m.chart_tag = create_chart_tag(char, label)
      return
    end
  end
  if util.distance(tag.position, p) >= TAG_MOVE_THRESHOLD then
    local ok_mv = pcall(function() tag.position = { x = p.x, y = p.y } end)
    local moved_ok = ok_mv and tag.valid and util.distance(tag.position, p) < TAG_SNAP_TOLERANCE
    if not moved_ok then
      if tag.valid then pcall(function() tag.destroy() end) end
      m.chart_tag = create_chart_tag(char, label)
    end
  end
end

function M.clear_actor(rec)
  if type(rec) ~= "table" then return end
  local m = rec.markers
  if type(m) == "table" then
    local obj = get_valid_text_obj(m)
    if obj then pcall(function() obj.destroy() end) end
    local tag = get_valid_chart_tag(m)
    if tag then pcall(function() tag.destroy() end) end
  end
  rec.markers = nil
  for i = 1, #clear_hooks do
    pcall(clear_hooks[i], rec)
  end
end

function M.sync_actor(rec, _tick)
  if type(rec) ~= "table" then return end
  local char = rec.character
  if rec.travel ~= nil or not (char and char.valid) then
    M.clear_actor(rec)
    return
  end
  if type(rec.color) ~= "table" then rec.color = M.default_color(rec.actor_id) end
  local ok_col, cur_col = pcall(function() return char.color end)
  if not (ok_col and colors_close(cur_col, rec.color)) then
    pcall(function() char.color = rec.color end)
  end
  rec.markers = rec.markers or {}
  local label = M.format_label(rec)
  ensure_nameplate(rec, char, label)
  ensure_chart_tag(rec, char, label)
end

function M.attach_actor(rec, color_arg)
  if type(rec) ~= "table" then return end
  if color_arg ~= nil then
    local resolved = M.resolve_color(color_arg)
    if resolved then rec.color = resolved end
  end
  if type(rec.color) ~= "table" then rec.color = M.default_color(rec.actor_id) end
  if rec.character and rec.character.valid then
    pcall(function() rec.character.color = rec.color end)
  end
  M.sync_actor(rec, game and game.tick or 0)
end

function M.status(rec)
  if type(rec) ~= "table" then
    return {
      display_name = nil,
      label = nil,
      show_ai_tag = true,
      color = nil,
      has_nameplate = false,
      has_chart_tag = false
    }
  end
  local m = rec.markers
  local col = type(rec.color) == "table" and copy_color(rec.color) or M.default_color(rec.actor_id)
  return {
    display_name = M.resolve_display_name(rec),
    label = M.format_label(rec),
    show_ai_tag = M.show_ai_tag(rec),
    color = col,
    has_nameplate = get_valid_text_obj(m) ~= nil,
    has_chart_tag = get_valid_chart_tag(m) ~= nil
  }
end

return M
