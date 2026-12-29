-- lib/util.lua: deterministic Lua 5.2 utilities and Factorio 2.1 compatibility helpers.
-- All iteration affecting simulation uses sorted_keys for multiplayer lockstep determinism.

local M = {}

local MOD_32 = 4294967296 -- 2^32, exact in IEEE 754 double (< 2^53)

--- Return sorted keys of a table for deterministic iteration across peers.
function M.sorted_keys(tbl)
  local keys = {}
  if type(tbl) ~= "table" then
    return keys
  end
  for k in pairs(tbl) do
    keys[#keys + 1] = k
  end
  table.sort(keys, function(a, b)
    local ta, tb = type(a), type(b)
    if ta ~= tb then
      return ta < tb
    end
    if ta == "number" or ta == "string" then
      return a < b
    end
    return tostring(a) < tostring(b)
  end)
  return keys
end

--- Round a numeric value to `decimals` places to prevent float JSON bloat.
function M.round_num(v, decimals)
  if type(v) ~= "number" then
    return v
  end
  local mult = 10 ^ (decimals or 3)
  if v >= 0 then
    return math.floor(v * mult + 0.5) / mult
  end
  return math.ceil(v * mult - 0.5) / mult
end

--- Normalize a Factorio position ({x, y} or {1, 2}) into a plain {x=..., y=...} table.
function M.pos_table(p)
  if type(p) ~= "table" then
    return nil
  end
  local x = p.x ~= nil and p.x or p[1]
  local y = p.y ~= nil and p.y or p[2]
  if type(x) ~= "number" or type(y) ~= "number" then
    return nil
  end
  return { x = x, y = y }
end

function M.round_pos(p, decimals)
  local n = M.pos_table(p)
  if not n then
    return nil
  end
  return { x = M.round_num(n.x, decimals or 3), y = M.round_num(n.y, decimals or 3) }
end

function M.distance_sq(a, b)
  local pa = M.pos_table(a)
  local pb = M.pos_table(b)
  if not pa or not pb then
    return math.huge
  end
  local dx = pa.x - pb.x
  local dy = pa.y - pb.y
  return dx * dx + dy * dy
end

function M.distance(a, b)
  return math.sqrt(M.distance_sq(a, b))
end

--- Normalize a bounding box into {left_top={x,y}, right_bottom={x,y}}.
function M.normalize_box(box)
  if type(box) ~= "table" then
    return nil
  end
  local lt = M.pos_table(box.left_top or box[1])
  local rb = M.pos_table(box.right_bottom or box[2])
  if not lt or not rb then
    return nil
  end
  return {
    left_top = { x = math.min(lt.x, rb.x), y = math.min(lt.y, rb.y) },
    right_bottom = { x = math.max(lt.x, rb.x), y = math.max(lt.y, rb.y) }
  }
end

function M.boxes_overlap(a, b)
  local ba = M.normalize_box(a)
  local bb = M.normalize_box(b)
  if not ba or not bb then
    return false
  end
  return ba.left_top.x < bb.right_bottom.x
    and ba.right_bottom.x > bb.left_top.x
    and ba.left_top.y < bb.right_bottom.y
    and ba.right_bottom.y > bb.left_top.y
end

function M.point_in_box(pt, box, pad)
  local p = M.pos_table(pt)
  local b = M.normalize_box(box)
  if not p or not b then
    return false
  end
  local margin = pad or 0
  return p.x >= b.left_top.x - margin
    and p.x <= b.right_bottom.x + margin
    and p.y >= b.left_top.y - margin
    and p.y <= b.right_bottom.y + margin
end

--- Distance from point `pt` to the nearest edge of bounding box `box` (0 if inside).
function M.distance_to_box(pt, box)
  local p = M.pos_table(pt)
  local b = M.normalize_box(box)
  if not p or not b then
    return math.huge
  end
  local cx = math.max(b.left_top.x, math.min(p.x, b.right_bottom.x))
  local cy = math.max(b.left_top.y, math.min(p.y, b.right_bottom.y))
  local dx = p.x - cx
  local dy = p.y - cy
  return math.sqrt(dx * dx + dy * dy)
end

-- Factorio 2.1 16-direction helpers (0..15; north=0, east=4, south=8, west=12).
local DIR_ORDER_8 = {
  "east", "southeast", "south", "southwest",
  "west", "northwest", "north", "northeast"
}

local DIR_NAMES_16 = {
  "north", "northnortheast", "northeast", "eastnortheast",
  "east", "eastsoutheast", "southeast", "southsoutheast",
  "south", "southsouthwest", "southwest", "westsouthwest",
  "west", "westnorthwest", "northwest", "northnorthwest"
}

function M.parse_direction(val)
  if val == nil then
    return defines.direction.north
  end
  if type(val) == "number" then
    local n = math.floor(val) % 16
    if n < 0 then
      n = n + 16
    end
    return n
  end
  if type(val) == "string" then
    local key = string.lower(val)
    local d = defines.direction[key]
    if d ~= nil then
      return d
    end
  end
  return nil
end

function M.direction_name(dir)
  if type(dir) ~= "number" then
    return "north"
  end
  local idx = (math.floor(dir) % 16) + 1
  return DIR_NAMES_16[idx] or "north"
end

--- Compute 8-way walking direction from `from` to `to` using Factorio 2.1 defines.direction.
function M.direction_to(from, to)
  local pf = M.pos_table(from)
  local pt = M.pos_table(to)
  if not pf or not pt then
    return defines.direction.north
  end
  local dx = pt.x - pf.x
  local dy = pt.y - pf.y
  if dx == 0 and dy == 0 then
    return defines.direction.north
  end
  local angle = math.atan2(dy, dx)
  local octant = math.floor((angle / (math.pi / 4)) + 0.5) % 8
  if octant < 0 then
    octant = octant + 8
  end
  local name = DIR_ORDER_8[octant + 1]
  return defines.direction[name]
end

--- Unit step vector for cardinal/diagonal directions (used by line placement).
function M.direction_vector(dir)
  local d = M.parse_direction(dir) or defines.direction.north
  local angle = (d - 4) * (math.pi / 8)
  local vx = math.cos(angle)
  local vy = math.sin(angle)
  if math.abs(vx) < 1e-6 then vx = 0 end
  if math.abs(vy) < 1e-6 then vy = 0 end
  return { x = vx, y = vy }
end

--- UTF-8 safe byte slicing: never splits a multi-byte UTF-8 sequence.
-- Continuation bytes have bit pattern 10xxxxxx (128..191).
function M.utf8_slice_bytes(str, start_byte, max_bytes)
  local len = #str
  if start_byte > len or max_bytes <= 0 then
    return "", start_byte
  end
  local stop_byte = math.min(len, start_byte + max_bytes - 1)
  if stop_byte < len then
    -- While the byte immediately after stop_byte is a UTF-8 continuation byte (0x80..0xBF),
    -- back up stop_byte so we end right before the start of that multi-byte codepoint.
    local next_b = string.byte(str, stop_byte + 1)
    while stop_byte >= start_byte and next_b ~= nil and next_b >= 128 and next_b <= 191 do
      stop_byte = stop_byte - 1
      next_b = string.byte(str, stop_byte + 1)
    end
    -- Guard against degenerate max_bytes smaller than a single 4-byte character:
    -- advance to the end of the single codepoint so progress is guaranteed.
    if stop_byte < start_byte then
      stop_byte = start_byte
      local after = string.byte(str, stop_byte + 1)
      while stop_byte < len and after ~= nil and after >= 128 and after <= 191 do
        stop_byte = stop_byte + 1
        after = string.byte(str, stop_byte + 1)
      end
    end
  end
  return string.sub(str, start_byte, stop_byte), stop_byte + 1
end

--- Split a UTF-8 string into chunks <= max_bytes without breaking multi-byte characters.
function M.utf8_chunk_split(str, max_bytes)
  local chunks = {}
  if type(str) ~= "string" then
    return chunks
  end
  if #str == 0 then
    chunks[1] = ""
    return chunks
  end
  local limit = math.max(4, math.floor(max_bytes or 16384))
  local pos = 1
  local len = #str
  while pos <= len do
    local piece, next_pos = M.utf8_slice_bytes(str, pos, limit)
    chunks[#chunks + 1] = piece
    pos = next_pos
  end
  return chunks
end

--- Deterministic canonical serializer for payload hashing (sorted object keys).
local function encode_canonical(val, depth)
  if depth > 32 then
    return '"<depth>"'
  end
  local tv = type(val)
  if val == nil then
    return "null"
  elseif tv == "boolean" then
    return val and "true" or "false"
  elseif tv == "number" then
    return string.format("%.12g", val)
  elseif tv == "string" then
    return string.format("%q", val)
  elseif tv == "table" then
    -- Detect dense 1..n array vs map deterministically.
    local max_i, count = 0, 0
    local is_array = true
    for k in pairs(val) do
      count = count + 1
      if type(k) == "number" and k >= 1 and k == math.floor(k) then
        if k > max_i then max_i = k end
      else
        is_array = false
      end
    end
    if is_array and count > 0 and max_i == count then
      local parts = {}
      for i = 1, max_i do
        parts[i] = encode_canonical(val[i], depth + 1)
      end
      return "[" .. table.concat(parts, ",") .. "]"
    end
    local keys = M.sorted_keys(val)
    local parts = {}
    for i = 1, #keys do
      local k = keys[i]
      parts[i] = string.format("%q:%s", tostring(k), encode_canonical(val[k], depth + 1))
    end
    return "{" .. table.concat(parts, ",") .. "}"
  end
  return string.format("%q", tostring(val))
end

function M.canonical_json(val)
  return encode_canonical(val, 0)
end

--- Pure Lua 5.2 deterministic 64-bit hex hash (dual 32-bit mixers, exact in IEEE-754 double).
function M.hash_string(str)
  local s = type(str) == "string" and str or tostring(str)
  local h1 = 2166136261
  local h2 = 33554467
  local bxor = bit32.bxor
  for i = 1, #s do
    local b = string.byte(s, i)
    -- 2^32 * 65599 < 2^48 < 2^53: exact integer arithmetic in Lua 5.2 doubles.
    h1 = (bxor(h1, b) * 65599) % MOD_32
    h2 = (bxor(h2, b + i) * 131 + 17) % MOD_32
  end
  return string.format("%08x%08x", h1, h2)
end

--- Factorio 2.1 safe JSON encode/decode wrappers.
function M.safe_json_encode(tbl)
  local ok, res = pcall(helpers.table_to_json, tbl)
  if ok and type(res) == "string" then
    return res, nil
  end
  return nil, tostring(res)
end

function M.safe_json_decode(raw)
  if type(raw) ~= "string" or raw == "" then
    return nil, "empty JSON string"
  end
  local ok, res = pcall(helpers.json_to_table, raw)
  if ok and res ~= nil then
    return res, nil
  end
  return nil, tostring(res)
end

--- Factorio 2.1 product amount helper (prefers native get_product_amount).
function M.get_product_amount(recipe_proto, product_index, productivity)
  if not recipe_proto then
    return 0
  end
  local ok_method, method = pcall(function() return recipe_proto.get_product_amount end)
  if ok_method and type(method) == "function" then
    local ok_val, amt = pcall(method, product_index, productivity or 0)
    if ok_val and type(amt) == "number" then
      return amt
    end
  end
  local products = recipe_proto.products
  local p = products and products[product_index]
  if not p then
    return 0
  end
  local base = p.amount or (((p.amount_min or 0) + (p.amount_max or 0)) / 2)
  local prob = p.probability
  if p.independent_probability ~= nil or p.shared_probability ~= nil then
    local ind = p.independent_probability or 1
    local sh = p.shared_probability and (p.shared_probability.max - p.shared_probability.min) or 1
    prob = ind * sh
  end
  return base * (prob or 1)
end

--- Factorio 2.1 recipe categories helper (2.1 removed recipe.category in favor of categories).
function M.get_recipe_categories(recipe_proto)
  local out = {}
  if not recipe_proto then
    return out
  end
  local ok_cats, cats = pcall(function() return recipe_proto.categories end)
  if ok_cats and type(cats) == "table" then
    for k, v in pairs(cats) do
      if type(k) == "string" and v then
        out[k] = true
      elseif type(v) == "string" then
        out[v] = true
      end
    end
    return out
  end
  local ok_cat, cat = pcall(function() return recipe_proto.category end)
  if ok_cat and type(cat) == "string" then
    out[cat] = true
  end
  return out
end

--- Resolve the item name required to place an entity prototype.
function M.get_entity_item_to_place(entity_name)
  local proto = prototypes.entity[entity_name]
  if not proto then
    return nil, nil
  end
  local items = proto.items_to_place_this
  if type(items) == "table" and items[1] then
    local first = items[1]
    if type(first) == "string" then
      return first, 1
    end
    if type(first) == "table" and first.name then
      return first.name, first.count or 1
    end
  end
  return nil, nil
end

return M
