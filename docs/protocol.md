> 归属：[文档总索引](./README.md)

# 游戏侧协议契约与零作弊规范

本文档定义 `mod/eucli-factorio-agent`、独立 CLI（`efactorio`）与独立 MCP 服务端（`efactorio-mcp`）共同遵守的唯一协议契约（Schema Version `1`）。

## 一、通道与帧格式

- **游戏内入口**：
  - 自定义命令 `/efa <single-line-json>`（仅限 RCON 与管理员；避免 `/silent-command` 首次触发禁用成就警告）。
  - 同源接口 `remote.call("eucli_factorio_agent", "dispatch", json_string)`（供 Factorio 2.1 `--test-scenario` 与模组间测试调用）。
- **抗杂音响应帧**：`EUCLI_RPC:<rid>:<single-line-json>`，外侧解析器按 `<rid>` 精确提取，彻底免疫其他模组或引擎控制台打印杂音。
- **双通道传输**：外侧 RCON 客户端维护持久写/控主通道（Packet ID 精确匹配、绝不使用 FIFO shift）与独立只读感知通道；大载荷按需走 `chunk_put`/`chunk_commit`/`chunk_get`（UTF-8 安全边界分片）。

## 二、统一请求与回执信封

- **请求**：`{ "v": 1, "rid": "<unique-id>", "actor_id": "<optional>", "epoch": 0, "action": "<name>", "args": {} }`
- **成功回执**：`{ "v": 1, "rid": "<rid>", "ok": true, "tick": 12345, "data": {} }`
- **失败回执**：`{ "v": 1, "rid": "<rid>", "ok": false, "tick": 12345, "error": { "code": "...", "message": "...", "effect": "not_happened|unknown|partial", "retriable": false, "details": {}, "hint": "..." } }`
- **幂等与租约围栏**：写操作由外侧 WAL 预写账本与模组侧 `rid` 缓存双保险去重（同 `rid` 异载荷立即快败报 `IDEMPOTENCY_CLASH`）；多角色并发受 `actor_id + epoch` 租约围栏约束，杜绝跨代理越权操控。
- **身份与展示解耦**：`actor_id` 作为永久不可变身份锚点，始终锚定存储表、租约纪元、建房归属、事件环与外侧 WAL；可选展示字段 `display_name`（UTF-8 最多 48 字节且中和富文本括号 `[`/`]`）、`color` 与 `show_ai_tag`（默认 `true`）可通过 `actor_claim` 或全图可用的 `actor_configure(op="set_profile")` 原位修改并同步刷新衣服配色、头顶铭牌、地图标签、聊天前缀与视觉场景，旧存档缺省字段自动无损回退为 `[AI] <actor_id>`。

## 三、核心能力与绝对零作弊红线

- **能力簇**：角色与会话（`actor_list`/`actor_claim`/`actor_release`/`actor_status`）、正交世界感知与双模视觉快照（`world_overview`/`world_observe`/`entity_inspect`/`world_visual_scene`/`world_screenshot`，CLI `world snapshot` 与 MCP 20 工具 `world_snapshot` 均支持 `mode=auto|schematic|native` 及默认网格线与世界坐标刻度）、物理执行与任务生命周期（`actor_move`/`actor_mine`/`actor_craft`/`actor_place`/`actor_transfer`/`actor_configure`/`actor_construct`/`actor_repair`/`actor_vehicle`/`space_travel`/`actor_say`/`queue_submit`/`task_status`/`task_cancel`）、虚影规划与标注（`blueprint_plan`/`world_annotate`）、安全控制与双向聊天事件（`emergency_stop`/`emergency_reset`/`heartbeat`/`events_summary`/`events_poll`；其中 `actor_say` 支持 `force|global|player` 分级发言、富文本防注入与 `[gps=...]` 保留及角色头顶非堆叠临时气泡，游戏内 `on_console_chat` 自动捕获人类发言并解析 `gps_pings` 推入 `player_chat` 全局事件）。
- **零作弊与迷雾红线**：模组源码中严禁实现瞬移、凭空刷物、无视手长建造/挖掘、同步瞬挖或修改在飞 `cargo-pod.force`，视觉感知严格遵守迷雾边界（未探明区块统一遮蔽为 `?`、未探明中心返回 `NOT_CHARTED`），由静态门禁 `verify-mod-static` 与无头真机场景自检持续守护。
