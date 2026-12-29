-- scenarios/selftest/suites_sync.lua: synchronous protocol contracts, dual-actor lease
-- fencing, idempotency, UTF-8 bidirectional chunking, build/transfer/fast-replace/configure,
-- and all negative zero-cheat guard assertions.

local H = require("helpers")

local M = {}

function M.run_initial_contracts(st)
  local has_iface = remote.interfaces["eucli_factorio_agent"] ~= nil
  H.record(st, "remote_interface_registered", has_iface, has_iface and "ok" or "missing remote interface")
  if not has_iface then
    return false
  end

  local ping_r = H.rpc({ v = 1, rid = "st-ping-1", action = "ping" })
  H.record(st, "dispatch_ping", ping_r and ping_r.ok and ping_r.data and ping_r.data.pong == true, "pong")

  local ver_r = H.rpc({ v = 1, rid = "st-ver-1", action = "version" })
  H.record(st, "dispatch_version", ver_r and ver_r.ok and ver_r.data and ver_r.data.protocol_version == 1, "v1")

  local bad_r = H.rpc({ v = 1, rid = "st-bad-1", action = "nonexistent_action" })
  H.record(st, "dispatch_unknown_action_rejected",
    bad_r and bad_r.ok == false and bad_r.error and bad_r.error.code == "UNKNOWN_ACTION" and bad_r.error.effect == "not_happened",
    "not_happened")

  -- Claim two independent actors + monotonic epoch + stale epoch rejection
  local c_alpha = H.rpc({ v = 1, rid = "st-claim-a1", action = "actor_claim", args = { actor_id = "alpha", position = { x = 0, y = 0 } } })
  local c_beta = H.rpc({ v = 1, rid = "st-claim-b1", action = "actor_claim", args = { actor_id = "beta", position = { x = 0, y = -6 } } })
  local a_ok = c_alpha and c_alpha.ok and c_alpha.data.epoch == 1 and c_alpha.data.unit_number ~= nil
  local b_ok = c_beta and c_beta.ok and c_beta.data.epoch == 1 and c_beta.data.unit_number ~= nil
  local distinct = a_ok and b_ok and c_alpha.data.unit_number ~= c_beta.data.unit_number

  local c_alpha2 = H.rpc({ v = 1, rid = "st-claim-a2", action = "actor_claim", args = { actor_id = "alpha" } })
  local re_ok = c_alpha2 and c_alpha2.ok and c_alpha2.data.epoch == 2
  local stale_r = H.rpc({
    v = 1, rid = "st-stale-1", actor_id = "alpha", epoch = 1,
    action = "actor_move", args = { position = { x = 5, y = 0 } }
  })
  local lease_blocked = stale_r and stale_r.ok == false and stale_r.error
    and stale_r.error.code == "LEASE_CONFLICT" and stale_r.error.effect == "not_happened"

  H.record(st, "dual_actors_claim_and_lease_fence", distinct and re_ok and lease_blocked,
    string.format("distinct=%s epoch2=%s lease_conflict=%s", tostring(distinct), tostring(re_ok), tostring(lease_blocked)))
  if not (distinct and re_ok) then
    return false
  end
  st.alpha_epoch = c_alpha2.data.epoch
  st.alpha_unit = c_alpha2.data.unit_number
  st.beta_epoch = c_beta.data.epoch
  st.beta_unit = c_beta.data.unit_number

  -- Idempotency cache hit & mismatch clash
  local idem1 = H.rpc({ v = 1, rid = "st-idem-1", action = "emergency_reset", args = { reason = "idem-alpha" } })
  local idem2 = H.rpc({ v = 1, rid = "st-idem-1", action = "emergency_reset", args = { reason = "idem-alpha" } })
  local clash = H.rpc({ v = 1, rid = "st-idem-1", action = "emergency_reset", args = { reason = "idem-different" } })
  local idem_ok = idem1 and idem1.ok and idem2 and idem2.ok and idem1.tick == idem2.tick
    and clash and clash.ok == false and clash.error
    and clash.error.code == "IDEMPOTENCY_CLASH" and clash.error.effect == "not_happened"
  H.record(st, "idempotency_cache_and_clash", idem_ok,
    "clash_code=" .. tostring(clash and clash.error and clash.error.code))

  -- UTF-8 Chinese bidirectional chunking aligned with Go internal/rcon/chunking.go
  -- Tests both data mode (echo_chunked) and response mode (chunk_response=true).
  local utf8_sample = "异星工厂2.1空间时代-零作弊多角色协议测试-铁矿采掘与产线调度★" .. string.rep("中文分片边界校验测试_", 6)
  local chunk_id = "up-utf8-1"
  local half = math.floor(#utf8_sample / 2)
  local put1 = H.rpc({ v = 1, rid = "st-cput-1", action = "chunk_put", args = { chunk_id = chunk_id, index = 1, total = 2, data = string.sub(utf8_sample, 1, half) } })
  local put2 = H.rpc({ v = 1, rid = "st-cput-2", action = "chunk_put", args = { chunk_id = chunk_id, index = 2, total = 2, data = string.sub(utf8_sample, half + 1) } })
  local com = H.rpc({ v = 1, rid = "st-ccom-1", action = "chunk_commit", args = { chunk_id = chunk_id, total = 2, echo_chunked = true, chunk_size = 23 } })
  local rebuilt = {}
  local chunk_valid_utf8 = true
  if com and com.ok and com.data and com.data.chunk_id and com.data.mode == "data" then
    local total_out = com.data.total or 0
    for idx = 1, total_out do
      local g = H.rpc({ v = 1, rid = "st-cget-" .. tostring(idx), action = "chunk_get", args = { chunk_id = com.data.chunk_id, index = idx } })
      if not (g and g.ok and type(g.data.data) == "string" and g.data.chunk_id == com.data.chunk_id and g.data.total == total_out) then
        chunk_valid_utf8 = false
        break
      end
      local first_b = string.byte(g.data.data, 1)
      if first_b and first_b >= 128 and first_b <= 191 then
        chunk_valid_utf8 = false
      end
      rebuilt[#rebuilt + 1] = g.data.data
    end
  else
    chunk_valid_utf8 = false
  end

  -- Also verify mode="response" full envelope chunking over chunk_put + chunk_commit + chunk_get
  local inner_json = helpers.table_to_json({ v = 1, rid = "st-cresp-1", action = "version" })
  local put_r = H.rpc({ v = 1, rid = "st-cput-r1", action = "chunk_put", args = { chunk_id = "up-resp-1", index = 1, total = 1, data = inner_json } })
  local com_r = H.rpc({ v = 1, rid = "st-cresp-1", action = "chunk_commit", args = { chunk_id = "up-resp-1", total = 1, chunk_response = true, chunk_size = 37 } })
  local resp_mode_ok = false
  if put_r and put_r.ok and com_r and com_r.ok and com_r.data and com_r.data.mode == "response" and com_r.data.chunk_id then
    local parts = {}
    local ok_all = true
    for idx = 1, (com_r.data.total or 0) do
      local g = H.rpc({ v = 1, rid = "st-cget-r-" .. tostring(idx), action = "chunk_get", args = { chunk_id = com_r.data.chunk_id, index = idx } })
      if not (g and g.ok and type(g.data.data) == "string") then
        ok_all = false
        break
      end
      parts[#parts + 1] = g.data.data
    end
    if ok_all then
      local ok_dec, decoded = pcall(helpers.json_to_table, table.concat(parts))
      resp_mode_ok = ok_dec and type(decoded) == "table" and decoded.ok == true and decoded.rid == "st-cresp-1"
        and decoded.data and decoded.data.protocol_version == 1
    end
  end

  local roundtrip_ok = put1 and put1.ok and put2 and put2.ok and chunk_valid_utf8 and (table.concat(rebuilt) == utf8_sample) and resp_mode_ok
  H.record(st, "utf8_bidirectional_chunking", roundtrip_ok,
    string.format("bytes=%d chunks=%s exact=%s resp_mode=%s",
      #utf8_sample, tostring(com and com.data and com.data.total), tostring(table.concat(rebuilt) == utf8_sample), tostring(resp_mode_ok)))
  return true
end

function M.run_build_and_negatives(st)
  local surface = game.surfaces[1]
  local force = game.forces["player"]
  local alpha_char = H.find_character_by_unit(surface, st.alpha_unit)
  local base_x = math.floor(alpha_char.position.x)
  local base_y = math.floor(alpha_char.position.y)

  alpha_char.insert({ name = "wooden-chest", count = 2 })
  alpha_char.insert({ name = "iron-chest", count = 1 })
  alpha_char.insert({ name = "assembling-machine-1", count = 2 })
  alpha_char.insert({ name = "transport-belt", count = 1 })
  alpha_char.insert({ name = "coal", count = 10 })

  -- Place wooden-chest, transfer put/take, fast-replace -> iron-chest (explicit inventory deduction check)
  local chest_pos = { x = base_x + 2.5, y = base_y + 2.5 }
  local p1 = H.rpc({
    v = 1, rid = "st-place-1", actor_id = "alpha", epoch = st.alpha_epoch,
    action = "actor_place", args = { name = "wooden-chest", position = chest_pos }
  })
  local wood_after_place = alpha_char.get_item_count("wooden-chest")
  local t_put = H.rpc({
    v = 1, rid = "st-tr-put", actor_id = "alpha", epoch = st.alpha_epoch,
    action = "actor_transfer", args = { direction = "put", position = chest_pos, item = "coal", count = 5 }
  })
  local t_take = H.rpc({
    v = 1, rid = "st-tr-take", actor_id = "alpha", epoch = st.alpha_epoch,
    action = "actor_transfer", args = { direction = "take", position = chest_pos, item = "coal", count = 2 }
  })
  local p_fr = H.rpc({
    v = 1, rid = "st-place-fr", actor_id = "alpha", epoch = st.alpha_epoch,
    action = "actor_place", args = { name = "iron-chest", position = chest_pos, fast_replace = true }
  })
  local iron_chest_rem = alpha_char.get_item_count("iron-chest")
  local wood_refunded = alpha_char.get_item_count("wooden-chest")
  local upgraded = surface.find_entity("iron-chest", chest_pos)
  local coal_in_upgraded = upgraded and upgraded.get_item_count("coal") or -1

  -- Place assembling-machine-1 & set recipe; place transport-belt & rotate
  local asm_pos = { x = base_x - 3.5, y = base_y + 3.5 }
  local p_asm = H.rpc({
    v = 1, rid = "st-place-asm", actor_id = "alpha", epoch = st.alpha_epoch,
    action = "actor_place", args = { name = "assembling-machine-1", position = asm_pos }
  })
  local cfg_rec = H.rpc({
    v = 1, rid = "st-cfg-rec", actor_id = "alpha", epoch = st.alpha_epoch,
    action = "actor_configure", args = { op = "set_recipe", position = asm_pos, recipe = "iron-gear-wheel" }
  })
  local asm_ent = surface.find_entity("assembling-machine-1", asm_pos)
  local asm_rec_ok = asm_ent and asm_ent.get_recipe() and asm_ent.get_recipe().name == "iron-gear-wheel"

  local belt_pos = { x = base_x + 3.5, y = base_y + 1.5 }
  local p_belt = H.rpc({
    v = 1, rid = "st-place-belt", actor_id = "alpha", epoch = st.alpha_epoch,
    action = "actor_place", args = { name = "transport-belt", position = belt_pos, direction = "north" }
  })
  local cfg_rot = H.rpc({
    v = 1, rid = "st-cfg-rot", actor_id = "alpha", epoch = st.alpha_epoch,
    action = "actor_configure", args = { op = "rotate", position = belt_pos }
  })
  local rot_ok = p_belt and p_belt.ok and cfg_rot and cfg_rot.ok and cfg_rot.data.rotated == true and cfg_rot.data.before ~= cfg_rot.data.after

  local build_ok = p1 and p1.ok and wood_after_place == 1
    and t_put and t_put.ok and t_put.data.transferred == 5
    and t_take and t_take.ok and t_take.data.transferred == 2
    and p_fr and p_fr.ok and iron_chest_rem == 0 and wood_refunded == 2 and coal_in_upgraded == 3
    and p_asm and p_asm.ok and cfg_rec and cfg_rec.ok and asm_rec_ok and rot_ok
  H.record(st, "real_build_transfer_fast_replace_configure", build_ok,
    string.format("iron_rem=%d wood_ref=%d coal=%d asm_rec=%s rot=%s",
      iron_chest_rem, wood_refunded, coal_in_upgraded, tostring(asm_rec_ok), tostring(rot_ok)))

  -- Negative 1: OUT_OF_REACH build on charted spot (22 tiles away)
  local far_pos = { x = base_x + 22.5, y = base_y + 0.5 }
  local wood_before_far = alpha_char.get_item_count("wooden-chest")
  local neg_far = H.rpc({
    v = 1, rid = "st-neg-far", actor_id = "alpha", epoch = st.alpha_epoch,
    action = "actor_place", args = { name = "wooden-chest", position = far_pos }
  })
  local reach_ok = neg_far and neg_far.ok == false and neg_far.error
    and neg_far.error.code == "OUT_OF_REACH" and neg_far.error.effect == "not_happened"
    and alpha_char.get_item_count("wooden-chest") == wood_before_far
    and surface.find_entity("wooden-chest", far_pos) == nil
  H.record(st, "negative_out_of_reach_build", reach_ok,
    "code=" .. tostring(neg_far and neg_far.error and neg_far.error.code))

  -- Negative 2: NO_ITEMS build
  local neg_noitem = H.rpc({
    v = 1, rid = "st-neg-noitem", actor_id = "alpha", epoch = st.alpha_epoch,
    action = "actor_place", args = { name = "steel-chest", position = { x = base_x + 3.5, y = base_y + 2.5 } }
  })
  local noitem_ok = neg_noitem and neg_noitem.ok == false and neg_noitem.error
    and neg_noitem.error.code == "NO_ITEMS" and neg_noitem.error.effect == "not_happened"
  H.record(st, "negative_no_items_build", noitem_ok,
    "code=" .. tostring(neg_noitem and neg_noitem.error and neg_noitem.error.code))

  -- Negative 3: COLLISION build (overlapping iron-chest without fast_replace)
  local neg_col = H.rpc({
    v = 1, rid = "st-neg-col", actor_id = "alpha", epoch = st.alpha_epoch,
    action = "actor_place", args = { name = "assembling-machine-1", position = chest_pos }
  })
  local col_ok = neg_col and neg_col.ok == false and neg_col.error
    and neg_col.error.code == "COLLISION" and neg_col.error.effect == "not_happened"
    and neg_col.error.details and type(neg_col.error.details.blockers) == "table" and #neg_col.error.details.blockers >= 1
  H.record(st, "negative_collision_build", col_ok,
    "code=" .. tostring(neg_col and neg_col.error and neg_col.error.code))

  -- Negative 4: Forbidden natural-only deconstruct of player building & base_supply zero-theft
  local foreign_pos = { x = base_x - 2.5, y = base_y - 2.5 }
  local foreign_chest = surface.create_entity({ name = "wooden-chest", position = foreign_pos, force = force })
  foreign_chest.insert({ name = "iron-plate", count = 10 })
  local ins = surface.create_entity({ name = "inserter", position = { x = foreign_pos.x, y = foreign_pos.y - 1 }, force = force, direction = defines.direction.north })
  for _ = 1, 4 do
    local pp = ins.pickup_position
    if math.abs(pp.x - foreign_pos.x) < 0.6 and math.abs(pp.y - foreign_pos.y) < 0.6 then
      break
    end
    ins.rotate()
  end

  local neg_decon = H.rpc({
    v = 1, rid = "st-neg-decon", actor_id = "alpha", epoch = st.alpha_epoch,
    action = "actor_configure", args = { op = "deconstruct", position = foreign_pos, natural_only = true }
  })
  local neg_steal = H.rpc({
    v = 1, rid = "st-neg-steal", actor_id = "alpha", epoch = st.alpha_epoch,
    action = "actor_transfer", args = { direction = "take", position = foreign_pos, item = "iron-plate", count = 5 }
  })
  local guard_ok = neg_decon and neg_decon.ok == false and neg_decon.error
    and neg_decon.error.code == "FORBIDDEN_TARGET" and neg_decon.error.effect == "not_happened"
    and neg_steal and neg_steal.ok == false and neg_steal.error
    and neg_steal.error.code == "FORBIDDEN_TARGET" and neg_steal.error.effect == "not_happened"
    and foreign_chest.valid and foreign_chest.get_item_count("iron-plate") == 10
  H.record(st, "negative_forbidden_deconstruct_and_base_supply", guard_ok,
    string.format("decon=%s steal=%s plates=%d",
      tostring(neg_decon and neg_decon.error and neg_decon.error.code),
      tostring(neg_steal and neg_steal.error and neg_steal.error.code),
      foreign_chest.get_item_count("iron-plate")))
end

return M
