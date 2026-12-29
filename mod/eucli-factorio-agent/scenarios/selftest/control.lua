-- Factorio 2.1 native `--test-scenario eucli-factorio-agent/selftest` harness.
-- Multi-tick real-engine state machine orchestrating sync contracts, real walking,
-- real mining, real hand crafting + stats, build/fast-replace/negatives, ghost
-- construction, scripted repair, emergency stop/reset, and events polling.

local H = require("helpers")
local S = require("suites_sync")

local function init_state()
  local surface = game.surfaces[1]
  local force = game.forces["player"]
  H.prepare_arena(surface, force)
  storage.st = {
    phase = "sync_contracts",
    results = {},
    all_passed = true,
    finished = false,
    alpha_epoch = 0,
    alpha_unit = nil,
    beta_epoch = 0,
    beta_unit = nil,
    phase_start_tick = game.tick
  }
end

local function step_sync_contracts(st)
  if not S.run_initial_contracts(st) then
    H.finish_report(st)
    return
  end
  local mv = H.rpc({
    v = 1, rid = "st-move-1", actor_id = "alpha", epoch = st.alpha_epoch,
    action = "actor_move", args = { position = { x = 10, y = 0 }, radius = 1.2 }
  })
  local alpha_char = H.find_character_by_unit(game.surfaces[1], st.alpha_unit)
  if not (mv and mv.ok and mv.data.task_id and alpha_char) then
    H.record(st, "real_walking_no_teleport", false, "failed to start actor_move")
    H.finish_report(st)
    return
  end
  st.walk_task_id = mv.data.task_id
  st.walk_prev_pos = { x = alpha_char.position.x, y = alpha_char.position.y }
  st.walk_max_step = 0
  st.walk_speed_cap = (alpha_char.character_running_speed or 0.15) * 1.5 + 0.25
  st.phase = "walk_monitor"
  st.phase_start_tick = game.tick
end

local function step_walk_monitor(st)
  local surface = game.surfaces[1]
  local alpha_char = H.find_character_by_unit(surface, st.alpha_unit)
  if not (alpha_char and alpha_char.valid) then
    H.record(st, "real_walking_no_teleport", false, "alpha character lost")
    H.finish_report(st)
    return
  end
  local cur = { x = alpha_char.position.x, y = alpha_char.position.y }
  local step = H.distance(st.walk_prev_pos, cur)
  if step > st.walk_max_step then
    st.walk_max_step = step
  end
  st.walk_prev_pos = cur

  local ts = H.rpc({ v = 1, rid = "st-wstat-" .. tostring(game.tick), action = "task_status", args = { task_id = st.walk_task_id } })
  local status = ts and ts.ok and ts.data and ts.data.status or "unknown"
  if not st.walk_rid_active_checked and status == "running" then
    local by_rid = H.rpc({ v = 1, rid = "st-wrid-active", action = "task_status", args = { rid = "st-move-1" } })
    st.walk_rid_active_ok = by_rid and by_rid.ok and by_rid.data and by_rid.data.found == true
      and by_rid.data.status == "running" and by_rid.data.task_id == st.walk_task_id
    st.walk_rid_active_checked = true
  end
  if status == "completed" then
    local final_dist = H.distance(cur, { x = 10, y = 0 })
    local elapsed = game.tick - st.phase_start_tick
    local passed = (st.walk_max_step <= st.walk_speed_cap) and (final_dist <= 1.5) and (elapsed >= 15)
    H.record(st, "real_walking_no_teleport", passed,
      string.format("ticks=%d max_step=%.3f cap=%.3f dist=%.2f", elapsed, st.walk_max_step, st.walk_speed_cap, final_dist))
    st.phase = "mine_start"
    return
  end
  if status == "failed" or (game.tick - st.phase_start_tick) > 400 then
    H.record(st, "real_walking_no_teleport", false, "walk failed or timed out: status=" .. tostring(status))
    st.phase = "mine_start"
  end
end

local function step_mine_start(st)
  local surface = game.surfaces[1]
  local alpha_char = H.find_character_by_unit(surface, st.alpha_unit)
  local ore_pos = { x = alpha_char.position.x + 1.5, y = alpha_char.position.y }
  local ore = surface.create_entity({ name = "iron-ore", position = ore_pos, amount = 500 })
  st.ore_entity = ore
  st.ore_before_inv = alpha_char.get_item_count("iron-ore")
  st.ore_before_amt = ore and ore.amount or 0

  local mr = H.rpc({
    v = 1, rid = "st-mine-1", actor_id = "alpha", epoch = st.alpha_epoch,
    action = "actor_mine", args = { position = ore_pos, name = "iron-ore", count = 2 }
  })
  if not (mr and mr.ok and mr.data.task_id) then
    H.record(st, "real_mining_iron_ore", false, "failed to start actor_mine: " .. tostring(mr and mr.error and mr.error.message))
    st.phase = "craft_start"
    return
  end
  st.mine_task_id = mr.data.task_id
  st.phase = "mine_monitor"
  st.phase_start_tick = game.tick
end

local function step_mine_monitor(st)
  local ts = H.rpc({ v = 1, rid = "st-mstat-" .. tostring(game.tick), action = "task_status", args = { task_id = st.mine_task_id } })
  local status = ts and ts.ok and ts.data and ts.data.status or "unknown"
  if status == "completed" then
    local surface = game.surfaces[1]
    local alpha_char = H.find_character_by_unit(surface, st.alpha_unit)
    local gained = alpha_char.get_item_count("iron-ore") - st.ore_before_inv
    local after_amt = (st.ore_entity and st.ore_entity.valid) and st.ore_entity.amount or 0
    local depleted_amt = st.ore_before_amt - after_amt
    local elapsed = game.tick - st.phase_start_tick
    local passed = gained >= 2 and depleted_amt >= 2 and elapsed > 5
    H.record(st, "real_mining_iron_ore", passed,
      string.format("ticks=%d gained=%d ground_delta=%d", elapsed, gained, depleted_amt))
    st.phase = "craft_start"
    return
  end
  if status == "failed" or (game.tick - st.phase_start_tick) > 600 then
    H.record(st, "real_mining_iron_ore", false, "mine failed or timed out: status=" .. tostring(status))
    st.phase = "craft_start"
  end
end

local function step_craft_start(st)
  local surface = game.surfaces[1]
  local alpha_char = H.find_character_by_unit(surface, st.alpha_unit)
  alpha_char.insert({ name = "iron-plate", count = 10 })
  st.craft_plates_before = alpha_char.get_item_count("iron-plate")
  st.craft_gears_before = alpha_char.get_item_count("iron-gear-wheel")
  local stats = game.forces["player"].get_item_production_statistics(surface)
  st.craft_stats_before = stats.get_input_count("iron-gear-wheel")

  local cr = H.rpc({
    v = 1, rid = "st-craft-1", actor_id = "alpha", epoch = st.alpha_epoch,
    action = "actor_craft", args = { recipe = "iron-gear-wheel", count = 2 }
  })
  if not (cr and cr.ok and cr.data.task_id) then
    H.record(st, "real_hand_crafting_and_stats", false, "failed to start actor_craft: " .. tostring(cr and cr.error and cr.error.message))
    st.phase = "build_and_negatives"
    return
  end
  st.craft_task_id = cr.data.task_id
  st.phase = "craft_monitor"
  st.phase_start_tick = game.tick
end

local function step_craft_monitor(st)
  local ts = H.rpc({ v = 1, rid = "st-cstat-" .. tostring(game.tick), action = "task_status", args = { task_id = st.craft_task_id } })
  local status = ts and ts.ok and ts.data and ts.data.status or "unknown"
  if status == "completed" then
    local surface = game.surfaces[1]
    local alpha_char = H.find_character_by_unit(surface, st.alpha_unit)
    local plates_spent = st.craft_plates_before - alpha_char.get_item_count("iron-plate")
    local gears_gained = alpha_char.get_item_count("iron-gear-wheel") - st.craft_gears_before
    local stats_after = game.forces["player"].get_item_production_statistics(surface).get_input_count("iron-gear-wheel")
    local stats_delta = stats_after - st.craft_stats_before
    local elapsed = game.tick - st.phase_start_tick
    local passed = plates_spent == 4 and gears_gained == 2 and stats_delta >= 2 and elapsed > 5
    H.record(st, "real_hand_crafting_and_stats", passed,
      string.format("ticks=%d plates_spent=%d gears=%d stats_delta=%d", elapsed, plates_spent, gears_gained, stats_delta))
    st.phase = "build_and_negatives"
    return
  end
  if status == "failed" or (game.tick - st.phase_start_tick) > 300 then
    H.record(st, "real_hand_crafting_and_stats", false, "craft failed or timed out: status=" .. tostring(status))
    st.phase = "build_and_negatives"
  end
end

local function step_build_and_negatives(st)
  S.run_build_and_negatives(st)
  local surface = game.surfaces[1]
  local force = game.forces["player"]
  local alpha_char = H.find_character_by_unit(surface, st.alpha_unit)
  local base_x = math.floor(alpha_char.position.x)
  local base_y = math.floor(alpha_char.position.y)

  local ghost_pos = { x = base_x + 4.5, y = base_y - 3.5 }
  surface.create_entity({ name = "entity-ghost", inner_name = "stone-furnace", position = ghost_pos, force = force })
  alpha_char.insert({ name = "stone-furnace", count = 1 })
  st.ghost_pos = ghost_pos
  local gc = H.rpc({
    v = 1, rid = "st-construct-1", actor_id = "alpha", epoch = st.alpha_epoch,
    action = "actor_construct", args = { position = ghost_pos, radius = 12 }
  })
  st.construct_task_id = gc and gc.ok and gc.data.task_id or nil
  st.phase = "construct_monitor"
  st.phase_start_tick = game.tick
end

local function step_construct_monitor(st)
  local surface = game.surfaces[1]
  local ts = st.construct_task_id and H.rpc({ v = 1, rid = "st-gstat-" .. tostring(game.tick), action = "task_status", args = { task_id = st.construct_task_id } })
  local status = ts and ts.ok and ts.data and ts.data.status or "failed"
  if status == "completed" then
    local alpha_char = H.find_character_by_unit(surface, st.alpha_unit)
    local built = surface.find_entity("stone-furnace", st.ghost_pos)
    local passed = built ~= nil and built.valid and alpha_char.get_item_count("stone-furnace") == 0
    H.record(st, "real_ghost_construct", passed, passed and "revived stone-furnace" or "missing revived furnace")
    if passed then
      built.health = built.max_health * 0.5
      alpha_char.insert({ name = "repair-pack", count = 1 })
      local pack = alpha_char.get_main_inventory().find_item_stack("repair-pack")
      st.repair_dur_before = pack and pack.durability or 0
      st.repair_target = built
      local rp = H.rpc({
        v = 1, rid = "st-repair-1", actor_id = "alpha", epoch = st.alpha_epoch,
        action = "actor_repair", args = { unit_number = built.unit_number }
      })
      st.repair_task_id = rp and rp.ok and rp.data.task_id or nil
      st.phase = "repair_monitor"
      st.phase_start_tick = game.tick
      return
    end
    H.record(st, "real_script_repair", false, "skipped because construct failed")
    st.phase = "estop_start"
    return
  end
  if status == "failed" or (game.tick - st.phase_start_tick) > 300 then
    H.record(st, "real_ghost_construct", false, "construct timed out or failed: " .. tostring(status))
    H.record(st, "real_script_repair", false, "skipped")
    st.phase = "estop_start"
  end
end

local function step_repair_monitor(st)
  local surface = game.surfaces[1]
  local ts = st.repair_task_id and H.rpc({ v = 1, rid = "st-rstat-" .. tostring(game.tick), action = "task_status", args = { task_id = st.repair_task_id } })
  local status = ts and ts.ok and ts.data and ts.data.status or "failed"
  if status == "completed" then
    local alpha_char = H.find_character_by_unit(surface, st.alpha_unit)
    local full = st.repair_target and st.repair_target.valid and st.repair_target.health >= st.repair_target.max_health
    local pack = alpha_char.get_main_inventory().find_item_stack("repair-pack")
    local dur_used = (pack == nil) or (pack.durability < st.repair_dur_before)
    H.record(st, "real_script_repair", full and dur_used,
      string.format("full=%s dur_before=%.1f dur_after=%.1f", tostring(full), st.repair_dur_before or 0, pack and pack.durability or 0))
    st.phase = "quality_ghost_start"
    return
  end
  if status == "failed" or (game.tick - st.phase_start_tick) > 300 then
    H.record(st, "real_script_repair", false, "repair timed out or failed: " .. tostring(status))
    st.phase = "quality_ghost_start"
  end
end

local function step_quality_ghost_start(st)
  if script.active_mods["space-age"] == nil or not (prototypes.quality and prototypes.quality["uncommon"]) then
    H.record(st, "ghost_construct_quality_zero_cheat", true, "skipped (space-age quality inactive)")
    st.phase = "estop_start"
    return
  end
  local surface = game.surfaces[1]
  local force = game.forces["player"]
  local alpha_char = H.find_character_by_unit(surface, st.alpha_unit)
  local qpos = { x = math.floor(alpha_char.position.x) + 6, y = math.floor(alpha_char.position.y) - 6 }
  surface.create_entity({
    name = "entity-ghost",
    inner_name = "stone-furnace",
    quality = "uncommon",
    position = qpos,
    force = force
  })
  -- Give ONLY normal stone-furnace first: must NOT revive uncommon ghost!
  alpha_char.insert({ name = "stone-furnace", count = 1, quality = "normal" })
  st.qghost_pos = qpos
  st.qghost_normal_before = alpha_char.get_item_count({ name = "stone-furnace", quality = "normal" })
  local gc1 = H.rpc({
    v = 1, rid = "st-qconstruct-1", actor_id = "alpha", epoch = st.alpha_epoch,
    action = "actor_construct", args = { position = qpos, radius = 12 }
  })
  st.qconstruct1_id = gc1 and gc1.ok and gc1.data.task_id or nil
  st.phase = "quality_ghost_verify_reject"
  st.phase_start_tick = game.tick
end

local function step_quality_ghost_verify_reject(st)
  local surface = game.surfaces[1]
  local ts = st.qconstruct1_id and H.rpc({ v = 1, rid = "st-qg1-" .. tostring(game.tick), action = "task_status", args = { task_id = st.qconstruct1_id } })
  local status = ts and ts.ok and ts.data and ts.data.status or "failed"
  if status == "completed" or status == "failed" or (game.tick - st.phase_start_tick) > 120 then
    local alpha_char = H.find_character_by_unit(surface, st.alpha_unit)
    local ghost_still = surface.find_entities_filtered({ position = st.qghost_pos, radius = 1, type = "entity-ghost" })
    local any_built = surface.find_entities_filtered({ position = st.qghost_pos, radius = 1, name = "stone-furnace" })
    local normal_kept = alpha_char.get_item_count({ name = "stone-furnace", quality = "normal" }) == st.qghost_normal_before
    st.qghost_rejected_normal = (#ghost_still == 1) and normal_kept and (#any_built == 0)
    -- Now provide exact uncommon stone-furnace and verify clean revival.
    alpha_char.insert({ name = "stone-furnace", count = 1, quality = "uncommon" })
    local gc2 = H.rpc({
      v = 1, rid = "st-qconstruct-2", actor_id = "alpha", epoch = st.alpha_epoch,
      action = "actor_construct", args = { position = st.qghost_pos, radius = 12 }
    })
    st.qconstruct2_id = gc2 and gc2.ok and gc2.data.task_id or nil
    st.phase = "quality_ghost_verify_accept"
    st.phase_start_tick = game.tick
  end
end

local function step_quality_ghost_verify_accept(st)
  local surface = game.surfaces[1]
  local ts = st.qconstruct2_id and H.rpc({ v = 1, rid = "st-qg2-" .. tostring(game.tick), action = "task_status", args = { task_id = st.qconstruct2_id } })
  local status = ts and ts.ok and ts.data and ts.data.status or "failed"
  if status == "completed" then
    local alpha_char = H.find_character_by_unit(surface, st.alpha_unit)
    local built = surface.find_entity({ name = "stone-furnace", quality = "uncommon" }, st.qghost_pos)
    local built_uncommon = built ~= nil and built.valid and built.quality ~= nil and built.quality.name == "uncommon"
    local unc_rem = alpha_char.get_item_count({ name = "stone-furnace", quality = "uncommon" })
    local norm_rem = alpha_char.get_item_count({ name = "stone-furnace", quality = "normal" })
    local ok_all = st.qghost_rejected_normal and built_uncommon and unc_rem == 0 and norm_rem == st.qghost_normal_before
    H.record(st, "ghost_construct_quality_zero_cheat", ok_all,
      string.format("reject_normal=%s built_uncommon=%s unc_rem=%d norm_rem=%d",
        tostring(st.qghost_rejected_normal), tostring(built_uncommon), unc_rem, norm_rem))
    st.phase = "estop_start"
    return
  end
  if status == "failed" or (game.tick - st.phase_start_tick) > 200 then
    H.record(st, "ghost_construct_quality_zero_cheat", false, "quality construct failed: status=" .. tostring(status))
    st.phase = "estop_start"
  end
end

local function step_estop_start(st)
  local mv = H.rpc({
    v = 1, rid = "st-beta-move", actor_id = "beta", epoch = st.beta_epoch,
    action = "actor_move", args = { position = { x = 24, y = -6 }, radius = 1.2 }
  })
  st.beta_task_id = mv and mv.ok and mv.data.task_id or nil
  st.phase = "estop_verify"
  st.phase_start_tick = game.tick
end

local function step_estop_verify(st)
  if game.tick - st.phase_start_tick < 15 then
    return
  end
  local before_ts = st.beta_task_id and H.rpc({ v = 1, rid = "st-bstat-pre", action = "task_status", args = { task_id = st.beta_task_id } })
  st.estop_running_before = before_ts and before_ts.ok and before_ts.data.status == "running"

  local estop = H.rpc({ v = 1, rid = "st-estop-1", action = "emergency_stop", args = { reason = "selftest-halt" } })
  local after_ts = st.beta_task_id and H.rpc({ v = 1, rid = "st-bstat-post", action = "task_status", args = { task_id = st.beta_task_id } })
  local beta_char = H.find_character_by_unit(game.surfaces[1], st.beta_unit)
  st.estop_ok = estop and estop.ok == true
  st.estop_after_status = after_ts and after_ts.ok and after_ts.data and after_ts.data.status or "missing"
  st.estop_imm_walk = beta_char and beta_char.walking_state.walking
  st.estop_beta_pos = beta_char and { x = beta_char.position.x, y = beta_char.position.y } or nil

  local blocked = H.rpc({
    v = 1, rid = "st-estop-blocked", actor_id = "alpha", epoch = st.alpha_epoch,
    action = "actor_place", args = { name = "wooden-chest", position = { x = 8.5, y = 4.5 } }
  })
  st.estop_write_refused = blocked and blocked.ok == false and blocked.error
    and blocked.error.code == "EMERGENCY_STOPPED" and blocked.error.effect == "not_happened"

  st.phase = "estop_hold"
  st.phase_start_tick = game.tick
end

local function step_estop_hold(st)
  if game.tick - st.phase_start_tick < 10 then
    return
  end
  local beta_char = H.find_character_by_unit(game.surfaces[1], st.beta_unit)
  local hold_walk = beta_char and beta_char.walking_state.walking
  local drift = (beta_char and st.estop_beta_pos) and H.distance(beta_char.position, st.estop_beta_pos) or 999
  local halted = (st.estop_after_status == "cancelled") and (hold_walk == false) and (drift < 0.01)

  local reset = H.rpc({ v = 1, rid = "st-ereset-1", action = "emergency_reset", args = { reason = "selftest-resume" } })
  local hb = H.rpc({ v = 1, rid = "st-hb-1", actor_id = "alpha", epoch = st.alpha_epoch, action = "heartbeat" })
  local status_r = H.rpc({ v = 1, rid = "st-astat-1", actor_id = "alpha", action = "actor_status" })
  local resumed_ok = reset and reset.ok and hb and hb.ok and status_r and status_r.ok and status_r.data.epoch == st.alpha_epoch

  H.record(st, "negative_emergency_stop_and_reset",
    st.estop_running_before and st.estop_ok and halted and st.estop_write_refused and resumed_ok,
    string.format("pre_run=%s after=%s imm_walk=%s hold_walk=%s drift=%.3f refused=%s resumed=%s",
      tostring(st.estop_running_before), tostring(st.estop_after_status), tostring(st.estop_imm_walk),
      tostring(hold_walk), drift, tostring(st.estop_write_refused), tostring(resumed_ok)))

  -- WAL reconciliation by rid: active task, archived task, sync write ok/fail, and unknown rid/task_id -> found=false
  local r_arch = H.rpc({ v = 1, rid = "st-rec-arch", action = "task_status", args = { rid = "st-move-1" } })
  local r_sync_ok = H.rpc({ v = 1, rid = "st-rec-sync-ok", action = "task_status", args = { rid = "st-place-1" } })
  local r_sync_err = H.rpc({ v = 1, rid = "st-rec-sync-err", action = "task_status", args = { rid = "st-neg-noitem" } })
  local r_miss_rid = H.rpc({ v = 1, rid = "st-rec-miss-rid", action = "task_status", args = { rid = "never-existed-rid-999" } })
  local r_miss_tid = H.rpc({ v = 1, rid = "st-rec-miss-tid", action = "task_status", args = { task_id = "task-never-999" } })
  local rec_ok = (st.walk_rid_active_ok == true)
    and r_arch and r_arch.ok and r_arch.data.found == true and r_arch.data.status == "completed" and r_arch.data.task_id == st.walk_task_id
    and r_sync_ok and r_sync_ok.ok and r_sync_ok.data.found == true and r_sync_ok.data.status == "completed"
    and r_sync_ok.data.result and r_sync_ok.data.result.name == "wooden-chest"
    and r_sync_err and r_sync_err.ok and r_sync_err.data.found == true and r_sync_err.data.status == "failed"
    and r_sync_err.data.error and r_sync_err.data.error.code == "NO_ITEMS"
    and r_miss_rid and r_miss_rid.ok and r_miss_rid.data.found == false and r_miss_rid.data.status == "not_happened"
    and r_miss_tid and r_miss_tid.ok and r_miss_tid.data.found == false and r_miss_tid.data.status == "not_happened"
  H.record(st, "task_status_rid_reconcile", rec_ok,
    string.format("active=%s arch=%s sync_ok=%s sync_err=%s miss_rid=%s miss_tid=%s",
      tostring(st.walk_rid_active_ok),
      tostring(r_arch and r_arch.data and r_arch.data.status),
      tostring(r_sync_ok and r_sync_ok.data and r_sync_ok.data.status),
      tostring(r_sync_err and r_sync_err.data and r_sync_err.data.status),
      tostring(r_miss_rid and r_miss_rid.data and r_miss_rid.data.found),
      tostring(r_miss_tid and r_miss_tid.data and r_miss_tid.data.found)))

  local esum = H.rpc({ v = 1, rid = "st-esum-1", actor_id = "alpha", action = "events_summary" })
  local epoll = H.rpc({ v = 1, rid = "st-epoll-1", actor_id = "alpha", action = "events_poll", args = { scope = "both", limit = 50 } })
  local ev_ok = esum and esum.ok and esum.data.global and esum.data.global.latest_seq >= 1
    and epoll and epoll.ok and epoll.data.actor and epoll.data.actor.count >= 1
  H.record(st, "events_summary_and_poll", ev_ok,
    string.format("global_seq=%s actor_events=%s",
      tostring(esum and esum.data and esum.data.global and esum.data.global.latest_seq),
      tostring(epoll and epoll.data and epoll.data.actor and epoll.data.actor.count)))

  H.finish_report(st)
end

script.on_event(defines.events.on_tick, function()
  if not storage.st then
    init_state()
    return
  end
  local st = storage.st
  if st.finished then
    return
  end
  if st.phase == "sync_contracts" then
    step_sync_contracts(st)
  elseif st.phase == "walk_monitor" then
    step_walk_monitor(st)
  elseif st.phase == "mine_start" then
    step_mine_start(st)
  elseif st.phase == "mine_monitor" then
    step_mine_monitor(st)
  elseif st.phase == "craft_start" then
    step_craft_start(st)
  elseif st.phase == "craft_monitor" then
    step_craft_monitor(st)
  elseif st.phase == "build_and_negatives" then
    step_build_and_negatives(st)
  elseif st.phase == "construct_monitor" then
    step_construct_monitor(st)
  elseif st.phase == "repair_monitor" then
    step_repair_monitor(st)
  elseif st.phase == "quality_ghost_start" then
    step_quality_ghost_start(st)
  elseif st.phase == "quality_ghost_verify_reject" then
    step_quality_ghost_verify_reject(st)
  elseif st.phase == "quality_ghost_verify_accept" then
    step_quality_ghost_verify_accept(st)
  elseif st.phase == "estop_start" then
    step_estop_start(st)
  elseif st.phase == "estop_verify" then
    step_estop_verify(st)
  elseif st.phase == "estop_hold" then
    step_estop_hold(st)
  end
end)
