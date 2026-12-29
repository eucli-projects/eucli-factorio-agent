-- lib/perception_inspect.lua: entity status enum decoder and deep read-only
-- Factorio 2.1 native single-entity inspector (uses fluids_count / get_fluid /
-- get_fluid_box_pipe_connections, belt_shape, belt_neighbours, and or_create=false
-- wire connectors; never invokes desync-prone pseudo-readonly mutations).

local util = require("lib.util")
local pindex = require("lib.perception_index")

local M = {}

M.PROBLEM_STATUS_NAMES = {
  no_power = true,
  low_power = true,
  no_fuel = true,
  no_ingredients = true,
  fluid_ingredient_shortage = true,
  full_output = true,
  full_burnt_result_output = true,
  frozen = true,
  no_minable_resources = true,
  no_recipe = true,
  disabled_by_control_behavior = true,
  disabled_by_script = true,
  no_ammo = true,
  low_temperature = true,
  not_plugged_in_electric_network = true,
  networks_disconnected = true,
  fluid_output_full = true,
  broken = true
}

local STATUS_BY_ID = nil
function M.status_name(status_id)
  if status_id == nil then
    return nil
  end
  if not STATUS_BY_ID then
    STATUS_BY_ID = {}
    for k, v in pairs(defines.entity_status or {}) do
      STATUS_BY_ID[v] = k
    end
  end
  return STATUS_BY_ID[status_id] or tostring(status_id)
end

local function compact_ref(ent)
  if not (ent and ent.valid) then
    return nil
  end
  return {
    unit_number = ent.unit_number,
    name = ent.name,
    type = ent.type,
    position = util.round_pos(ent.position, 2),
    direction = ent.direction
  }
end

local function inspect_fluids_21(ent)
  local ok_fc, fc = pcall(function() return ent.fluids_count end)
  if not ok_fc or type(fc) ~= "number" or fc <= 0 then
    return nil
  end
  local boxes = {}
  for idx = 1, fc do
    local ok_f, fluid = pcall(function() return ent.get_fluid(idx) end)
    if not (ok_f and fluid) then
      local ok_sf, sfluid = pcall(function() return ent.get_fluid_segment_fluid(idx) end)
      if ok_sf and sfluid then ok_f, fluid = true, sfluid end
    end
    local ok_cap, cap = pcall(function() return ent.get_fluid_capacity(idx) end)
    local ok_flt, flt = pcall(function() return ent.get_fluid_filter(idx) end)
    local ok_con, conns = pcall(function() return ent.get_fluid_box_pipe_connections(idx) end)
    local conn_list = {}
    if ok_con and type(conns) == "table" then
      for j = 1, #conns do
        local c = conns[j]
        conn_list[#conn_list + 1] = {
          flow_direction = c.flow_direction,
          connection_type = c.connection_type,
          position = util.round_pos(c.position, 2),
          target_position = util.round_pos(c.target_position, 2),
          target = compact_ref(c.target),
          target_fluidbox_index = c.target_fluidbox_index
        }
      end
    end
    boxes[#boxes + 1] = {
      index = idx,
      fluid = (ok_f and fluid) and {
        name = fluid.name,
        amount = util.round_num(fluid.amount, 2),
        temperature = util.round_num(fluid.temperature, 1)
      } or nil,
      capacity = ok_cap and util.round_num(cap, 2) or nil,
      filter = (ok_flt and type(flt) == "table") and flt.name or (ok_flt and type(flt) == "string" and flt or nil),
      connections = conn_list
    }
  end
  return boxes
end

local function summarize_inventory_safe(inv)
  if not (inv and inv.valid) then
    return nil
  end
  local ok_c, contents = pcall(function() return inv.get_contents() end)
  if not ok_c or type(contents) ~= "table" then
    return nil
  end
  local items = {}
  for i = 1, #contents do
    local entry = contents[i]
    if type(entry) == "table" and entry.name then
      items[#items + 1] = {
        name = entry.name,
        quality = entry.quality or "normal",
        count = entry.count or 0
      }
    end
  end
  return { slots = #inv, items = items }
end

local INSPECT_INVENTORIES = {
  { key = "chest", id = defines.inventory.chest },
  { key = "fuel", id = defines.inventory.fuel },
  { key = "burnt_result", id = defines.inventory.burnt_result },
  { key = "crafter_input", id = defines.inventory.crafter_input },
  { key = "crafter_output", id = defines.inventory.crafter_output },
  { key = "lab_input", id = defines.inventory.lab_input },
  { key = "turret_ammo", id = defines.inventory.turret_ammo }
}

local function inspect_circuit_readonly(ent)
  local ok_cb, cb = pcall(function() return ent.get_control_behavior() end)
  local ok_wc, connectors = pcall(function() return ent.get_wire_connectors(false) end)
  local wire_list = {}
  if ok_wc and type(connectors) == "table" then
    for _, cid in ipairs(util.sorted_keys(connectors)) do
      local conn = connectors[cid]
      if conn and conn.valid and (conn.connection_count or 0) > 0 then
        wire_list[#wire_list + 1] = {
          connector_id = cid,
          network_id = conn.network_id,
          connection_count = conn.connection_count
        }
      end
    end
  end
  if not (ok_cb and cb and cb.valid) and #wire_list == 0 then
    return nil
  end
  local info = {
    has_control_behavior = (ok_cb and cb and cb.valid) == true,
    wire_connections = wire_list
  }
  if ok_cb and cb and cb.valid then
    local ok_t, cbt = pcall(function() return cb.type end)
    if ok_t then info.behavior_type = cbt end
    local ok_en, en = pcall(function() return cb.circuit_enable_disable end)
    if ok_en and type(en) == "boolean" then info.circuit_enable_disable = en end
    local ok_sr, sr = pcall(function() return cb.circuit_set_recipe end)
    if ok_sr and type(sr) == "boolean" then info.circuit_set_recipe = sr end
    local ok_rc, rc = pcall(function() return cb.circuit_read_contents end)
    if ok_rc and type(rc) == "boolean" then info.circuit_read_contents = rc end
  end
  return info
end

function M.inspect_entity_deep(ent)
  local out = {
    unit_number = ent.unit_number,
    name = ent.name,
    type = ent.type,
    force = ent.force and ent.force.name or nil,
    surface = ent.surface.name,
    position = util.round_pos(ent.position, 2),
    bounding_box = {
      left_top = util.round_pos(ent.bounding_box.left_top, 2),
      right_bottom = util.round_pos(ent.bounding_box.right_bottom, 2)
    },
    direction = ent.direction,
    direction_name = util.direction_name(ent.direction),
    status = M.status_name(ent.status),
    as_of_tick = game and game.tick or 0
  }
  local ok_q, q = pcall(function() return ent.quality end)
  if ok_q and q then out.quality = type(q) == "string" and q or q.name end
  local ok_hp, hp = pcall(function() return ent.health end)
  local ok_mhp, mhp = pcall(function() return ent.max_health end)
  if ok_hp and type(hp) == "number" then out.health = util.round_num(hp, 1) end
  if ok_mhp and type(mhp) == "number" and mhp > 0 then out.max_health = util.round_num(mhp, 1) end
  local ok_lu, lu = pcall(function() return ent.last_user end)
  if ok_lu and lu and lu.valid then out.last_user = lu.name end

  local ok_bs, bshape = pcall(function() return ent.belt_shape end)
  if ok_bs and bshape ~= nil then out.belt_shape = bshape end
  local ok_bn, bneigh = pcall(function() return ent.belt_neighbours end)
  if ok_bn and type(bneigh) == "table" then
    local ins, outs = {}, {}
    for i = 1, #(bneigh.inputs or {}) do ins[#ins + 1] = compact_ref(bneigh.inputs[i]) end
    for i = 1, #(bneigh.outputs or {}) do outs[#outs + 1] = compact_ref(bneigh.outputs[i]) end
    out.belt_neighbours = { inputs = ins, outputs = outs }
  end
  local ok_ug, ug = pcall(function() return ent.underground_belt_neighbour end)
  if ok_ug and ug and ug.valid then out.underground_belt_neighbour = compact_ref(ug) end
  local ok_ugt, ugt = pcall(function() return ent.belt_to_ground_type end)
  if ok_ugt and ugt ~= nil then out.belt_to_ground_type = ugt end

  local ok_pp, pp = pcall(function() return ent.pickup_position end)
  if ok_pp and pp then out.pickup_position = util.round_pos(pp, 2) end
  local ok_dp, dp = pcall(function() return ent.drop_position end)
  if ok_dp and dp then out.drop_position = util.round_pos(dp, 2) end
  local ok_pt, pt = pcall(function() return ent.pickup_target end)
  if ok_pt and pt and pt.valid then out.pickup_target = compact_ref(pt) end
  local ok_dt, dt = pcall(function() return ent.drop_target end)
  if ok_dt and dt and dt.valid then out.drop_target = compact_ref(dt) end

  local fluid_boxes = inspect_fluids_21(ent)
  if fluid_boxes then
    out.fluids_count = #fluid_boxes
    out.fluid_boxes = fluid_boxes
  end

  local ok_enid, enid = pcall(function() return ent.electric_network_id end)
  if ok_enid and type(enid) == "number" then out.electric_network_id = enid end
  local ok_rec, rec, rec_q = pcall(function() return ent.get_recipe() end)
  if ok_rec and rec then
    out.recipe = { name = rec.name, quality = rec_q and rec_q.name or "normal" }
  end
  local ok_mod, mod_inv = pcall(function() return ent.get_module_inventory() end)
  if ok_mod and mod_inv and mod_inv.valid then out.modules = summarize_inventory_safe(mod_inv) end

  local invs, has_inv = {}, false
  for i = 1, #INSPECT_INVENTORIES do
    local spec = INSPECT_INVENTORIES[i]
    if spec.id ~= nil then
      local ok_iv, iv = pcall(function() return ent.get_inventory(spec.id) end)
      if ok_iv and iv and iv.valid then
        local sum = summarize_inventory_safe(iv)
        if sum then invs[spec.key] = sum; has_inv = true end
      end
    end
  end
  if has_inv then out.inventories = invs end
  local circuit = inspect_circuit_readonly(ent)
  if circuit then out.circuit = circuit end
  return out
end

function M.find_entity_for_inspect(surface, rec, args)
  if type(args.unit_number) == "number" then
    local uid = args.unit_number
    local hints = {}
    local idx_pos = pindex.lookup_indexed_position(surface.index, uid)
    if idx_pos then hints[#hints + 1] = { pos = idx_pos, r = 4 } end
    local arg_pos = util.pos_table(args.position or args.center)
    if arg_pos then hints[#hints + 1] = { pos = arg_pos, r = 16 } end
    if rec and rec.character and rec.character.valid and rec.character.surface == surface then
      hints[#hints + 1] = { pos = rec.character.position, r = 64 }
    end
    hints[#hints + 1] = { pos = { x = 0, y = 0 }, r = 96 }
    for i = 1, #hints do
      local list = surface.find_entities_filtered({ position = hints[i].pos, radius = hints[i].r })
      for j = 1, #list do
        if list[j].valid and list[j].unit_number == uid then return list[j] end
      end
    end
    return nil
  end
  local pos = util.pos_table(args.position or args.center)
  if not pos then return nil end
  local filter = { position = pos, radius = math.max(0.5, math.min(4, args.radius or 1.5)) }
  if type(args.name) == "string" and args.name ~= "" then filter.name = args.name end
  if type(args.type) == "string" and args.type ~= "" then filter.type = args.type end
  local list = surface.find_entities_filtered(filter)
  local best, best_d
  for i = 1, #list do
    local e = list[i]
    if e.valid then
      local d = util.distance_sq(e.position, pos)
      if not best_d or d < best_d then best, best_d = e, d end
    end
  end
  return best
end

return M
