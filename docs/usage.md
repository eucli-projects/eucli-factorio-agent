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
