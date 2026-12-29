> 归属：[开发工具总索引](../../README.md)

# 无头真机验收执行器（`verify-factorio-headless`）

驱动隔离的 Factorio 2.1 无头可执行文件执行三层真机验收（默认在云端 CI 下载官方 `2.1.28` 无头服务端运行；未显式设置 `EUCLI_FACTORIO_BIN` 且未传 `--require` 时自动安全 `SKIP`，严禁探测或触碰宿主机游戏目录）：

- **Tier 1（`--tier 1`）**：在独立临时 `config.ini` 与 `mod-directory` 下运行 Factorio 2.1 原生 `--test-scenario eucli-factorio-agent/selftest` 与 `--check-unused-prototype-data`，完成秒级真机加载、接口、阶段二规划/反射与零作弊断言。
- **Tier 2（`--tier 2`）**：即时编译真实 `efactorio` CLI 与 `efactorio-mcp` 双二进制，执行 `--dump-data` 导出 2.1 + Space Age 实机原型数据并拉起隔离无头服（`auto_pause=false`），先后与并发驱动三类真实外部调用方（`efactorio` CLI 子进程、`efactorio-mcp` `stdio` 锁定 `alpha`、`efactorio-mcp` Streamable HTTP 锁定 `beta`），最终由独立 RCON 探针直查引擎实体真值。
- **Tier 3（`--tier 3`）**：创建隔离存档并以 `--benchmark --benchmark-ticks <N> --benchmark-runs 1` 执行长时稳态推演，校验零 Lua 运行期错误并汇报实测 `ms/tick` 与等效 `UPS`。

```bash
EUCLI_FACTORIO_BIN=/path/to/factorio EUCLI_FACTORIO_REQUIRE=1 \
  go -C .dev-tools run ./cmd/verify-factorio-headless --root .. --tier 1

EUCLI_FACTORIO_BIN=/path/to/factorio EUCLI_FACTORIO_REQUIRE=1 \
  go -C .dev-tools run ./cmd/verify-factorio-headless --root .. --tier 2 --timeout-sec 300

EUCLI_FACTORIO_BIN=/path/to/factorio EUCLI_FACTORIO_REQUIRE=1 \
  go -C .dev-tools run ./cmd/verify-factorio-headless --root .. --tier 3 --benchmark-ticks 3600
```
