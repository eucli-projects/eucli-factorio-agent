-- scenarios/selftest/suites_stage2.lua: Stage 2 real-engine Tier 1 test suites.
-- Verifies world_overview (grid + planet_profile + incremental building index),
-- world_observe (binary byte paging + projection + as_of_tick), entity_inspect
-- (2.1 belt_shape/fluids/inserter), blueprint_plan (dry_run, stale lock, tech lock,
-- remove guard, occupancy 'd', trace_belt, check_train_stop, find_buildable,
-- natural-only deconstruction), world_annotate, queue_submit, and reflex.

local H = require("helpers")
local SV = require("suites_visual")

local M = {}

local function run_overview_test(st, surface, force)
  local furn_pos = { x = -20.5, y = -20.5 }
  local belt_pos = { x = -18.5, y = -20.5 }
  local furn = surface.create_entity({ name = "stone-furnace", position = furn_pos, force = force, raise_built = true })
  local belt = surface.create_entity({ name = "transport-belt", position = belt_pos, direction = defines.direction.east, force = force, raise_built = true })

  local ov1 = H.rpc({ v = 1, rid = "st2-ov-1", action = "world_overview", args = { cell_size = 32 } })
  local rev1 = ov1 and ov1.ok and ov1.data and ov1.data.world_rev or 0
  local idx1 = ov1 and ov1.ok and ov1.data and ov1.data.building_index or nil
  local prof = ov1 and ov1.ok and ov1.data and ov1.data.planet_profile or nil

  local has_furn = idx1 and idx1.by_type and (idx1.by_type["furnace"] or 0) >= 1
  local no_belt_in_idx = idx1 and idx1.by_type and idx1.by_type["transport-belt"] == nil
  local prof_ok = prof and prof.surface == "nauvis" and type(prof.mineable_resources) == "table" and #prof.mineable_resources >= 1
    and type(prof.fluid_tiles) == "table" and #prof.fluid_tiles >= 1

  local idx_before = idx1 and idx1.indexed_count or 0
  if furn and furn.valid then furn.destroy({ raise_destroy = true }) end
  if belt and belt.valid then belt.destroy({ raise_destroy = true }) end

  local ov2 = H.rpc({ v = 1, rid = "st2-ov-2", action = "world_overview", args = { cell_size = 32 } })
  local rev2 = ov2 and ov2.ok and ov2.data and ov2.data.world_rev or 0
  local idx_after = ov2 and ov2.ok and ov2.data and ov2.data.building_index and ov2.data.building_index.indexed_count or -1

  local passed = ov1 and ov1.ok and ov1.data.charted_chunks >= 4 and #ov1.data.cells >= 1
    and prof_ok and has_furn and no_belt_in_idx and rev2 > rev1 and idx_after == (idx_before - 1)
  H.record(st, "perception_world_overview_profile_and_index", passed,
    string.format("chunks=%s cells=%s rev=%d->%d idx=%d->%d prof=%s",
      tostring(ov1 and ov1.data and ov1.data.charted_chunks),
      tostring(ov1 and ov1.data and #ov1.data.cells),
      rev1, rev2, idx_before, idx_after, tostring(prof_ok)))
end

local function run_observe_test(st, surface, force)
  local spawned = {}
  for i = 0, 11 do
    local e = surface.create_entity({ name = "wooden-chest", position = { x = -24.5 + i, y = -16.5 }, force = force })
    if e and e.valid then spawned[#spawned + 1] = e end
  end

  local seen, pages, all_under_cap, no_dups = {}, 0, true, true
  local cursor, last_resp = nil, nil
  local total_collected = 0
  for step = 1, 20 do
    local resp = H.rpc({
      v = 1, rid = "st2-obs-p" .. tostring(step), action = "world_observe",
      args = { center = { x = -18.5, y = -16.5 }, radius = 10, names = { "wooden-chest" }, max_bytes = 600, cursor = cursor }
    })
    if not (resp and resp.ok and resp.data) then
      all_under_cap = false
      break
    end
    pages = pages + 1
    last_resp = resp
    if (resp.data.bytes or 9999) > 600 then
      all_under_cap = false
    end
    for _, row in ipairs(resp.data.entities or {}) do
      local uid = row.unit_number
      if uid and seen[uid] then no_dups = false end
      if uid then seen[uid] = true end
      total_collected = total_collected + 1
    end
    cursor = resp.data.next_cursor
    if not cursor then break end
  end

  local proj = H.rpc({
    v = 1, rid = "st2-obs-proj", action = "world_observe",
    args = { position = { x = -18.5, y = -16.5 }, radius = 10, type = "container", name = "wooden-chest", fields = { "unit_number", "position" } }
  })
  local sample = proj and proj.ok and proj.data and proj.data.entities and proj.data.entities[1]
  local proj_ok = sample ~= nil and proj.data.total_matched == 12
    and sample.unit_number ~= nil and sample.position ~= nil and sample.name == nil and sample.type == nil
  local final_ok = last_resp and last_resp.data.selection_complete == true and last_resp.data.truncated == false
    and type(last_resp.data.as_of_tick) == "number"

  for i = 1, #spawned do if spawned[i].valid then spawned[i].destroy() end end

  local passed = pages >= 2 and all_under_cap and no_dups and total_collected == 12 and proj_ok and final_ok
  H.record(st, "perception_world_observe_binary_paging_and_projection", passed,
    string.format("pages=%d collected=%d under_cap=%s no_dups=%s proj=%s",
      pages, total_collected, tostring(all_under_cap), tostring(no_dups), tostring(proj_ok)))
end

local function run_inspect_test(st, surface, force)
  local b_in = surface.create_entity({ name = "transport-belt", position = { x = -20.5, y = -10.5 }, direction = defines.direction.east, force = force })
  local b_turn = surface.create_entity({ name = "transport-belt", position = { x = -19.5, y = -10.5 }, direction = defines.direction.south, force = force })
  local p1 = surface.create_entity({ name = "pipe", position = { x = -16.5, y = -10.5 }, force = force })
  local p2 = surface.create_entity({ name = "pipe", position = { x = -15.5, y = -10.5 }, force = force })
  if p1 and p1.valid then p1.insert_fluid({ name = "water", amount = 50, temperature = 15 }) end
  local ins = surface.create_entity({ name = "inserter", position = { x = -13.5, y = -10.5 }, direction = defines.direction.north, force = force })

  local ib_in = b_in and H.rpc({ v = 1, rid = "st2-ins-belt-in", action = "entity_inspect", args = { unit_number = b_in.unit_number, position = b_in.position } })
  local ib = b_turn and H.rpc({ v = 1, rid = "st2-ins-belt", action = "entity_inspect", args = { unit_number = b_turn.unit_number, position = b_turn.position } })
  local ip = p1 and H.rpc({ v = 1, rid = "st2-ins-pipe", action = "entity_inspect", args = { unit_number = p1.unit_number, position = p1.position } })
  local ii = ins and H.rpc({ v = 1, rid = "st2-ins-ins", action = "entity_inspect", args = { unit_number = ins.unit_number, position = ins.position } })

  local bshape = ib and ib.ok and ib.data.belt_shape or nil
  local belt_ok = ib_in and ib_in.ok and ib_in.data.belt_shape == "straight"
    and (bshape == "right" or bshape == "left")
    and ib.data.belt_neighbours and ib.data.belt_neighbours.inputs and #ib.data.belt_neighbours.inputs >= 1
  local fb1 = ip and ip.ok and ip.data.fluid_boxes and ip.data.fluid_boxes[1]
  local pipe_conn_ok = false
  if fb1 and type(fb1.connections) == "table" then
    for _, c in ipairs(fb1.connections) do
      if c.target and p2 and c.target.unit_number == p2.unit_number then pipe_conn_ok = true; break end
    end
  end
  local fluid_ok = ip and ip.ok and (ip.data.fluids_count or 0) >= 1 and fb1 and fb1.fluid and fb1.fluid.name == "water" and pipe_conn_ok
  local ins_ok = ii and ii.ok and ii.data.pickup_position ~= nil and ii.data.drop_position ~= nil
    and math.abs(ii.data.pickup_position.y - ii.data.drop_position.y) >= 1.5

  for _, e in ipairs({ b_in, b_turn, p1, p2, ins }) do if e and e.valid then e.destroy() end end

  H.record(st, "perception_entity_inspect_21_native_apis", belt_ok and fluid_ok and ins_ok,
    string.format("belt_shape=%s fluid_ok=%s ins_ok=%s",
      tostring(ib and ib.data and ib.data.belt_shape), tostring(fluid_ok), tostring(ins_ok)))
end

local function run_planning_ghosts_test(st, surface, force)
  local obs = H.rpc({ v = 1, rid = "st2-pl-obs", action = "world_observe", args = { center = { x = -18, y = 12 }, radius = 8 } })
  local as_of = obs and obs.ok and obs.data.as_of_tick or game.tick

  local dry = H.rpc({
    v = 1, rid = "st2-pl-dry", action = "blueprint_plan",
    args = {
      op = "place_ghosts", plan_id = "plan-s2", as_of_tick = as_of, dry_run = true,
      entities = {
        { name = "transport-belt", position = { x = -18.5, y = 12.5 }, direction = "east" },
        { name = "transport-belt", position = { x = -17.5, y = 12.5 }, direction = "east" }
      }
    }
  })
  local dry_ghosts = surface.find_entities_filtered({ position = { x = -18, y = 12.5 }, radius = 2, type = "entity-ghost" })
  local dry_ok = dry and dry.ok and dry.data.dry_run == true and dry.data.would_place == 2 and #dry_ghosts == 0

  local locked = H.rpc({
    v = 1, rid = "st2-pl-lock", action = "blueprint_plan",
    args = { op = "place_ghosts", as_of_tick = as_of, entities = { { name = "assembling-machine-3", position = { x = -18.5, y = 12.5 } } } }
  })
  local lock_ok = locked and locked.ok == false and locked.error and locked.error.code == "TECH_LOCKED" and locked.error.effect == "not_happened"

  -- Bystander ghost outside plan-s2 must never be deleted by plan-s2 diff or plan-s2 removal.
  local bystander = surface.create_entity({ name = "entity-ghost", inner_name = "stone-furnace", position = { x = -14.5, y = 12.5 }, force = force })
  local p1 = H.rpc({
    v = 1, rid = "st2-pl-p1", action = "blueprint_plan",
    args = {
      op = "place_ghosts", plan_id = "plan-s2", as_of_tick = game.tick,
      ghosts = {
        { name = "transport-belt", position = { x = -18.5, y = 12.5 }, direction = "east" },
        { name = "transport-belt", position = { x = -17.5, y = 12.5 }, direction = "east" }
      }
    }
  })
  local p1_replay = H.rpc({
    v = 1, rid = "st2-pl-p1", action = "blueprint_plan",
    args = {
      op = "place_ghosts", plan_id = "plan-s2", as_of_tick = game.tick,
      ghosts = {
        { name = "transport-belt", position = { x = -18.5, y = 12.5 }, direction = "east" },
        { name = "transport-belt", position = { x = -17.5, y = 12.5 }, direction = "east" }
      }
    }
  })
  local p1_clash = H.rpc({
    v = 1, rid = "st2-pl-p1", action = "blueprint_plan",
    args = { op = "place_ghosts", plan_id = "plan-s2", as_of_tick = game.tick, ghosts = { { name = "wooden-chest", position = { x = -18.5, y = 12.5 } } } }
  })
  local p2 = H.rpc({
    v = 1, rid = "st2-pl-p2", action = "blueprint_plan",
    args = {
      op = "place_ghosts", plan_id = "plan-s2", as_of_tick = game.tick,
      entities = {
        { name = "transport-belt", position = { x = -18.5, y = 12.5 }, direction = "east" },
        { name = "transport-belt", position = { x = -16.5, y = 12.5 }, direction = "east" }
      }
    }
  })
  local diff_ok = p1 and p1.ok and p1.data.placed_count == 2
    and p1_replay and p1_replay.ok and p1_replay.data.placed_count == 2
    and p1_clash and p1_clash.ok == false and p1_clash.error and p1_clash.error.code == "IDEMPOTENCY_CLASH"
    and p2 and p2.ok and p2.data.kept_count == 1 and p2.data.removed_count == 1 and p2.data.placed_count == 1
    and bystander and bystander.valid

  -- Stale optimistic lock check: mutate cell at game.tick then submit with as_of_tick = game.tick - 1.
  local mut = surface.create_entity({ name = "wooden-chest", position = { x = -18.5, y = 14.5 }, force = force, raise_built = true })
  local stale = H.rpc({
    v = 1, rid = "st2-pl-stale", action = "blueprint_plan",
    args = { op = "place_ghosts", as_of_tick = game.tick - 1, entities = { { name = "transport-belt", position = { x = -17.5, y = 14.5 } } } }
  })
  local stale_ok = stale and stale.ok == false and stale.error
    and stale.error.code == "STALE_STATE" and stale.error.effect == "not_happened"

  -- Negative bare-radius remove_ghosts must be refused; plan_id remove must succeed without harming bystander.
  local bad_rm = H.rpc({
    v = 1, rid = "st2-pl-rm-bad", action = "blueprint_plan",
    args = { op = "remove_ghosts", center = { x = -18, y = 12 }, radius = 10 }
  })
  local good_rm = H.rpc({
    v = 1, rid = "st2-pl-rm-ok", action = "blueprint_plan",
    args = { op = "remove_ghosts", plan_id = "plan-s2" }
  })
  local rm_ok = bad_rm and bad_rm.ok == false and bad_rm.error and bad_rm.error.code == "FORBIDDEN_TARGET"
    and good_rm and good_rm.ok and good_rm.data.removed_count == 2 and bystander and bystander.valid

  if mut and mut.valid then mut.destroy({ raise_destroy = true }) end
  if bystander and bystander.valid then bystander.destroy() end

  H.record(st, "planning_place_ghosts_dryrun_stale_lock_and_remove_guard",
    dry_ok and lock_ok and diff_ok and stale_ok and rm_ok,
    string.format("dry=%s(%s) lock=%s diff=%s stale=%s rm=%s",
      tostring(dry_ok), tostring(dry and dry.error and dry.error.code or "ok"),
      tostring(lock_ok), tostring(diff_ok), tostring(stale_ok), tostring(rm_ok)))
end

local function run_advisors_and_decon_test(st, surface, force)
  -- 1) get_occupancy with 'd' reserved slots
  local ins = surface.create_entity({ name = "inserter", position = { x = -10.5, y = 12.5 }, direction = defines.direction.east, force = force })
  local occ = H.rpc({
    v = 1, rid = "st2-adv-occ", action = "blueprint_plan",
    args = { op = "get_occupancy", area = { left_top = { x = -13, y = 10 }, right_bottom = { x = -7, y = 15 } } }
  })
  local grid_str = occ and occ.ok and table.concat(occ.data.rows or {}) or ""
  local occ_ok = occ and occ.ok and string.find(grid_str, "i", 1, true) ~= nil
    and string.find(grid_str, "d", 1, true) ~= nil and #(occ.data.reserved_slots or {}) >= 2
  if ins and ins.valid then ins.destroy() end

  -- 2) trace_belt (upstream/downstream + lane item)
  local tb1 = surface.create_entity({ name = "transport-belt", position = { x = -20.5, y = 18.5 }, direction = defines.direction.east, force = force })
  local tb2 = surface.create_entity({ name = "transport-belt", position = { x = -19.5, y = 18.5 }, direction = defines.direction.east, force = force })
  local tb3 = surface.create_entity({ name = "transport-belt", position = { x = -18.5, y = 18.5 }, direction = defines.direction.east, force = force })
  if tb2 and tb2.valid then tb2.get_transport_line(1).insert_at_back({ name = "iron-plate", count = 1 }) end
  local tr = tb2 and H.rpc({ v = 1, rid = "st2-adv-belt", action = "blueprint_plan", args = { op = "trace_belt", unit_number = tb2.unit_number, position = tb2.position } })
  local trace_ok = tr and tr.ok and #(tr.data.upstream or {}) >= 1 and #(tr.data.downstream or {}) >= 1
    and tr.data.start and tr.data.start.lanes and #(tr.data.start.lanes.left or {}) >= 1
  for _, e in ipairs({ tb1, tb2, tb3 }) do if e and e.valid then e.destroy() end end

  -- 3) check_train_stop (rails + stop + aligned fluid pump)
  local rails = {}
  for x = -23, -9, 2 do
    local r = surface.create_entity({ name = "straight-rail", position = { x = x, y = 23 }, direction = defines.direction.east, force = force })
    if r and r.valid then rails[#rails + 1] = r end
  end
  local stop = surface.create_entity({ name = "train-stop", position = { x = -9, y = 25 }, direction = defines.direction.east, force = force })
  local pump = surface.create_entity({ name = "pump", position = { x = -12.5, y = 25 }, direction = defines.direction.north, force = force })
  local cts = stop and H.rpc({ v = 1, rid = "st2-adv-train", action = "blueprint_plan", args = { op = "check_train_stop", unit_number = stop.unit_number, wagons = 2 } })
  local train_ok = cts and cts.ok and cts.data.has_connected_rail == true and (cts.data.valid_straight_length or 0) >= 14
    and #(cts.data.carriage_slots or {}) == 2 and cts.data.pumps and cts.data.pumps[1] and cts.data.pumps[1].pump_aligned == true
  for _, e in ipairs(rails) do if e.valid then e.destroy() end end
  if stop and stop.valid then stop.destroy() end
  if pump and pump.valid then pump.destroy() end

  -- 4) find_buildable strictly read-only (also tests size fallback)
  local before_cnt = surface.count_entities_filtered({ position = { x = -24, y = 2 }, radius = 14 })
  local fb = H.rpc({ v = 1, rid = "st2-adv-fb", action = "blueprint_plan", args = { op = "find_buildable", center = { x = -24, y = 2 }, size = 4, max_radius = 12 } })
  local after_cnt = surface.count_entities_filtered({ position = { x = -24, y = 2 }, radius = 14 })
  local fb_ok = fb and fb.ok and (fb.data.count or 0) >= 1 and fb.data.width == 4 and fb.data.height == 4 and before_cnt == after_cnt

  -- 5) mark_deconstruction natural-only whitelist
  local tree_name = "tree-01"
  if not prototypes.entity[tree_name] then
    for pname, ep in pairs(prototypes.entity) do
      if ep.type == "tree" then tree_name = pname; break end
    end
  end
  local tree = surface.create_entity({ name = tree_name, position = { x = -24.5, y = -2.5 } })
  local furn = surface.create_entity({ name = "stone-furnace", position = { x = -20.5, y = -2.5 }, force = force })
  local d_bad = H.rpc({ v = 1, rid = "st2-dec-bad", action = "blueprint_plan", args = { op = "mark_deconstruction", position = { x = -20.5, y = -2.5 } } })
  local d_ok = H.rpc({ v = 1, rid = "st2-dec-ok", action = "blueprint_plan", args = { op = "mark_deconstruction", position = { x = -24.5, y = -2.5 } } })
  local decon_ok = d_bad and d_bad.ok == false and d_bad.error and d_bad.error.code == "FORBIDDEN_TARGET"
    and string.find(d_bad.error.hint or "", "world_annotate", 1, true) ~= nil
    and furn and furn.valid and not furn.to_be_deconstructed()
    and d_ok and d_ok.ok and d_ok.data.marked_count == 1 and tree and tree.valid and tree.to_be_deconstructed()
  if tree and tree.valid then tree.destroy() end

  -- 6) world_annotate draw + list + tag-scoped clear (uses furn before destroying it)
  local a1 = furn and H.rpc({
    v = 1, rid = "st2-ann-1", action = "world_annotate",
    args = { op = "add", tag = "tag-a", target_unit_number = furn.unit_number, position = furn.position, text = "review furnace", color = "yellow", ttl_ticks = 600 }
  })
  local a2 = H.rpc({
    v = 1, rid = "st2-ann-2", action = "world_annotate",
    args = { op = "annotate", tag = "tag-b", shape = "rectangle", area = { left_top = { x = -26, y = -6 }, right_bottom = { x = -22, y = -3 } }, text = "bus zone", color = "cyan", ttl_ticks = 600 }
  })
  local al1 = H.rpc({ v = 1, rid = "st2-ann-l1", action = "world_annotate", args = { op = "list" } })
  local ac1 = H.rpc({ v = 1, rid = "st2-ann-c1", action = "world_annotate", args = { op = "annotate", clear = true, tag = "tag-a" } })
  local al2 = H.rpc({ v = 1, rid = "st2-ann-l2", action = "world_annotate", args = { op = "list" } })
  local ac2 = H.rpc({ v = 1, rid = "st2-ann-c2", action = "world_annotate", args = { op = "clear", tag = "tag-b" } })
  local ann_ok = a1 and a1.ok and a1.data.entity_mounted == true and a1.data.count == 2
    and a2 and a2.ok and a2.data.count == 2
    and al1 and al1.ok and al1.data.total == 4
    and ac1 and ac1.ok and ac1.data.cleared == 2
    and al2 and al2.ok and al2.data.tags["tag-a"] == nil and al2.data.tags["tag-b"] == 2
    and ac2 and ac2.ok and ac2.data.cleared == 2
  if furn and furn.valid then furn.destroy() end

  H.record(st, "planning_occupancy_advisors_and_natural_decon",
    occ_ok and trace_ok and train_ok and fb_ok and decon_ok,
    string.format("occ=%s trace=%s train=%s fb=%s decon=%s",
      tostring(occ_ok), tostring(trace_ok), tostring(train_ok), tostring(fb_ok), tostring(decon_ok)))
  H.record(st, "planning_world_annotate_draw_and_tag_clear", ann_ok,
    string.format("total1=%s clr_a=%s rem_b=%s clr_b=%s",
      tostring(al1 and al1.data and al1.data.total),
      tostring(ac1 and ac1.data and ac1.data.cleared),
      tostring(al2 and al2.data and al2.data.tags and al2.data.tags["tag-b"]),
      tostring(ac2 and ac2.data and ac2.data.cleared)))
end

function M.run_sync_and_start_queue(st)
  local surface = game.surfaces[1]
  local force = game.forces["player"]
  run_overview_test(st, surface, force)
  run_observe_test(st, surface, force)
  run_inspect_test(st, surface, force)
  run_planning_ghosts_test(st, surface, force)
  run_advisors_and_decon_test(st, surface, force)
  SV.run_visual_tests(st, surface, force)

  -- Start test 7: scheduler queue_submit (expected_revision conflict + 4-step plan)
  local alpha_char = H.find_character_by_unit(surface, st.alpha_unit)
  alpha_char.insert({ name = "transport-belt", count = 1 })
  local qpos = { x = math.floor(alpha_char.position.x) + 2.5, y = math.floor(alpha_char.position.y) + 4.5 }
  st.q_belt_pos = qpos
  st.q_belts_before = alpha_char.get_item_count("transport-belt")

  local q_clash = H.rpc({
    v = 1, rid = "st2-q-clash", actor_id = "alpha", epoch = st.alpha_epoch,
    action = "queue_submit", args = { expected_revision = 99, steps = { { action = "wait_ticks", args = { ticks = 2 } } } }
  })
  st.q_clash_ok = q_clash and q_clash.ok == false and q_clash.error
    and q_clash.error.code == "VERSION_CONFLICT" and q_clash.error.effect == "not_happened"

  local q_sub = H.rpc({
    v = 1, rid = "st2-q-sub", actor_id = "alpha", epoch = st.alpha_epoch,
    action = "queue_submit",
    args = {
      expected_revision = 0,
      guards = { min_health_ratio = 0.2 },
      steps = {
        { action = "actor_place", args = { name = "transport-belt", position = qpos, direction = "north" } },
        { action = "wait_ticks", args = { ticks = 5 } },
        { action = "actor_place", on_fail = "skip", args = { name = "steel-chest", position = { x = qpos.x + 1, y = qpos.y } } },
        { action = "actor_configure", args = { op = "rotate", position = qpos } }
      }
    }
  })
  st.q_sub_ok = q_sub and q_sub.ok == true and q_sub.data.revision == 1
  st.phase = "stage2_queue_monitor"
  st.phase_start_tick = game.tick
end

function M.step_queue_monitor(st)
  local qs = H.rpc({ v = 1, rid = "st2-qstat-" .. tostring(game.tick), actor_id = "alpha", action = "queue_status" })
  local status = qs and qs.ok and qs.data and qs.data.status or "unknown"
  if status == "completed" or status == "failed" or status == "aborted" or (game.tick - st.phase_start_tick) > 60 then
    local surface = game.surfaces[1]
    local alpha_char = H.find_character_by_unit(surface, st.alpha_unit)
    local placed = surface.find_entity("transport-belt", st.q_belt_pos)
    local rotated = placed ~= nil and placed.valid and placed.direction ~= defines.direction.north
    local consumed = alpha_char.get_item_count("transport-belt") == (st.q_belts_before - 1)
    local ok_all = st.q_clash_ok and st.q_sub_ok and status == "completed"
      and qs.data.completed_steps == 3 and qs.data.skipped_steps == 1 and rotated and consumed
    H.record(st, "scheduler_queue_submit_exec_and_revision_conflict", ok_all,
      string.format("clash=%s status=%s done=%s skip=%s rot=%s consumed=%s",
        tostring(st.q_clash_ok), tostring(status),
        tostring(qs and qs.data and qs.data.completed_steps),
        tostring(qs and qs.data and qs.data.skipped_steps),
        tostring(rotated), tostring(consumed)))

    -- Start test 8: reflex explicit toggle + low_health trigger + emergency_stop silence
    local pre = H.rpc({ v = 1, rid = "st2-rf-pre", actor_id = "alpha", action = "actor_status" })
    st.rf_default_off = pre and pre.ok and pre.data.reflex and pre.data.reflex.enabled == false
    local en = H.rpc({
      v = 1, rid = "st2-rf-on", actor_id = "alpha", epoch = st.alpha_epoch,
      action = "actor_configure", args = { op = "set_reflex", enabled = true, low_health_ratio = 0.5, cooldown_ticks = 15 }
    })
    st.rf_enabled_ok = en and en.ok and en.data.reflex and en.data.reflex.enabled == true
    local es = H.rpc({ v = 1, rid = "st2-rf-es0", actor_id = "alpha", action = "events_summary" })
    st.rf_seq_before = es and es.ok and es.data.actor and es.data.actor.latest_seq or 0
    alpha_char.health = alpha_char.max_health * 0.25
    st.phase = "stage2_reflex_trigger"
    st.phase_start_tick = game.tick
  end
end

function M.step_reflex_trigger(st)
  if game.tick - st.phase_start_tick < 15 then return end
  local ep = H.rpc({ v = 1, rid = "st2-rf-poll1", actor_id = "alpha", action = "events_poll", args = { scope = "actor", since_actor_seq = st.rf_seq_before, limit = 20 } })
  local fired = false
  for _, ev in ipairs((ep and ep.ok and ep.data.actor and ep.data.actor.events) or {}) do
    if ev.kind == "reflex_triggered" and ev.data and ev.data.kind == "low_health" then
      fired = true; break
    end
  end
  st.rf_fired = fired

  H.rpc({ v = 1, rid = "st2-rf-estop", action = "emergency_stop", args = { reason = "reflex-silence-check" } })
  local es = H.rpc({ v = 1, rid = "st2-rf-es1", actor_id = "alpha", action = "events_summary" })
  st.rf_seq_stopped = es and es.ok and es.data.actor and es.data.actor.latest_seq or 0
  st.phase = "stage2_reflex_estop"
  st.phase_start_tick = game.tick
end

function M.step_reflex_estop(st)
  if game.tick - st.phase_start_tick < 25 then return end
  local ep = H.rpc({ v = 1, rid = "st2-rf-poll2", actor_id = "alpha", action = "events_poll", args = { scope = "actor", since_actor_seq = st.rf_seq_stopped, limit = 20 } })
  local leaked = false
  for _, ev in ipairs((ep and ep.ok and ep.data.actor and ep.data.actor.events) or {}) do
    if ev.kind == "reflex_triggered" then leaked = true; break end
  end

  local alpha_char = H.find_character_by_unit(game.surfaces[1], st.alpha_unit)
  if alpha_char and alpha_char.valid then alpha_char.health = alpha_char.max_health end
  H.rpc({ v = 1, rid = "st2-rf-ereset", action = "emergency_reset", args = { reason = "reflex-silence-done" } })
  H.rpc({ v = 1, rid = "st2-rf-off", actor_id = "alpha", epoch = st.alpha_epoch, action = "actor_configure", args = { op = "set_reflex", enabled = false } })

  H.record(st, "reflex_explicit_toggle_low_health_and_estop_silence",
    st.rf_default_off and st.rf_enabled_ok and st.rf_fired and (not leaked),
    string.format("default_off=%s enabled=%s fired=%s silent_in_estop=%s",
      tostring(st.rf_default_off), tostring(st.rf_enabled_ok), tostring(st.rf_fired), tostring(not leaked)))
  SV.start_markers_test(st)
end

return M
