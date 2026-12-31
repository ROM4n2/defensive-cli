# Research Brief: 定向完整单元测试证明复用与高信噪比输出

> **状态**：已完成外部一手调研与代码回溯并落盘（2027-01-01），供设计稿 [2027-01-01-targeted-unit-proof-reuse-design.md](2027-01-01-targeted-unit-proof-reuse-design.md) 引用。
> **关联**：Issue `#153`（P1 定向完整单元测试证明安全复用）、`#49`（演进路线）、`#103`/`#104`/`#117`（失效与正向非零证据红线）、`ADR-0006` / `ADR-0008`。

## 1. Question & Scope
- **Question**：如何把显式 `dfs-cli run <完整包目标>` 已证实的完整单元测试通过证明安全复用于紧随其后的裸 `dfs-cli run`，同时保持高信噪比输出、零重复造轮子与零额外依赖？
- **In Scope**：Bazel、`go1.27.4` `cmd/go/internal/test`、Turborepo / Nx、`cargo-nextest`、`gotestsum` 的缓存键、过滤隔离、重复目标语义与摘要输出设计；本仓 `internal/testplan`、`internal/reuse`、`internal/engine`、`internal/run`、`internal/storage` 现有路径与隐蔽缺陷核查。
- **Out of Scope**：跨 worktree / 跨机器共享缓存、数据库存储、用例粒度重写、pytest 黑盒单单元写证明。
- **Version / Date Pin**：`main` @ `f427a89`，`go1.27.4 windows/amd64`，检索与本地探针日期 `2027-01-01`。

## 2. Direct Answer
1. **复用仓内现有基础设施，零新增依赖、零新存储 schema**：`UnitProof`（`internal/reuse/cache.go`）、`<git-dir>/dfs-unit-cache.json`（`internal/storage/unit_cache.go`，`Schema = 1`）、原生 `go test -json` 证据解析（`internal/engine/go_evidence.go`）与 `attempt` 失效链（`internal/run/attempt*.go`）已覆盖 90% 能力；缺失的是**定向完整包写通（write-through）**、**单包/全仓闭包哈希同构**与**失败期结构化去噪**。
2. **外部一线工具收敛出 4 条清晰契约**：
   - 规范化单元键属于测试单元本身而非调用范围（Bazel、Turborepo、Nx）；
   - 测试过滤条件（`--filter` / `TESTBRIDGE_TEST_ONLY`）与整单元缓存隔离，绝不污染整单元证明（Bazel）；
   - 上次失败 / `external` / 跨进程风险测试无条件重跑（Bazel、Azure TIA、DFS `auto-suspect`）；
   - 默认成功只给短摘要、失败直出失败包/用例与必要上下文（Bazel `--test_summary=terse`、`cargo-nextest` `--success-output=never`、`gotestsum` `--hide-summary`、Turborepo `--output-logs=errors-only`）。
3. **重复运行同一显式目标采取 write-through 而非 read-through**：不同于构建工具默认对重复单目标回放缓存，DFS 面向 Agent 调试反馈，重复 `dfs-cli run <target>` 默认仍强制新鲜实跑（`-count=1`）并刷新证明，仅由后续裸 `dfs-cli run` 复用。

## 3. Claims & Evidence

| # | 参考对象 | 一手发现与机制 | Locator | Version / Date |
|---|---|---|---|---|
| 1 | **Bazel** | `TestRunnerAction.computeKey` 将 `testFilter`（`TESTBRIDGE_TEST_ONLY`）、参数与环境纳入动作键；`shouldAcceptCachedResult` 对 `isExternal`、`cacheTestResults=NO` 及 `AUTO && runsPerTest > 1` 拒绝缓存，且 `AUTO` 对上次失败测试无条件重跑。`TerminalTestResultNotifier` 支持 `TERSE`（仅失败/flaky）与 `SHORT` 汇总（`Executed X out of Y`）。 | `bazelbuild/bazel`: `TestRunnerAction.java`, `TerminalTestResultNotifier.java`; `https://bazel.build/docs/user-manual` | retrieved `2027-01-01` |
| 2 | **Go `cmd/go/internal/test`** | `runCache.tryCacheWithID` 仅对白名单 `-test.*` flag（含 `-test.run`）启用内容寻址缓存，且追踪包内 `os.Open`/`os.Stat`/`os.Getenv`，但**不追踪子进程打开的文件（如 `os/exec` E2E）与 cgo C 库变化**，也无法单独保证 `#103`/`#104` 门禁契约。 | Go stdlib `src/cmd/go/internal/test/test.go:1794-1915` | `go1.27.4` |
| 3 | **Go `go list -deps -test -json`** | 单包探针自带 `<pkg>.test` 的完整 `Deps` 与 `TestImports`；本仓实测 `./internal/reuse` `167ms`、`./internal/run` `203ms`，对比全仓 `./...` `786ms`（约 4–5x；在数百包仓库差距更显著）。 | 本地受控探针（`go1.27.4 windows/amd64`） | `2027-01-01` |
| 4 | **Turborepo & Nx** | 单目标与 affected 共享同一计算哈希；`--output-logs=errors-only` / `--output-style=summary` 仅在失败时吐任务日志。区别：两者对重复单目标默认回放缓存（需 `--force` 强制重跑）。 | `https://turborepo.dev/docs/reference/run`; `https://nx.dev/docs/reference/inputs` | retrieved `2027-01-01` |
| 5 | **`cargo-nextest` & `gotestsum`** | `cargo-nextest` 以 `--success-output=never`、`--failure-output=immediate`、`--final-status-level=fail` 将进度、状态等级与输出正交分离；`gotestsum` 提供 `--format=pkgname` 与 `--no-summary` 裁剪汇总。 | `https://nexte.st/docs/reporting/`; `gotestyourself/gotestsum` `README.md` | retrieved `2027-01-01` |

## 4. 代码回溯发现的 4 个隐蔽坑

1. **`collectUnitBlobs` 对传递依赖过度遍历测试图**：`internal/run/impact_cache.go` 此前对传递依赖也遍历 `TestImports`/`XTestImports` 并哈希其 `TestFiles`/`testdata/`。单包 `go list -deps -test ./pkg/a` 不会加载依赖包的测试专属依赖，会导致定向写入后裸跑静默 miss。→ **修复**：仅根单元 `unitID` 包含测试图与 `testdata/`，传递依赖仅遍历 `Imports`/`Deps` 并哈希 `CodeFiles`/`CgoFiles`。
2. **外部测试循环变体 `dep [pkg.test]` 缺普通节点**：`internal/testplan/impact.go` 对 `pkg.ForTest != ""` 的编译变体此前直接 `continue`。在 `pkg_test -> helper -> pkg` 循环下，单包 `go list -deps -test ./pkg` 可能不返回无 `ForTest` 的普通 `dep` 节点。→ **修复**：记录 `plainSeen` 与 `variantNodes`，若流结束仍无普通节点则由变体补齐并继续执行文件重叠检查。
3. **`GoPlanTarget` 会将 `.go` 文件路径折算为目录**：`internal/testplan/gotarget.go` 把 `pkg/a/a_test.go` 归一化为 `./pkg/a`。→ **修复**：在 `GoTarget` 显式暴露 `IsFile bool`，定向写证明严格拒绝单文件目标。
4. **`reuse.RecordUnitPasses` 会顺手清除 `LastFailedUnits`**：`internal/reuse/cache.go` 写入通过证明时会移除对应失败记忆。→ **修复**：新增纯函数 `reuse.RecordTargetedUnitPasses`，跳过任何位于 `LastFailedUnits` 中的单元，且永不修改 `LastFailedUnits` 与 `FullEntries`。

## 5. Retrieval Summary
- Primary sources: Go stdlib `test.go` + Bazel Java source + `cargo-nextest` / Turborepo / `gotestsum` docs + local `go list` timing probe.
- Decision: zero new third-party Go dependencies, zero new storage files/schemas, reuse existing `UnitProof` and `go test -json` pipeline.
