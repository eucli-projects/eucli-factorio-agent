> 归属：[项目总览](../README.md)

# 开发与治理支撑底座总索引（`.dev-tools`）

本目录承接 `eucli-test-base` 与 `eucli-cli-base` 纯标准库 Go 统一治理底座，并扩展了 Factorio 2.1 模组静态门禁与无头真机执行器。

## 一、核心编排与公共底座

| 模块 | 说明 |
| --- | --- |
| [共享支撑底座 (`common/`)](./common/README.md) | 自隔离会话、进程树回收、哨兵目录、零污染守卫、造数引擎与云端 CI 路由 |
| [跨平台动作执行器 (`run-actions`)](./cmd/run-actions/README.md) | 按根目录 `eucli-run.json` 编排验证与构建动作 |
| [云端 CI 路由器 (`ci-route`)](./cmd/ci-route/README.md) | 重型验证默认路由云端 CI 并保留 `*-local` 离线兜底 |
| [测试数据生成器 (`eucli-testdata`)](./cmd/eucli-testdata/README.md) | 确定性外部目录测试数据生成器 |

## 二、Factorio 专项与通用实心验证原子

| 验证原子 | 说明 |
| --- | --- |
| [模组静态门禁 (`verify-mod-static`)](./cmd/verify-mod-static/README.md) | Lua 5.2 语法拦截、零作弊与 2.1 防崩禁令、`info.json` 同步与版权资产洁净检查 |
| [无头真机验收执行器 (`verify-factorio-headless`)](./cmd/verify-factorio-headless/README.md) | 隔离调用官方 Factorio 2.1 无头服务端运行 Tier 1/2/3 真机测试 |
| [静态文档体检 (`verify-doc-check`)](./cmd/verify-doc-check/README.md) | `edm` 严格一跳文档门禁与双项负向反证 |
| [静态密钥扫描 (`verify-secret-scan`)](./cmd/verify-secret-scan/README.md) | `gitleaks` 全历史脱敏扫描与陷阱负向反证 |
| [静态代码检查 (`verify-static-lint`)](./cmd/verify-static-lint/README.md) | 根双二进制模块与 `.dev-tools` 的 `gofmt`/`go vet`/`golangci-lint`（含双二进制 `depguard` 隔离） |
| [单一事实源基线 (`verify-ssot`)](./cmd/verify-ssot/README.md) | 根清单版本一致性与模板定制引导 |
| [多栈 Lint 配置基线 (`verify-lint-baseline`)](./cmd/verify-lint-baseline/README.md) | 跨技术栈严格 Lint 配置基线 |
| [硬编码超时反模式基线 (`verify-timeout-baseline`)](./cmd/verify-timeout-baseline/README.md) | 全仓扫描非测试代码一刀切硬编码超时（`AP-01`） |
| [测试体系元自检 (`verify-test-system`)](./cmd/verify-test-system/README.md) | 校验隔离、单文件上限、CI 防重触发与文档健康 |
| [隔离与进程树自检 (`verify-isolation`)](./cmd/verify-isolation/README.md) | 探针黑盒验证并发、锁/端口冲突与孙进程清零 |
| [测试数据端到端验收 (`verify-testdata`)](./cmd/verify-testdata/README.md) | 校验造数确定性指纹与零污染守卫 |
| [可复现构建验收 (`verify-repro-build`)](./cmd/verify-repro-build/README.md) | 独立缓存验证 `efactorio` 与 `efactorio-mcp` 逐字节一致编译 |
| [性能基准验收 (`verify-benchmark`)](./cmd/verify-benchmark/README.md) | 预热与多轮采样中位数/P95 性能门禁 |

## 三、按仓定制占位入口

| 占位入口 | 说明 |
| --- | --- |
| [功能正确性 (`verify-functional`)](./cmd/verify-functional/README.md) | 业务逻辑契约、异常分支与历史回归入口 |
| [数据迁移与恢复 (`verify-data-migration`)](./cmd/verify-data-migration/README.md) | 持久化跨版本迁移与损坏防护入口 |
| [扩展安装与破包拦截 (`verify-extension-install`)](./cmd/verify-extension-install/README.md) | 外部插件/模组包安全校验入口 |
| [子进程安全与进程树 (`verify-subprocess-safety`)](./cmd/verify-subprocess-safety/README.md) | 子进程限流与整棵进程树清理入口 |
| [安全策略判定 (`verify-security-policy`)](./cmd/verify-security-policy/README.md) | 权限过滤与输入安全策略入口 |
| [云端构建缓存互通 (`verify-build-cache`)](./cmd/verify-build-cache/README.md) | 日常 CI 与发版构建缓存互通核对入口 |
| [路径与文件名函数化归口 (`verify-path-centralization`)](./cmd/verify-path-centralization/README.md) | 业务路径收口核对入口 |
