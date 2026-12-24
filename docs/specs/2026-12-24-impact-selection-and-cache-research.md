# Research Brief: 智能选测与可信增量缓存的上游实现及依赖复用评估

> **状态**：已完成调研并落盘（2026-12-24），供 `ADR-0006`（智能选测 + 可信增量缓存契约决策）引用。
> **关联**：Issue `#93`（外部工程实践参考索引）、`#39`（静态范围选测）、`#99`（Go 依赖影响影子计划）、`#103` / `#104`（前置假绿契约红线）。

## 1. Question & Scope
- **Question**：Issue `#93` 列出的上游工具如何实现智能选测与增量缓存，其中哪些可直接以 Go 依赖复用、哪些应复用原生工具/借鉴机制而非引入依赖？
- **In Scope**：`exoscale/goaffected`、`takuo/go-testsplitter`、Go 原生 `go list` / `go test` 缓存 / `GOCACHEPROG`、`golang.org/x/tools/go/packages`、`dominikbraun/graph`、`bmatcuk/doublestar`、`Vitest` / `Jest` / `pytest-testmon` / `Azure TIA`、`Bazel` / `Nx`。
- **Out of Scope**：远程分布式缓存服务端、跨节点 CI 调度器、通用自定义任务 DAG 框架。
- **Version / Date Pin**：本地 Go `go1.27.4`、仓库 `go.mod`（`go 1.26.0`），检索日期 `2026-12-24`。

## 2. Direct Answer
1. **两个 Go 选测上游均不能直接作为 Go 库 `import`**：`exoscale/goaffected` 与 `takuo/go-testsplitter` 的核心影响分析逻辑全部位于各自仓库的 `internal/` 下（Go 编译器禁止跨模块导入 `internal/`），且两者做包级依赖图时底层都仅调用原生 **`go list -json`**（与本仓 `#99` 已有的 `internal/run/impact.go` 同源）。
2. **V1 包级智能选测无需新增第三方依赖**：直接演进原生 `go list -deps -test -json`（零新依赖、warm ~208ms）并吸收上游 4 项成熟机制，优于立即引入重型全量类型检查依赖（`golang.org/x/tools/go/packages`）；同时在 `internal/testplan` 预留结构化单元接口（如 `SelectedUnit.SubTests` 与多语言 `ImpactAdapter`），以便未来按需引入函数级选测或跨语言原生适配器。仅当未来确需 `{a,b}` 等高级 glob 语法时，再按 ADR 例外评估 `bmatcuk/doublestar/v4`（MIT）。
3. **跨语言（JS/TS、Python）应走“原生选测入口 + DFS 外层 fail-closed 基线与回执契约”**：Vitest `--changed`、Jest `--findRelatedTests`、pytest-testmon 均各自记录了明确盲区（外部静态文件、未追踪快照、网络服务、Git ref 移动丢失未测提交），不应在 Go 中重写其他语言解析器，也不能盲信原生工具退出码。

## 3. Claims & Evidence

| # | 发现与机制 | Tier | Locator | Version / Date |
|---|---|---|---|---|
| 1 | **`exoscale/goaffected` 不可作为库导入**（`internal/affected`、`internal/golist`、`internal/git`、`internal/config` 均在 `internal/`），仅依赖 `go.yaml.in/yaml/v3`，核心调用 `go list -e -json`。可借鉴三项机制：① 区分 **code 变更**（传播到反向导入者）与 **testOnly 变更**（`*_test.go` / `testdata/` 仅重测本包）；② `triggers`（文件/目录 → 包模式或 `all`）声明跨进程 E2E 与非 Go 资产边；③ 显式区分 `Imports` 与 `TestImports/XTestImports`。缺陷：仅看当前图、未含 `TestEmbedFiles`/`XTestEmbedFiles`、遇未归属文件或包错误仅输出 warning 而非 fail-closed。 | A | `https://github.com/exoscale/goaffected` (`go.mod`, `README.md`, `internal/affected/affected.go`, `internal/affected/triggers.go`, `internal/affected/conditions.go`, `internal/golist/golist.go`) | Apache-2.0, `go 1.24`, pushed `2026-12-16` |
| 2 | **`takuo/go-testsplitter` 的 `impact`/`scanner` 均在 `internal/`（仅 `pkg/durchunk` 公开）**。包级 `internal/scanner/deps.go` 用 `go list -deps -test -json=ImportPath,Dir,ForTest,Deps,Standard,Module,EmbedFiles,TestEmbedFiles,XTestEmbedFiles` 直接读取 `*.test` 测试二进制的 **`Deps`** 并同时索引三类 `EmbedFiles`；函数级 `internal/impact/impact.go` 依赖 `golang.org/x/tools/go/packages`（`LoadAllSyntax`）做全量类型检查与 `init`/接口分析，开销高且遇 `init()`、包级变量等仍需回退整包。 | A | `https://github.com/takuo/go-testsplitter` (`go.mod`, `internal/scanner/deps.go`, `internal/impact/impact.go`) | MIT, `go 1.26.0`, pushed `2026-10-22` |
| 3 | **`go list` 原生暴露完整包级元数据**（`Deps`, `EmbedFiles`, `TestEmbedFiles`, `XTestEmbedFiles`, `IgnoredGoFiles`, `CgoFiles`, `BuildID`）；`golang.org/x/tools/go/packages` 底层同样驱动 `go list`，且 Go 官方设计文档明确指出**任意静态工具都无法自动推导所有合法 build tags 组合**。 | A | `go help list`; `https://github.com/golang/tools` (`go/packages/packages.go`, `gopls/doc/design/design.md`, `cmd/deadcode/deadcode.go`) | `go1.27.4` / `2026-12-24` |
| 4 | **Go 原生 `go test` 缓存机制与盲区**：`go test` 内置内容寻址包级缓存（追踪源码、编译选项、缓存白名单 flag 及包内 `os.Open`/`os.Stat`/`os.Getenv`），`-count=1` 显式禁用缓存；Go 1.24+ 提供 `GOCACHEPROG` 子进程 JSON 协议接管构建缓存。但原生缓存**不追踪 cgo C 库变化、不追踪子进程打开的文件（如跨进程 E2E 启动 `git`/`dfs-cli`）**，且无法单独保证 DFS 的 `#104` 非零用例实证。 | A | `go help test`, `go help cache`, `go doc cmd/go/internal/cacheprog` | `go1.27.4` / `2026-12-24` |
| 5 | **Vitest / Jest 原生选测及盲区**：Vitest `--changed <ref>` 遍历 Vite 静态模块图反向依赖（`AffectedModulesResolver` / `GraphWalk`），对 `setupFiles`/`globalSetup`/`.env`/`package.json`/config/`forceRerunTriggers` 自动全跑，但**明确不追踪 `toMatchFileSnapshot` 外部文件**，且依赖 Git ref（已提交未测变更在 ref 移动后会脱离 diff）。Jest 提供 `--findRelatedTests <files>` 与 `--changedSince <ref>`（注意禁配 `--passWithNoTests`）。 | A | `https://github.com/vitest-dev/vitest` (`docs/config/changed.md`, `docs/guide/recipes/affected-tests.md`, `packages/vitest/src/node/affected-modules.ts`); `https://jestjs.io/docs/cli` | retrieved `2026-12-24` |
| 6 | **pytest-testmon 动态覆盖率选测盲区**：通过 `.testmondata` 记录项目源码、Python 版本、环境名（`--testmon-env`）与依赖版本，**明确不追踪静态资产文件与外部网络服务**，且要求首次全量启用 `--testmon` 采集。 | A | `https://www.testmon.org/local/` | retrieved `2026-12-24` |
| 7 | **Azure TIA 三条门禁规则**：选中集合必须同时包含 **受影响测试 + 上次失败测试 + 新增测试**；遇无法分析的非代码资产安全回退全量；保留周期性/显式全量覆盖。 | A | `https://learn.microsoft.com/en-us/azure/devops/pipelines/test/test-impact-analysis` | updated `2026-05-07` |
| 8 | **Bazel / Nx 可信增量缓存原则**：任务缓存可信前提是输入封闭（源码 + 外部依赖/lockfile + 工具运行时身份 + **显式声明的环境变量**）；Bazel 明确指出不能仅靠 stdout/stderr 判断是否命中缓存。对照本仓 `internal/run/reuse.go`，直接哈希完整 `os.Environ()` 易受终端会话噪声干扰，而盲目忽略环境变量又会触发 `#103` 式环境开关假绿。 | A | `https://bazel.build/remote/caching`; `https://nx.dev/docs/reference/inputs`; `https://nx.dev/docs/reference/project-configuration`; `internal/run/reuse.go` | retrieved `2026-12-24` |
| 9 | **通用图库 / Glob 库评估**：`dominikbraun/graph`（Apache-2.0，2,238★，2024-12 停更）对 ~15 行反向邻接表 BFS 过重；`bmatcuk/doublestar`（MIT，734★，2026-11 活跃）仅在需要高级 glob 语法时有引入价值，当前仓内已有单一规则源 `gate.GlobToRegex`。 | A | GitHub API `repos/dominikbraun/graph`, `repos/bmatcuk/doublestar`; `internal/testplan/impact.go`, `internal/testplan/scope.go` | `2026-12-24` |

## 4. Conflicts & Gaps
- **Fail-open vs Fail-closed 冲突**：`goaffected` 默认把未归属文件和包加载错误降级为 warning，并提供 `test_imports: direct` 以接受部分漏测换取提速；DFS 作为 fail-closed 门禁必须坚持反向原则——未归属文件、包加载错误、删除/重命名/build-tag 不可归属、共享配置变动一律回退全量，且默认按 `transitive` 处理测试导入闭包。
- **检索说明**：`raw.githubusercontent.com` 返回 429 后改经认证 GitHub API 读取 `exoscale/goaffected` 与 `takuo/go-testsplitter` 源码与文档，无信息缺口。

## 5. Architectural Implication（面向 ADR-0006）
1. **复用阶梯落地（零新依赖膨胀 + 预留扩展点）**：
   - V1 零新第三方依赖：复用原生 `go list -deps -test -json`（含 `*.test` `Deps` 与三类 `EmbedFiles`）+ 现有 `#99`/`#39`/`reuse.go` 骨架。
   - 在 `internal/testplan` 定义消费方小接口（`ImpactAdapter`）和结构化选中单元（含预留 `SubTests []string`、`Cacheable bool`），为未来 **多语言原生适配器（Vitest/Jest 等）** 与 **可选函数级选测（类 `go-testsplitter` + `golang.org/x/tools/go/packages`）** 留出清晰接缝，V1 不提前引入 `x/tools` 或空壳框架。
   - **函数级选测预留安全约束（提前定死）**：未来若启用 `SubTests` 窄跑单包内部分函数，必须满足 `#104` 非零用例实证，且**绝不可将包内部分函数通过写入“整包已通过”缓存**。
2. **补齐 `#99` 影子计划到可执行选测的 4 块拼图**：
   - 持久化最近一次真实 `all` 基线的已验证图与工具链指纹（合并 `old_graph ∪ new_graph`）；
   - 补全 `EmbedFiles` / `TestEmbedFiles` / `XTestEmbedFiles`、`testdata/` 及 `code vs testOnly` 区分；
   - `.dfs.toml` 声明非导入边 `triggers`（如跨进程 `tests/e2e` 且默认 `cacheable = false`）；
   - 建立在 `#103`（失败必使同树与单元失效 + 上次失败必重跑）与 `#104`（正向非零用例证明）之上的诚实分层回执与渐进式披露。

## 6. Retrieval Summary
- Calls made: repo/context7 9 | external/gh-api 8 | Claims: A=9 B=0 C=0 UNVERIFIED=0
