# eucli-factorio-agent

面向 **Factorio 2.1 + Space Age** 的游戏侧多 AI 协作底座，包含纯被动多角色零作弊游戏模组、独立绿色命令行工具（`efactorio`）与物理拆离的独立 MCP 工具服务端（`efactorio-mcp`）。

**职责边界**
- 负责：在单机或多人联机存档中提供多个独立、真实、严格零作弊的工程师肉身与五层安全护栏；通过原生 RCON 提供稳定的双通道桥接、幂等账本、离线 2.1 数据算力与双形态工具入口（CLI + MCP `stdio`/HTTP）。
- 不负责：内置大模型推理大脑、外部多代理调度编排服务或 Web 监控界面（这些能力在外部独立演进，仅消费本仓标准工具契约）。

## 快速上手

- **运行本机快速验证**（零游戏依赖，秒级覆盖 Lint、密钥、文档、Lua 5.2 与零作弊静态门禁及 Go 单测）：
  ```bash
  go -C .dev-tools run ./cmd/run-actions --root .. verify-fast
  ```
- **编译双二进制**：`go build ./cmd/efactorio` 与 `go build ./cmd/efactorio-mcp`。
- **云端无头真机测试**：所有 PR 与主干推送会在 GitHub Actions 自动下载并缓存官方 Factorio 2.1.28 无头服务端（含 Space Age 数据）运行真机验证。

## 完整总目录

### 一、架构、使用与协议文档（[文档总索引](docs/README.md)）

| 章节 | 干嘛的 | 什么时候翻阅 |
| --- | --- | --- |
| [体系概览与双二进制架构](docs/overview.md) | 说明游戏内模组、独立 CLI 与独立 MCP 的职责边界与物理拆离（内嵌为 `guide overview`） | 首次接触本仓或梳理模块边界时 |
| [配置、连接与安全写操作](docs/usage.md) | 说明便携数据目录、单/多服务器规则、双模输出、退出码与写操作保护（内嵌为 `guide usage`） | 配置 RCON 目标、脚本调用或扩展命令时 |
| [游戏侧协议契约与零作弊规范](docs/protocol.md) | 定义 `/efa` 帧格式、请求/回执信封、租约围栏、全量能力簇（含 20 MCP 工具、双模视觉快照、双向聊天与载具）与零作弊红线（内嵌为 `guide protocol`） | 开发模组能力、桥接协议或外部集成时 |
| [构建、验证与无头真机测试](docs/development.md) | 说明本机门禁、双二进制编译与云端 Factorio 2.1.28 无头真机 CI 流水线 | 本地编译、调试或维护 CI 流水线时 |
| [测试与治理底座接入指南](docs/testing.md) | 说明分层测试体系、可运行占位与元自检门禁规则 | 新增验证原子或排查元自检时 |

### 二、开发与治理支撑底座（[开发工具总索引](.dev-tools/README.md)）

| 模块 / 工具 | 干嘛的 | 什么时候翻阅 |
| --- | --- | --- |
| [共享支撑底座 (`common/`)](.dev-tools/common/README.md) | 自隔离会话、进程树回收、哨兵目录、零污染守卫、造数引擎与 CI 路由 | 维护或扩展仓库级验证原子时 |
| [跨平台动作执行器 (`run-actions`)](.dev-tools/cmd/run-actions/README.md) | 按 `eucli-run.json` 串行编排验证与编译动作 | 维护分层验证入口时 |
| [云端 CI 路由器 (`ci-route`)](.dev-tools/cmd/ci-route/README.md) | 将 `verify-all` / `verify-instances` 默认路由云端 CI 并保留 `*-local` 兜底 | 排查云端验证路由或离线兜底时 |
| [测试数据生成器 (`eucli-testdata`)](.dev-tools/cmd/eucli-testdata/README.md) | 确定性外部目录测试数据生成器 | 准备隔离测试数据时 |

### 三、独立验证原子（均可独立直调且自带负向反证）

| 验证原子 | 干嘛的 | 覆盖边界 |
| --- | --- | --- |
| [模组静态门禁 (`verify-mod-static`)](.dev-tools/cmd/verify-mod-static/README.md) | 针对 `mod/eucli-factorio-agent` 的零引擎静态安全与兼容检查 | Lua 5.2 语法、零作弊禁令、2.1 清单同步与零版权资产 |
| [无头真机验收执行器 (`verify-factorio-headless`)](.dev-tools/cmd/verify-factorio-headless/README.md) | 驱动隔离的 Factorio 2.1 无头服务端跑实机验收 | Tier 1 原生场景自检、Tier 2 无头服 E2E 与 Tier 3 长时稳态 |
| [静态文档体检 (`verify-doc-check`)](.dev-tools/cmd/verify-doc-check/README.md) | `edm` 严格一跳文档门禁与双项负向反证 | 死链、野文档、一跳深度与依赖锚点 |
| [静态密钥扫描 (`verify-secret-scan`)](.dev-tools/cmd/verify-secret-scan/README.md) | `gitleaks` 三模式脱敏扫描与陷阱负向反证 | 工作区、暂存区、全历史与官方规则继承 |
| [静态代码检查 (`verify-static-lint`)](.dev-tools/cmd/verify-static-lint/README.md) | `gofmt`、`go build`、`go vet` 与 `golangci-lint` | 根双二进制模块（含 CLI/MCP 双向 `depguard`）与 `.dev-tools` |
| [单一事实源基线 (`verify-ssot`)](.dev-tools/cmd/verify-ssot/README.md) | 核对现存根清单版本一致性并输出单一事实源定制引导 | `eucli-templates.json` 与 `version.json` 同步拦截 |
| [多栈 Lint 配置基线 (`verify-lint-baseline`)](.dev-tools/cmd/verify-lint-baseline/README.md) | 递归核对跨栈严格 Lint 配置基线 | Rust/TS/Python 扩展覆盖与模板定制引导 |
| [硬编码超时反模式基线 (`verify-timeout-baseline`)](.dev-tools/cmd/verify-timeout-baseline/README.md) | 全仓扫描非测试代码一刀切硬编码超时（`AP-01`） | Go 与 JS/TS 裸字面量超时拦截 |
| [测试体系元自检 (`verify-test-system`)](.dev-tools/cmd/verify-test-system/README.md) | 校验测试治理体系自身全部技术栈无关硬规范 | 隔离、单文件上限、`CI-01`/`CI-02`、一跳文档与洁净度 |
| [隔离与进程树自检 (`verify-isolation`)](.dev-tools/cmd/verify-isolation/README.md) | 真实探针黑盒验证五项隔离与进程树不变量 | 并发、锁/端口冲突、优先级、孙进程清零与零污染 |
| [测试数据端到端验收 (`verify-testdata`)](.dev-tools/cmd/verify-testdata/README.md) | 校验造数确定性指纹、追加保旧与路径守卫 | 全生命周期与源码树零污染 |
| [可复现构建验收 (`verify-repro-build`)](.dev-tools/cmd/verify-repro-build/README.md) | 双目录独立缓存验证正式二进制 SHA-256 逐字节一致 | 同时校验 `efactorio` 与 `efactorio-mcp` 静态可复现构建 |
| [性能基准验收 (`verify-benchmark`)](.dev-tools/cmd/verify-benchmark/README.md) | 预热加多轮采样的中位数/P95 性能门禁原子 | 绝对阈值与基线 JSON 回归退化双重门禁 |

### 四、按仓定制占位入口（随阶段推进就地定制或裁剪）

| 占位入口 | 对应场景 | 处理方式 |
| --- | --- | --- |
| [功能正确性 (`verify-functional`)](.dev-tools/cmd/verify-functional/README.md) | 业务逻辑契约、异常分支与历史回归 | 随阶段推进就地替换为全链路功能验收 |
| [数据迁移与恢复 (`verify-data-migration`)](.dev-tools/cmd/verify-data-migration/README.md) | 本地便携配置与 WAL 账本跨版本演进与损坏恢复 | 随阶段推进就地替换为账本/配置恢复验收 |
| [扩展安装与破包拦截 (`verify-extension-install`)](.dev-tools/cmd/verify-extension-install/README.md) | 模组打包安装与破包拦截校验 | 适用时就地替换，不适用时裁剪 |
| [子进程安全与进程树 (`verify-subprocess-safety`)](.dev-tools/cmd/verify-subprocess-safety/README.md) | 无头测试与离线原型导出子进程整棵进程树清理 | 随阶段推进就地替换为子进程树回收验收 |
| [安全策略判定 (`verify-security-policy`)](.dev-tools/cmd/verify-security-policy/README.md) | 回环默认限制、角色租约与输入清洗安全策略 | 随阶段推进就地替换为安全策略验收 |
| [云端构建缓存互通 (`verify-build-cache`)](.dev-tools/cmd/verify-build-cache/README.md) | 日常 CI 与发版流的 Go / Factorio 缓存互通核对 | 按本仓 CI 落地后定型 |
| [路径与文件名函数化归口 (`verify-path-centralization`)](.dev-tools/cmd/verify-path-centralization/README.md) | 便携数据目录、配置、账本与缓存路径统一入口函数派生 | 随阶段推进就地替换校验 |
