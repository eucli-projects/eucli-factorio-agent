# eucli-factorio-agent

面向《异星工厂》（Factorio 2.1 + Space Age）的多 AI 零作弊协作执行底座与游戏外独立配套工具层。

**职责边界**
- 负责：
  1. **游戏内纯被动执行模组**：提供多个独立、真实、零作弊的原生工程师角色肉身与合法动作库，经引擎原生远程控制台（RCON）对外暴露干净的按角色独立操作接口；绝不主动调用外部大模型、绝不内嵌网页。
  2. **游戏外配套工具层（CLI / MCP）**：统一对接游戏原生端口，将多角色操控、世界感知与辅助能力封装为标准工具供外部任意调用方（如 Codex、Claude Code 或独立编排服务端）接入。
- 不负责：从零重复造大模型 Agent 大脑，不耦合特定外部调度服务器或可视化网页 UI，也不包含整合包业务配置。

## 场景速查

- **快速本地自检**：执行 `go -C .dev-tools run ./cmd/run-actions --root .. verify-fast`（覆盖静态门禁、元自检与底座单测）。
- **离线全量验收**：执行 `go -C .dev-tools run ./cmd/run-actions --root .. verify-all-local`（或通过 `verify-all` 路由至云端 CI）。
- **造隔离测试数据**：执行 `go -C .dev-tools run ./cmd/eucli-testdata list` 查看预设与主题。
- **开发与门禁清单**：动作入口见 [eucli-run.json](eucli-run.json)，详细规则见 [开发约定与自检](docs/development.md) 与 [测试与治理底座接入指南](docs/testing.md)。

## 完整总目录

### 一、专题文档（[文档总索引](docs/README.md)）

| 章节 | 干嘛的 | 什么时候翻阅 |
| --- | --- | --- |
| [开发约定与自检](docs/development.md) | 说明仓库分区边界、模板版本印记、本地与云端基础门禁及上层模板叠加约定 | 初始化开发、叠加测试底座或核对门禁命令时 |
| [测试与治理底座接入指南](docs/testing.md) | 说明纯 Go 单语言底座的分层架构、语言插槽接法、元自检规则清单与双平台云端 CI | 接入测试底座、挂载多语言检查插槽或排查元自检红灯时 |

### 二、底座支撑与编排工具（[开发工具总索引](.dev-tools/README.md)）

| 模块 / 工具 | 干嘛的 | 什么时候翻阅 |
| --- | --- | --- |
| [共享支撑底座 (`common/`)](.dev-tools/common/README.md) | 零依赖公共支撑：自隔离会话、进程树回收、哨兵目录、零污染守卫、造数引擎、CI 路由与预览原语 | 扩展新验证原子、接入业务造数主题或编写隔离实机工具时 |
| [跨平台动作执行器 (`run-actions`)](.dev-tools/cmd/run-actions/README.md) | 读取 `eucli-run.json` 顺序编排薄封装动作，防循环依赖并跨平台透传退出码 | 维护组合验证入口或排查动作串行调度时 |
| [云端 CI 路由器 (`ci-route`)](.dev-tools/cmd/ci-route/README.md) | 将 `verify-all` / `verify-instances` 默认路由到 GitHub Actions 云端 CI 并保留 `*-local` 兜底 | 调整云端验证路由、排查未推送拦截或离线兜底时 |
| [测试数据生成器 (`eucli-testdata`)](.dev-tools/cmd/eucli-testdata/README.md) | 测试数据即代码：必备基底 + 主题原子 + 预设 + 冻结故障样本，外部目录注入与安全回收 | 生成确定性隔离数据、扩展业务主题或排查目标目录守卫时 |

### 三、独立验证原子（均可独立直调且自带负向反证）

| 验证原子 | 干嘛的 | 覆盖边界 |
| --- | --- | --- |
| [静态文档体检 (`verify-doc-check`)](.dev-tools/cmd/verify-doc-check/README.md) | 封装无状态 `edm` 执行严格文档与一跳直达门禁 | 死链、野文档、一跳深度超限、依赖锚点与临时目录双项负向反证 |
| [静态密钥扫描 (`verify-secret-scan`)](.dev-tools/cmd/verify-secret-scan/README.md) | 封装 `gitleaks` 执行工作区/暂存区/全量历史脱敏扫描 | `.gitleaks.toml` 官方规则继承校验与运行时合成陷阱负向反证 |
| [静态代码检查 (`verify-static-lint`)](.dev-tools/cmd/verify-static-lint/README.md) | 统一执行 `gofmt`、`go vet` 与 `golangci-lint`（含配置核验与串行锁保护） | `.dev-tools` 及仓内 Go 模块的编译/类型/广义 Lint 规则门禁 |
| [单一事实源基线 (`verify-ssot`)](.dev-tools/cmd/verify-ssot/README.md) | 通用基线 + 模板提示：自动核对现存根清单版本一致性并输出五类单一事实源按仓核查方向 | 多清单版本漂移/畸形清单拦截、按需跳过缺失清单与定制引导 |
| [多栈 Lint 配置基线 (`verify-lint-baseline`)](.dev-tools/cmd/verify-lint-baseline/README.md) | 通用基线 + 模板提示：递归扫描并核对现存 Rust/TS/Python 严格 Lint 配置基线并输出扩展清单 | 嵌套子项目与 workspace 继承覆盖、无对应栈自动跳过与定制引导 |
| [硬编码超时反模式基线 (`verify-timeout-baseline`)](.dev-tools/cmd/verify-timeout-baseline/README.md) | 通用基线 + 模板提示：全仓扫描非测试 Go 与 JS/TS 裸写硬编码超时并输出定制清单 | 固定总超时拦截与定制引导 |
| [测试体系元自检 (`verify-test-system`)](.dev-tools/cmd/verify-test-system/README.md) | 校验仓库测试与治理体系自身是否遵守全部技术栈无关硬性规范 | 导入与同级隔离、原子独立性、配置/密钥/Git/CI/行数上限、文档树与洁净度 |
| [隔离与进程树自检 (`verify-isolation`)](.dev-tools/cmd/verify-isolation/README.md) | 以真实独立探针二进制验证多实例隔离与零污染契约 | 并发端口/数据隔离、锁与端口冲突拒绝、参数优先级、孙进程清零与零污染 |
| [测试数据端到端验收 (`verify-testdata`)](.dev-tools/cmd/verify-testdata/README.md) | 校验 `eucli-testdata` 全生命周期与确定性指纹契约 | 逐字节确定性、防重追加、非法/受保护目录拒绝、安全回收与源码树零污染 |
| [可复现构建验收 (`verify-repro-build`)](.dev-tools/cmd/verify-repro-build/README.md) | 双独立临时目录与独立缓存下核验产物逐字节一致 | Go 静态可复现编译、归档逐项差异定位及工作区零污染 |
| [性能基准验收 (`verify-benchmark`)](.dev-tools/cmd/verify-benchmark/README.md) | 预热加多轮采样的中位数/P95 性能门禁原子 | 内置自基准与外部命令基准、绝对阈值与基线回归退化双重门禁 |

### 四、按仓定制占位入口（待定型具体业务栈后就地替换或裁剪）

| 占位入口 | 对应场景 | 处理方式 |
| --- | --- | --- |
| [功能正确性 (`verify-functional`)](.dev-tools/cmd/verify-functional/README.md) | 业务逻辑契约、异常分支、历史回归与属性/模糊测试 | 后续替换为游戏内多角色无头实机与 CLI/MCP 契约测试 |
| [服务启动与鉴权 (`verify-service-auth`)](.dev-tools/cmd/verify-service-auth/README.md) | 常驻服务端或本地 HTTP/IPC 冷启动与鉴权隔离 | 按最终 CLI/MCP 形态就地替换或删除 |
| [数据迁移与恢复 (`verify-data-migration`)](.dev-tools/cmd/verify-data-migration/README.md) | 本地持久化跨版本升级、旧版兼容、回滚与局部损坏防护 | 按需替换或删除 |
| [扩展安装与破包拦截 (`verify-extension-install`)](.dev-tools/cmd/verify-extension-install/README.md) | 插件或模组包动态安装、更新、防覆盖与破包拒装 | 按需替换为模组打包与安装校验或删除 |
| [子进程安全与进程树 (`verify-subprocess-safety`)](.dev-tools/cmd/verify-subprocess-safety/README.md) | 业务派生外部子进程的限流、防洪与整棵进程树清理 | 后续用于守护无头 Factorio 实例子进程树 |
| [安全策略判定 (`verify-security-policy`)](.dev-tools/cmd/verify-security-policy/README.md) | 命令安全分析、路径穿越守卫、输入清洗与权限过滤 | 后续用于校验零作弊动作边界与 RCON 注入防护 |
| [前端治理与状态刷新 (`verify-frontend-governance`)](.dev-tools/cmd/verify-frontend-governance/README.md) | 前端 UI 或桌面双层治理与刷新防回归 | 若纯后端/模组/CLI 仓，定型后可直接删除 |
| [云端构建缓存互通 (`verify-build-cache`)](.dev-tools/cmd/verify-build-cache/README.md) | 按本仓实际技术栈核对日常 CI 与发版流的依赖/编译缓存互通 | 定型语言栈后落实 |
| [路径与文件名函数化归口 (`verify-path-centralization`)](.dev-tools/cmd/verify-path-centralization/README.md) | 业务配置、数据、缓存、日志等路径与文件名收敛到入口函数派生 | 定型实现后就地替换 |
| [视觉色号与间距设计令牌化 (`verify-visual-tokens`)](.dev-tools/cmd/verify-visual-tokens/README.md) | 图形界面或主题系统中拦截裸写色号与固定间距字面量 | 若无前端 UI，定型后可直接删除 |
