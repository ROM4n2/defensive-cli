# Design Spec: 定向完整单元测试证明安全复用与高信噪比输出 (#153)

> **状态**：已确认并进入实施（2027-01-01）。
> **前置调研**：[2027-01-01-targeted-unit-proof-reuse-research.md](2027-01-01-targeted-unit-proof-reuse-research.md)。
> **约束依据**：`ADR-0002`（四层单向依赖）、`ADR-0003`/`0004`（零新第三方依赖）、`ADR-0006`/`0008`（锚定基线、自动准入、Auto-Suspect、fail-closed 失效）。

## 1. Goals & Non-Goals

### Goals
1. 在已存在可信全量基线（`dfs-impact-baseline.json` 且未置位 `dfs-scope-invalidated`）的前提下，显式 `dfs-cli run <完整包目标>`（单包目录或同模块递归 `./...`）在新鲜非零通过后将合格单元写入现有 `dfs-unit-cache.json` (`UnitProof`)。
2. 紧随其后的裸 `dfs-cli run` 自动复用仍有效的 `UnitProof`，仅实跑其余受影响单元，回执诚实区分 `executed` / `reused` / `mixed` 与 `ran=X, reused=Y`。
3. 显式目标**仍不签发或更新 Stop 回执**，**永不清除** `dfs-scope-invalidated` 或 `LastFailedUnits`；重复执行同一显式目标始终新鲜实跑（write-through，非 read-through）。
4. 延续现有 `go test -json` 管道提供高信噪比成功短摘要与失败期结构化去噪（非 `-v` 过滤通过包与通过用例，保留失败/未完结包、祖先子测试与编译输出）。

### Non-Goals
- 不引入数据库或新状态文件，不修改 `dfs-unit-cache.json` schema (`Schema = 1`)。
- 不跨 worktree / 跨机器共享缓存，不拦截原生 `go test`。
- 不在首版对 `--filter`、单 `.go` 文件、自定义命令或 pytest 黑盒适配器写整单元通过证明。

## 2. Fail-Fast Write-Through Pipeline

```text
dfs-cli run <target>
  ├─ [1] 内存门控 (<0.1ms):
  │      !acceptance && !fresh && filter=="" && !CI && Go单根/多模块规范命令(FullGoCommand)
  │      && len(fast_command)==0 && 原始目标为目录/包(!gt.IsFile) && 影响准入开启(Reviewed || AutoMode)
  ├─ [2] 本地状态检查 (<1ms):
  │      !ScopeBaselineInvalidated && 存在有效 dfs-impact-baseline.json
  ├─ [3] 工具链/环境指纹对齐:
  │      以规范化全仓命令计算 fingerprint == baseline.Fingerprint
  │      └─ 任一不满足 → 回退原普通 targeted 执行，不附加探针、不写 UnitProof
  ├─ [4] 新鲜实跑（重复同一目标默认始终真跑，附加 -json -count=1）:
  │      └─ 失败/超时/取消/零用例 → 既有失败阻断 + #103/#117 全量失效（零 go list 开销）
  ├─ [5] 仅在通过且 NativeGoPackageEvidence 确认 !Cached && OK && Passed>0 后:
  │      检查 baseline..initialTree 差异（排除空 diff、D/R/C、共享路径、go.mod/sum/work、原生文件、All trigger）
  │      → 执行目标闭包 `go list -deps -test -json <moduleArg>`（不扫 ./...）
  │      → 紧接做 1 次 finalTree == initialTree（同时覆盖测试期与探针期）
  ├─ [6] 单一可缓存策略校验（testplan.EvaluateGoUnitCachePolicy）:
  │      排除 !HasTests、AlwaysRun、LastFailedUnits、AutoMode suspect、cacheable=false trigger、
  │      以及闭包内变更了 cgo/ignored/invalid 文件的单元；cacheable=true trigger 绑定 TreeBoundCache(initialTree)
  └─ [7] 原子写通 UnitProof（reuse.RecordTargetedUnitPasses），不触碰 dfs-state.json
```

## 3. Output SNR Contract

- **成功（影响选测）**：
  - `verified: impact:6/300 @ tree <hash> (runner=go, source=mixed, baseline=<base>, ran=4, reused=2)`
  - `reused: impact:6/300 @ tree <hash> (not rerun; runner=go; source=reused, baseline=<base>, ran=0, reused=6)`
- **成功（定向通过且落盘证明）**：
  - `targeted pass (no stop-gate receipt): ./pkg/a @ tree <hash> (proof saved: 1 unit)`
  - `[NEXT] run bare \`dfs-cli run\` (without a target path) before ending the turn to record the stop-gate receipt.`
- **失败（Go 非 `-v` 结构化去噪）**：
  - 合法 `go test -json` 流下，若存在失败或未完结包：输出 `go: <failed> failed, <ok> ok (<cached> cached, <ran> ran[, <no-tests> no-tests])`，保留全部 `build-output`/`build-fail`、失败/未完结包的包级输出及失败/未完结用例与其父级子测试输出，折叠已通过包与同包内已通过/跳过的兄弟用例。
  - 显式 `-v` 保持完整输出；遇畸形 JSON 行保持原有截断与 `[NOTE] Go event output withheld` 安全语义。

## 4. Module Ownership (4-Layer DAG & Anti-God-File)

| Layer | File | Responsibility |
|---|---|---|
| Capability | `internal/testplan/gotarget.go` | `GoTarget.IsFile` 区分单文件与目录/包目标 |
| Capability | `internal/testplan/impact.go` | 补齐 `ForTest` 变体在单包探针下的普通节点 |
| Capability | `internal/testplan/impact_unit_policy.go` | 单一规则源 `EvaluateGoUnitCachePolicy` 与 `GoUnitArgv` |
| Capability | `internal/reuse/cache.go` | `RecordTargetedUnitPasses`（拒写失败记忆，永不清除失效标记） |
| Capability | `internal/engine/go_display.go` | `GoDisplayOutput` 失败期结构化去噪 |
| Application | `internal/run/impact.go` | `probeImpactPackagesForPatternCtx` 支持目标模式探针 |
| Application | `internal/run/impact_cache.go` | 修复 `collectUnitBlobs` 闭包范围，对齐单包与全仓哈希 |
| Application | `internal/run/targeted_proof.go` | 定向预检、闭包裹挟校验、证明构建与写通落盘 |
| Application | `internal/run/run.go` | 薄钩子（预检、失败记录、证明构建与落盘） |
| Interaction | `internal/output/output.go`, `internal/cli/cli.go`, `internal/cli/help.go` | `ran`/`reused`/`proof saved` 渲染与 `run --help` 说明 |

## 5. Benchmark Protocol & Results (Acceptance #4)

- **Repository**: `protocolbuffers/protobuf-go` @ `40e285e` (`150` Go packages total, `55` testable packages with `*_test.go`, `48` with runnable tests under default flags; zero external module deps).
- **Environment**: `go1.27.4 windows/amd64`, `CI` unset, warm Go build cache.
- **Note on Repo Selection**: `kubernetes/apimachinery` (4 Unix path/message failures), `cli/cli` (requires `go1.27.5` > host `go1.27.4`), `helm/helm` (Unix permission/plugin failures), and `go-git/go-git` (2 SSH/repo failures) were disqualified on Windows before selecting `protobuf-go` (100% green `go test -count=1 ./...` in `6.1–11.1s`).

### 5.1 Four-Runner Comparison (Full Baseline, Edit, Targeted -> Bare, Repeat)

Edit: `encoding/protojson/encode.go` + `encoding/prototext/encode.go` (fan-out `45/55 = 0.82 > 0.60`, so both `base` and `cand` correctly fell back to full suite; `cand_targeted` still wrote `UnitProof` safely).

| Runner / Scenario | Exit | Wall (ms) | `git_hash` / `probe` / `select` / `exec` (ms) | Planned / Ran / Reused / Total | Stdout (B/L) | Stderr (B/L) |
|---|---:|---:|---|---:|---:|---:|
| `go test ./...` (cold, empty testcache) | 0 | 6215 | — | — / 150 pkg lines | 11155 / 150 | 0 / 0 |
| `go test ./...` (after edit, default cache) | 0 | 3241 | — | — / 150 pkg lines | 11263 / 150 | 0 / 0 |
| `go test ./encoding/protojson` (default cache) | 0 | 883 | — | — / 1 pkg line | 60 / 1 | 0 / 0 |
| `go test ./...` (repeat, default cache) | 0 | 3006 | — | — / 150 pkg lines | 11263 / 150 | 0 / 0 |
| `go test -count=1 ./...` (cold) | 0 | 6255 | — | — / 150 pkg lines | 11155 / 150 | 0 / 0 |
| `go test -count=1 ./...` (after edit) | 0 | 6155 | — | — / 150 pkg lines | 11155 / 150 | 0 / 0 |
| `go test -count=1 ./encoding/protojson` | 0 | 1558 | — | — / 1 pkg line | 58 / 1 | 0 / 0 |
| `go test -count=1 ./...` (independent fresh) | 0 | 6119 | — | — / 150 pkg lines | 11155 / 150 | 0 / 0 |
| `base` (`f427a89`) cold `run` | 0 | 9513 | 1178 / 76 / 0 / 6035 | full (48 ran, 102 no-tests) | 108 / 2 | 0 / 0 |
| `base` (`f427a89`) `run ./encoding/protojson` | 0 | 2526 | — | targeted (1 ran) | 216 / 3 | 0 / 0 |
| `base` (`f427a89`) repeat bare `run` | 0 | 983 | — | full reused | 68 / 1 | 0 / 0 |
| `cand` (`#153`) cold `run` | 0 | 9015 | 597 / 77 / 0 / 6152 | full (48 ran, 102 no-tests) | 108 / 2 | 0 / 0 |
| `cand` (`#153`) `run ./encoding/protojson` | 0 | 3086 | — | targeted (1 ran, proof saved) | 238 / 3 | 0 / 0 |
| `cand` (`#153`) repeat bare `run` | 0 | 951 | — | full reused | 68 / 1 | 0 / 0 |

### 5.2 Green Targeted -> Bare `source=mixed` Impact Reuse (`[tests.impact] enabled = true`)

Edit: `encoding/protodelim/protodelim.go` + `internal/cmd/pbdump/pbdump_test.go` (`2/55` testable packages affected; `dfs-impact-baseline.json` = `732,284 B`; `dfs-unit-cache.json` = `248 B` after cold -> `594 B` after targeted (`+346 B` for 1 `UnitProof`) -> `923 B` after mixed bare run).

| Runner / Scenario | Exit | Wall (ms) | `git_hash` / `probe` / `select` / `exec` (ms) | Strategy & Counts (`plan/exec/reuse/total`) | Stdout (B/L) |
|---|---:|---:|---|---|---:|
| `base` cold `run` | 0 | 8822 | 557 / 76 / 0 / 6078 | `full_executed` (48/150 ok, 102 no-tests) | 184 / 3 |
| `base` `run ./encoding/protodelim` | 0 | 1208 | 595 / 0 / 0 / 411 | `targeted` (1 cached, 0 ran) | 217 / 3 |
| `base` bare `run` after targeted | 0 | 4330 | 566 / 1828 / 5 / 1479 | `impact_executed` (`2 / 2 / 0 / 55`) | 119 / 2 |
| `base` repeat bare `run` | 0 | 2813 | 570 / 1816 / 6 / 0 | `impact_reused` (`2 / 0 / 2 / 55`) | 107 / 1 |
| `cand` cold `run` | 0 | 8828 | 563 / 73 / 0 / 6080 | `full_executed` (48/150 ok, 102 no-tests) | 184 / 3 |
| `cand` `run ./encoding/protodelim` | 0 | 2682 | 597 / 269 / 0 / 1371 | `targeted` (0 cached, 1 ran, `proof saved: 1 unit`) | 239 / 3 |
| `cand` bare `run` after targeted | 0 | 4100 | 559 / 1821 / 6 / 1238 | **`impact_mixed` (`2 / 1 / 1 / 55`)** | 133 / 2 |
| `cand` repeat bare `run` | 0 | 2778 | 553 / 1799 / 5 / 0 | `impact_reused` (`2 / 0 / 2 / 55`) | 114 / 1 |

### 5.3 Real-World Defect Caught & Fixed (`isSelfTest` Edge Isolation)

Benchmarking `encoding/protodelim/protodelim.go` uncovered a pre-existing bug in `internal/testplan/impact.go`: internal test variants `<pkg> [<pkg>.test]` routed `TestGoFiles` imports into production `node.Imports`/`node.Deps`. This both polluted `UnitHash` (causing single-pkg `go list` closure = `33` vs full `./...` = `51`) and over-selected dependents. Routing `isSelfTest` imports/deps into `node.TestImports` achieved **0 closure diffs** on `protobuf-go`, flipped auto-mode `inspect --impact` after targeted `./encoding/protodelim` from `reuse=0` to **`reuse=1, run=4`**, and reduced `protodelim + anypb` impact selection from **`26/55` (`base`, wall `5654ms`, exec `2962ms`)** to **`9/55` (`cand`, wall `4533ms`, exec `1887ms`)**.

### 5.4 Failure-Phase Go SNR Comparison (150 Packages, 1 Failing Test)

Injected 1 failing test into `encoding/protojson/encode_test.go` and ran `run ./...`:

| Runner | Exit | Stdout (B / L) | Stderr (B / L) |
|---|---:|---:|---:|
| `base` (`f427a89`) | 1 | 1300 / 29 | 102 / 2 |
| `cand` (`#153`) | 1 | **227 / 6** (`-82.5%` B, `-79.3%` L) | 102 / 2 |

### 5.5 Honest Trade-Offs (No Token Estimates)
- On a fast unit package (`~0.4s` native cached, `~1.3s` fresh), the write-through `-count=1` + `269ms` single-pkg `go list` probe adds `~1.5s` to the targeted call and saves `~0.24s` on the subsequent bare call (`1479ms -> 1238ms` exec). Real wall-clock wins scale with test execution time on slow packages (seconds to minutes).
- `cand` emits `ran=X, reused=Y` explicitly with zero token-savings claims; failure-phase denoising drops 150-package stdout from `1300 B / 29 L` to `227 B / 6 L` while preserving the exact failing test name, line, reason, and summary counts.
