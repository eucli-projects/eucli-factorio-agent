> 归属：[文档总索引](./README.md)

# 配置、连接与安全写操作

## 一、便携数据目录与优先级

`efactorio` 与 `efactorio-mcp` 默认不污染当前工作目录（CWD），按以下优先级解析便携数据目录：

1. 命令行 `--data-dir <DIR>`（显式空值立即快败退出码 `3`）；
2. 环境变量 `EFACTORIO_DATA_DIR`（显式空值同样快败）；
3. 默认便携落盘：可执行文件同级 `efactorio-data/` 目录。

## 二、单/多 Factorio 服务器配置规则

- 所有 RCON 服务器连接配置通过 `efactorio config` 自管理，默认仅放行回环地址（`127.0.0.1` / `localhost` / `::1`）；连接远端联机服务器须显式开启 `allowRemote`；连接桌面图形客户端时可按需配置 `--script-output-dir` 以开启 `world snapshot` 的原生游戏截图模式（无头服务端或未配置时自动无缝回退纯 Go 工程俯视图，默认带网格与世界坐标刻度）。
- **单服务器自动选中，多服务器严禁隐式默认**：配置唯一服务器时直接连接；配置 2 台及以上服务器时必须通过 `--server` 或 `EFACTORIO_SERVER` 显式指明目标。

## 三、人机双模输出、防转义与写操作保护

- 默认输出精炼人类可读文本，加 `--json` 返回统一稳定 JSON 信封（`{ "ok": true, "data": ... }` 或 `{ "ok": false, "error": ... }`）并搭配语义退出码（`0` 成功、`1` 内部错、`2` 参数错、`3` 配置非法、`4` 连接或游戏规则拒绝、`5` 资源不存在、`6` 并发版本/租约冲突）。
- 复杂文本入参提供 `--xxx-file <路径|->` 通道避开 Shell 转义（例如 `efactorio actor say` 支持位置参数、`--message` 与 `--message-file <PATH|->`，以及 `--scope force|global|player`、`--player` 与头顶气泡选项 `--bubble` / `--bubble-ticks`）；高风险写操作支持 `--expected-version` 乐观锁与 `--dry-run` 预演。

## 四、常用动作与 JSON 载荷速查

- **`actor profile`（角色展示档案原位更新，不改动底层 `actor_id`）**：
  - `efactorio actor profile [--display-name <TEXT> | --display-name-file <PATH|->] [--clear-display-name] [--color <NAME|R,G,B>] [--show-ai-tag=true|false] [--args-json <JSON> | --args-file <PATH|->]`；
  - 底层经 `actor_configure` 的 `set_profile` 在全图任意状态（存活/死亡/太空平台）原位生效，立即联动刷新角色衣服配色、头顶铭牌、地图标签、聊天发言前缀与视觉场景条目；推荐在 Windows Shell 传中文名时使用 `--display-name-file <PATH|->` 彻底避开转义；`actor claim` 同样支持 `--display-name` / `--display-name-file` / `--color` / `--show-ai-tag`。
- **`actor configure`（9 个模组 `op`，经 `--args-json` / `--args-file` 传入）**：
  - `research_queue`（**全图可用，无需靠近实验室**）：`{"op":"research_queue","technology":"automation"}` 或取消当前研究 `{"op":"research_queue","cancel":true}`；
  - `set_recipe`：`{"op":"set_recipe","unit_number":12,"recipe":"iron-gear-wheel","quality":"normal"}`（亦可用 `position` 定位）；
  - `rotate`：`{"op":"rotate","unit_number":12,"reverse":true}`；
  - `set_filter`：`{"op":"set_filter","unit_number":12,"index":1,"filter":"iron-plate"}`；
  - `wire_connect` / `wire_disconnect`：`{"op":"wire_connect","unit_number":12,"target_unit_number":18,"wire":"circuit_red"}`（线型 `circuit_red` / `circuit_green`，对端亦支持 `target_position` + `target_name`）；
  - `deconstruct`：`{"op":"deconstruct","unit_number":12,"allow_foreign_building":false}`；
  - `set_reflex`（**全图可用**）：`{"op":"set_reflex","reflex_enabled":true}`（开关角色物理反射保护）；
  - `set_profile`（**全图可用，绝不改动底层 `actor_id`**）：`{"op":"set_profile","display_name":"铁匠晶晶","color":"coral","show_ai_tag":false}`（支持 `display_name=""` 或 `clear_display_name:true` 恢复默认 `actor_id`，`color` 支持 `cyan|emerald|amber|magenta|sky|coral|lime|violet` 或 `{r,g,b[,a]}`）。
- **`actor vehicle`（载具上车/下车/驾驶）**：
  - `efactorio actor vehicle --op enter --unit-number 42`（或 `--x <X> --y <Y> [--name car]`）；
  - `efactorio actor vehicle --op exit`；
  - `efactorio actor vehicle --op drive --acceleration accelerating|braking|reversing|nothing --steering straight|left|right --ticks 60`。
- **`actor transfer`（背包与实体物品装卸）**：
  - `efactorio actor transfer --op insert|extract|put|take (--unit-number <U> | --x <X> --y <Y>) --item <I> [--count C] [--inventory auto|fuel|input|output|chest|ammo] [--quality Q]`；如需从受保护主基地物资箱取物，在 `--args-json` 中显式传 `{"allow_base_supply":true}`。
- **`world annotate`（游戏内可视化标注）**：
  - 新增圆/矩形或实体附着标注：`{"op":"add","shape":"circle|rectangle","position":{"x":0,"y":0},"area":{"left_top":{"x":0,"y":0},"right_bottom":{"x":4,"y":4}},"target_unit_number":12,"text":"smelter","tag":"plan","color":"yellow","ttl_ticks":1800}`；
  - 列出/清除标注：`{"op":"list"}`、`{"op":"clear","tag":"plan"}` 或 `{"op":"clear","all":true}`。
- **`events poll`（事件环分通道拉取）**：
  - `efactorio events poll [--cursor N] [--limit N] [--scope both|global|actor]`；人类玩家在游戏公屏发送的聊天消息以 `player_chat` 事件落在 `global` 通道中，拉取人类发言须使用 `--scope global` 或默认 `both`。
- **`task queue`（声明式 1..32 步短队列）**：
  - 载荷结构：`{"steps":[{"action":"actor_move","args":{"position":{"x":4,"y":0}},"on_fail":"abort"}],"expected_revision":0,"guards":{"min_health":50,"min_health_ratio":0.3,"abort_on_emergency_stop":true}}`；
  - 允许的 11 个步骤动作：`wait_ticks`、`actor_move`、`actor_mine`、`actor_craft`、`actor_place`、`actor_transfer`、`actor_configure`、`actor_construct`、`actor_repair`、`actor_vehicle`、`space_travel`。
- **`bp plan`（零破坏虚影规划与空间诊断）**：
  - `place_ghosts`（`as_of_tick` 必填、`entities`/`ghosts`、`plan_id`、`dry_run`）、`remove_ghosts`（须传 `plan_id`、`names` 或 `positions`，禁裸半径清空）、`mark_deconstruction`（仅自然障碍）、`get_occupancy`（`area` 或 `position`+`width`/`height`/`radius`，上限 64x64）、`trace_belt`（`unit_number`/`position`、`direction`、`max_steps`）、`check_train_stop`（`unit_number`/`position`、`wagons`、`locomotives`）、`find_buildable`（`position`、`entity_name`/`width`/`height`/`size`、`max_radius`、`step`、`limit`）。
