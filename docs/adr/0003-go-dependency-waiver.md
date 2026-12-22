---
title: "ADR-0003: Go CLI 第三方依赖例外（go-toml/v2）"
date: 2026-12-21
status: accepted
decision-makers: defensive-cli maintainers
---

# ADR-0003：Go CLI 第三方依赖例外（go-toml/v2）

## 背景

PR3 首次为 Go CLI 支持 `.dfs.toml`。v4.5.0 Python CLI 使用标准库 `tomllib`；
Go 标准库没有 TOML 解析器。`AGENTS.md` 与 ADR-0002 的默认约束是 Go 模块无第三方运行时依赖（stdlib only）。

## 决策

经用户于 2026-12-21 逐项批准，仅允许 `github.com/pelletier/go-toml/v2` 作为 Go 模块的第三方运行时依赖，
固定版本为 `v2.4.3`（MIT 许可证），归属 `internal/config`（基础设施层，仅负责 `.dfs.toml` 解码）。
`go/go.sum` 随该依赖生成；这是 M3 合同受保护路径 lockfile 的唯一授权变更。

## 边界与约束

- 除本 ADR 列出的依赖外，继续遵守 stdlib only；新增第三方依赖须逐项获批并更新本 ADR 或另立 ADR。
- 依赖方向不变：`internal/config` 不导入上层包；TOML 解码结果仍在本包 schema 校验并转为显式值类型。
- Python 过渡实现保持 stdlib only（`tomllib`）。
- 非法 TOML 与未知配置项 fail closed，不自动重试、不静默忽略；回归测试见
  `go/internal/config/config_test.go` 与 `tests/test_go_testplan.py`。
