-- scenarios/selftest/suites_visual.lua: Tier 1 visual perception & native screenshot tests.
-- Verifies world_visual_scene (tiles, entities, reserved slots, living actors, fog-of-war '?')
-- and world_screenshot (NOT_CHARTED rejection, filename traversal sanitization, headless safety).

local H = require("helpers")

local M = {}

local function run_visual_scene_test(st, surface, force)
  local alpha_char = H.find_character_by_unit(surface, st.alpha_unit)
  local base_x = alpha_char and math.floor(alpha_char.position.x) or 0
  local base_y = alpha_char and math.floor(alpha_char.position.y) or 0

  local belt = surface.create_entity({
    name = "transport-belt",
    position = { x = base_x + 2.5, y = base_y + 0.5 },
    direction = defines.direction.east,
    force = force
  })
  local ins = surface.create_entity({
    name = "inserter",
    position = { x = base_x + 3.5, y = base_y + 0.5 },
    direction = defines.direction.east,
    force = force
  })
  local ghost = surface.create_entity({
    name = "entity-ghost",
    inner_name = "stone-furnace",
    position = { x = base_x + 5.5, y = base_y + 1.5 },
    force = force
  })

  local res = H.rpc({
    v = 1,
    rid = "st4-vis-scene-1",
    actor_id = "alpha",
    action = "world_visual_scene",
    args = { center = { x = base_x + 2, y = base_y }, width = 20, height = 16 }
  })

  local d = res and res.ok and res.data or nil
  local dims_ok = d ~= nil and d.width == 20 and d.height == 16
    and type(d.tiles) == "table" and #d.tiles == 16 and #(d.tiles[1] or "") == 20
    and type(d.origin) == "table" and (d.charted_tiles or 0) == 320 and (d.fog_tiles or -1) == 0

  local has_belt, has_ins, has_ghost, has_actor = false, false, false, false
  for _, e in ipairs((d and d.entities) or {}) do
    if e.category == "belt" and e.name == "transport-belt" then has_belt = true end
    if e.category == "inserter" and e.name == "inserter" then has_ins = true end
    if e.category == "ghost" and e.ghost_name == "stone-furnace" then has_ghost = true end
  end
  for _, a in ipairs((d and d.actors) or {}) do
    if a.actor_id == "alpha" then has_actor = true end
  end
  local slots_ok = d ~= nil and type(d.reserved_slots) == "table" and #d.reserved_slots >= 2

  -- Fog-of-war masking test: find boundary between charted chunk cx and uncharted cx+1.
  local fog_masked_ok = false
  local fog_count = 0
  for cx = 1, 10 do
    local edge_resp = H.rpc({
      v = 1,
      rid = "st4-vis-edge-" .. tostring(cx),
      action = "world_visual_scene",
      args = { center = { x = cx * 32 + 26, y = 0 }, width = 20, height = 8 }
    })
    if edge_resp and edge_resp.ok and edge_resp.data and (edge_resp.data.fog_tiles or 0) > 0 then
      local joined = table.concat(edge_resp.data.tiles or {})
      if string.find(joined, "?", 1, true) ~= nil then
        fog_masked_ok = true
        fog_count = edge_resp.data.fog_tiles
        break
      end
    end
  end

  -- Uncharted center must fail fast with NOT_CHARTED.
  local unch = H.rpc({
    v = 1,
    rid = "st4-vis-uncharted",
    action = "world_visual_scene",
    args = { center = { x = 2000, y = 2000 }, width = 16, height = 16 }
  })
  local unch_ok = unch and unch.ok == false and unch.error and unch.error.code == "NOT_CHARTED"

  for _, e in ipairs({ belt, ins, ghost }) do
    if e and e.valid then e.destroy() end
  end

  local passed = dims_ok and has_belt and has_ins and has_ghost and has_actor and slots_ok and fog_masked_ok and unch_ok
  H.record(st, "visual_scene_tiles_entities_actors_and_fog", passed,
    string.format("dims=%s belt=%s ins=%s ghost=%s actor=%s slots=%s fog=%s(%d) unch=%s",
      tostring(dims_ok), tostring(has_belt), tostring(has_ins), tostring(has_ghost),
      tostring(has_actor), tostring(slots_ok), tostring(fog_masked_ok), fog_count, tostring(unch_ok)))
end

local function run_world_screenshot_test(st)
  local unch = H.rpc({
    v = 1,
    rid = "st4-shot-uncharted",
    action = "world_screenshot",
    args = { position = { x = 2000, y = 2000 } }
  })
  local unch_ok = unch and unch.ok == false and unch.error
    and unch.error.code == "NOT_CHARTED" and unch.error.effect == "not_happened"

  local shot = H.rpc({
    v = 1,
    rid = "st4-shot-safe",
    actor_id = "alpha",
    action = "world_screenshot",
    args = {
      position = { x = 0, y = 0 },
      width = 512,
      height = 512,
      zoom = 1.5,
      filename = "../../evil/sub\\shot_01"
    }
  })
  local d = shot and shot.ok and shot.data or nil
  local rel = d and d.relative_path or ""
  local path_safe = rel == "eucli-snapshots/evilsubshot_01.png"
    and string.find(rel, "..", 1, true) == nil
    and string.find(rel, "\\", 1, true) == nil
  local res_ok = d ~= nil and d.mode == "native" and d.show_entity_info == true
    and d.resolution and d.resolution.x == 512 and d.resolution.y == 512

  local passed = unch_ok and path_safe and res_ok
  H.record(st, "visual_screenshot_charted_guard_and_path_sanitize", passed,
    string.format("unch=%s path=%s res_ok=%s", tostring(unch_ok), tostring(rel), tostring(res_ok)))
end

function M.run_visual_tests(st, surface, force)
  run_visual_scene_test(st, surface, force)
  run_world_screenshot_test(st)
end

return M
