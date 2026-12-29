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
  M.run_actor_display_profile_test(st, surface, force)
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

local function color_near(c, r, g, b)
  return type(c) == "table"
    and math.abs((c.r or 0) - r) <= 0.03
    and math.abs((c.g or 0) - g) <= 0.03
    and math.abs((c.b or 0) - b) <= 0.03
end

local function find_actor_entry(list, actor_id)
  for _, item in ipairs(list or {}) do
    if item.actor_id == actor_id then
      return item
    end
  end
  return nil
end

function M.run_actor_display_profile_test(st, surface, force)
  local c1 = H.rpc({
    v = 1, rid = "st4-prof-claim1", action = "actor_claim",
    args = { actor_id = "prof_a", position = { x = -12, y = -8 } }
  })
  local ep = c1 and c1.ok and c1.data and c1.data.epoch or nil
  local unit = c1 and c1.ok and c1.data and c1.data.unit_number or nil
  local char = unit and H.find_character_by_unit(surface, unit) or nil
  if not (ep and char and char.valid) then
    H.record(st, "actor_display_profile_decoupling", false, "failed to claim prof_a")
    return
  end

  -- 1) Default legacy actor without custom display_name shows "[AI] prof_a" everywhere.
  local s0 = H.rpc({ v = 1, rid = "st4-prof-s0", actor_id = "prof_a", action = "actor_status" })
  local say0 = H.rpc({
    v = 1, rid = "st4-prof-say0", actor_id = "prof_a", epoch = ep, action = "actor_say",
    args = { message = "legacy hello", bubble = false }
  })
  local legacy_ok = c1.data.display_name == "prof_a" and c1.data.label == "[AI] prof_a" and c1.data.show_ai_tag == true
    and s0 and s0.ok and s0.data.display_name == "prof_a" and s0.data.label == "[AI] prof_a"
    and find_marker_nameplate(char, "[AI] prof_a") ~= nil
    and find_chart_tag_by_text(force, surface, "[AI] prof_a") ~= nil
    and say0 and say0.ok and say0.data.actor_id == "prof_a"
    and say0.data.display_name == "prof_a" and say0.data.label == "[AI] prof_a"

  -- Place an owned building to prove building ownership survives display profile updates.
  char.insert({ name = "wooden-chest", count = 1 })
  local chest_pos = { x = math.floor(char.position.x) + 2.5, y = math.floor(char.position.y) + 0.5 }
  local placed = H.rpc({
    v = 1, rid = "st4-prof-place", actor_id = "prof_a", epoch = ep, action = "actor_place",
    args = { name = "wooden-chest", position = chest_pos }
  })
  local owned_unit = placed and placed.ok and placed.data and placed.data.unit_number or nil

  -- 2) In-place set_profile with Chinese name + coral color + show_ai_tag=false updates all surfaces same tick.
  local es0 = H.rpc({ v = 1, rid = "st4-prof-es0", actor_id = "prof_a", action = "events_summary" })
  local seq0 = es0 and es0.ok and es0.data and es0.data.actor and es0.data.actor.latest_seq or 0
  local p1 = H.rpc({
    v = 1, rid = "st4-prof-set1", actor_id = "prof_a", epoch = ep, action = "actor_configure",
    args = { op = "set_profile", display_name = "铁匠晶晶", color = "coral", show_ai_tag = false }
  })
  local list1 = H.rpc({ v = 1, rid = "st4-prof-list1", action = "actor_list" })
  local stat1 = H.rpc({ v = 1, rid = "st4-prof-stat1", actor_id = "prof_a", action = "actor_status" })
  local say1 = H.rpc({
    v = 1, rid = "st4-prof-say1", actor_id = "prof_a", epoch = ep, action = "actor_say",
    args = { message = "改名成功", bubble = false }
  })
  local vis1 = H.rpc({
    v = 1, rid = "st4-prof-vis1", actor_id = "prof_a", action = "world_visual_scene",
    args = { center = char.position, width = 12, height = 12 }
  })
  local epoll1 = H.rpc({
    v = 1, rid = "st4-prof-ev1", actor_id = "prof_a", action = "events_poll",
    args = { scope = "actor", since_actor_seq = seq0, limit = 20 }
  })
  local prof_ev_ok = false
  for _, ev in ipairs((epoll1 and epoll1.ok and epoll1.data and epoll1.data.actor and epoll1.data.actor.events) or {}) do
    if ev.kind == "actor_profile_updated" and ev.data and ev.data.actor_id == "prof_a"
      and ev.data.display_name == "铁匠晶晶" and ev.data.label == "铁匠晶晶" and ev.data.show_ai_tag == false then
      prof_ev_ok = true
      break
    end
  end
  local np1 = find_marker_nameplate(char, "铁匠晶晶")
  local tag1 = find_chart_tag_by_text(force, surface, "铁匠晶晶")
  local list_entry1 = find_actor_entry(list1 and list1.ok and list1.data and list1.data.actors, "prof_a")
  local vis_entry1 = find_actor_entry(vis1 and vis1.ok and vis1.data and vis1.data.actors, "prof_a")
  local own_decon = owned_unit and H.rpc({
    v = 1, rid = "st4-prof-decon", actor_id = "prof_a", epoch = ep, action = "actor_configure",
    args = { op = "deconstruct", unit_number = owned_unit }
  })
  local chest_ent = surface.find_entity("wooden-chest", chest_pos)
  if chest_ent and chest_ent.valid then chest_ent.destroy() end

  local update_ok = p1 and p1.ok and p1.data.actor_id == "prof_a" and p1.data.display_name == "铁匠晶晶"
    and p1.data.label == "铁匠晶晶" and p1.data.show_ai_tag == false and color_near(p1.data.color, 1.0, 0.42, 0.35)
    and list_entry1 ~= nil and list_entry1.display_name == "铁匠晶晶" and list_entry1.label == "铁匠晶晶" and list_entry1.epoch == ep
    and stat1 and stat1.ok and stat1.data.epoch == ep and stat1.data.display_name == "铁匠晶晶" and stat1.data.label == "铁匠晶晶"
    and np1 ~= nil and color_near(np1.color, 1.0, 0.42, 0.35) and color_near(char.color, 1.0, 0.42, 0.35)
    and tag1 ~= nil and find_chart_tag_by_text(force, surface, "[AI] prof_a") == nil
    and say1 and say1.ok and say1.data.actor_id == "prof_a" and say1.data.display_name == "铁匠晶晶" and say1.data.label == "铁匠晶晶"
    and vis_entry1 ~= nil and vis_entry1.display_name == "铁匠晶晶" and vis_entry1.label == "铁匠晶晶"
    and prof_ev_ok and own_decon and own_decon.ok and own_decon.data.marked == true

  -- Toggle show_ai_tag back to true -> label becomes "[AI] 铁匠晶晶" same tick.
  local p_tag_on = H.rpc({
    v = 1, rid = "st4-prof-tagon", actor_id = "prof_a", epoch = ep, action = "actor_configure",
    args = { op = "set_profile", show_ai_tag = true }
  })
  local tag_on_ok = p_tag_on and p_tag_on.ok and p_tag_on.data.label == "[AI] 铁匠晶晶"
    and find_marker_nameplate(char, "[AI] 铁匠晶晶") ~= nil
    and find_chart_tag_by_text(force, surface, "[AI] 铁匠晶晶") ~= nil

  -- 3) Rich-text injection neutralization + UTF-8 byte-safe truncation (48 bytes = 16 Chinese chars; never splits multi-byte char).
  local p_rt = H.rpc({
    v = 1, rid = "st4-prof-rt", actor_id = "prof_a", epoch = ep, action = "actor_configure",
    args = { op = "set_profile", display_name = "[img=item/iron-plate]铁匠", show_ai_tag = false }
  })
  local rt_np_ok = find_marker_nameplate(char, "(img=item/iron-plate)铁匠") ~= nil
  local long_cn = string.rep("龙", 20) -- 60 UTF-8 bytes -> must truncate cleanly to 16 chars (48 bytes)
  local p_utf8 = H.rpc({
    v = 1, rid = "st4-prof-utf8", actor_id = "prof_a", epoch = ep, action = "actor_configure",
    args = { op = "set_profile", display_name = long_cn, show_ai_tag = false }
  })
  local utf8_np_ok = find_marker_nameplate(char, string.rep("龙", 16)) ~= nil
  local boundary_cn = string.rep("龙", 15) .. "A" .. "龙" -- 45 + 1 + 3 = 49 bytes -> must stop at 46 bytes
  local p_utf8_edge = H.rpc({
    v = 1, rid = "st4-prof-utf8-edge", actor_id = "prof_a", epoch = ep, action = "actor_configure",
    args = { op = "set_profile", display_name = boundary_cn, show_ai_tag = false }
  })
  local sanitize_ok = p_rt and p_rt.ok and p_rt.data.display_name == "(img=item/iron-plate)铁匠"
    and rt_np_ok
    and p_utf8 and p_utf8.ok and p_utf8.data.display_name == string.rep("龙", 16) and #p_utf8.data.display_name == 48
    and utf8_np_ok
    and p_utf8_edge and p_utf8_edge.ok and p_utf8_edge.data.display_name == (string.rep("龙", 15) .. "A") and #p_utf8_edge.data.display_name == 46

  -- 4) Empty string & clear_display_name restore actor_id; invalid color / empty set_profile fail fast.
  local p_empty = H.rpc({
    v = 1, rid = "st4-prof-empty", actor_id = "prof_a", epoch = ep, action = "actor_configure",
    args = { op = "set_profile", display_name = "", show_ai_tag = true }
  })
  local p_set_again = H.rpc({
    v = 1, rid = "st4-prof-again", actor_id = "prof_a", epoch = ep, action = "actor_configure",
    args = { op = "set_profile", display_name = "临时昵称" }
  })
  local p_clr = H.rpc({
    v = 1, rid = "st4-prof-clr", actor_id = "prof_a", epoch = ep, action = "actor_configure",
    args = { op = "set_profile", clear_display_name = true }
  })
  local bad_col = H.rpc({
    v = 1, rid = "st4-prof-badcol", actor_id = "prof_a", epoch = ep, action = "actor_configure",
    args = { op = "set_profile", color = "not-a-color" }
  })
  local bad_noop = H.rpc({
    v = 1, rid = "st4-prof-noop", actor_id = "prof_a", epoch = ep, action = "actor_configure",
    args = { op = "set_profile" }
  })
  local clear_and_neg_ok = p_empty and p_empty.ok and p_empty.data.display_name == "prof_a" and p_empty.data.label == "[AI] prof_a"
    and p_set_again and p_set_again.ok and p_set_again.data.display_name == "临时昵称"
    and p_clr and p_clr.ok and p_clr.data.display_name == "prof_a" and p_clr.data.label == "[AI] prof_a"
    and find_marker_nameplate(char, "[AI] prof_a") ~= nil
    and find_chart_tag_by_text(force, surface, "[AI] prof_a") ~= nil
    and bad_col and bad_col.ok == false and bad_col.error and bad_col.error.code == "INVALID_ARGUMENT" and bad_col.error.effect == "not_happened"
    and bad_noop and bad_noop.ok == false and bad_noop.error and bad_noop.error.code == "INVALID_ARGUMENT" and bad_noop.error.effect == "not_happened"

  -- 5) actor_claim directly with display_name/color/show_ai_tag + invalid claim color fails fast before spawning.
  local bad_claim = H.rpc({
    v = 1, rid = "st4-prof-badclaim", action = "actor_claim",
    args = { actor_id = "prof_never", color = "invalid_hue" }
  })
  local bad_claim_stat = H.rpc({ v = 1, rid = "st4-prof-badstat", actor_id = "prof_never", action = "actor_status" })
  local c2 = H.rpc({
    v = 1, rid = "st4-prof-claim2", action = "actor_claim",
    args = { actor_id = "prof_b", position = { x = -12, y = -12 }, display_name = "采矿小龙", color = "emerald", show_ai_tag = false }
  })
  local ep2 = c2 and c2.ok and c2.data and c2.data.epoch or nil
  local char2 = c2 and c2.ok and c2.data and c2.data.unit_number and H.find_character_by_unit(surface, c2.data.unit_number) or nil
  local claim_prof_ok = bad_claim and bad_claim.ok == false and bad_claim.error and bad_claim.error.code == "INVALID_ARGUMENT"
    and bad_claim_stat and bad_claim_stat.ok == false and bad_claim_stat.error and bad_claim_stat.error.code == "ACTOR_NOT_FOUND"
    and c2 and c2.ok and c2.data.actor_id == "prof_b" and c2.data.display_name == "采矿小龙"
    and c2.data.label == "采矿小龙" and c2.data.show_ai_tag == false
    and char2 ~= nil and color_near(char2.color, 0.20, 0.90, 0.45)
    and find_marker_nameplate(char2, "采矿小龙") ~= nil
    and find_chart_tag_by_text(force, surface, "采矿小龙") ~= nil

  release_marker_actor("prof_a", ep, "st4-prof-rel-a")
  release_marker_actor("prof_b", ep2, "st4-prof-rel-b")

  local passed = legacy_ok and update_ok and tag_on_ok and sanitize_ok and clear_and_neg_ok and claim_prof_ok
  H.record(st, "actor_display_profile_decoupling", passed,
    string.format("legacy=%s update=%s tag_on=%s sanitize=%s clear_neg=%s claim=%s",
      tostring(legacy_ok), tostring(update_ok), tostring(tag_on_ok),
      tostring(sanitize_ok), tostring(clear_and_neg_ok), tostring(claim_prof_ok)))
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
