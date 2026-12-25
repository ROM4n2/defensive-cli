# Research Brief: 长跑心跳价值、高信噪比反馈设计与进程退出收尾

> **状态**：已完成调研与 Windows 受控实验并落盘（2026-12-25）；非 TTY 心跳方向已锁定为 **路线 1（超低频 + 异常插队）**。
> **关联**：Issue `#122`（心跳信噪比过低与 `ok` 后停滞）、`#41` / `#28`（心跳演进）、`SPEC 03`（`docs/specs/2026-12-21-run-feedback-design.md`）、`#119`（L1/L2 可观测性）、`#93`（外部工程实践参考索引）。

## 1. Question & Scope
- **Question（3 个可证伪命题）**：
  1. 在现代 AI Agent 宿主与主流 CI 中，CLI 周期性心跳是否具备“防静默超时保活”价值，还是在非 TTY 管道下造成上下文与日志污染？
  2. 一线构建/测试工具（Bazel、`cargo-nextest`、Go `test2json`、`clig.dev`）如何在非交互流中区分“正常推进”与“高价值异常”？
  3. Issue `#122` 中 Windows `ok ... 339.727s` 后停滞 72s / 369.2s 是否由 Go 测试孙进程泄漏管道或并发修改触发 `WorktreeTreeHash` 阻塞引起；Go stdlib `WaitDelay` 与 `cargo-nextest` `leak-timeout` 如何处理主进程退出后的管道/孤儿进程？
- **In Scope**：仓库既有反馈与宿主调研（`#28`/`#41`/`SPEC 03`/`host-result-recovery.md`/`#89`/`#119`/`#93`）；Claude Code、OpenAI Codex、GitHub Actions、CircleCI 超时与输出模型；Bazel `progress_report_interval`、`cargo-nextest` `show-progress`/`status-level`/`slow-timeout`/`leak-timeout`、`clig.dev`；Go stdlib `os/exec.Cmd.WaitDelay`、`cmd/go/internal/test` Windows 句柄隔离；Windows 受控探针实验（Probe 1 & Probe 2）。
- **Out of Scope**：在本阶段直接修改生产代码；常驻后台任务服务/任务数据库（SPEC 03 未立项）；定向 `run <target>` 全局回执锁调整（受 `#103`/`#117` 约束）与 `-run <regex>` 参数透传。
- **Version / Date Pin**：`main` @ `fcb0891`、`go1.27.4 windows/amd64`、外部官方文档与源码于 `2026-12-25` 抓取核验。

## 2. Direct Answer
1. **周期心跳对现代 Agent 宿主几乎没有“保活价值”，且在非 TTY 下有负外部性**：Claude Code、Codex、Pi、GitHub Actions 均采用 **wall-clock（绝对墙钟）** 超时或后台任务机制，不依赖 stdout/stderr 字节刷新静默计时器；相反，非 TTY 管道中的重复心跳会永久留在上下文窗口，并在 Claude Code 失败时挤占前 `10,000` 字符读回预算。心跳仅在交互终端（TTY）、老式静默超时 CI（如 CircleCI 默认 `10m`）以及“中途首次失败 / 真卡死（`>= 60s`）/ 主进程退出异常”三类窄场景具备价值。
2. **正确解是“TTY / 非 TTY 分流 + 严重度分级（`status-level`）+ 原生结构化 `Action` 状态机”**：非 TTY 下例行推进（`=== RUN`、`--- PASS`、`ok`、pytest 点阵、活跃包列表）不得重置退避；采用用户确认的 **路线 1（超低频 + 异常插队）**，可将 6 分钟心跳从约 29–39 行压缩到 **2–3 行（降噪 ~89.7%）**，同时保留首次失败、真卡顿与 `PostExit` 即时反馈。
3. **推翻了“Go 测试孙进程继承管道导致 Windows `ok` 后停滞”的假设，但实测验证了非 Go 引擎确有此风险**：Go 1.27.4 在 Windows 上使用 `PROC_THREAD_ATTRIBUTE_HANDLE_LIST` 隔离句柄，且 `go test` 内置 `cmd.WaitDelay = max(5s, testTimeout/10)`（默认 60s）并先等 `cmd.Run() == nil` 才打印 `ok`。受控 Probe 1 实测 `./internal/run` 并发修改 `README.md` 时 `ok -> mainExit` 仅 **`71ms`**、`mainExit -> readersEOF` 为 **`-3ms`**、`WorktreeTreeHash(after)` 仅 **`509ms`**——**未复现 72s / 369s 停滞**，其精确阻塞点仍为 **`UNVERIFIED`**；同时 Probe 2 证实**非 Go 引擎**孙进程继承 stdout 管道时确会阻塞 `readersDone`（实测 `3.005s` 空窗），需要 `MainExited` 阶段语义与可选 `PostExitWaitDelay`（`>= 5s`）防护。

## 3. Repo Prior Research Check
- **Issue `#28`（v4.3.4 起点）**：最初引入心跳是为了解决 Python `subprocess.run(capture_output=True)` 全程 0 字节静默、撞上 120s 默认工具超时后无现场。
- **`docs/specs/2026-12-21-run-feedback-design.md`（SPEC 03）与 Issue `#41`**：早已确立“仅在宿主能收到且会重置静默计时器时才认定心跳有保活价值；未验证前不锁定心跳间隔”。
- **`docs/host-result-recovery.md`**：已实测 Windows Codex `exec_command`/`write_stdin` 连续空等 `300.02s` 零字节不超时；Pi `bg_run` 走后台落盘 + 终态推送，内联只截尾部 5 KB。
- **PR `#89`（`9fe62dc`，`internal/output/heartbeat.go`）**：仅对 pytest 点阵（`dotProgressRE`）做了 `10s -> 30s -> 60s` 退避，未覆盖 Go `=== RUN` / `--- PASS` / `running:` 流。
- **PR `#119`（`67ec21a`，`docs/specs/2026-12-25-cli-friction-observability-design.md`）**：补齐了 `goPreview` 多包活跃列表与 `heartbeat_stalled`（`>= 60s`）事件，但未处理单包/全包结束态与 `=== RUN` 退避重置。
- **Issue `#93`**：汇总了 RTK / `isitdone` / `go test2json` / Codex 截断借鉴边界，尚未纳入 Bazel、`cargo-nextest` 非 TTY 策略及 `os/exec.WaitDelay`。

## 4. Claims & Evidence

| # | Claim | Tier | Locator | Version / Date |
|---|---|---|---|---|
| 1 | **Claude Code Bash/PowerShell** 采用 wall-clock 超时（默认 120s、上限 600s；超限可自动切后台再给 30m），无静默超时；结束时读回工作文件——成功默认前 `30,000` 字符，**失败仅前 `10,000` 字符**（头部冗余心跳会挤占失败读回窗口）。 | A | `https://code.claude.com/docs/en/tools-reference` (`#bash-tool-behavior`, `#output-limits`); `https://code.claude.com/docs/en/env-vars` | retrieved `2026-12-25` (docs ref v2.1.261–v2.1.288) |
| 2 | **OpenAI Codex (`unified_exec`)** 默认 `tty = false`、`yield_time_ms = 10_000`（固定墙钟让出），输出受 `max_output_tokens` 限制；本仓实测 `write_stdin` 连续 `300.02s` 无输出不超时。 | A | `https://raw.githubusercontent.com/openai/codex/main/codex-rs/core/src/tools/handlers/unified_exec.rs` (`L70-L120`); `docs/host-result-recovery.md:7-16` | `main` @ `2026-12-25`; 实测 `2026-12-23` |
| 3 | **GitHub Actions** 无原生 `no_output_timeout`（仅墙钟 `timeout-minutes`，默认 360m）；**CircleCI** 默认 `10m` `no_output_timeout`。 | B | GitHub Actions / CircleCI 官方文档检索摘要（`search_web`） | `2026-12-25` |
| 4 | **Bazel** 在 `--curses=no`（非 TTY）下 `--progress_report_interval=0` 采用不随日志内容重置的阶梯：首跳 `10s`，次跳 `30s`，之后每 `60s`。 | A | `https://raw.githubusercontent.com/bazelbuild/bazel/master/src/main/java/com/google/devtools/build/lib/buildtool/BuildRequestOptions.java` (`L115-L128`) | `master` @ `2026-12-25` |
| 5 | **`cargo-nextest`** 正交分离进度形态与严重度：`--show-progress=auto`（TTY 用 bar，非 TTY 用 `counter` / `none`）；`--status-level` 分 `none/fail/retry/slow/leak/pass/skip/all`；默认 `--failure-output=immediate`、`--success-output=never`、`slow-timeout = 60s`。 | A | `https://nexte.st/docs/reporting/`; `https://nexte.st/docs/features/slow-tests/` | v0.9.108–0.9.133 @ `2026-12-25` |
| 6 | **`clig.dev`**：区分人类与管道/机器消费的最基础启发式是检测 TTY；状态/日志走 `stderr`，主结果走 `stdout`。 | B | `https://clig.dev/` (`#output`) | `2026-12-25` |
| 7 | **Go stdlib `os/exec.Cmd.WaitDelay`**（Go 1.20+，Proposal #50436）：主进程退出后若孙进程占住 I/O 管道，到期关闭管道并返回 `exec.ErrWaitDelay`。 | A | Go stdlib `src/os/exec/exec.go:125-128, 289-314, 977-1016` | `go1.27.4` |
| 8 | **Go `cmd/go/internal/test`** 已给每个测试二进制设 `cmd.WaitDelay = max(5s, testTimeout/10)`（默认 10m → `60s`），且先等 `cmd.Run() == nil` 才打印 `ok`；触发 `ErrWaitDelay` 会打印 `*** Test I/O incomplete ...` 并判 **`FAIL`**。 | A | Go stdlib `src/cmd/go/internal/test/test.go:836-840, 1703-1756` | `go1.27.4` |
| 9 | **Go on Windows 句柄隔离**：子进程启动使用 `PROC_THREAD_ATTRIBUTE_HANDLE_LIST` 严格限制继承句柄；`go test -json` 经 `io.MultiWriter` 中转输出，故 `<pkg>.test.exe` 孙进程不会继承 `dfs-cli` 给 `go.exe` 的管道。 | A | Go stdlib `src/syscall/exec_windows.go:420-427`; `src/cmd/go/internal/test/test.go:1503, 1672` | `go1.27.4` |
| 10 | **`cargo-nextest` `leak-timeout`** 默认 `100ms`（Windows 杀软下可调 `500ms`）探测退出后残留句柄，默认仅标 `LEAK` 仍 PASS，需显式配置 `result = "fail"` 才失败。 | A | `https://nexte.st/docs/features/leaky-tests/` | v0.9.95+ @ `2026-12-25` |
| 11 | **受控实验 Probe 1（Windows 单包 `go test -json -count=1 ./internal/run` + 15s 并发修改 `README.md`）**：`ok -> mainExit = 71ms`、`mainExit -> readersEOF = -3ms`、`WorktreeTreeHash(after) = 509ms`；估算心跳从旧版 `29` 行降至路线 1 的 `3` 行。 | A | 隔离克隆 `main@fcb0891` 受控探针实测（§5） | `2026-12-25` (`go1.27.4`) |
| 12 | **受控实验 Probe 2（Windows 非 Go 子进程退出 0、孙进程持继承 stdout 睡 3s）**：`t_main_exit = 196ms`（`activeJobPids` 仍有 1 个存活孙进程），`t_stdout_eof = 3.201s`，`gap = 3.005s`。 | A | 隔离临时二进制 + 同款 Windows Job Object 探针实测（§5） | `2026-12-25` (`go1.27.4`) |
| 13 | **Issue `#122` 历史上 Windows `ok` 后停滞 72s / 369.2s 的精确阻塞点**。 | UNVERIFIED | 单包并发修改探针（Probe 1）未复现；历史运行未留存 `mainDone` / `readersDone` / `tree.waitGone` / `WorktreeTreeHash` 分段耗时及完整命令行 | — |

## 5. Controlled Experiment Results (Windows, `go1.27.4`, `main@fcb0891`)

实验在工作树外的隔离临时克隆运行，复用与 `internal/process/tree_windows.go` 相同的 Windows Job Object（`CREATE_SUSPENDED` → `AssignProcessToJobObject` → `NtResumeProcess`）及 `os.Pipe()` 双流排空循环。

### Probe 1：`go test -json -count=1 ./internal/run`（`t=15s` 并发追加 `README.md`）

| 指标 | 实测值 | 备注 |
|---|---:|---|
| `WorktreeTreeHash(before)` | `2.723s` | `ls-files 73ms`, `update-index 67ms`, `add-A 2.483s`, `write-tree 99ms` |
| `t_pkg_start` | `1.590s` | 含编译/缓存预热 |
| 并发修改 `README.md` | `15.006s` | 模拟 `#122` 期间改其他目录文件 |
| `t_ok_line` / `t_pkg_pass` | `5m44.978s` | `ok .../internal/run 343.389s` |
| `t_stdout_eof` / `t_stderr_eof` | `5m45.045s` | `stderrBytes = 0` |
| `t_main_exit` (`cmd.Wait()`) | `5m45.049s` | `err = <nil>` |
| `gap(ok -> mainExit)` | **`71ms`** | 未复现 72s / 369.2s 停滞 |
| `gap(mainExit -> readersEOF)` | **`-3ms`** | 管道在 `cmd.Wait()` 返回前已关闭 |
| `t_tree_wait` | `0s` | Job Object 已无残余进程 |
| `WorktreeTreeHash(after)` | `509.489ms` | `changed = true`（`add-A 205ms`） |
| JSON 事件总数 / `run` / `pass` / `fail` | `540 / 134 / 134 / 0` | — |
| 估算心跳行数（旧 10s diagnostic vs 路线 1） | **`29` → `3`** | **减少 89.7%** |

### Probe 2：非 Go 父进程立即退出 `0`，孙进程继承 stdout 保持 `3s`

| 指标 | 实测值 |
|---|---:|
| `t_main_exit` | `196ms`（`err = <nil>`，Job Object 内仍有 1 个存活孙进程） |
| `t_stdout_eof` / `t_stderr_eof` | `3.201s` |
| `gap(mainExit -> stdoutEOF)` | **`3.005s`**（准确复现 `MainExited == true` 但 `readersDone` 阻塞空窗） |

**实验结论**：
- Probe 1 排除了“单包 `./internal/run` + 并发文件修改 + `WorktreeTreeHash` 必然引发数十秒至数分钟 `ok` 后卡死”的假设；Issue `#122` 历史上 72s / 369.2s 的停滞仍需通过 `dfs-cli` 内置阶段耗时区分（候选：(a) 实际运行含其他未输出包如 `tests/e2e`（~369s）或 `goPreview` 漏事件；(b) 某次 `go.exe` 在 `b.Close()` / Windows 杀软下延迟退出；(c) `go.exe` 直接子进程偶发占住管道）。
- Probe 2 实锤了非 Go 引擎（`pytest` / `Vitest` / `Jest` / shell）在孙进程泄漏句柄时确实会让 `process.Run` 卡在 `readersDone`，验证了 `MainExited` 阶段语义与可选 `PostExitWaitDelay` 的必要性。

## 6. Conflicts & Gaps
- **冲突 1（孤儿管道泄漏：Fail vs Warn）**：Go `go test` 超 `WaitDelay` 直接判 `FAIL`（默认最低 `5s`），而 `cargo-nextest` 默认 `100ms` 仅标 `LEAK` 警告仍 PASS。`dfs-cli` 已有 `CleanupError` fail-closed 契约，但若给非 Go 引擎设 `PostExitWaitDelay`，**不得使用 `100ms`**，应参考 Go 经验设 `>= 5s` 以避免 Windows 杀软误报。
- **冲突 2（非 TTY 静默 vs 保活/可观测）**：纯静默对 Claude Code 最省上下文，但 CircleCI（10m 无输出超时）及中途硬杀前的排障需要极低频锚点 → 通过 **路线 1** 折中解决（6 分钟仅 2–3 行）。
- **缺口**：Issue `#122` 的历史 72s / 369.2s 阻塞点仍为 `UNVERIFIED`（见 Claim #13），需在实施阶段埋入最小阶段区分（`MainExited` 与 `AllPackagesFinished`）并继续观察真实发生时的事件记录。

## 7. Architectural Implication & Locked Direction (Route 1)
1. **非 TTY vs TTY 心跳分流（用户已确认：路线 1 — 超低频 + 异常插队）**：
   - **非 TTY（Agent 宿主 / CI 默认）**：例行推进（Go `=== RUN` / `=== PAUSE` / `=== CONT` / `--- PASS:` / `--- SKIP:` / `ok` / `running:`、pytest 点阵/百分比）只刷新内部状态，**不触发输出且不重置退避**；正常推进采用超低频保活（首跳 **`60s`**，后续每 **`120s`**，6 分钟仅 2–3 行）。
   - **异常插队（立即输出，同类最短节流 `>= 10s`）**：首次/新增失败（Go `fail` / `build-fail`、stderr 致命错误）、真卡顿（`SLOW / STALLED >= 60s`，对齐 `cargo-nextest` 与现有 `HeartbeatStalledThreshold`）、进入 `PostExit` 阶段、以及脱敏 `withheld` 提示。
   - **TTY（交互式人类终端）**：保持 `10s -> 30s -> 60s` 低频刷新，例行推进同样不重置退避。
2. **Go 进度分类（`internal/run/go_preview.go`）**：基于 `engine.GoEventLifecycle` 原生 `Action` 维护绝对包计数（`active` / `done` / `failed`）与 4 态阶段（`Building/Starting` → `Running` → `FirstFailureSeen` → `AllPackagesFinished`），彻底避免结束后反复回显陈旧 `ok ...`。
3. **进程阶段区分与非 Go 引擎管道防护（`internal/process` + `internal/run`）**：
   - `process.Heartbeat` 暴露 `MainExited bool`；展示层与 `heartbeat_stalled` 遥测共享同一阶段判定源，主进程已退出时报告 `main process exited; waiting for output streams` 而非 `stalled on "ok ..."`。
   - `process.Request` 可选 `PostExitWaitDelay`（默认 `0` 保持既有底层测试契约不变）；对非 Go 测试引擎在 `run` 层评估启用 `>= 5s` 宽限期，超限后以独立非取消上下文回收并记录 `cleanup_incomplete`。
4. **明确不在本期范围（Out of Scope）**：定向 `run <target>` 全局回执锁（受 `#103`/`#117` `TestImpactTargetedFailureRetiresUnitCacheBeforeNextBareRun` 约束）与 `-run <regex>` 参数透传。

## 8. Confirmed Baseline & Repository Engineering Lessons

- **锁定基调**：**Agent 优先**（非 TTY 低噪、不误导、真异常才插队），兼顾人类 TTY 终端；进程收尾先可观测定位、再保守兜底，绝不以削弱防假绿或回执一致性换取体验优化。
- **4 条仓库级工程教训**：
  1. **不把面向人类的 TTY 输出习惯照搬到 Agent 非 TTY 管道**：新增 stdout/stderr 进度、提示或日志前，先评估 LLM 上下文与宿主截断窗口成本，显式分流 TTY vs non-TTY；常规推进保持静默/超低频，只让高信号异常插队。
  2. **疑难进程/平台故障先查一手源码并用受控探针证伪**：涉及 OS/运行时/子进程挂起或管道问题时，先核查标准库/上游源码并跑最小受控实验；未复现故障诚实标注 `UNVERIFIED`、先埋阶段观测，而非盲打推测性补丁。
  3. **跨引擎/跨模式共享策略必须配齐矩阵回归测试**：共享反馈、脱敏或门禁规则时，回归测试须覆盖其管辖的全部活跃引擎与输出模式（如 Go / pytest / Node 与 TTY / non-TTY），不能只测触发 bug 的单一变体。
  4. **动锁、降噪、缓存或提速前先回溯安全红线测试**：提议移除锁、跳过检查或放宽守卫前，先 grep 现有 E2E/回归测试确认其保护的不变量（如 `#103`/`#117` 定向失败撤销同树缓存），绝不用体验优化削弱门禁可信度。

## 9. Retrieval Summary
- Calls made: repo/stdlib `18` | external (`fetch` + `search_web`) `16` | controlled Windows probes `2` | Claims: `A=10 B=2 C=0 UNVERIFIED=1`
