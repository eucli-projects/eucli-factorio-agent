-- lib/protocol.lua: EUCLI_RPC framing, structured error/ok envelopes,
-- 256-entry / 8 MiB rid idempotency cache, and UTF-8 safe bidirectional chunking
-- aligned with Go internal/rcon/chunking.go (chunk_id, index, total, total_bytes, mode).

local util = require("lib.util")

local M = {}

M.PROTOCOL_VERSION = 1
M.MOD_VERSION = "0.1.0"
M.RESPONSE_PREFIX = "EUCLI_RPC:"
M.AUTO_CHUNK_THRESHOLD_BYTES = 48 * 1024

local IDEMPOTENCY_MAX_ENTRIES = 256
local IDEMPOTENCY_MAX_BYTES = 8 * 1024 * 1024
local CHUNK_TTL_TICKS = 7200
local DEFAULT_CHUNK_SIZE = 16384
local MAX_CHUNK_TOTAL_BYTES = 4 * 1024 * 1024

local VALID_EFFECTS = {
  not_happened = true,
  unknown = true,
  partial = true
}

function M.ensure_storage()
  storage.protocol_version = M.PROTOCOL_VERSION
  storage.idempotency = storage.idempotency or {
    entries = {},
    order = {},
    total_bytes = 0
  }
  storage.chunks_in = storage.chunks_in or {}
  storage.chunks_out = storage.chunks_out or {}
  storage.chunk_seq = storage.chunk_seq or 0
end

function M.make_ok(rid, data)
  return {
    v = M.PROTOCOL_VERSION,
    rid = rid or "",
    ok = true,
    tick = game and game.tick or 0,
    data = data or {}
  }
end

function M.make_err(rid, code, message, effect, retriable, details, hint)
  local eff = VALID_EFFECTS[effect] and effect or "not_happened"
  local err_obj = {
    code = code or "INTERNAL_ERROR",
    message = message or "unknown error",
    effect = eff,
    retriable = retriable == true
  }
  if details ~= nil then
    err_obj.details = details
  end
  if hint ~= nil and hint ~= "" then
    err_obj.hint = hint
  end
  return {
    v = M.PROTOCOL_VERSION,
    rid = rid or "",
    ok = false,
    tick = game and game.tick or 0,
    error = err_obj
  }
end

function M.frame_response(resp)
  local rid = type(resp) == "table" and type(resp.rid) == "string" and resp.rid or ""
  local encoded, err = util.safe_json_encode(resp)
  if not encoded then
    local fallback = {
      v = M.PROTOCOL_VERSION,
      rid = rid,
      ok = false,
      tick = game and game.tick or 0,
      error = {
        code = "INTERNAL_ERROR",
        message = "failed to encode response JSON: " .. tostring(err),
        effect = "unknown",
        retriable = false
      }
    }
    encoded = helpers.table_to_json(fallback)
  end
  return M.RESPONSE_PREFIX .. rid .. ":" .. encoded
end

--- Compute deterministic payload hash for idempotency clash detection.
function M.payload_hash(req)
  local canonical = util.canonical_json({
    action = req.action or "",
    actor_id = req.actor_id or "",
    epoch = req.epoch or 0,
    args = req.args or {}
  })
  return util.hash_string(canonical)
end

--- Read-only lookup of a cached response by rid (for WAL reconciliation).
function M.idempotency_get(rid)
  M.ensure_storage()
  if type(rid) ~= "string" or rid == "" then
    return nil
  end
  local entry = storage.idempotency.entries[rid]
  if not entry then
    return nil
  end
  local decoded = util.safe_json_decode(entry.response_json)
  return type(decoded) == "table" and decoded or nil
end

--- Look up `rid` in the idempotency cache with payload hash validation.
function M.idempotency_lookup(rid, p_hash)
  M.ensure_storage()
  local entry = storage.idempotency.entries[rid]
  if not entry then
    return nil, nil
  end
  if entry.hash ~= p_hash then
    return nil, M.make_err(
      rid,
      "IDEMPOTENCY_CLASH",
      "rid already used with a different request payload",
      "not_happened",
      false,
      { rid = rid, expected_hash = entry.hash, got_hash = p_hash },
      "generate a fresh unique rid for every distinct request"
    )
  end
  local decoded, dec_err = util.safe_json_decode(entry.response_json)
  if not decoded then
    return nil, M.make_err(rid, "INTERNAL_ERROR", "corrupt idempotency cache entry: " .. tostring(dec_err), "unknown", false)
  end
  return decoded, nil
end

local function evict_oldest_idempotency()
  local idem = storage.idempotency
  while #idem.order > 0 and (#idem.order > IDEMPOTENCY_MAX_ENTRIES or idem.total_bytes > IDEMPOTENCY_MAX_BYTES) do
    local oldest_rid = table.remove(idem.order, 1)
    local old = idem.entries[oldest_rid]
    if old then
      idem.total_bytes = math.max(0, idem.total_bytes - (old.bytes or 0))
      idem.entries[oldest_rid] = nil
    end
  end
end

function M.idempotency_store(rid, p_hash, resp)
  M.ensure_storage()
  if type(rid) ~= "string" or rid == "" then
    return
  end
  local encoded = util.safe_json_encode(resp)
  if not encoded then
    return
  end
  local size = #encoded
  if size > IDEMPOTENCY_MAX_BYTES then
    return
  end
  local idem = storage.idempotency
  if idem.entries[rid] then
    return
  end
  idem.entries[rid] = {
    hash = p_hash,
    response_json = encoded,
    bytes = size,
    tick = game and game.tick or 0
  }
  idem.order[#idem.order + 1] = rid
  idem.total_bytes = idem.total_bytes + size
  evict_oldest_idempotency()
end

--- Store an outbound UTF-8 payload split into safe chunks for `chunk_get`.
-- Returns canonical envelope matching Go internal/rcon/chunking.go:
-- { chunk_id, total, total_bytes, mode = "response" | "data" }.
function M.store_outbound_chunks(raw_str, chunk_size, mode)
  M.ensure_storage()
  local size = math.max(16, math.min(65536, math.floor(chunk_size or DEFAULT_CHUNK_SIZE)))
  local pieces = util.utf8_chunk_split(raw_str, size)
  storage.chunk_seq = storage.chunk_seq + 1
  local chunk_id = "dl-" .. tostring(game and game.tick or 0) .. "-" .. tostring(storage.chunk_seq)
  storage.chunks_out[chunk_id] = {
    chunks = pieces,
    total = #pieces,
    total_bytes = #raw_str,
    created_tick = game and game.tick or 0
  }
  return {
    chunk_id = chunk_id,
    total = #pieces,
    total_bytes = #raw_str,
    mode = mode == "response" and "response" or "data"
  }
end

--- Wrap an outbound response in a chunked envelope when exceeding threshold or explicitly requested.
function M.maybe_chunk_response(resp, force_chunk, chunk_size)
  if type(resp) ~= "table" then
    return resp
  end
  local encoded = util.safe_json_encode(resp)
  if not encoded then
    return resp
  end
  if force_chunk == true or #encoded > M.AUTO_CHUNK_THRESHOLD_BYTES then
    local env = M.store_outbound_chunks(encoded, chunk_size, "response")
    return M.make_ok(resp.rid or "", env)
  end
  return resp
end

--- Handle `chunk_put`: upload one UTF-8 chunk into storage.chunks_in using canonical `chunk_id`.
function M.handle_chunk_put(rid, args)
  M.ensure_storage()
  if type(args) ~= "table" then
    return M.make_err(rid, "INVALID_ARGUMENT", "chunk_put requires args object", "not_happened", false)
  end
  local chunk_id = type(args.chunk_id) == "string" and args.chunk_id or ""
  local index = type(args.index) == "number" and math.floor(args.index) or 0
  local total = type(args.total) == "number" and math.floor(args.total) or 0
  local data = type(args.data) == "string" and args.data or nil
  if chunk_id == "" or index < 1 or total < 1 or index > total or data == nil then
    return M.make_err(rid, "INVALID_ARGUMENT", "chunk_put requires chunk_id, 1<=index<=total, and string data", "not_happened", false)
  end
  local slot = storage.chunks_in[chunk_id]
  if not slot then
    slot = {
      total = total,
      parts = {},
      received = 0,
      bytes = 0,
      created_tick = game and game.tick or 0
    }
    storage.chunks_in[chunk_id] = slot
  elseif slot.total ~= total then
    return M.make_err(rid, "INVALID_ARGUMENT", "chunk_put total mismatch for chunk_id", "not_happened", false)
  end

  local prev = slot.parts[index]
  local new_bytes = slot.bytes - (prev and #prev or 0) + #data
  if new_bytes > MAX_CHUNK_TOTAL_BYTES then
    return M.make_err(rid, "INVALID_ARGUMENT", "chunk upload exceeds 4 MiB safety cap", "not_happened", false)
  end
  if not prev then
    slot.received = slot.received + 1
  end
  slot.parts[index] = data
  slot.bytes = new_bytes
  slot.updated_tick = game and game.tick or 0

  return M.make_ok(rid, {
    chunk_id = chunk_id,
    index = index,
    total = total,
    received = slot.received,
    bytes = slot.bytes
  })
end

--- Handle `chunk_commit`: reassemble uploaded chunks by `chunk_id`, dispatch inner request,
-- and chunk outbound responses if requested or oversized.
function M.handle_chunk_commit(rid, args, dispatch_fn)
  M.ensure_storage()
  if type(args) ~= "table" or type(args.chunk_id) ~= "string" or args.chunk_id == "" then
    return M.make_err(rid, "INVALID_ARGUMENT", "chunk_commit requires chunk_id", "not_happened", false)
  end
  local chunk_id = args.chunk_id
  local slot = storage.chunks_in[chunk_id]
  if not slot then
    return M.make_err(rid, "INVALID_ARGUMENT", "unknown chunk_id: " .. chunk_id, "not_happened", false)
  end
  if type(args.total) == "number" and math.floor(args.total) ~= slot.total then
    return M.make_err(rid, "INVALID_ARGUMENT", "chunk_commit total mismatch for chunk_id", "not_happened", false)
  end

  local pieces = {}
  for i = 1, slot.total do
    local p = slot.parts[i]
    if p == nil then
      return M.make_err(
        rid,
        "INVALID_ARGUMENT",
        "missing chunk index " .. tostring(i) .. " of " .. tostring(slot.total),
        "not_happened",
        true,
        { chunk_id = chunk_id, missing_index = i }
      )
    end
    pieces[i] = p
  end
  storage.chunks_in[chunk_id] = nil
  local combined = table.concat(pieces)

  if args.echo_chunked == true then
    local mode = args.mode == "response" and "response" or "data"
    local env = M.store_outbound_chunks(combined, args.chunk_size, mode)
    return M.make_ok(rid, env)
  end

  local inner_req, dec_err = util.safe_json_decode(combined)
  if type(inner_req) ~= "table" then
    return M.make_err(rid, "INVALID_ARGUMENT", "reassembled chunk payload is not valid JSON object: " .. tostring(dec_err), "not_happened", false)
  end
  inner_req.rid = inner_req.rid or rid
  local inner_resp = dispatch_fn(inner_req)
  inner_resp.rid = rid
  return M.maybe_chunk_response(inner_resp, args.chunk_response == true, args.chunk_size)
end

--- Handle `chunk_get`: retrieve one UTF-8 safe outbound chunk by `chunk_id` and 1-based `index`.
function M.handle_chunk_get(rid, args)
  M.ensure_storage()
  if type(args) ~= "table" or type(args.chunk_id) ~= "string" or args.chunk_id == "" then
    return M.make_err(rid, "INVALID_ARGUMENT", "chunk_get requires chunk_id", "not_happened", false)
  end
  local chunk_id = args.chunk_id
  local slot = storage.chunks_out[chunk_id]
  if not slot then
    return M.make_err(rid, "INVALID_ARGUMENT", "unknown or expired chunk_id: " .. chunk_id, "not_happened", false)
  end
  local index = type(args.index) == "number" and math.floor(args.index) or 1
  if index < 1 or index > slot.total then
    return M.make_err(rid, "INVALID_ARGUMENT", "chunk index out of range", "not_happened", false)
  end
  local data = slot.chunks[index]
  local done = (index == slot.total)
  if done and args.keep ~= true then
    storage.chunks_out[chunk_id] = nil
  end
  return M.make_ok(rid, {
    chunk_id = chunk_id,
    index = index,
    total = slot.total,
    total_bytes = slot.total_bytes,
    data = data,
    done = done
  })
end

--- Garbage-collect stale chunk sessions older than 7200 ticks.
function M.gc_chunks(tick)
  M.ensure_storage()
  for _, k in ipairs(util.sorted_keys(storage.chunks_in)) do
    local slot = storage.chunks_in[k]
    local ref_tick = slot.updated_tick or slot.created_tick or 0
    if tick - ref_tick >= CHUNK_TTL_TICKS then
      storage.chunks_in[k] = nil
    end
  end
  for _, k in ipairs(util.sorted_keys(storage.chunks_out)) do
    local slot = storage.chunks_out[k]
    if tick - (slot.created_tick or 0) >= CHUNK_TTL_TICKS then
      storage.chunks_out[k] = nil
    end
  end
end

return M
