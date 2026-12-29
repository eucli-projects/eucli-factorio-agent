> 归属：[开发工具总索引](../../README.md)

# 模组静态门禁（`verify-mod-static`）

针对 `mod/eucli-factorio-agent` 的零引擎静态安全与兼容检查原子（Tier 0）：

- **Lua 5.2 语法拦截**：剔除注释与字符串后扫描全量 `.lua`，拦截 Factorio 内置 Lua 5.2 不支持的 `//` 整除与位运算符（`<<`、`>>`、`&`、`|`、独立 `~`）。
- **零作弊与 2.1 防崩禁令**：扫描生产模组代码，拦截 `.teleport(`、`.cheat_mode`、`free_materials`、`instant_build`、`research_now`、同步 `.mine{` 及修改在飞 `cargo_pod.force`。
- **清单与版权资产洁净度**：校验 `info.json` 标识、`factorio_version == "2.1"`、与根 `version.json` 单一事实源一致；仅白名单放行符合 `144x144` 且 `<= 128 KiB` 的原创 `mod/eucli-factorio-agent/thumbnail.png`，严禁其他任何图片、音频或官方脚本资产。

```bash
go -C .dev-tools run ./cmd/verify-mod-static --root ..
```
