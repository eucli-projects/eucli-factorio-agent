> 归属：[文档总索引](./README.md)

# 开发约定与自检

本仓库基于 `eucli-repo-base` 地基模板初始化，后续按需单向叠加测试治理底座与具体业务实现。

## 分区职责

| 路径 | 职责边界 |
| --- | --- |
| `README.md` | 仓库唯一总入口：写清定位、职责边界、场景速查，以及一跳直达全仓所有有效文档的总目录 |
| `docs/` | 对外专题文档区：存放随源码公开的定稿说明，入口统一为大写 `README.md` |
| `.dev-tools/` | 仓库级开发与治理工具物理隔离区：独立于产品源码，用于承接测试治理底座与无头验证工具 |
| `.github/workflows/` | 云端自动化工作流区：默认自带零编译文档体检门禁 [doc-check.yml](../.github/workflows/doc-check.yml)，预留后续 CI 工作流位置 |
| `eucli-run.json` | 仓库统一动作编排入口：收口本地门禁、验证与云端 CI 查看动作 |
| `eucli-templates.json` | 模板版本印记清单：记录所对齐的上游模板名与三段式版本号，便于后续按差量升级 |
| `.gitattributes` / `.gitignore` | 跨平台换行策略（默认 LF，Windows 脚本锁定 CRLF）与通用临时/私密产物忽略基线 |
| `.gitleaks.toml` | 静态密钥扫描最小基线：继承官方默认规则集，永不整目录豁免测试代码 |

## 基础自检

在仓库根目录可直接通过 `eucli-run` 或以下原生命令执行基础健康检查：

- **文档一跳与链接严格体检**：`edm check --mode source --strict .`
- **工作区静态密钥扫描**：`gitleaks dir --config .gitleaks.toml --redact .`
- **云端文档门禁**：通过 [`.github/workflows/doc-check.yml`](../.github/workflows/doc-check.yml) 在每次推送与 PR 自动运行共享文档体检。
