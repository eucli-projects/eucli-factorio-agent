-- eucli-factorio-agent: passive multi-character zero-cheat Factorio 2.1 + Space Age mod.
-- Foundation skeleton (Stage 0): generational GC, /efa custom command, remote interface,
-- framed EUCLI_RPC:<rid>:<json> responses, and zero-cheat invariants.

pcall(collectgarbage, "generational")

local PROTOCOL_VERSION = 1
local MOD_VERSION = "0.1.0"
local RESPONSE_PREFIX = "EUCLI_RPC:"

local function ensure_storage()
  storage.protocol_version = PROTOCOL_VERSION
  storage.agents = storage.agents or {}
  storage.emergency_stopped = storage.emergency_stopped or false
end

local function make_ok(rid, data)
  return {
    v = PROTOCOL_VERSION,
    rid = rid or "",
    ok = true,
    tick = game and game.tick or 0,
    data = data or {}
  }
end

local function make_err(rid, code, message, effect, retriable, details, hint)
  return {
    v = PROTOCOL_VERSION,
    rid = rid or "",
    ok = false,
    tick = game and game.tick or 0,
    error = {
      code = code,
      message = message,
      effect = effect or "not_happened",
      retriable = retriable == true,
      details = details,
      hint = hint
    }
  }
end

local function frame_response(resp)
  local rid = resp.rid or ""
  return RESPONSE_PREFIX .. rid .. ":" .. helpers.table_to_json(resp)
end

local function dispatch_request(req)
  ensure_storage()
  if type(req) ~= "table" then
    return make_err("", "INVALID_ARGUMENT", "request payload must decode to a JSON object", "not_happened", false)
  end
  local rid = type(req.rid) == "string" and req.rid or ""
  if rid == "" then
    return make_err("", "INVALID_ARGUMENT", "request rid must be a non-empty string", "not_happened", false)
  end
  local action = type(req.action) == "string" and req.action or ""
  if action == "ping" then
    return make_ok(rid, {
      pong = true,
      mod_version = MOD_VERSION,
      protocol_version = PROTOCOL_VERSION,
      space_age = script.active_mods["space-age"] ~= nil,
      emergency_stopped = storage.emergency_stopped == true
    })
  elseif action == "version" then
    return make_ok(rid, {
      mod_version = MOD_VERSION,
      protocol_version = PROTOCOL_VERSION,
      active_mods = script.active_mods
    })
  end
  return make_err(rid, "UNKNOWN_ACTION", "unknown action: " .. action, "not_happened", false)
end

local function dispatch_json(raw_json)
  if type(raw_json) ~= "string" or raw_json == "" then
    return frame_response(make_err("", "INVALID_ARGUMENT", "missing JSON payload", "not_happened", false))
  end
  local ok_parse, req = pcall(helpers.json_to_table, raw_json)
  if not ok_parse or type(req) ~= "table" then
    return frame_response(make_err("", "INVALID_ARGUMENT", "invalid JSON payload", "not_happened", false))
  end
  local ok_exec, resp = pcall(dispatch_request, req)
  if not ok_exec then
    local rid = type(req.rid) == "string" and req.rid or ""
    return frame_response(make_err(rid, "INTERNAL_ERROR", tostring(resp), "unknown", false))
  end
  return frame_response(resp)
end

script.on_init(function()
  ensure_storage()
end)

script.on_configuration_changed(function()
  ensure_storage()
end)

commands.add_command("efa", "Eucli Factorio Agent structured JSON-RPC entrypoint (RCON/Admin only)", function(cmd)
  if cmd.player_index ~= nil then
    local p = game.get_player(cmd.player_index)
    if p == nil or not p.admin then
      local denied = frame_response(make_err("", "UNAUTHORIZED", "non-admin players cannot invoke /efa", "not_happened", false))
      if p ~= nil then
        p.print(denied)
      end
      return
    end
  end
  local out = dispatch_json(cmd.parameter or "")
  if rcon and cmd.player_index == nil then
    rcon.print(out)
  elseif cmd.player_index ~= nil then
    local p = game.get_player(cmd.player_index)
    if p ~= nil then
      p.print(out)
    end
  end
end)

remote.add_interface("eucli_factorio_agent", {
  dispatch = function(raw_json)
    return dispatch_json(raw_json)
  end
})
