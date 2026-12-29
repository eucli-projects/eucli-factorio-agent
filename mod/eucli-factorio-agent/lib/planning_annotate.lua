-- lib/planning_annotate.lua: entity-mounted or world-coordinate visual overlay
-- annotations (rendering.draw_circle / draw_rectangle / draw_text) with auto-TTL
-- and tag-based cleanup for human-AI collaboration.

local util = require("lib.util")
local proto = require("lib.protocol")

local M = {}

local DEFAULT_ANNOTATE_TTL = 1800

local COLOR_PRESETS = {
  yellow = { r = 1.0, g = 0.9, b = 0.2, a = 0.9 },
  red = { r = 1.0, g = 0.25, b = 0.25, a = 0.9 },
  green = { r = 0.25, g = 0.95, b = 0.35, a = 0.9 },
  blue = { r = 0.3, g = 0.65, b = 1.0, a = 0.9 },
  cyan = { r = 0.2, g = 0.95, b = 0.95, a = 0.9 },
  orange = { r = 1.0, g = 0.55, b = 0.15, a = 0.9 },
  white = { r = 1.0, g = 1.0, b = 1.0, a = 0.9 }
}

function M.ensure_storage()
  storage.annotations = storage.annotations or { by_tag = {} }
  storage.annotations.by_tag = storage.annotations.by_tag or {}
end

local function resolve_color(val)
  if type(val) == "string" and COLOR_PRESETS[val] then
    return COLOR_PRESETS[val]
  end
  if type(val) == "table" and type(val.r) == "number" then
    return { r = val.r, g = val.g or 0.8, b = val.b or 0.2, a = val.a or 0.9 }
  end
  return COLOR_PRESETS.yellow
end

local function destroy_tag_entries(entries)
  local cleared = 0
  for i = 1, #(entries or {}) do
    local rec = entries[i]
    local obj = rec and rec.id and rendering.get_object_by_id(rec.id)
    if obj and obj.valid then
      obj.destroy()
      cleared = cleared + 1
    end
  end
  return cleared
end

function M.gc_annotations(tick)
  M.ensure_storage()
  local by_tag = storage.annotations.by_tag
  for _, tag in ipairs(util.sorted_keys(by_tag)) do
    local list = by_tag[tag]
    local kept = {}
    for i = 1, #list do
      local rec = list[i]
      local obj = rec and rec.id and rendering.get_object_by_id(rec.id)
      if obj and obj.valid and tick < (rec.expires_tick or 0) then
        kept[#kept + 1] = rec
      elseif obj and obj.valid then
        obj.destroy()
      end
    end
    if #kept > 0 then by_tag[tag] = kept else by_tag[tag] = nil end
  end
end

function M.handle_world_annotate(rid, req, resolve_sf_fn)
  M.ensure_storage()
  local args = type(req.args) == "table" and req.args or {}
  local op = type(args.op) == "string" and args.op or "add"
  if args.clear == true then
    op = "clear"
  elseif op == "annotate" then
    op = "add"
  end
  local by_tag = storage.annotations.by_tag

  if op == "clear" then
    local cleared = 0
    if args.all == true then
      for _, tag in ipairs(util.sorted_keys(by_tag)) do
        cleared = cleared + destroy_tag_entries(by_tag[tag])
        by_tag[tag] = nil
      end
      return proto.make_ok(rid, { op = "clear", all = true, cleared = cleared })
    end
    local tag = type(args.tag) == "string" and args.tag ~= "" and args.tag or nil
    if not tag then
      return proto.make_err(rid, "INVALID_ARGUMENT", "world_annotate clear requires tag or all=true", "not_happened", false)
    end
    cleared = destroy_tag_entries(by_tag[tag])
    by_tag[tag] = nil
    return proto.make_ok(rid, { op = "clear", tag = tag, cleared = cleared })
  elseif op == "list" then
    M.gc_annotations(game.tick)
    local tags, total = {}, 0
    for _, tag in ipairs(util.sorted_keys(by_tag)) do
      tags[tag] = #by_tag[tag]
      total = total + #by_tag[tag]
    end
    return proto.make_ok(rid, { op = "list", total = total, tags = tags })
  elseif op ~= "add" then
    return proto.make_err(rid, "INVALID_ARGUMENT", "unsupported world_annotate op: " .. tostring(op), "not_happened", false)
  end

  local surface, force = resolve_sf_fn(req, args)
  if not (surface and surface.valid) then
    return proto.make_err(rid, "INVALID_ARGUMENT", "unknown or invalid surface", "not_happened", false)
  end
  local tag = type(args.tag) == "string" and args.tag ~= "" and args.tag or "default"
  local ttl = math.max(60, math.min(36000, math.floor(args.ttl_ticks or DEFAULT_ANNOTATE_TTL)))
  local color = resolve_color(args.color)
  local shape = type(args.shape) == "string" and args.shape or (args.area and "rectangle" or "circle")
  local target_ent = nil
  if type(args.target_unit_number) == "number" then
    local center = util.pos_table(args.position) or { x = 0, y = 0 }
    local hits = surface.find_entities_filtered({ position = center, radius = 96 })
    for i = 1, #hits do
      if hits[i].valid and hits[i].unit_number == args.target_unit_number then
        target_ent = hits[i]
        break
      end
    end
    if not target_ent then
      return proto.make_err(rid, "INVALID_ARGUMENT", "target_unit_number not found for annotation", "not_happened", false)
    end
  end

  local ids = {}
  local bucket = by_tag[tag]
  if not bucket then
    bucket = {}
    by_tag[tag] = bucket
  end
  local expires_tick = game.tick + ttl
  local text_target = nil

  if shape == "rectangle" then
    local box = util.normalize_box(args.area)
    if not box then
      local p = (target_ent and util.pos_table(target_ent.position)) or util.pos_table(args.position)
      if not p then
        return proto.make_err(rid, "INVALID_ARGUMENT", "rectangle annotation requires area or position", "not_happened", false)
      end
      local r = math.max(0.5, math.min(32, type(args.radius) == "number" and args.radius or 2))
      box = { left_top = { x = p.x - r, y = p.y - r }, right_bottom = { x = p.x + r, y = p.y + r } }
    end
    local ro = rendering.draw_rectangle({
      color = color,
      width = math.max(1, math.min(8, args.width or 2)),
      filled = args.filled == true,
      left_top = box.left_top,
      right_bottom = box.right_bottom,
      surface = surface,
      forces = force and { force } or nil,
      time_to_live = ttl
    })
    ids[#ids + 1] = ro.id
    bucket[#bucket + 1] = { id = ro.id, surface = surface.name, expires_tick = expires_tick }
    text_target = { x = (box.left_top.x + box.right_bottom.x) / 2, y = box.left_top.y - 0.6 }
  else
    local pos = util.pos_table(args.position)
    if not target_ent and not pos then
      return proto.make_err(rid, "INVALID_ARGUMENT", "circle annotation requires target_unit_number or position", "not_happened", false)
    end
    local ro = rendering.draw_circle({
      color = color,
      radius = math.max(0.3, math.min(32, type(args.radius) == "number" and args.radius or 1.2)),
      width = math.max(1, math.min(8, args.width or 2)),
      filled = args.filled == true,
      target = target_ent or pos,
      surface = surface,
      forces = force and { force } or nil,
      time_to_live = ttl
    })
    ids[#ids + 1] = ro.id
    bucket[#bucket + 1] = { id = ro.id, surface = surface.name, expires_tick = expires_tick }
    text_target = target_ent and { entity = target_ent, offset = { 0, -1.4 } } or { x = pos.x, y = pos.y - 1.4 }
  end

  if type(args.text) == "string" and args.text ~= "" then
    local tro = rendering.draw_text({
      text = args.text,
      surface = surface,
      target = text_target,
      color = color,
      scale = math.max(0.5, math.min(3, args.scale or 1.0)),
      alignment = "center",
      forces = force and { force } or nil,
      time_to_live = ttl
    })
    ids[#ids + 1] = tro.id
    bucket[#bucket + 1] = { id = tro.id, surface = surface.name, expires_tick = expires_tick }
  end

  return proto.make_ok(rid, {
    op = "add",
    tag = tag,
    shape = shape,
    entity_mounted = target_ent ~= nil,
    ids = ids,
    count = #ids,
    expires_tick = expires_tick,
    as_of_tick = game.tick
  })
end

return M
