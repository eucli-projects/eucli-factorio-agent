> 归属：[开发工具总索引](../../README.md)

# 无头真机验收执行器（`verify-factorio-headless`）

驱动隔离的 Factorio 2.1 无头可执行文件跑实机测试（默认在云端 CI 下载官方 2.1.28 无头服务端运行，严禁自动探测或触碰宿主机用户游戏目录）：

- **Tier 1（`--tier 1`）**：生成独立临时 `config.ini` 与 `mod-directory`，通过 Factorio 2.1 原生 `--test-scenario eucli-factorio-agent/selftest` 与 `--check-unused-prototype-data` 完成秒级真机加载、接口与零作弊断言。
- **Tier 2 / Tier 3**：分别承接隔离无头服真机端到端多角色并发验证（CLI + MCP 双路径）与 `--benchmark` 长时稳态推演。

```bash
EUCLI_FACTORIO_BIN=/path/to/factorio EUCLI_FACTORIO_REQUIRE=1 \
  go -C .dev-tools run ./cmd/verify-factorio-headless --root .. --tier 1
```
