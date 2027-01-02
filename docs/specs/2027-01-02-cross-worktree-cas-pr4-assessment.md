# Assessment Report: 跨工作树 Go 不可变 CAS 与环境漂移实证评估 (ADR-0008 PR-4)

> **状态**：已完成只读诊断与临时双工作树实证评估（2027-01-02）；同日（`v5.7.0 @ c2d1486`+）用户已批准在 `.dfs.toml` 试点 `[tests.cache].strict_env = true` 以采集真实跨会话漂移数据（不改 `.go` 代码、`go.mod`、`go.sum` 或 CI）。PR-5（`<git-common-dir>/dfs-cas/v1/`）实施仍维持 **`HOLD`**，直至试点采集满足 §4 复评门槛。此前所有 `%TEMP%` 临时仓、工作树与二进制已在记录测量后彻底删除。
> **评估基线**：`main @ be786b9`（`v5.6.0 @ f84aab6` + `#155`），`dfs-cli 5.6.0`，Windows amd64（`go.mod` `go 1.26.0`）。
> **隐私声明**：本文仅记录聚合统计、哈希相等性、非敏感环境变量**键名**（不含值）与 7 类固定公开分类，不含个人主机路径、CSRF Token、密钥或原始环境值。

## 1. 结论摘要

1. **ADR-0008 Direction D（PR-5 跨 linked worktree Go 不可变 CAS）裁定：`HOLD`（暂缓实施，待前置条件闭环后复评）**。
   - **技术可行性已证实**：代码审计与双 linked worktree 实测均证明，`tree`、`policy_hash`、`command_hash`、`tools_hash` 与 `unit_hash` **零绝对/工作树路径污染**，在 `strict_env = true` 与 `env_keys = []` 下跨工作树字节级全等；纯证明 CAS 磁盘开销极低（单条 `FullPassEntry` ~222 B，单条 `UnitProof` ~329 B）。
   - **当前直接上马 PR-5 净收益为 `0`**：本仓 `inspect --stats --json` 实测 `7/7 full_executed`（`5/7 env_changed`，`2/7 fresh_flag`，`0%` 复用）且 `full_entries` 中 `8/8` 全为不同树哈希——在默认 `full` 环境策略与未启用 `strict_env` 前，即便落地跨工作树 CAS 命中率仍为 **`0%`**。
2. **本仓 `env_changed` 根因与近期最大杠杆**：近期 `v5.5.0+` 的 5 次 `env_changed` 回退中，**4/5 仅涉及 `agent_harness, other`**（会话级 `ANTIGRAVITY_*`/`AGY_*`/`CHROME_DEVTOOLS_MCP_*`/`MISE_*`/`__MISE_*`/`GIT_EDITOR`），启用 `[tests.cache].strict_env = true`（零 CAS 新代码）即可直接消除；剩余 **1/5** 与实时会话对比均出现 `PATH` / `PATHEXT` / `locale` / `shell_terminal` 漂移，而 `strict_env = true` 按安全契约保留 `PATH`/`PATHEXT`，因此仍需稳定跨会话 `PATH` 并积累真实命中数据后再评估 PR-5。
3. **不建议为本仓配置 `[tests.cache].env_keys = []`**：虽然它能无视 `PATH` 漂移命中缓存，但不会从测试子进程中剥离未声明变量，破坏哈希与运行态一致性（例如依赖 `PATH` 或 `TERM` 的测试会静默复用陈旧证明）；**建议后续经独立评审为 `.dfs.toml` 评估 `[tests.cache].strict_env = true`**（本次不修改）。

## 2. 本仓 `defensive-cli` 现状诊断（只读）

### 2.1 `inspect --stats --json` 聚合统计

| 指标 | 实测值 | 备注 |
|---|---:|---|
| `totals`（`runs` / `passed` / `blocked` / `canceled` / `timed_out`） | `7 / 6 / 1 / 0 / 0` | 覆盖 `2026-12-31T04:34Z` – `2027-01-01T11:56Z` |
| `rates`（`reuse` / `impact` / `unit_reuse`） | `0 / 0 / null` | `7/7 full_executed`，其他策略均为 `0` |
| `fallbacks` | `env_changed: 5`, `fresh_flag: 2` | `71.4%` 运行因环境漂移回退全量 |
| 单次耗时（6 次 `passed`） | `465.8s – 525.9s`（中位 `518.8s`） | `exec` 占 **`> 99.3%`**（`git_hash` `0.6–2.5s`，`probe` `64–84ms`，`select` `0ms`） |

`recent` 明细：

| 时间 (UTC) | 结果 | 回退分类 | 总耗时 (ms) | `git_hash` | `probe` | `select` | `exec` |
|---|---|---|---:|---:|---:|---:|---:|
| `2026-12-31T04:34:46Z` | `passed` | `fresh_flag` | 519363 | 1818 | 76 | 0 | 516585 |
| `2026-12-31T04:51:59Z` | `passed` | `env_changed` | 517820 | 756 | 77 | 0 | 516142 |
| `2026-12-31T07:30:29Z` | `passed` | `env_changed` | 525934 | 1200 | 74 | 0 | 523802 |
| `2026-12-31T08:05:41Z` | `blocked` | `env_changed` | 436663 | 597 | 68 | 0 | 435795 |
| `2026-12-31T08:33:18Z` | `passed` | `fresh_flag` | 466187 | 638 | 64 | 0 | 464764 |
| `2026-12-31T20:00:58Z` | `passed` | `env_changed` | 465784 | 695 | 68 | 0 | 464219 |
| `2027-01-01T11:56:49Z` | `passed` | `env_changed` | 518790 | 2516 | 84 | 0 | 515149 |

### 2.2 `inspect --events --json` 与 `inspect --impact --json` 漂移分类

- `inspect --events --json`（共 `31` 条，自 `v5.1.0` 2026-12-25 起）：`26` 条 `impact_fallback`（其中 `23` 条指纹/环境变化、`3` 条 `fresh_flag`），`2` 条 `heartbeat_stalled`（`internal/run`、`tests/e2e`）。
- 近期 5 次 `env_changed`（`v5.5.0`–`v5.6.0`）：
  - **4/5**（`2026-12-31T04:43Z`、`07:21Z`、`07:58Z`、`19:53Z`）：`categories: agent_harness, other`；
  - **1/5**（`2027-01-01T11:48Z`）：`categories: agent_harness, locale, os_system, other, shell_terminal, toolchain`。
- 实时会话 `inspect --impact --json` 对比 `d1160d2e9c` 基线（`2027-01-01T11:56:49Z`，`mode: "reviewed"`，`total_testable: 22`）：
  - `decision: "fallback"`，`changed_env_keys`: **`24`**，`removed_env_keys_count`: **`96`**；
  - 基线 `env_key_digests` 计数：`172`；实时 `os.Environ()` 计数：`97`（`hidden_drive=0`）。
  - `24` 个 `changed_env_keys` 按 `internal/reuse/env_category.go` 归类：

| 分类 | 数量 | 观察到的变更键名（无值） | 备注 |
|---|---:|---|---|
| `agent_harness` | 12 | `AGY_REQUIRE_AUTHENTICATED_UI_BOOTSTRAP`、`ANTIGRAVITY_AGENT`、`ANTIGRAVITY_AGENTAPI_EXE`、`ANTIGRAVITY_APP_DATA_DIR`、`ANTIGRAVITY_CONVERSATION_ID`、`ANTIGRAVITY_CSRF_TOKEN`、`ANTIGRAVITY_LS_ADDRESS`、`ANTIGRAVITY_LS_VERSION`、`ANTIGRAVITY_PROJECT_ID`、`ANTIGRAVITY_ROOT_CONVERSATION_ID`、`ANTIGRAVITY_SOURCE_METADATA`、`ANTIGRAVITY_TRAJECTORY_ID` | 会话级标识与代理地址，每次新会话必变 |
| `other` | 9 | `CHROME_DEVTOOLS_MCP_JS`、`CHROME_DEVTOOLS_MCP_NO_CONFIG_DISCOVERY`、`CHROME_DEVTOOLS_MCP_NO_UPDATE_CHECKS`、`CHROME_DEVTOOLS_MCP_NO_USAGE_STATISTICS`、`GIT_EDITOR`、`MISE_SHELL`、`__MISE_DIFF`、`__MISE_ORIG_PATH`、`__MISE_SESSION` | 分类器观察：`isAgentHarnessEnvKey` 仅匹配 `MCP_` 前缀未含 `CHROME_DEVTOOLS_MCP_`；`isShellTerminalEnvKey` 仅含 `EDITOR`/`VISUAL` 未含 `GIT_EDITOR` |
| `toolchain` | 2 | `PATH`、`PATHEXT` | `strict_env = true` 仍保留并哈希这两项 |
| `os_system` | 1 | `PSMODULEPATH` | 在 `isOSSystemEnvKey` 中显式列出；`strict_env = true` 会剥离 |
| `locale` / `shell_terminal` | — | 来自 `96` 个已移除键 | 基线仅存加盐 16-hex 摘要，不落盘原始键名 |

- **顺带发现**：`MandatoryEnvKey`（`internal/reuse/env_fingerprint.go`）使用宽前缀 `GO*`，实时环境中 `GoLand`（IDE 键，非 Go 工具链变量）也会被强制保留。

### 2.3 `.git/` 现有缓存体积与结构

| 文件 | 大小 (B) | 内容摘要 |
|---|---:|---|
| `dfs-unit-cache.json` | 1,774 | `schema: 1`，`full_entries: 8`（**8 个互异 tree**，单条 ~222 B），`unit_proofs: 0`，`last_failed_units: null` |
| `dfs-impact-baseline.json` | 139,972 | `schema: 1`，`nodes: 26`（`nodes` JSON 132,362 B，占 **94.6%**；`fingerprint_parts` JSON 7,394 B，占 **5.3%**：含 `env_key_digests` 6,537 B、`env_category_hashes` 477 B） |
| `dfs-run-stats.json` | 2,219 | 有界 `<= 64 KiB` |
| `dfs-cli-events.jsonl` | 5,401 | 有界 `<= 32 KiB` |
| `dfs-state.json` | 354 | 当前树回执 |
| `dfs-last-run.log` | 169,689 | 最近一次阻断运行脱敏日志 |

**关键观察**：`8/8` `full_entries` 全部对应不同树哈希（说明真实开发中每轮验证基本伴随代码改动）。因此本仓真正损失的并非 Tier 1 同树 `full_reused`，而是 **`env_changed` 持续阻断了 Tier 2 锚定影响选测**——每次改动都要重跑约 `518s` 的全量套件。

### 2.4 `[tests.cache].strict_env = true` 与显式 `env_keys` 对比（仅提案，未改 `.dfs.toml`）

| 策略 | 剥离测试子进程环境？ | 哈希/运行态一致？ | 消除 `4/5`（`agent_harness, other`）？ | 消除 `PATH` 漂移？ | 评估结论 |
|---|:-:|:-:|:-:|:-:|-|
| 默认 `full`（现状） | 否 | 是 | 否 | 否 | 跨会话 `71.4%` 回退，阻断 Tier 2 选测 |
| **`strict_env = true`** | **是** | **是** | **是** | 否（保留 `PATH`/`PATHEXT`） | **推荐优先试点**：避免未声明会话变量悄悄影响测试，且严格保留 `#147` 一致性 |
| `env_keys = []`（白名单） | **否** | **否** | 是 | 是（忽略 `PATH`） | **不推荐本仓采用**：跳过 `PATH`/`TERM` 等变量哈希却不剥离，易致陈旧证明假绿（对照 `tests/e2e/cache_env_contract_test.go`） |

> 本仓测试引用扫描（`internal/`、`tests/e2e/`）表明：`tests/e2e/worktree_and_snr_contract_test.go` 读取 `PATH`，`harness_test.go` 仅可选读取 `DFS_E2E_TEST_BINARY`，其余环境变量均由测试夹具自行注入；因此试点 `strict_env = true` 兼容性风险低，但修改 `.dfs.toml` 前需独立评审并运行 `tests/architecture` 与完整 `dfs-cli run`。

## 3. 代码审计与双 Linked Worktree 实证实验

### 3.1 缓存键路径无关性审计

核查 `internal/reuse/{cache,env_fingerprint,strict_env,env_category,env_key_digest,fingerprint_parts}.go`、`internal/run/{impact_cache,reuse,impact_run}.go` 与 `internal/testplan/impact_select.go`：

- `tree`：Git 工作树对象哈希，不含工作树路径。
- `command_hash` / `unit.Argv`：Go 单元命令为 `go test -json -count=1 <importPath>`（子模块为 `go -C <relModuleDir> ...`），无绝对路径。
- `tools_hash`：`[executableIdentity, probes]`，含 `go` 与 `compile[.exe]` 的绝对路径/size/mtime/ctime（同机同工具链一致）、13 项 `go env -json`（要求 `GOWORK` 为 `""`/`"off"`、`GOFLAGS` 为 `""`）与相对 `inv.Label`——**无工作树路径**。
- `unit_hash`（`ComputeUnitHash`）：绑定 `unitID`、`unit.Argv` 与排序后的 `[repoRelPath, blobHash]`（或树绑定模式下绑定 `tree`）——**无工作树路径**。
- **唯一导致跨工作树指纹分叉的来源是环境变量**：`full` 策略保留 `PWD` 及 Windows 隐藏驱动器目录条目（如 `=C:=<worktree>`），以及 `ANTIGRAVITY_*`、`MISE_*`、`PSMODULEPATH`、`WT_SESSION`、`GIT_EDITOR`、`CHROME_DEVTOOLS_MCP_*` 与 `PATH`/`PATHEXT`；而 `allowlist`（跳过空名 `=X:`）与 `strict_env = true`（显式过滤 `=` 前缀及非白名单键）均可消除 `PWD` 与 `=X:` 差异。

### 3.2 双 Linked Worktree 实测矩阵（8 包 Go 仓，`wt1`/`wt2` 共享 `<git-common-dir>`）

实验设置（临时构建 `dfs-cli 5.6.0` 于 `%TEMP%`，完成后已全量删除）：
- 8 个包（`core`/`util`/`service`/`api`/`cli`/`e2e`/`alpha`/`beta`），`max_affected_ratio = 0.6`，`pkg/cli/** -> ./pkg/e2e (cacheable=false)`。
- `Session A` vs `Session B`：注入并变更 `ANTIGRAVITY_CONVERSATION_ID`、`ANTIGRAVITY_CSRF_TOKEN`、`CHROME_DEVTOOLS_MCP_JS`、`MISE_SHELL`、`__MISE_SESSION`、`GIT_EDITOR`、`PSMODULEPATH`、`WT_SESSION`、`PWD=<wt>` 与隐藏驱动器条目 `=C:=<wt>`（`PATH` 不变）。
- `Session C`：在 `Session A` 基础上向 `PATH` 追加一个额外目录。

| 场景 | `full`（默认） | `strict_env = true` | `env_keys = []` |
|---|---|---|---|
| **R1** `wt1` 冷基线（`Session A`） | `full_executed` `5221ms` (`git=1134`, `probe=142`, `exec=2901`) | `full_executed` `3301ms` (`git=629`, `probe=97`, `exec=1912`) | `full_executed` `2968ms` (`git=599`, `probe=87`, `exec=1682`) |
| **R2** `wt1` 同树暖跑（`Session A`） | `full_reused` `2049ms` (`exec=0`) | `full_reused` `978ms` (`exec=0`) | `full_reused` `899ms` (`exec=0`) |
| **R3** `wt1` 同树暖跑（`Session B` 非 `PATH` 漂移） | `full_executed` `4716ms` (`env_changed`, `inspect=fallback`, 8 键) | **`full_reused` `982ms`** (`exec=0`, `inspect=reuse_full`, 0 键) | **`full_reused` `1180ms`** (`exec=0`, `inspect=reuse_full`, 0 键) |
| **R4** `wt1` 同树暖跑（`Session C` `PATH` 漂移） | `full_executed` `4949ms` (`env_changed`) | `full_executed` `3190ms` (`env_changed`) | **`full_reused` `1141ms`**（牺牲运行态一致性） |
| **R5** `wt1` 改 `pkg/alpha`（`Session B` 漂移） | `full_executed` `4509ms` (`env_changed`, `exec=2209`) | **`impact_executed` `2918ms`** (`plan=1/1/0`, `probe=460`, `exec=1265`) | **`impact_executed` `2811ms`** (`plan=1/1/0`, `probe=392`, `exec=1316`) |
| **R6** 跨工作树基线（`wt1/A` vs `wt2/B`） | `tree=eq`, **`fp=ne`**, `tools=eq`, `cmd=eq`, `pol=eq`, `diff=[agent_harness os_system other shell_terminal]` | **`tree=eq, fp=eq, tools=eq, cmd=eq, pol=eq, env=eq`** | **`tree=eq, fp=eq, tools=eq, cmd=eq, pol=eq, env=eq`** |
| **R6b** 跨工作树基线（完全一致洁净环境） | **`tree=eq, fp=eq, tools=eq, env=eq`** | **`tree=eq, fp=eq, tools=eq, env=eq`** | **`tree=eq, fp=eq, tools=eq, env=eq`** |
| **R7** 跨工作树定向 `UnitProof`（同补丁 `pkg/alpha`） | `base=eq, fp=ne, unit_hash=eq` (`passed=1/1`) | **`base=eq, fp=eq, unit_hash=eq`** (`passed=1/1`) | **`base=eq, fp=eq, unit_hash=eq`** (`passed=1/1`) |
| 基线 / 单测缓存体积（8 包仓） | `25,326 B` / `248 B → 577 B` | `24,706 B` / `248 B → 577 B` | `23,756 B` / `248 B → 577 B` |

> 注：R1 跨策略顺序执行时冷耗时 `5221ms → 3301ms → 2968ms` 含 OS 与 Go 构建缓存预热效应，评估命中/回退收益应**在同一策略内纵向对比**（例如 `strict_env` 下 R2/R3 `~980ms` vs R1/R4 `~3200ms`，而本仓实测跳过一次全量运行可省 `~518s`）。

### 3.3 `<git-common-dir>/dfs-cas/v1/` 体积估算与风险权衡

- **纯不可变证明 CAS（不含 `baseline_tree` 图）**：按实测 `FullPassEntry ≈ 222 B`、`UnitProof ≈ 329 B` 估算：
  - 32 条整树记录（上限）≈ `~7.1 KiB`；
  - 26 包 × 10 树 = 260 条 `UnitProof` ≈ **`~86 KiB`**（含目录/摘要元数据 `< 256 KiB`），远低于 `MaxCacheFileBytes = 2 MiB`。
- **若一并共享不可变 `baseline_tree` 图快照**：本仓 26 包单份 `139,972 B`，8 棵树 ≈ `~1.1 MiB`；对数百包大仓单份即可逼近 `2 MiB` 上限，需单独压缩或分片策略。
- **核心风险与工程复杂度（相对当前 `0%` 收益不成比例）**：
  1. **并发与原子性**：`<git-common-dir>/dfs-cas/v1/` 严禁跨工作树读-改-写共享单 JSON，必须使用按摘要命名的不可变文件 + `fsio.AtomicReplace`（含 Windows 重命名/杀毒锁定重试与符号链接/重解析点拒绝）及有界 GC。
  2. **`#103` 隔离与 flaky 传染边界**：回执（`dfs-state.json`）、锁（`dfs-state.lock`）、`dfs-run-pending.json`、`dfs-scope-invalidated`、`last_failed_units` 必须严格留在 per-worktree `<git-dir>/`。若 `wt1` 在某 `(tree, fp)` 或单元上失败，仅写本地 `last_failed_units` 会导致 `wt2` 仍可能复用旧 CAS 通过项；若引入全局 tombstone 又会破坏工作树故障隔离，需先定死语义。
  3. **多工作树真实树重叠率未知**：若并行 Agent 工作树各自处于不同分支/commit（如本仓 `8/8` 不同树），仅共享 `FullPassEntry` 命中率仍偏低；若共享 `UnitProof` 则必须同时解决 `baseline_tree` 对齐问题。

## 4. 决策与重启 PR-5 的前置门槛

**最终裁定：`HOLD`（暂缓 ADR-0008 Direction D / PR-5 实施，维持 per-worktree 隔离）。**

重新评估并翻转至 `GO` 的硬性前置条件：

1. **先用零新代码止血**：在至少 1–2 个真实仓库（优先 `defensive-cli` 自身，经独立评审变更 `.dfs.toml`）启用 `[tests.cache].strict_env = true`，并确认日常 Agent/终端会话间的 `PATH`/`PATHEXT` 一致性（禁止通过裸 `env_keys = []` 隐式忽略 `PATH` 破坏一致性）。
2. **补齐真实多会话观测数据**：在启用 `strict_env = true` 后收集 **`>= 20–30` 次**跨会话 / 跨 linked worktree 的 `dfs-run-stats.json` 记录，满足：
   - `env_changed` 回退率从当前 `71.4%`（`5/7`）降至 **`< 20%`**；
   - 本地复用 + 影响选测率（`full_reused` + `impact_*`）达到 **`>= 30%`**；
   - 可量化观测到 sibling linked worktree 间存在真实的 `(tree, fingerprint)` 或 `(baseline_tree, fingerprint, unit_hash)` 重复执行。
3. **锁定 PR-5 最小契约再动工**：明确 `<git-common-dir>/dfs-cas/v1/` 的按摘要不可变文件布局与总字节上限/GC、Windows 原子替换与符号链接校验、`#103` 跨树失败语义（本地 `last_failed_units` vs 全局 tombstone），以及仅共享证明（`~100 KiB` 级）还是同时共享不可变 `baseline_tree` 图快照（`~1.1 MiB` 级）。
4. **顺带可独立评估的小改进**（非 PR-5 阻塞项）：
   - `internal/reuse/env_category.go` 增补 `CHROME_DEVTOOLS_MCP_`（归入 `agent_harness`）与 `GIT_EDITOR`（归入 `shell_terminal`），提升分类诊断准确性；
   - 审视 `internal/reuse/env_fingerprint.go` 中 `MandatoryEnvKey` 的宽前缀 `GO*`（避免将 `GoLand` 等无关 IDE 变量视为强制工具链键）。

## 5. 试点启动与跨会话漂移采集方案（v5.7.0+）

### 5.1 试点前基线快照（`v5.7.0 @ c2d1486`，`full` 策略）

- `dfs-cli inspect --stats --json`（累计 `9` 次）：`9/9 full_executed`（`passed: 7`、`blocked: 2`、`canceled: 0`、`timed_out: 0`），`rates.reuse: 0`、`rates.impact: 0`、`rates.unit_reuse: null`，回退分布 `env_changed: 6`（`66.7%`）、`fresh_flag: 3`（`33.3%`）。
- 试点前实时 `dfs-cli inspect --impact --json`（同树 `be0bad38f9`，`changed_files_count: 0`，`total_testable: 24`）：因 `ANTIGRAVITY_SOURCE_METADATA`、`__MISE_SESSION` 2 个会话键变化触发 `decision: "fallback"`（`categories: agent_harness, other`，`removed_env_keys_count: 0`）。

### 5.2 试点配置变更

- 在 `.dfs.toml` 的 `[tests.cache]` 下启用 `strict_env = true`（保留 `max_full_entries = 8`），不修改 `.go` 代码、`go.mod`/`go.sum`、`[tests.scopes]`、`[tests.impact]` 或 CI 配置。
- 首次运行预期因策略域从 `full` 切换至 `strict` 触发一次性 `policy_changed` 全量基线重建；此后未声明的 `agent_harness`、`shell_terminal`、Windows 隐藏驱动器条目与 `other` 变量将同时从缓存指纹与测试子进程环境中剥离（保留 `PATH`/`PATHEXT`、最小 OS 运行时键及强制工具链/CI/locale 键，`--acceptance` 保持完整环境）。

### 5.3 跨会话漂移与复用采集规程（零隐私泄露）

- 后续每次跨会话或跨 linked worktree 运行自然累积到 `<git-dir>/dfs-run-stats.json`（上限 `<= 64 KiB`）。
- 使用只读命令定期复盘（不落盘原始键名、值或主机路径）：
  - `dfs-cli inspect --stats --json`：追踪 `reuse`/`impact`/`unit_reuse` 命中率与 `fallbacks` 分类分布；
  - `dfs-cli inspect --impact --json`：核查实时会话漂移键名与分类（仅实时 stdout，不持久化）；
  - `dfs-cli inspect --events`：观察策略切换、`env_changed` 及异常/停滞事件。
- 重点观测项：
  1. 启用 `strict_env = true` 后，非 `PATH` 会话漂移（如 `ANTIGRAVITY_*`、`__MISE_*`、`CHROME_DEVTOOLS_MCP_*`、`GIT_EDITOR`、`PSModulePath`）是否清零；
  2. 日常会话与终端之间 `PATH`/`PATHEXT` 是否仍引发 `toolchain` 类 `env_changed`；
  3. 并行 linked worktree 间是否出现真实的 `(tree, fingerprint)` 或 `(baseline_tree, fingerprint, unit_hash)` 重复执行。

### 5.4 PR-5 复评放行门槛（沿用 §4）

- 在启用 `strict_env = true` 后积累 **`>= 20–30` 次**有效跨会话 / 跨工作树运行记录，且同时满足：
  - `env_changed` 回退率 **`< 20%`**；
  - 本地复用 + 影响选测率（`full_reused + impact_*`）**`>= 30%`**；
  - 证实 sibling linked worktree 间存在真实的树/单元重叠重复执行。
- 达标后再启动 PR-5（`<git-common-dir>/dfs-cas/v1/`）最小契约设计与实现；在此之前保持 **`HOLD`**。
