> 归属：[文档总索引](./README.md)

# 构建、验证与无头真机测试

## 一、本机快速验证与编译

- 快速静态门禁与纯单测（无需安装 Factorio）：
  ```bash
  go -C .dev-tools run ./cmd/run-actions --root .. verify-fast
  ```
- 编译双二进制：
  ```bash
  go -C .dev-tools run ./cmd/run-actions --root .. build
  go -C .dev-tools run ./cmd/run-actions --root .. build-mcp
  ```
- 全量离线验收（`verify-all` 默认经 `ci-route` 路由至云端 CI，`verify-all-local` 为本机兜底）：
  ```bash
  go -C .dev-tools run ./cmd/run-actions --root .. verify-all-local
  ```

## 二、云端 Factorio 2.1.28 无头真机 CI

- 本仓严禁向 Git 提交任何 Factorio 游戏本体或版权美术/音频资产。
- `.github/workflows/ci.yml` 中的 `factorio-headless-2-1` 任务会在 Linux Runner 上自动拉取并缓存官方免费免登录的 `factorio-headless_linux_2.1.28.tar.xz`（自带 Space Age 逻辑数据），在完全隔离的临时 `config.ini` 与 `mod-directory` 下串行跑完三层实机门禁：
  - **Tier 1（`atom-factorio-tier1`）**：原生 `--test-scenario eucli-factorio-agent/selftest` + `--check-unused-prototype-data` 秒级加载、契约、视觉感知迷雾防护与零作弊断言；
  - **Tier 2（`atom-factorio-tier2`）**：隔离无头服 `--start-server`（`auto_pause=false`）+ `--dump-data`，黑盒驱动真实 `efactorio` CLI（含双模 `world snapshot` PNG 落盘解码）、`efactorio-mcp` `stdio`（锁定 `alpha`）与 `efactorio-mcp` Streamable HTTP（锁定 `beta`）并发双角色操作及 `world_snapshot` `image/png` 实测，并由独立 RCON 探针直验引擎实况；
  - **Tier 3（`atom-factorio-tier3`）**：隔离存档 `--benchmark --benchmark-ticks 3600 --benchmark-runs 1` 长时稳态回放，断言零 Lua 错误并记录 `ms/tick` 与等效 `UPS`。
- 若需本机独立副本联调，可显式传入 `EUCLI_FACTORIO_BIN` 环境变量指向隔离无头副本；工具绝不会自动扫描或触碰宿主机玩家游戏目录。
