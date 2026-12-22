---
title: "ADR-0004: Go CLI Python 解析器依赖例外（Grove）"
date: 2026-12-22
status: accepted
decision-makers: defensive-cli maintainers
---

# ADR-0004：Go CLI Python 解析器依赖例外（Grove）

## 背景

M5 需要把 v4.5.0 的 Python 语法检查、结构审计和 `--structure-base` 增量比较迁移到 Go CLI。
Go 标准库没有 Python AST 解析器；纯文本规则无法可靠替代 `ast.parse` 的语法判定与节点位置。
`AGENTS.md` 与 ADR-0002 的默认约束是 Go 模块无第三方运行时依赖（stdlib only）。

## 决策

经用户于 2026-12-22 批准项目级依赖准入，允许 Go 模块引入：

- `github.com/ludo-technologies/grove`，固定版本 `v0.0.0-20260712160838-e7b607824808`（MIT 许可证），
  用于 `internal/audit/structure` 的 Python 3 语法解析与 AST 结构审计。
- `golang.org/x/text v0.21.0`（BSD-3-Clause 许可证），仅作为 Grove 解析器 NFKC 标识符规范化的传递依赖。

`go/go.sum` 随上述依赖更新；这是 M5 合同受保护路径 lockfile 的授权变更。
解析器适配层同时补齐 CPython 3.13 的静态限制（括号嵌套深度、缩进层级、十进制整数位数上限与
EOF 缺块行号），差异关闭证据见 `go/internal/audit/structure/syntax_test.go`。

## 边界与约束

- 除 ADR-0003、本 ADR 列出的依赖外，继续遵守 stdlib only；新增第三方依赖须逐项获批并另立 ADR。
- 依赖方向不变：`internal/audit/structure` 仅由 `internal/check` 调用，不导入 git/config/check 等上层包。
- 语法解析失败按 v4.5.0 规则跳过并报告位置；`--structure-base` 遇到未解析模块必须阻断，不得当作空结果放行。
- Python 过渡实现保持 stdlib only（`ast`）。
