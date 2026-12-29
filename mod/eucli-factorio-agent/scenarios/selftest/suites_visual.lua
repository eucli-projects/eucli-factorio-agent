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

local function is_render_obj_alive(id)
  if id == nil then return false end
  local ok, obj = pcall(rendering.get_object_by_id, id)
  return ok and obj ~= nil and obj.valid == true
end

local function run_chat_and_bubble_test(st)
  local cl = H.rpc({
    v = 1, rid = "st4-chat-claim", action = "actor_claim",
    args = { actor_id = "chatter", position = { x = -12, y = 4 } }
  })
  local ep = cl and cl.ok and cl.data and cl.data.epoch or nil
  if not ep then
    H.record(st, "actor_chat_bubble_and_player_chat_events", false, "failed to claim chatter")
    return
  end

  local say1 = H.rpc({
    v = 1, rid = "st4-chat-say1", actor_id = "chatter", epoch = ep, action = "actor_say",
    args = { scope = "force", message = "你好 [gps=10,20] [color=red]hack[/color]", bubble = true, bubble_ticks = 300 }
  })
  local d1 = say1 and say1.ok and say1.data or nil
  local msg1 = d1 and d1.message or ""
  local sanitize_ok = d1 ~= nil
    and string.find(msg1, "你好", 1, true) ~= nil and string.find(msg1, "[gps=10,20]", 1, true) ~= nil
    and string.find(msg1, "[color=", 1, true) == nil and string.find(msg1, "[/color]", 1, true) == nil
  local b1_id = d1 and d1.bubble_id or nil
  local b1_ok = d1 ~= nil and d1.bubble_shown == true and is_render_obj_alive(b1_id)

  local say2 = H.rpc({
    v = 1, rid = "st4-chat-say2", actor_id = "chatter", epoch = ep, action = "actor_say",
    args = { message = "second bubble message" }
  })
  local d2 = say2 and say2.ok and say2.data or nil
  local b2_id = d2 and d2.bubble_id or nil
  local replace_ok = d2 ~= nil and d2.bubble_shown == true
    and b2_id ~= nil and b2_id ~= b1_id and (not is_render_obj_alive(b1_id)) and is_render_obj_alive(b2_id)

  local bad_p = H.rpc({
    v = 1, rid = "st4-chat-badp", actor_id = "chatter", epoch = ep, action = "actor_say",
    args = { scope = "player", target_player = "nonexistent_player_xyz", message = "whisper" }
  })
  local bad_p_ok = bad_p ~= nil and bad_p.ok == false and bad_p.error ~= nil
    and bad_p.error.code == "INVALID_ARGUMENT" and bad_p.error.effect == "not_happened"

  local rel = H.rpc({
    v = 1, rid = "st4-chat-rel", actor_id = "chatter", epoch = ep, action = "actor_release",
    args = { destroy = true }
  })
  local release_clean_ok = rel ~= nil and rel.ok == true and rel.data and rel.data.destroyed == true
    and (not is_render_obj_alive(b2_id))

  local esum = H.rpc({ v = 1, rid = "st4-chat-esum", action = "events_summary" })
  local seq_before = esum and esum.ok and esum.data and esum.data.global and esum.data.global.latest_seq or 0
  remote.call("eucli_factorio_agent", "on_console_chat", { message = "hello [gps=12.5,-8,nauvis]", player_index = nil })
  local epoll = H.rpc({
    v = 1, rid = "st4-chat-epoll", action = "events_poll",
    args = { scope = "global", since_global_seq = seq_before, limit = 20 }
  })
  local chat_ev_ok = false
  for _, ev in ipairs((epoll and epoll.ok and epoll.data and epoll.data.global and epoll.data.global.events) or {}) do
    local p = ev.kind == "player_chat" and ev.data or nil
    local g1 = p and type(p.gps_pings) == "table" and p.gps_pings[1] or nil
    if p and p.player == "server" and p.message == "hello [gps=12.5,-8,nauvis]"
      and g1 and g1.x == 12.5 and g1.y == -8 and g1.surface == "nauvis" then
      chat_ev_ok = true
      break
    end
  end

  local passed = sanitize_ok and b1_ok and replace_ok and bad_p_ok and release_clean_ok and chat_ev_ok
  H.record(st, "actor_chat_bubble_and_player_chat_events", passed,
    string.format("sanitize=%s b1=%s replace=%s bad_p=%s rel_clean=%s chat_ev=%s",
      tostring(sanitize_ok), tostring(b1_ok), tostring(replace_ok),
      tostring(bad_p_ok), tostring(release_clean_ok), tostring(chat_ev_ok)))
end

function M.run_visual_tests(st, surface, force)
  run_visual_scene_test(st, surface, force)
  run_world_screenshot_test(st)
  run_chat_and_bubble_test(st)
end

local function colors_differ(c1, c2)
  if type(c1) ~= "table" or type(c2) ~= "table" then
    return false
  end
  local diff = math.abs((c1.r or 0) - (c2.r or 0))
    + math.abs((c1.g or 0) - (c2.g or 0))
    + math.abs((c1.b or 0) - (c2.b or 0))
  return diff > 0.05
end

local function find_marker_nameplate(char, expected_text)
  local objs = rendering.get_all_objects("eucli-factorio-agent")
  for i = 1, #objs do
    local obj = objs[i]
    if obj and obj.valid and obj.type == "text" and obj.text == expected_text then
      if char == nil then
        return obj
      end
      local ok_t, tgt = pcall(function() return obj.target end)
      if ok_t and type(tgt) == "table" and tgt.entity and tgt.entity.valid
        and tgt.entity.unit_number == char.unit_number then
        return obj
      end
    end
  end
  return nil
end

local function find_chart_tag_by_text(force, surface, expected_text)
  local tags = force.find_chart_tags(surface)
  for i = 1, #tags do
    local tag = tags[i]
    if tag and tag.valid and tag.text == expected_text then
      return tag
    end
  end
  return nil
end

local function release_marker_actor(actor_id, epoch, rid)
  if not epoch then
    return nil
  end
  return H.rpc({
    v = 1,
    rid = rid,
    actor_id = actor_id,
    epoch = epoch,
    action = "actor_release",
    args = { destroy = true }
  })
end

function M.start_markers_test(st)
  local surface = game.surfaces[1]
  local force = game.forces["player"]

  local ca = H.rpc({
    v = 1, rid = "st4-mark-claim-a", action = "actor_claim",
    args = { actor_id = "mark_a", position = { x = -16, y = 4 } }
  })
  local cb = H.rpc({
    v = 1, rid = "st4-mark-claim-b", action = "actor_claim",
    args = { actor_id = "mark_b", position = { x = -16, y = 8 } }
  })
  local sa = H.rpc({ v = 1, rid = "st4-mark-stat-a", actor_id = "mark_a", action = "actor_status" })

  st.mark_a_epoch = ca and ca.ok and ca.data.epoch or nil
  st.mark_b_epoch = cb and cb.ok and cb.data.epoch or nil
  st.mark_a_unit = ca and ca.ok and ca.data.unit_number or nil
  st.mark_b_unit = cb and cb.ok and cb.data.unit_number or nil

  local char_a = st.mark_a_unit and H.find_character_by_unit(surface, st.mark_a_unit) or nil
  local char_b = st.mark_b_unit and H.find_character_by_unit(surface, st.mark_b_unit) or nil

  st.mark_colors_ok = char_a ~= nil and char_b ~= nil and colors_differ(char_a.color, char_b.color)
  st.mark_claim_ok = ca ~= nil and ca.ok and ca.data.markers ~= nil
    and ca.data.markers.has_nameplate == true and ca.data.markers.has_chart_tag == true
    and cb ~= nil and cb.ok and cb.data.markers ~= nil
    and cb.data.markers.has_nameplate == true and cb.data.markers.has_chart_tag == true
    and sa ~= nil and sa.ok and sa.data.markers ~= nil
    and sa.data.markers.has_nameplate == true and sa.data.markers.has_chart_tag == true
  st.mark_nameplates_ok = char_a ~= nil and char_b ~= nil
    and find_marker_nameplate(char_a, "[AI] mark_a") ~= nil
    and find_marker_nameplate(char_b, "[AI] mark_b") ~= nil
  st.mark_tags_ok = find_chart_tag_by_text(force, surface, "[AI] mark_a") ~= nil
    and find_chart_tag_by_text(force, surface, "[AI] mark_b") ~= nil

  if not (char_a and st.mark_a_epoch) then
    release_marker_actor("mark_a", st.mark_a_epoch, "st4-mark-fail-rel-a")
    release_marker_actor("mark_b", st.mark_b_epoch, "st4-mark-fail-rel-b")
    H.record(st, "actor_native_markers_and_cleanup", false, "failed to claim mark_a/mark_b")
    H.finish_report(st)
    return
  end

  st.mark_a_start = { x = char_a.position.x, y = char_a.position.y }
  local mv = H.rpc({
    v = 1,
    rid = "st4-mark-move-a",
    actor_id = "mark_a",
    epoch = st.mark_a_epoch,
    action = "actor_move",
    args = { position = { x = char_a.position.x + 6, y = char_a.position.y }, radius = 1.0 }
  })
  st.mark_move_task_id = mv and mv.ok and mv.data.task_id or nil
  st.mark_sync_wait_until = nil
  st.mark_move_done = false
  st.phase = "stage2_markers_monitor"
  st.phase_start_tick = game.tick
end

function M.step_markers_monitor(st)
  if st.mark_sync_wait_until == nil then
    local ts = st.mark_move_task_id and H.rpc({
      v = 1,
      rid = "st4-mark-mstat-" .. tostring(game.tick),
      action = "task_status",
      args = { task_id = st.mark_move_task_id }
    })
    local status = ts and ts.ok and ts.data and ts.data.status or "failed"
    if status == "completed" then
      st.mark_move_done = true
      st.mark_sync_wait_until = game.tick + 18
      return
    end
    if status ~= "failed" and (game.tick - st.phase_start_tick) <= 300 then
      return
    end
  elseif game.tick < st.mark_sync_wait_until then
    return
  end

  local surface = game.surfaces[1]
  local force = game.forces["player"]
  local char_a = st.mark_a_unit and H.find_character_by_unit(surface, st.mark_a_unit) or nil
  local moved_dist = (char_a and st.mark_a_start) and H.distance(st.mark_a_start, char_a.position) or 0
  local tag_a = find_chart_tag_by_text(force, surface, "[AI] mark_a")
  local tag_dist = (char_a and tag_a and tag_a.valid) and H.distance(tag_a.position, char_a.position) or 999
  local tag_followed_ok = st.mark_move_done == true and moved_dist >= 3.0 and tag_dist < 2.0

  local ra = release_marker_actor("mark_a", st.mark_a_epoch, "st4-mark-rel-a")
  local rb = release_marker_actor("mark_b", st.mark_b_epoch, "st4-mark-rel-b")
  local leaked_np = find_marker_nameplate(nil, "[AI] mark_a") ~= nil
    or find_marker_nameplate(nil, "[AI] mark_b") ~= nil
  local leaked_tag = find_chart_tag_by_text(force, surface, "[AI] mark_a") ~= nil
    or find_chart_tag_by_text(force, surface, "[AI] mark_b") ~= nil
  local cleanup_ok = ra ~= nil and ra.ok and ra.data.destroyed == true
    and rb ~= nil and rb.ok and rb.data.destroyed == true
    and (not leaked_np) and (not leaked_tag)

  local passed = st.mark_colors_ok and st.mark_claim_ok and st.mark_nameplates_ok
    and st.mark_tags_ok and tag_followed_ok and cleanup_ok
  H.record(st, "actor_native_markers_and_cleanup", passed,
    string.format("colors=%s claim=%s np=%s tags=%s moved=%.2f tag_dist=%.2f cleanup=%s(leak_np=%s,leak_tag=%s)",
      tostring(st.mark_colors_ok), tostring(st.mark_claim_ok), tostring(st.mark_nameplates_ok),
      tostring(st.mark_tags_ok), moved_dist, tag_dist, tostring(cleanup_ok),
      tostring(leaked_np), tostring(leaked_tag)))
  H.finish_report(st)
end

return M
