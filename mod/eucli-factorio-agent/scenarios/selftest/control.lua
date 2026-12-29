-- Factorio 2.1 native `--test-scenario eucli-factorio-agent/selftest` harness.
-- Runs deterministic mod loading & contract assertions at full CPU speed and exits via script.finish_test.

local function decode_framed(framed, expected_rid)
  local prefix = "EUCLI_RPC:" .. expected_rid .. ":"
  if type(framed) ~= "string" then
    return nil, "non-string response"
  end
  if string.sub(framed, 1, #prefix) ~= prefix then
    return nil, "missing expected frame prefix: " .. tostring(framed)
  end
  local body = string.sub(framed, #prefix + 1)
  local ok, tbl = pcall(helpers.json_to_table, body)
  if not ok or type(tbl) ~= "table" then
    return nil, "failed to decode response JSON: " .. tostring(body)
  end
  return tbl, nil
end

local function run_suite()
  local results = {}
  local all_passed = true

  local function record(name, passed, detail)
    results[#results + 1] = {
      name = name,
      passed = passed == true,
      detail = detail or ""
    }
    if not passed then
      all_passed = false
    end
  end

  local has_iface = remote.interfaces["eucli_factorio_agent"] ~= nil
  record("remote_interface_registered", has_iface, has_iface and "ok" or "missing remote interface")

  if has_iface then
    local ping_raw = remote.call("eucli_factorio_agent", "dispatch", helpers.table_to_json({
      v = 1,
      rid = "selftest-ping-1",
      action = "ping"
    }))
    local ping_resp, ping_err = decode_framed(ping_raw, "selftest-ping-1")
    local ping_ok = ping_resp ~= nil and ping_resp.ok == true and ping_resp.data ~= nil and ping_resp.data.pong == true
    record("dispatch_ping", ping_ok, ping_err or (ping_ok and "pong=true" or tostring(ping_raw)))

    local ver_raw = remote.call("eucli_factorio_agent", "dispatch", helpers.table_to_json({
      v = 1,
      rid = "selftest-ver-1",
      action = "version"
    }))
    local ver_resp, ver_err = decode_framed(ver_raw, "selftest-ver-1")
    local ver_ok = ver_resp ~= nil and ver_resp.ok == true and ver_resp.data ~= nil and ver_resp.data.protocol_version == 1
    record("dispatch_version", ver_ok, ver_err or (ver_ok and ("mod=" .. tostring(ver_resp.data.mod_version)) or tostring(ver_raw)))

    local bad_raw = remote.call("eucli_factorio_agent", "dispatch", helpers.table_to_json({
      v = 1,
      rid = "selftest-bad-1",
      action = "nonexistent_action"
    }))
    local bad_resp, bad_err = decode_framed(bad_raw, "selftest-bad-1")
    local bad_ok = bad_resp ~= nil and bad_resp.ok == false and bad_resp.error ~= nil
      and bad_resp.error.code == "UNKNOWN_ACTION" and bad_resp.error.effect == "not_happened"
    record("dispatch_unknown_action_rejected", bad_ok, bad_err or (bad_ok and "not_happened" or tostring(bad_raw)))
  end

  local report_json = helpers.table_to_json({
    passed = all_passed,
    tick = game.tick,
    space_age = script.active_mods["space-age"] ~= nil,
    results = results
  })
  helpers.write_file("eucli-selftest-report.json", report_json, false)
  log("EUCLI_SELFTEST_REPORT:" .. report_json)

  script.finish_test(all_passed)
end

script.on_event(defines.events.on_tick, function()
  if storage.selftest_ran then
    return
  end
  storage.selftest_ran = true
  run_suite()
end)
