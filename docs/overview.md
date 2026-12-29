> 归属：[文档总索引](./README.md)

# 体系概览与双二进制架构

`eucli-factorio-agent` 是面向 **Factorio 2.1 + Space Age** 的纯游戏侧开源底座，彻底解耦外部大模型大脑、调度编排与可视化界面，仅交付三件职责清晰的产物：

1. **游戏内纯被动多角色零作弊模组（`mod/eucli-factorio-agent`）**：在同一存档内派生并隔离多个真实无主工程师肉身，严守物理手长、背包、手搓、2.1 跨星运载与五层联机安全护栏，仅经原生 RCON 自定义命令 `/efa` 与 `remote` 接口被动响应。
2. **独立单体命令行工具（`efactorio`）**：基于纯标准库 Go 零依赖编译的独立单体 CLI，内置 `--help` 与 `guide` 分职、默认便携落盘、人机双模输出、语义退出码、文件/`stdin` 通道与写操作乐观锁/`--dry-run` 预演，严禁暗藏后台常驻服务。
3. **独立 MCP 工具服务端（`efactorio-mcp`）**：与 `efactorio` 物理拆离（由静态 `depguard` 规则强制互不导入），但 100% 共享 `internal/` 核心协议、双通道 RCON、WAL 幂等账本与 2.1 离线数据算力，提供 `stdio` 与 `Streamable HTTP` 双传输对接任意外部代理或编排服务端。
