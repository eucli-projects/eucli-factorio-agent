package cli

import (
	"fmt"
	"io"
)

func printConfigHelp(w io.Writer, b string) {
	_, _ = fmt.Fprintf(w, `%s config - 管理便携配置与 Factorio 服务器目标

用法:
  %s config [show]
  %s config set [--log-level debug|info|warn|error] [--note <TEXT> | --note-file <PATH|->] [--expected-version <N>] [--dry-run]
  %s config reset [--expected-version <N>] [--dry-run]
  %s config server [list]
  %s config server add <name> --host <H> --port <P> (--password <PW> | --password-file <PATH|->) [--allow-remote] [--default-actor <ID>] [--script-output-dir <DIR>] [--connect-timeout-ms <N>] [--rpc-timeout-ms <N>] [--idle-timeout-ms <N>] [--expected-version <N>] [--dry-run]
  %s config server remove <name> [--expected-version <N>] [--dry-run]
`, b, b, b, b, b, b, b)
}

func printActorHelp(w io.Writer, b string) {
	_, _ = fmt.Fprintf(w, `%s actor - 多角色租约管理与零作弊物理执行

用法:
  %s actor list
  %s actor claim <actor_id> [--force F] [--surface S] [--x X --y Y] [--heartbeat-timeout-ticks N] [--reflex-enabled=true|false] [--display-name <TEXT> | --display-name-file <PATH|->] [--color <NAME|R,G,B>] [--show-ai-tag=true|false]
  %s actor release [--actor <ID>] [--epoch <N>] [--destroy]
  %s actor status [--actor <ID>]
  %s actor profile [--display-name <TEXT> | --display-name-file <PATH|->] [--clear-display-name] [--color <NAME|R,G,B>] [--show-ai-tag=true|false] [--args-json <JSON> | --args-file <PATH|->]
  %s actor move --x <X> --y <Y> [--radius R] [--wait-ms N] [--rid ID] [--args-json <JSON> | --args-file <PATH|->]
  %s actor mine [--x X --y Y] [--name N] [--type T] [--unit-number U] [--count C] [--radius R] [--args-json <JSON> | --args-file <PATH|->]
  %s actor craft --recipe <R> [--count C] [--args-json <JSON> | --args-file <PATH|->]
  %s actor place --name <N> --x <X> --y <Y> [--direction D] [--mode single|line] [--count C] [--fast-replace] [--quality Q] [--args-json <JSON> | --args-file <PATH|->]
  %s actor transfer --op insert|extract|put|take (--unit-number <U> | --x <X> --y <Y>) --item <I> [--count C] [--inventory auto|fuel|input|output|chest|ammo] [--quality Q] [--args-json <JSON> | --args-file <PATH|->]
  %s actor configure (--args-json <JSON> | --args-file <PATH|->)
  %s actor construct [--x X --y Y] [--radius R] [--args-json <JSON> | --args-file <PATH|->]
  %s actor repair (--unit-number <U> | --x <X> --y <Y>) [--args-json <JSON> | --args-file <PATH|->]
  %s actor vehicle --op enter|exit|drive [--unit-number <U> | --x <X> --y <Y>] [--name <N>] [--acceleration accelerating|braking|reversing|nothing] [--steering straight|left|right] [--ticks <N>] [--args-json <JSON> | --args-file <PATH|->]
  %s actor space-travel --op status|board_rocket|land_on_planet [--args-json <JSON> | --args-file <PATH|->]
  %s actor say [<message> | --message <TEXT> | --message-file <PATH|->] [--scope force|global|player] [--player <NAME>] [--bubble=true|false] [--bubble-ticks N]

actor configure 支持的 9 个 op（--args-json / --args-file）:
  research_queue   {"op":"research_queue","technology":"<tech>"} 或 {"op":"research_queue","cancel":true}（全图可用，无需靠近实验室）
  set_recipe       {"op":"set_recipe","unit_number":<U>,"recipe":"<R>"[,"quality":"<Q>"]}（亦支持 position）
  rotate           {"op":"rotate","unit_number":<U>[,"reverse":true]}
  set_filter       {"op":"set_filter","unit_number":<U>,"index":1,"filter":"<item>"}
  wire_connect     {"op":"wire_connect","unit_number":<U>,"target_unit_number":<V>,"wire":"circuit_red|circuit_green"}（亦支持 position/target_position/target_name）
  wire_disconnect  同 wire_connect，断开指定红/绿电路连线
  deconstruct      {"op":"deconstruct","unit_number":<U>[,"allow_foreign_building":true]}
  set_reflex       {"op":"set_reflex","reflex_enabled":true|false}（全图可用，开关物理反射保护）
  set_profile      {"op":"set_profile","display_name":"<名称>","clear_display_name":false,"color":"coral|{r,g,b}","show_ai_tag":true}（全图可用，仅修改展示名/配色/[AI]前缀，绝不改动底层 actor_id）

常用 JSON 扩展字段（经 --args-json / --args-file 合并）:
  mine             allow_foreign_building:true（显式允许拆除他人建筑）
  place            step（line 步进格距）、line_direction（延伸方向）、as_of_tick（脏格乐观锁）
  transfer         allow_base_supply:true（显式允许从受保护主基地物资箱取物）
  space-travel     silo_position（发射井坐标 {x,y}）、platform / platform_index（目标太空平台）
`, b, b, b, b, b, b, b, b, b, b, b, b, b, b, b, b, b)
}

func printWorldHelp(w io.Writer, b string) {
	_, _ = fmt.Fprintf(w, `%s world - 正交世界感知、双模视觉快照与标注

用法:
  %s world overview [--surface S] [--cell-size N] [--x <X> --y <Y>] [--radius <R>]
  %s world observe [--surface S] [--x X --y Y] [--radius R] [--max-bytes N] [--cursor C] [--fields f1,f2] [--types t1,t2] [--names n1,n2]
  %s world inspect (--unit-number <U> | --x <X> --y <Y> [--name N]) [--surface S]
  %s world annotate (--args-json <JSON> | --args-file <PATH|->)
  %s world snapshot [--mode auto|schematic|native] [--surface S] [--x X --y Y] [--width W] [--height H] [--radius R] [--tile-px N] [--grid=true|false] [--coords=true|false] [--legend=true|false] [--alt-mode=true|false] [--zoom Z] [--res-w W] [--res-h H] [--script-output-dir DIR] [--out PATH.png] [--include-base64]

world observe 常用 --fields 投影字段:
  unit_number, name, type, position, direction, force, status, amount, ghost_name, health, recipe, quality

world annotate JSON 字段（--args-json / --args-file）:
  op               add（默认）| list | clear
  shape            circle（默认）| rectangle
  目标定位          position {x,y} | area {left_top,right_bottom} | target_unit_number <U>
  样式与清理        text、tag、color（预设色名或 {r,g,b,a}）、ttl_ticks（60..36000）、radius、width、filled、scale；clear 时用 tag 或 all:true
`, b, b, b, b, b, b)
}

func printEventsHelp(w io.Writer, b string) {
	_, _ = fmt.Fprintf(w, `%s events - 游戏事件环查询

用法:
  %s events summary [--cursor N]
  %s events poll [--cursor N] [--limit N] [--scope both|global|actor]

说明:
  --scope  事件通道范围（默认 both）；人类玩家在游戏公屏的发言事件 player_chat 位于 global 通道。
`, b, b, b)
}

func printTaskHelp(w io.Writer, b string) {
	_, _ = fmt.Fprintf(w, `%s task - 任务生命周期与只读 WAL 对账

用法:
  %s task wait --task-id <ID> [--wait-ms N]
  %s task status [--task-id <ID> | --rid <RID> | --actor <ID>]
  %s task cancel [--actor <ID>] [--epoch <N>] [--reason R] [--cancel-crafting]
  %s task resume --rid <RID>
  %s task uncertain [--actor <ID>]
  %s task queue (--args-json <JSON> | --args-file <PATH|->)

task queue JSON 结构（1..32 步）:
  {
    "steps": [{"action": "<动作名>", "args": {...}, "on_fail": "abort|skip"}],
    "expected_revision": 0,
    "guards": {"min_health": 50, "min_health_ratio": 0.3, "abort_on_emergency_stop": true}
  }
  允许的 11 个步骤动作:
    wait_ticks, actor_move, actor_mine, actor_craft, actor_place, actor_transfer,
    actor_configure, actor_construct, actor_repair, actor_vehicle, space_travel
`, b, b, b, b, b, b, b)
}

func printBPHelp(w io.Writer, b string) {
	_, _ = fmt.Fprintf(w, `%s bp - 离线蓝图解析与在线虚影规划

用法:
  %s bp inspect (--string <BP> | --string-file <PATH|->) [--raw] [--data-file <JSON>]
  %s bp plan --op <place_ghosts|remove_ghosts|mark_deconstruction|get_occupancy|trace_belt|check_train_stop|find_buildable> (--args-json <JSON> | --args-file <PATH|->) [--dry-run]

bp plan 各 op 关键 JSON 字段速查:
  place_ghosts         as_of_tick（必填）, entities/ghosts [{name,position,direction,quality,recipe,type}], plan_id, dry_run
  remove_ghosts        plan_id 或 names+area/(position+radius) 或 positions（禁止裸半径清空）
  mark_deconstruction  area 或 position+radius（仅限自然障碍 tree/simple-entity/item-entity/fish；可选 strict:true）
  get_occupancy        area 或 position+width/height/radius（最大 64x64）
  trace_belt           unit_number 或 position, direction（both|upstream|downstream）, max_steps
  check_train_stop     unit_number 或 position, wagons, locomotives
  find_buildable       position, entity_name/name 或 width/height/size, direction, max_radius, step, limit
`, b, b, b)
}

func printCalcHelp(w io.Writer, b string) {
	_, _ = fmt.Fprintf(w, `%s calc - 离线 Factorio 2.1 配比与产线求解（需 --data-file 或 --factorio-bin）

用法:
  %s calc ratio --recipe <R> --rate <N> [--target-product <P>] [--machine M] [--quality Q] [--modules m1,m2] [--beacon <B>] [--beacon-count N] [--beacon-modules b1,b2] (--data-file <JSON> | --factorio-bin <PATH>) [--mod-dir <DIR>]
  %s calc chain --target <T> --rate <N> [--planet P] [--allow-recycling] [--max-depth N] (--data-file <JSON> | --factorio-bin <PATH>) [--mod-dir <DIR>]
`, b, b, b)
}

func printProtoHelp(w io.Writer, b string) {
	_, _ = fmt.Fprintf(w, `%s proto - 离线 Factorio 2.1 原型与配方查询（需 --data-file 或 --factorio-bin）

用法:
  %s proto lookup --type <T> --name <N> [--fields f1,f2] (--data-file <JSON> | --factorio-bin <PATH>) [--mod-dir <DIR>]
  %s proto recipe --name <N> (--data-file <JSON> | --factorio-bin <PATH>) [--mod-dir <DIR>]
`, b, b, b)
}
