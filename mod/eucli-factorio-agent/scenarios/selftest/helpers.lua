-- scenarios/selftest/helpers.lua: deterministic test arena setup and RPC helpers
-- for Factorio 2.1 native `--test-scenario eucli-factorio-agent/selftest`.

local M = {}

function M.decode_framed(framed, expected_rid)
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

function M.rpc(req)
  local rid = req.rid or "selftest-rid"
  local raw = remote.call("eucli_factorio_agent", "dispatch", helpers.table_to_json(req))
  local resp, err = M.decode_framed(raw, rid)
  return resp, err, raw
end

function M.record(st, name, passed, detail)
  st.results[#st.results + 1] = {
    name = name,
    passed = passed == true,
    detail = detail or ""
  }
  if not passed then
    st.all_passed = false
  end
end

--- Prepare a deterministic flat grass arena around (0, 0) so tests never flake on random water/cliffs.
function M.prepare_arena(surface, force)
  surface.request_to_generate_chunks({ 0, 0 }, 4)
  surface.force_generate_chunk_requests()

  local tiles = {}
  for x = -36, 36 do
    for y = -36, 36 do
      tiles[#tiles + 1] = { name = "grass-1", position = { x = x, y = y } }
    end
  end
  surface.set_tiles(tiles, true)

  local area = { { -34, -34 }, { 34, 34 } }
  local clutter = surface.find_entities(area)
  for i = 1, #clutter do
    local e = clutter[i]
    if e.valid and e.type ~= "character" then
      e.destroy()
    end
  end
  force.chart(surface, { { -64, -64 }, { 64, 64 } })
end

function M.find_character_by_unit(surface, unit_number)
  local chars = surface.find_entities_filtered({ type = "character" })
  for i = 1, #chars do
    if chars[i].valid and chars[i].unit_number == unit_number then
      return chars[i]
    end
  end
  return nil
end

function M.distance(a, b)
  local dx = a.x - b.x
  local dy = a.y - b.y
  return math.sqrt(dx * dx + dy * dy)
end

function M.finish_report(st)
  st.finished = true
  local report_json = helpers.table_to_json({
    passed = st.all_passed,
    tick = game.tick,
    space_age = script.active_mods["space-age"] ~= nil,
    results = st.results
  })
  helpers.write_file("eucli-selftest-report.json", report_json, false)
  log("EUCLI_SELFTEST_REPORT:" .. report_json)
  script.finish_test(st.all_passed)
end

return M
