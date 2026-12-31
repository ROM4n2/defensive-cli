<div align="center">

# defensive-cli (dfs-cli)

**给 AI 编码 Agent 的本地验证与交付门禁。少打扰，真验收。**

[![Release](https://img.shields.io/github/v/release/ROM4n2/defensive-cli?style=flat-square)](https://github.com/ROM4n2/defensive-cli/releases/latest)
[![CI](https://github.com/ROM4n2/defensive-cli/actions/workflows/ci.yml/badge.svg)](https://github.com/ROM4n2/defensive-cli/actions/workflows/ci.yml)
[![Go](https://img.shields.io/badge/Go-1.26+-00ADD8?style=flat-square&logo=go&logoColor=white)](https://go.dev/)
[![MIT](https://img.shields.io/badge/license-MIT-green?style=flat-square)](LICENSE)

**简体中文** | [English](README.en.md)

</div>

## 它解决什么问题？

Agent 说「完成了」，不代表当前代码真的通过了验证。DFS CLI 把测试、代码卫生、敏感信息检查与 Stop 门禁集中到一个原生 Go 命令行工具中。它不替换你的 Agent，也不替换仓库已有的测试框架。

- **可信验证**：回执绑定工作树内容，区分全量、按需和独立验收；各 worktree 的状态隔离。
- **低开销**：定向测试、可选按需选测、Go 全量结果复用、长套件分片续跑。
- **高信噪比**：心跳去重、失败原因摘要、明确的 `[BLOCK]` / `[NEXT]`。
- **渐进式门禁**：Agent 收尾、Git 提交、可选推送前和 CI 分层检查。

完整能力、使用方式与限制统一维护在 **[FEATURES.md](FEATURES.md)**。

## 安装

从 [GitHub Releases](https://github.com/ROM4n2/defensive-cli/releases/latest) 下载 Windows x64 或 Linux x64 二进制，核对 `SHA256SUMS`，重命名为 `dfs-cli.exe` 或 `dfs-cli` 并放入 PATH（Linux 需赋予执行权限，推荐用于不含 Go 的 CI 环境）。已安装 Go 1.26+ 也可通过 `go install` 安装（`/v5` 模块后缀自 `v5.5.0` 之后的 `v5.x.y` 版本起生效）：

```sh
go install github.com/ROM4n2/defensive-cli/v5/cmd/dfs-cli@latest
# 或指定版本：go install github.com/ROM4n2/defensive-cli/v5/cmd/dfs-cli@v5.x.y
```

如需使用 `v5.5.0` 及更早版本，请从 GitHub Releases 下载对应二进制，或在检出仓库源码后本地构建（主线可能包含未发布改动）：

```sh
go build ./cmd/dfs-cli
# 将生成的 dfs-cli / dfs-cli.exe 放入 PATH，再运行 dfs-cli --version
```

CLI 本身无需 Python 或 Node；目标项目仍需 Git 及对应测试所用的工具链。

## 快速上手

在目标 Git 仓库根目录执行：

```sh
dfs-cli inspect                 # 查看测试入口
dfs-cli install --agent claude  # Git pre-commit + Claude Code Stop
# 使用 Pi 时改为 dfs-cli install --agent pi
dfs-cli run                     # 按实际仓库策略验证并记录适用回执
dfs-cli receipt                 # 查看验证范围与当前状态
```

日常小改动先运行针对性测试，例如 `dfs-cli run ./internal/check`（Go）或 `dfs-cli run tests/test_api.py`（pytest）。定向检查不会更新 Stop 回执。交付时按仓库策略裸跑 `dfs-cli run`；启用选测时，不确定影响范围则回退全量。

不明确的测试入口可先用 `dfs-cli inspect --toml` 获取建议，审阅后填入 `.dfs.toml`。不要直接重定向覆盖已有配置。

## 文档

- [功能清单与配置](FEATURES.md)：已实现能力、选测、缓存、心跳、门禁及使用边界。
- [更新日志](CHANGELOG.md)：已发布版本、未发布改动与迁移说明。
- [架构](docs/ARCHITECTURE.md) · [ADR](docs/adr/README.md) · [Agent 开发规范](AGENTS.md)：贡献者入口。
- [defensive-skills](https://github.com/ROM4n2/defensive-skills)：配套 Agent 工作流技能。

MIT License · [LICENSE](LICENSE)
