# Investigation Report: 静态正确性检查的实际增益与低成本接入 (#152)

> **状态**：已完成只读实证调研（2027-01-01），未修改代码、依赖、`.dfs.toml` 或 CI。
> **冻结基线**：`main @ f84aab6`（`v5.6.0`），`go1.27.4 windows/amd64`（`go.mod` `go 1.26.0`；CI 固定 `go 1.26.12`）。

## 1. 结论摘要

1. **不在 `dfs-cli` 内置、默认开启或封装第三方静态分析器**：在真实仓 `f84aab6` 上，所有候选工具发现的**高/中危真实正确性缺陷净增量为 `0`**；相反，第三方 Go 分析器存在严重的 **Go 工具链 export-data 版本耦合故障**（本机原有 `staticcheck 2026.1 v0.7.0` 与 `golangci-lint v2.3.1` 在 `go1.27.4` 下均直接崩溃），且 `errcheck` / `ineffassign` / `nilerr` / `errorlint` 在本仓产生大量误报。
2. **历史真实错误类（`#47` / `#56` / `#57`）靠默认静态规则难以拦截**：默认配置命中率 **`0/3`**；仅 `errcheck -blank` 能抓到 `#47`（`_ = jsonLine(...)`），代价是本仓炸出 `290` 行噪声（含 `os.RemoveAll`/`Close`/`Chmod`/最佳努力遥测与非致命缓存写）。
3. **项目自有 CI 的唯一低噪可选项是版本钉死的 `staticcheck -checks="SA*"`**：与 `go1.27.4` 匹配的 `staticcheck v0.8.2` 在本仓冷 `8.3s` / 暖 `0.97s`、`0` 误报，且在合成反例中补齐了 `go vet` 未覆盖的 `SA1000` / `SA4006` / `SA4011` / `SA5001` / `SA9003`（零误报）。如确需接入，应留在项目自身 CI（非 `dfs-cli` 默认门禁），并严格固定与 CI `go-version` 兼容的版本。

## 2. 现有基线盘点与耗时（`main @ f84aab6`）

| 检查项 | 覆盖范围 | 冷耗时 (ms) | 暖耗时 (ms) | 结果 |
|---|---|---:|---:|---|
| `go vet ./...` (+ `-tags pi_e2e`) | 35 个 Go 1.27.4 内置 analyzer（`appends`/`assign`/`atomic`/`bools`/`buildtag`/`copylocks`/`defers`/`errorsas`/`httpresponse`/`ifaceassert`/`loopclosure`/`lostcancel`/`nilfunc`/`printf`/`shift`/`sigchanyzer`/`slog`/`stdmethods`/`stdversion`/`stringintconv`/`structtag`/`testinggoroutine`/`tests`/`timeformat`/`unmarshal`/`unreachable`/`unsafeptr`/`unusedresult`/`waitgroup` 等） | 16224 | 1181 | `rc=0`, 0 issues |
| `dfs-cli check --mode ci` | 文件卫生（大小/行长/路径/冲突/文件名规则）、泄漏扫描、Python AST 结构审计、map-status | — | 1597 | `rc=0` |
| `tests/architecture`（5 文件） | 四层 DAG、`/v5` 模块版本策略、CI docs-only 策略、自举 impact/scopes 配置守卫 | — | — | `PASS`（203） |

**近 40 条历史 `fix(...)` 粗分**：约 90% 为契约/状态机/安全/平台语义缺陷（如 `#103`/`#104`/`#113`/`#115`/`#117`/`#126`/`#136`/`#150`），通用静态分析无法捕获；仅 3 类典型“未处理/吞掉错误”历史 Bug 可作静态检查对照样本：
- **`#47`（`0489ec1`）**：`_ = output.JSONLine(stdout, ...)`（显式 blank 忽略关键写错误）
- **`#56`（`40f6b72`）**：`git.SetHooksPath(...)` 返回 `bool` 但调用方忽略返回值
- **`#57`（`1316b7e`）**：`if err != nil { continue }` 静默跳过不可读文件

## 3. 工具链版本耦合实证（升级前预装工具）

| 本机预装工具 | 构建/版本 | 相对 `go1.27.4` 表现 | 冷 / 暖耗时 (ms) |
|---|---|---|---|
| `staticcheck` | `2026.1 (v0.7.0)` | **崩溃 `rc=1`**：`cannot decode "internal/byteorder", export data version 5 is greater than maximum supported version 2` | 16752 / 1845 |
| `golangci-lint` | `v2.3.1`（`go1.26.6` 构建） | **崩溃 `rc=3`**：`buildir: failed to load package goarch: could not load export data ... version 5 is greater than maximum supported version 2` | 8773 / 2936 |

相比之下，`go vet` 随 Go 工具链同版本发布，零外部下载、零版本漂移风险。

## 4. 匹配 `go1.27.4` 版本的真实仓实测（`main @ f84aab6`，只读隔离缓存）

| 工具 / 配置 | 体积 (MB) | 冷 (ms) | 暖 (ms) | 退出码 | 报告行数 / 问题数 | 逐项人工分诊 |
|---|---:|---:|---:|---:|---:|---|
| `staticcheck v0.8.2 -checks="SA*"` | 16.6 | 8271 | 966 | 0 | **0** | 0 缺陷，0 误报 |
| `staticcheck v0.8.2`（默认集） | 16.6 | 8939 | 1150 | 1 | 9 | 全部为风格/冗余：`U1000`×5、`S1016`×1、`ST1005`×3（0 正确性 Bug） |
| `errcheck v1.30.0`（默认） | 8.0 | 7122 | 908 | 1 | 176（prod 151 / test 25） | 主体为 `fmt.Fprintln`×66、`fmt.Fprintf`×39、`syscall.CloseHandle`×7、`defer *.Close()`×13、`stdout/stderr.Close()`×10、`defer os.Remove*`×5（噪声极高） |
| `errcheck v1.30.0 -blank` | 8.0 | 6451 | 922 | 1 | 290（prod 212 / test 78） | 新增大量清理/Windows `os.Chmod`/遥测/缓存写；**仅发现 1 处低风险 UX 缺口**：`internal/cli/cli.go:532`（`handoff rotate --json` 中 `_ = output.JSONPretty(stdout, payload)`，非门禁回执） |
| `ineffassign v0.2.0` | 8.0 | 1061 | 724 | 3 | 6（3 处重复输出） | `redact.go:48`、`git.go:281`、`gotarget.go:31`，均为无害初始化覆写（0 Bug） |
| `golangci-lint v2.16.0`（窄配置*，`check-blank=false`） | 56.2 | 11721 | 4380 | 1 | 67 issues（207 行） | `errcheck`×50、`nilerr`×6（**全部为误报**：缺省文件/损坏重置返回默认值 + `nil`）、`errorlint`×8（风格/包装建议，0 活跃 Bug）、`ineffassign`×3、`SA*`×0、`bodyclose`×0 |
| `golangci-lint v2.16.0`（窄配置*，`check-blank=true`） | 56.2 | 11575 | 4393 | 1 | 67 issues（207 行） | 同上（与 `errcheck -blank` 相比受内建 exclude 过滤） |

> *窄配置：`errcheck` + `ineffassign` + `staticcheck (SA*)` + `nilerr` + `bodyclose` + `errorlint`；`golangci-lint v2.16.0` 拉取了 100+ 传递依赖。

## 5. 隔离合成反例矩阵（`example.com/staticeval`，`go 1.26.0`）

| 用例 | 来源/含义 | `go vet` | `dfs-cli ci` | `staticcheck SA*` | `errcheck` 默认 | `errcheck -blank` | `ineffassign` | `golangci-lint` (no-blank / blank) |
|---|---|:-:|:-:|:-:|:-:|:-:|:-:|:-:|
| `H1_UncheckedErrCall` | 裸调 `os.WriteFile`/`Encode` | FN | — | FN | **TP** | **TP** | FN | **TP / TP** |
| `H2_BlankedCriticalErr` | `#47` `_ = jsonLine(...)` | FN | — | FN | FN | **TP** | FN | FN / **TP** |
| `H3_IgnoredBoolFailure` | `#56` 忽略 `bool` 返回值 | FN | — | FN | FN | FN | FN | FN / FN |
| `H4_SwallowedErrContinue` | `#57` `if err != nil { continue }` | FN | — | FN | FN | FN | FN | FN / FN |
| `C1_VetAlreadyCatches` | `lostcancel` / `printf` / `unreachable` | **TP** (3/3) | — | 仅 `printf` (`SA5009`) | FN | FN | FN | 仅 `printf` (`SA5009`) |
| `C2_InvalidRegexp` | `regexp.Compile("[unclosed")` | FN | — | **TP** (`SA1000`) | FN | FN | FN | **TP / TP** (`SA1000`) |
| `C3_IneffectiveErrOverwrite` | `err` 未读即覆写 | FN | — | **TP** (`SA4006`) | FN | FN | **TP** | **TP / TP** (`ineffassign`) |
| `C4_DeferBeforeErrCheck` | `os.Open` 后未判错即 `defer Close` | FN | — | **TP** (`SA5001`) | **FP/TP**\* | **FP/TP**\* | FN | 漏 `SA5001`（仅报 `errcheck`）\* |
| `C5_IneffectiveBreakInSelect` | `for { select { break } }` | FN | — | **TP** (`SA4011`) | FN | FN | FN | **TP / TP** (`SA4011`) |
| `C6_EmptyBranch` | `if cond {}` | FN | — | **TP** (`SA9003`) | FN | FN | FN | **TP / TP** (`SA9003`) |
| `C7_NilErrReturn` | `if err != nil { return nil }` | FN | — | FN | FN | FN | FN | **TP / TP** (`nilerr`) |
| `L1_BestEffortCleanup` | 判错后 `defer f.Close()` + `_ = os.Remove(p)` | OK | OK | OK | **FP** (`defer`) | **FP** (`defer` + `_ =`) | OK | **FP** (`defer` / `defer`+`_=`) |
| `L2_BuilderWrite` | `strings.Builder.WriteString` | OK | OK | OK | OK | OK | OK | OK |
| `L3_IntentionalNoOpSwitch` | 显式空 `case` 分支 | OK | OK | OK | OK | OK | OK | OK |
| `L4_NormalCleanCode` | 常规判错 + 单测 | OK | OK | OK | OK | OK | OK | OK |

> \* `errcheck` 对 `L1` 与 `C4` 的 `defer f.Close()` 无差别报警；`golangci-lint v2.16.0` 内嵌的 `staticcheck` 漏检了独立 `staticcheck v0.8.2` 检出的 `SA5001`。`dfs-cli check --mode ci` 定位为卫生/泄漏/Python 结构审计（对 fixture 返回 `rc=0`），不承担 Go 语义分析。

## 6. 决策建议与跨生态说明

1. **`dfs-cli` 产品层（不接入）**：不内置、不默认开启、也不新增封装第三方静态分析器的子命令/配置。理由：导出数据版本强耦合、8–56 MB 外置二进制开销、高误报规则多且无法替代契约测试；同时避免把“静态通过”误导为测试或独立验收证据。
2. **本仓自身 CI（可选、极窄、非紧急）**：
   - 如需补齐 `SA1000`/`SA4006`/`SA4011`/`SA5001`/`SA9003` 这类低噪正确性盲区，可在 `.github/workflows/ci.yml`（项目自有 CI，而非 `dfs-cli`）单独可选接入**与 CI `go-version` 严格匹配**的 `staticcheck -checks="SA*" ./...`（暖跑 `< 1s`，本仓 `0` 误报）。
   - 不推荐默认开启 `errcheck`（默认误报 176 行、`-blank` 290 行）、`nilerr`（本仓 6/6 全误报）或 56 MB 的 `golangci-lint` 聚合器。
   - **顺带发现（非阻断）**：`internal/cli/cli.go:532`（`handoff rotate --json` 的 `_ = output.JSONPretty`）可按需在后续普通提交中补判写错。
3. **跨生态边界**：Python（`ruff`/`mypy`/`pyright`）、JS/TS（`tsc --noEmit`/`eslint`）同样遵循“项目自有 CI 工具链负责语义分析，工具缺失/报错不得冒充成功，静态通过不签发回执”的同一原则；除非后续多个真实项目暴露出完全一致的接入痛点，否则不在 `dfs-cli` 重造统一包装层。
4. **后续动作**：本调研证据已完备，建议评估后直接**关闭 `#152`**（或仅在本仓 CI 可选评估钉死版本的 `staticcheck -checks="SA*"`）。
