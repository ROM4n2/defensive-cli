# Research Brief: 多语言影响选测、结构化正向证据与缓存分级契约

> **状态**：已完成调研并落盘（2026-12-25），供 `ADR-0007` 引用。
> **关联**：`ADR-0006`（Go V1 影响选测与可信缓存）、Issue `#33`（跨语言测试入口与回执问题）、Issue `#93`（外部工程实践参考索引）、`#103` / `#104`（防假绿契约红线）。

## 1. Question & Scope
- **Question**：如何基于 `ADR-0006` 预留的 `ImpactAdapter` 接缝，为 Node（`Vitest`/`Jest`）和 Python（`pytest`）实现 fail-closed 智能影响选测与可信本地缓存，且不自造重型运行时或弱化 `#103`/`#104`？
- **In Scope**：`Vitest` CLI（`list --filesOnly --json --related`、`--reporter=json`、`--changed`/`passWithNoTests`）、`Jest` CLI（`--listTests --json --findRelatedTests`、`--runTestsByPath`、`--json`、`--onlyChanged`/`--passWithNoTests`）、`pytest` 核心退出码与收集协议、`pytest-testmon`、Go 生态 Python 导入图开源库核查、本仓已批准依赖 `github.com/ludo-technologies/grove` 以及 `internal/audit/structure/graph.go`、`internal/config/inspect.go`、`internal/storage/impact_baseline.go`。
- **Out of Scope**：自研语言解释器、常驻 DFS daemon、OS/syscall 沙箱追踪（Bazel/Buck2 路线）、跨机器远程缓存、Go 函数级选测（ADR-0006 Option 1B）。
- **Version / Date Pin**：`main` @ `1b9d797`，`go.mod`（`go 1.26.0`，`github.com/ludo-technologies/grove v0.0.0-20260712160838-e7b607824808`），检索日期 `2026-12-25`。

## 2. Direct Answer
1. **Vitest / Jest 具备官方原生反向依赖解析与同构 JSON 证据接口**：上游 `vitest-dev/vitest` `cli-config.ts` 明确设置 `related: null`（`--related` 不可挂在 `vitest list` 上），故 Vitest 通过本地 `node --input-type=module` 调用项目自带 `vitest/node`（`exports["./node"]`）公开 API `createVitest('test', { related, watch: false, run: true })` → `getRelevantTestSpecifications()`；Jest 使用 `jest --listTests --json --findRelatedTests <files...>`。两者均直接消费 DFS 的 `baseline_tree -> worktree` 变更集，绕开 `--changed`/`--onlyChanged` 的 Git ref 漂移与默认 `passWithNoTests=true` 空跑假绿陷阱；执行侧通过 `--outputFile=<git-dir-tmp>` 写出 Jest 同构 JSON 报告，以单一纯 Go 解析器守住 `#104`。
2. **黑盒适配器不可做跨中间修改的单文件 `UnitProof` 缓存**：Vitest/Jest 列表命令只输出受影响测试文件集合，不导出单测试文件的完整传递依赖闭包；因此对黑盒适配器仅开放“多条目整树全量 LRU 缓存 + 锚定 `baseline_tree` 影响选测（选中文件一律实跑）”，单单元 `UnitProof` 仅向拥有完整传递文件闭包的适配器开放（Go、Phase 2 Grove Python）。
3. **Python `pytest` 无需新增 Go 依赖，也不必强制用户安装 `pytest-testmon`**：GitHub 实测无成熟可复用的 Go Python 依赖图库，但 `go.mod` 已批准纯 Go AST 解析器 `grove` 且 `internal/audit/structure/graph.go` 已实现 `ResolveImports`。Phase 2 可直接复用 `grove` 构建 `old_graph ∪ new_graph` 并配保守护栏；V3 仅在实测静态回退率过高时按需演进为临时只读边采集器，绝不演进为重型常驻运行时。

## 3. Claims & Evidence

| # | Claim | Tier | Locator | Version / Date |
|---|---|---|---|---|
| 1 | Vitest `packages/vitest/src/node/cli/cli-config.ts` 显式设 `related: null`（`--related` 不是 `vitest list` 的 CLI flag）；但 `packages/vitest/package.json` 导出 `"./node": { "default": "./dist/node.js" }`，公开 API `createVitest('test', { related, watch: false, run: true })` → `getRelevantTestSpecifications()` 走 `filterTestsBySource` 静态模块图；`resolveConfig.ts` 在 `--changed` 时默认设 `passWithNoTests ??= true`；JSON reporter（`JsonTestResults`）输出 Jest 同构 `numPassedTests` 与分文件 `testResults`。 | A | `vitest-dev/vitest` (`packages/vitest/package.json`, `cli/cli-config.ts`, `specifications.ts`, `config/resolveConfig.ts`, `reporters/json.ts`) | retrieved `2026-12-25` |
| 2 | Jest 支持 `--findRelatedTests` + `--listTests --json` 输出文件数组，以及 `--json --outputFile=<path>` 写出结构化测试报告；`getNoTestsFoundMessage.ts` 中 `onlyChanged` 会将 `exitWith0` 置为 `true`。 | A | `jestjs/jest` (`packages/jest-core/src/runJest.ts`, `getNoTestsFoundMessage.ts`, `docs/CLI.md`, `docs/Configuration.md`) | retrieved `2026-12-25` |
| 3 | pytest 核心无原生 `--related`；退出码明确区分 `ExitCode.NO_TESTS_COLLECTED = 5` 与 `ExitCode.USAGE_ERROR = 4`。 | A | `pytest-dev/pytest` (`doc/en/reference/exit-codes.rst`, `src/_pytest/config/__init__.py`, `src/_pytest/main.py`) | retrieved `2026-12-25` |
| 4 | `pytest-testmon` 依赖 `.testmondata`（支持 `TESTMON_DATAFILE`），与 `--cov`/debugger 冲突（自动停止采集），逐次增量记录破坏 DFS `baseline_tree` 锚定契约，且不追踪静态资产文件与外部网络服务。 | A | `https://www.testmon.org/local/` | retrieved `2026-12-25` |
| 5 | Go 生态外部无成熟可复用的 Python 导入图 / pytest 影响选测库：`python import graph language:go` 命中 `0` 个仓库；`pytest affected OR impact language:go` 仅零星 0–16★ 个人仓。 | A | GitHub Search API | `2026-12-25` |
| 6 | 本仓 `go.mod` 已批准 `github.com/ludo-technologies/grove`（`v0.0.0-20260712160838-e7b607824808`，ADR-0004），纯 Go 无 CGO，`python/ast` 覆盖 `*ast.Import`/`*ast.ImportFrom`/`*ast.Call`，且 `internal/audit/structure/graph.go:22-71` 已实现 `ResolveImports`。 | A | `go.mod`; `internal/audit/structure/graph.go:10-71`; `go doc github.com/ludo-technologies/grove/python/ast` | `2026-12-25` |
| 7 | 本仓 V1 接缝实况：`internal/testplan/impact_select.go:11-25` 预留 `ImpactAdapter`/`SelectedUnit`；`internal/config/inspect.go:180-249` 已识别 Vitest/Jest/pytest；`internal/run/impact_run.go:82` 与 `internal/run/run.go:286` 当前限 Go；`internal/storage/impact_baseline.go:88-95` 强依赖 `len(Nodes) > 0`；`internal/reuse/env_fingerprint.go:25-37` 的 `MandatoryEnvKey` 需补充 Node/Python 运行时关键环境变量。 | A | `main` @ `1b9d797` | `2026-12-25` |
| 8 | Python 3.12+ `sys.monitoring` 在真实大型仓库上的动态边采集开销百分比尚未实测。 | UNVERIFIED | 未做基准实测，仅作 V3 候选演进记录，不作为 Phase 2 假设 | — |

## 4. Conflicts & Gaps
- **冲突（Fail-open vs Fail-closed & Vitest CLI 差异）**：① Vitest `--changed` 与 Jest `--onlyChanged` 在零命中时默认退出 `0`，与 DFS `#104` fail-closed 契约冲突 → 显式传变更文件并对空列表 `[]` 回退全量；② `vitest list` 不接受 `--related`（`cli-config.ts` 中 `related: null`）→ 改由本地 `node` 调用 `vitest/node` 公开 `createVitest` API。
- **缺口**：`sys.monitoring` 的真实仓性能开销未测（见 Claim #8）；Windows `.cmd` shim 参数长度与引号边界需在 M4 验证并优先解析直连 `node <cli.js>`。

## 5. Architectural Implication
1. 统一在 `ADR-0007` 定义多语言契约，分两期落地：Phase 1 实现 `Vitest` + `Jest`，Phase 2 实现 `pytest`（复用 `grove` + `ResolveImports`）。
2. `[tests.impact]` 扩展可选 `adapter` 与 `targets`（兼容保留 V1 `packages`）；所有语言共享多条目整树全量 LRU 缓存与锚定 `baseline_tree` 影响选测，单单元 `UnitProof` 仅向拥有完整传递文件闭包的适配器开放。
3. Vitest 与 Jest 共享一份纯 Go JSON 报告解析器与单一 Node 运行器识别源（与 `inspectNode` 统一），杜绝规则漂移。

## 6. Retrieval Summary
- Calls made: repo 11 | context7 6 | fetch 1 | gh-search/web 4 | Claims: A=7 B=0 C=0 UNVERIFIED=1
