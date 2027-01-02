# Features / 功能清单

This is the maintained capability catalog for the current Go CLI. 本文件是当前 Go 主线的能力清单，不是路线图或发布日志。
Unless noted otherwise, entries describe released capabilities. For exact version availability see [CHANGELOG](CHANGELOG.md) and [Releases](https://github.com/ROM4n2/defensive-cli/releases/latest).

## 1. Test execution & efficiency / 测试与效率

| Feature / 功能 | How to use / 用法 | Guarantee & limit / 能力与边界 |
|---|---|---|
| Native CLI / 原生单文件 | `dfs-cli --version`, `dfs-cli version` | Go binary; Windows/Linux x64 GitHub Releases, or `go install github.com/ROM4n2/defensive-cli/v5/cmd/dfs-cli@latest` (available from `v5.6.0`+). CLI 不需要 Python/Node 运行时；项目自行提供测试工具链。 |
| Entry discovery / 测试入口发现 | `inspect`, `inspect --toml`, `inspect --schema`, `run --discover` | Read-only Go, pytest and Node discovery. 只读探测根级和嵌套候选，明确入口可输出配置建议；拒绝自动推断时 `inspect --toml` 仍返回注释态合法模板与候选路径（退出码 `1`）；已有 `.dfs.toml` 时仍只读输出带提示头的建议配置或注释模板，永不修改现有文件；`inspect --schema` 在任何目录或已有/损坏 `.dfs.toml` 下均可输出与当前二进制单源同步的完整注释参考（退出码 `0`）；不执行测试、不安装依赖、不写配置。 |
| Local CLI diagnostics / 本地 CLI 诊断事件 | `inspect --events [--json]` | Read-only view of bounded `<git-dir>/dfs-cli-events.jsonl` (works even when `.dfs.toml` fails to parse). `--json` emits `schema_version: 1` with `read_only: true`, `max_entries`, `count`, and redacted `events[]` (`timestamp`, optional `severity`, `kind`, `command`, `version`, `detail`). 仅读取本地有界诊断事件，不修改状态。 |
| Run observability stats / 运行观测统计 | `inspect --stats [--json]` | Read-only diagnostic view of bounded `<git-dir>/dfs-run-stats.json` (Schema v1, <= 64 KiB, 32-entry ring, works even when `.dfs.toml` fails to parse): totals, strategy/fallback enum counts, unit reuse/impact rates, and phase timings (`git_hash`/`probe`/`select`/`exec` ms). `--json` emits `schema_version: 1` with `status: ok\|absent\|corrupt`, numeric `rates` (`0..1` or `null`), non-null `fallbacks`/`recent`, and preserves corrupt files untouched. Isolated from `dfs-cli-events.jsonl`, omitted from `receipt --markdown`, zero env/argv/path leakage, not acceptance evidence. |
| Full verification / 全量验证 | `run`, Go `run ./...` | Runs the repository's selected strategy with a tree-bound receipt. 裸跑可能按仓库配置启用快测、选测、复用或续跑，不等同于无条件全量。 |
| Targeted feedback / 定向测试 | `run <target>`, `run [target] --filter <pattern>` | Test file/directory/package inside the repo or cross-language single-test filter (`go test -run`, `pytest -k`, `vitest`/`jest -t`, `node --test --test-name-pattern`); no Stop receipt update (even with `./...`). Repeated targeted runs always execute fresh (`-count=1` for eligible Go write-through). When a valid Go or Python (`pytest`) impact baseline exists (and is not invalidated), complete non-zero fresh targets (Go package directories / same-module `./...`, or `pytest` test files / directories without `::` node-id selection or caller `--junitxml`; excluding `--filter`, single `.go` files, custom commands, `fast_command`, native Go `(cached)` streams, `always_run`, non-cacheable triggers, auto-suspect tests, `LastFailedUnits`, dynamic risks/root `conftest.py` deps, and disqualified deltas) save reusable `UnitProof` entries into `<git-dir>/dfs-unit-cache.json` (`(proof saved: N unit[s])`) so the subsequent bare `dfs-cli run` avoids re-executing them while running the rest of the affected set. Never clears `dfs-scope-invalidated` or `LastFailedUnits`; failures still revoke prior proof (`#103`); zero matches still block (`#104`). |
| Quick feedback / 快测 | `[tests].fast_command` | Explicit fast layer; not a full-suite proof. 配置快测或由变更测试文件推导的快速路径不冒充全量。 |
| Scoped selection / 按需选测 | `[tests.scopes]` (opt-in) | Explicit reviewed path rules, comparing against last verified tree rather than HEAD. 首次、未知/共享路径、基线不可信、CI 或 `--fresh` 回退全量；成功标记 `scoped:<name>`。 |
| Impact analysis / 影响分析 | `inspect --impact [--json]` | Advisory read-only preview unified with Go (single-module, multi-module, and `go.work` workspaces), Python (`pytest`), and Node (`Vitest >= 3.0` / `Jest`) impact selection (`dfs-impact-baseline.json`, adapter selectors, and unit-cache reuse lookup via zero-write isolated worktree diff and temp dirs outside `.git/`). Falls back to legacy `receipt_only` reverse-import shadow candidates for Go when no impact baseline exists, and returns `decision: "fallback"` on mixed/unknown repos. `--json` emits `schema_version: 1` with `read_only: true`, `advisory: true`, `adapter`, `mode`, `decision` (`impact\|reuse_full\|fallback`), `baseline_source` (`impact_baseline\|receipt_only\|none`), `baseline_tree`, `current_tree`, `modules[]`, optional `skipped_modules[]` (`{path, reason}` for host-platform-filtered Go modules), counts (`changed_files_count`/`total_testable`/`selected_count`/`run_count`/`reuse_count`), `matched_triggers[]`, `units[]` (capped at 200 with `units_truncated`; Node emits `action: "execute"` and `cacheable: false`), `fallback_reason`, `changed_env_keys[]` (live env key names only; values never shown, raw names never persisted or logged; capped at 50), and `removed_env_keys_count`. Text mode also prints skipped modules and a session-scoped hint pointing to `[tests.cache].env_keys` / `strict_env = true` to stabilize across agent sessions. **只读预览**，不执行测试、不写 `.git/` 或 `.git/objects/`、不写回执。 [Details / 边界](docs/impact-shadow.md) |
| Go, Node & Python impact execution / 图选测执行 | Default auto-admission (or explicit `[tests.impact].enabled = true` / `mode = "on"`); opt out via `enabled = false` or `mode = "off"` | Unambiguous single-ecosystem root Go, Python (`pytest`), and Node (`Vitest >= 3.0` / `Jest`) repos automatically establish a verified full baseline and run graph-based impact selection on bare `dfs-cli run` (first-time baseline initialization emits no fallback event or `[NOTE]`). In auto mode, the **Auto-Suspect guard** force-includes non-cacheable (`Cacheable: false`) tests on production edits (Go `os/exec` or `e2e`/`integration` path; Python `subprocess`/`os.system`/`os.popen` or `e2e`/`integration` path; Node `e2e`/`integration` path). Mixed root ecosystems, foreign root manifests (`Cargo.toml`, Gradle, Maven, `.sln`/`.csproj`), or non-Go nested manifests block bare runs without explicit `[tests].command` (`dfs-cli inspect --toml` / `dfs-cli run <target>`); runtime-only nested `package.json` subdirectories (no test/pretest/posttest scripts, no workspaces, no known test runner dependencies, and no test files) are ignored for admission blocking. Pure multi-module Go repositories and `go.work` workspaces (with or without root `go.mod`) auto-admit joint-graph impact selection without manual `.dfs.toml` (supporting zero-`replace` and in-repo relative `replace` directives verified strictly inside the repository root; external `use`/`replace`, omitted workspace modules, and custom `GOWORK` env values fall back to full suite without mutating repo manifests). In auto mode on multi-module Go repos, the Auto-Suspect guard is scoped to affected modules and reverse-dependent modules so isolated child-module edits do not trigger unrelated root `e2e` tests (declare cross-module implicit guards via `[tests.impact.triggers]` or `[tests.scopes]`). 签发 `impact:<selected>/<total>`，实跑/复用分开记录；未知影响、空列表、删除/重命名、非代码变更或基线失效回退全量。 |
| Multi-entry cache / 多条目增量缓存 | `[tests.cache]` (opt-in; also active with impact) | Matching full-tree LRU results (default 8, max 32) across Go, Node, and Python (`pytest`) adapters, plus input-bound `UnitProof` caching for Go and Python (`pytest`). Node black-box adapters (`Vitest`/`Jest`) always execute selected files without single-file `UnitProof` reuse. 默认绑定完整环境；失败、未知状态或输入变化不复用不可信证据。 |
| Full-pass cache / 全量结果复用 | `[tests].reuse_full = true` (Go only, opt-in) | Reuse one matching verified result; tree, command, toolchain and environment identity checked. 命中明确显示复用而非重跑，保留原验证时间；`run --fresh` 重新验证。 |
| Shard resume / 分片续跑 | `[tests].resume = true` (opt-in) | pytest files / Go packages checkpoint completed shards. 同树、同有效命令下可跳过已完成分片；变更使旧进度失效。全部分片覆盖后才签 Stop 回执，不保证同进程全套通过。 |
| Soft timeout / 软超时 | `[tests].run_timeout_s` | Bounded run; preserves applicable completed-shard progress. 到限终止当前子进程，保留可信续跑进度；不延长宿主硬超时。 |
| Independent acceptance / 独立验收 | `run --acceptance`, `check --require-acceptance` | Explicit acceptance command, independent receipt. 与普通回执隔离，即使工作树干净也需要匹配验收回执；不代替 CI。 |

### Configuration / 配置

Review the suggested command before creating `.dfs.toml`. Prefer argument arrays, not shell strings; subprocess stdin is closed during tests. 审阅后配置参数数组；测试所需数据用文件或参数传入。

```toml
[tests]
command = ["go", "test", "./..."]
# Other projects: ["pytest", "-q"] or ["npm", "test"]
# fast_command = ["pytest", "-q", "-x"]
# resume = true
# run_timeout_s = 90
# reuse_full = true
# acceptance_command = ["python", "scripts/run_acceptance.py"]
```

- **Go module platform filtering / 多 Go 模块平台过滤 (`[[tests.go_modules]]`):** restrict auto-discovered Go modules to specific host `GOOS` or `GOOS/GOARCH` specs (`path` exact normalized relative path or `"."`, `platforms` non-empty validated list, optional single-line `reason` <= 160 chars). Unmatched module paths, non-Go test commands, and configurations that skip every discovered module fail closed. Active-module filtering applies consistently across bare `run`, impact selection, `reuse_full`, `resume`, `go.work` coverage checks, targeted proof write-through, and `inspect --impact`; explicit target runs, `--acceptance`, and matching `[tests.scopes]` rules stay unfiltered. Skipped modules are always reported explicitly in terminal output (`[NOTE] skipped go module(s): ...` and `skipped_modules=N`), `dfs-state.json` (`skipped_modules`), and `receipt` (text / Markdown / JSON) with absolute paths redacted and control chars stripped.
- **Scopes:** use this repository's [`.dfs.toml`](.dfs.toml) as a syntax example, not a universal policy. Configure explicit dependencies and opt-in no-test paths only for proven prose-only changes. 不与 `fast_command` 混用；未知影响范围保守回退。
- **Reuse:** only eligible bare Go suite commands (`go test ./...`, `go test -count=1 ./...`). No cache on targets, fast commands, resume, acceptance or CI; uncertain inputs fall back. 依赖时间、外部服务、忽略文件或仓外可变输入的项目不要启用。缓存不是环境密封证明。
- **Impact & cache:** unambiguous single-ecosystem Go, Python (`pytest`), and Node (`Vitest >= 3.0` / `Jest`) repositories auto-admit impact selection by default; set `mode = "off"` or `enabled = false` to opt out, or `mode = "on"` / `enabled = true` for explicit reviewed config (contradictory `enabled`/`mode` combinations fail validation). Static scopes take precedence where eligible. Optional `adapter = "auto" | "go" | "vitest" | "jest" | "pytest"` selects the language adapter (mixed/ambiguous repos without explicit `[tests].command` block on bare runs); `triggers` / `always_run` accept `packages` (Go) or `targets` (neutral/Node/Python), never both in one trigger. In auto mode, the Auto-Suspect guard keeps process-spawning and `e2e`/`integration` tests non-cacheable and force-includes them whenever production code changes (falling back to full if `max_affected_ratio` is exceeded). Explicit reviewed mode disables Auto-Suspect so declared `triggers` / `always_run` remain authoritative. Fresh/CI bypass selection and reuse; configured independent acceptance stays separate. Trigger targets default to non-cacheable; explicitly cacheable trigger targets bind the entire tree. Prior failed units and `always_run` cannot be bypassed by a full-cache hit. Omit `env_keys` unless all relevant environment inputs are reviewed; Go/Node/Python/CGO/toolchain/locale and CI keys remain mandatory. Optional `[tests.cache].strict_env = true` (default `false`) enforces strict environment parity: undeclared `agent_harness`, `shell_terminal`, hidden Windows drive-directory entries, and `other` variables are stripped from **both** the cache fingerprint and ordinary/impact/scoped/resume/targeted test subprocesses (`--acceptance` keeps full env), keeping only minimal OS runtime essentials, mandatory toolchain/CI/locale keys, and declared `env_keys`. Unlisted env dependencies fail loudly instead of producing fake cache hits, stabilizing hit rates across Agent sessions. Vitest (`>= 3.0`) uses `vitest/node` `createVitest` → `getRelevantTestSpecifications()` and Jest uses `--listTests --json --findRelatedTests`; both disable `--changed`/`--onlyChanged`, require positive per-file JSON test counts, and never reuse black-box single-file `UnitProof` cache entries. Python `pytest` uses the approved `grove` AST parser, stdlib `encoding/xml` JUnit XML positive per-file evidence, `dfs-cli-python-env-policy-v2` fingerprinting (`PYTHONPATH`/`VIRTUAL_ENV`/Python env keys), and input-bound `UnitProof` caching. [ADR-0006](docs/adr/0006-impact-selection-and-trusted-cache.md), [ADR-0007](docs/adr/0007-multilang-impact-selection-and-cache.md).

```toml
# Single Go module, Node (Vitest >= 3.0 / Jest), or Python (pytest); adapt these examples to your repository.
[tests.impact]
mode = "auto" # default; "on" for explicit reviewed mode, "off" to opt out (legacy enabled = true/false still supported)
# adapter = "auto" # optional: auto | go | vitest | jest | pytest
max_affected_ratio = 0.6
[[tests.impact.triggers]]
name = "e2e-cli"
paths = ["cmd/**", "internal/**"]
packages = ["./tests/e2e"] # or targets = ["tests/e2e.test.ts"]
cacheable = false
[tests.cache]
# strict_env = false # true strips undeclared env from both hash and test subprocesses
max_full_entries = 8
```

- **Resume:** keep the soft budget below the caller's hard timeout. 与快测、定向和独立验收分开；仅绑定工作树与命令，不证明环境或跨分片状态不变。CI 独立全量测试。
- **Discovery:** if a root runner is ambiguous, configure `[tests].command` explicitly. Flat pytest inference is conservative; nested projects, conflicting locks or unsupported scripts need review. 不要直接把 `inspect --toml` 重定向到已有配置。

## 2. Agent feedback / Agent 反馈

| Feature / 功能 | What it does / 行为 | Boundary / 边界 |
|---|---|---|
| Heartbeat / 心跳 | Non-TTY (default for agent harnesses/CI) suppresses routine progress and sends ultra-sparse keepalives (`60s`, then every `120s`), interrupting immediately on first failure, real stall (`>= 60s`), `MainExited` post-exit phase, or withheld output. Interactive TTY keeps `10s → 30s → 60s` backoff without resetting on routine lines. Go native `go test -json` tracks absolute package counts (`done`/`active`/`failed`). | Does not extend host wall-clock timeouts. Post-exit pipe-leak guard (`5s` grace after main exit across engines) fails closed with `cleanup_incomplete` when descendants keep stdout/stderr open. |
| Noise filtering / 去重降噪 | Strip ANSI and classify Go `go test -json` `Action` states, pytest dot-matrix/percentage progress, and generic failure/routine text separately so routine progress never resets backoff. Non-verbose passing Go runs compress arbitrary package counts to a single line (`go: <ok>/<total> ok (<cached> cached, <ran> ran[, <no-tests> no-tests])`); non-verbose failing Go runs suppress passing packages and passing/skipped sibling tests while retaining build output, failing/unfinished packages, failing/unfinished tests (plus ancestor subtests), and a 1-line summary (`go: <failed> failed, <ok> ok (...)`). Impact summaries explicitly report `ran=<X>, reused=<Y>` alongside `impact:<selected>/<total>`. Non-TTY `resume` suppresses per-shard passed spam and caps `ShardSummary` to 5 items. | No claim of universal tool-output compression or fewer model tokens without measurement. Explicit `-v` and malformed event streams keep conservative behavior. |
| Failure anchors / 失败摘要 | Preserve buried Go/pytest failure anchors and final summary within 4 KiB. | Large blocked/timeout output can spill to `<git-dir>/dfs-last-run.log` (1 MiB cap). 日志有界，仍需按需查明细。 |
| Redaction / 脱敏 | Known-pattern redaction covers spilled failure logs, live previews, success output and complete recognized PEM blocks. | Not a general secret detector; raw evidence still determines the verdict. 分享诊断前仍需审阅。 |
| Unknown-key version hint / 配置版本提示 | Unknown config keys suggest checking `dfs-cli --version` and record a local `config_version_mismatch` event. 提示版本与 `.dfs.toml` 不匹配。 | Does not auto-edit `.dfs.toml` or relax strict key validation. |
| Host waiting / 宿主等待 | Reuse the original host task/session handle for long commands. [Verified procedures / 实测说明](docs/host-result-recovery.md) | Host-dependent, not a new daemon or durable background API. 不为获取日志重复跑测试；未知终态不报告通过。 |

## 3. Evidence & progressive gates / 可信回执与渐进式门禁

| Command / 命令 | What is checked / 检查内容 |
|---|---|
| `check --mode stop` | Agent Stop: protected paths, change budget, newly added skip markers, matching tree receipt. 无改动的普通回合放行；连续阻断达到配置上限（默认 3）停止并报告。 |
| `check --mode pre-commit` | Staged anti-leak, local `.dfs/` isolation, hygiene including size, source length, conflict markers, local paths and line endings. 暂存区检查而非全仓测试。 |
| `check --mode pre-push` | Optional push-time anti-leak over the ref input or explicit `--range`; incomplete Git evidence or budget exhaustion blocks. 可独立接入推送钩子，不由普通安装自动启用。 |
| `check --mode ci` | Whole-tree hygiene, Python AST structure, map freshness and leak audit; `--only hygiene\|structure\|map-status\|leak` selects checks. Whole-tree `ci` collapses unchanged tracked `[BLOAT-WARN]` files to one summary line and omits irrelevant no-Python `structure` `[SKIP]` lines (`--only structure` preserves `[SKIP]`). 这是审计而非替代测试，CI 仍应运行实际测试。 |
| `receipt [--format text\|markdown\|json] [--markdown] [--json] [--no-tree]` | Read-only compact Agent-First status summary (`scope`, `runner`, `source`, recorded `command`, `acceptance`, optional `baseline`/`impact`/`skipped_modules`, and 1-line `CLI notices` summary in terminal mode filtered to current version and last 7 days, omitted in `--markdown`). `--json` / `--format json` emits `schema_version: 1` with `read_only: true`, `tree_checked` (`true` when the current worktree tree was hashed and compared; `false` under `--no-tree` or unavailable tree), `status` (`current\|expired\|no_evidence\|unknown`), `stop_evidence.is_stop_pass: false`, redacted `command_status`/`impact_summary` counts (no raw argv or unit/trigger names), optional redacted `skipped_modules[]`, and `cli_notices_count`. `--no-tree` skips live worktree tree hashing for fast cold-start metadata reads, returning stored receipt metadata with `status: unknown` (or `no_evidence`) and `stop_evidence.matches_current_tree: false` (never `current`/`expired`). Tree hashing uses an isolated throwaway index and object directory backed by alternates (`GIT_OPTIONAL_LOCKS=0`), leaving `.git/index` and `.git/objects/` untouched to prevent watcher loops. 不运行测试、不写对象库、不改回执；新回执通过单一签发入口强制记录 `runner`/`command`/`source`，旧回执缺字段时在 `check --mode stop` 记录 `receipt_degraded`。Markdown 与 JSON 省略命令参数与单元明细。 |

**Contract / 契约：** `0` allow / `1` block. Blocks carry `[BLOCK]` (cause) and `[NEXT]` (action). For `--json` read-only commands (`receipt --json`, `inspect --impact --json`, `inspect --stats --json`, `inspect --events --json`), `exit 0` writes JSON to `stdout` (no trailing `[NEXT]`) and `exit 1` leaves `stdout` empty with the 2-line `[BLOCK]`/`[NEXT]` on `stderr`. Changes within a major `schema_version` (currently `1`) are strictly additive — new fields may be added, while existing field names, types, and enum semantics stay backward-compatible; consumers should ignore unknown fields within a supported `schema_version` and fail closed on any unknown future `schema_version`. Receipts bind the worktree tree rather than just HEAD; hashing does not modify the real index. Ordinary receipts are not a proof of independent acceptance or a replacement for CI. 运行态位于各 worktree 的 Git 目录，而非代码工作区。

- `dfs-state.json`: ordinary and acceptance evidence / 验证回执。
- `dfs-run-progress.json`: applicable shard progress / 分片进度。
- `dfs-run-last-pass.json`: legacy single-entry full-pass cache / 最近全量缓存。
- `dfs-impact-baseline.json` + `dfs-unit-cache.json`: anchored Go/Node/Python graph baseline and bounded full/unit proofs. `dfs-scope-invalidated` requires fresh ordinary full evidence after a failed/unsettled attempt; cached, targeted and acceptance results cannot clear it.
- `dfs-cli-events.jsonl`: bounded local CLI friction events (max 50 entries, 32 KiB file, 200 B sanitized detail, optional `severity`: `warn`/`error`) covering `impact_fallback`, `corrupt_state_discarded`, `cleanup_incomplete`, `config_version_mismatch`, `slow_check` (`>= 2s`), `heartbeat_stalled` (`>= 60s`), `hook_upstream_anomaly`, `receipt_degraded`, `unmatched_diff_runner` (ignoring untracked local cache/db artifacts like `*.db`, `*.sqlite*`, `*.log`, `.dfs/`), and `output_snr_fallback`. Fingerprint mismatches report only the changed component (command, toolchain, policy, or env) without logging raw env names or values. Read full bounded history via `dfs-cli inspect --events` (terminal `dfs-cli receipt` emits at most 1 compact summary line filtered to the current CLI version and last 7 days).
- `dfs-run-stats.json`: independent bounded run observability file (Schema v1, max 64 KiB, 32-entry `recent` ring) storing cumulative outcome/strategy/unit totals, fixed whitelisted `fallback_counts` enum keys, and coarse phase timings (`git_hash`/`probe`/`select`/`exec` ms). Routine runs never write to `dfs-cli-events.jsonl`. Corrupt/oversize files are safely reset without blocking `run`/`stop`. Read via `dfs-cli inspect --stats` (strictly read-only, not acceptance evidence, omitted from `receipt --markdown`).
- `dfs-state.lock` and `dfs-run-pending.json`: protect receipt transactions. A failed same-tree re-verification invalidates contradictory proof and an interrupted transaction blocks until recovery. 同树重跑失败撤销旧通过证据，异常中断不放行。
- Native Go/Node require positive test evidence; zero or fully skipped cases cannot sign `all`. Explicit zero summaries from recognized runners are rejected. Opaque custom commands retain configured command semantics. 原生测试防零用例假绿并非对任意脚本的通用测试覆盖证明。

### Gate configuration / 门禁配置

```toml
[gate]
protected_paths = [".github/workflows/**", ".dfs.toml", ".githooks/**", ".git/hooks/**"]
max_files = 30
max_changed_lines = 900
max_stop_failures = 3
map_max_stale_commits = 20
# skip_markers = [...]  # overrides the defaults; review carefully

# [gate.hygiene]  # optional pre-commit & ci hygiene rules
# forbid_filenames = ["*_wave_*", "re:^tmp_"]
# [gate.hygiene.max_lines_by_glob]
# "ui/**/*.tsx" = 300

[leak]
extra_patterns = ["INTERNAL-[0-9]{4}"]
```

- **Declarative hygiene rules / 声明式文件卫生规则 (`[gate.hygiene]`):** enforced in `check --mode pre-commit` (staged) and `check --mode ci` (tracked). `forbid_filenames` accepts OS-independent globs (`**`, `*`, `?`, `[...]`; no `/` matches basename, with `/` matches normalized repo-relative path) or `re:<regex>` (contains `/` matches repo-relative path, else basename) and emits non-ratchetable `[FORBID_NAME]` on all files including binaries. `max_lines_by_glob` applies per-glob `[BLOAT]` line caps (also to non-source text files matched explicitly), merged with `data/repo_hygiene.json`: exact literal paths override globs, otherwise the strictest matching cap wins.
- **Source length / 上帝文件门禁:** default advisory above 500 lines, hard `[BLOAT]` above 1000. In `data/repo_hygiene.json`, set `warn_source_lines` (e.g. 300) or reviewed `max_source_lines_patterns` exceptions. Example: `{"warn_source_lines": 300, "max_source_lines_patterns": {"web/types.ts": 1500}}`. Full exact path wins, then strictest glob; path-segment matching, no recursive `**`. No automatic generated-file exemption. 提醒不阻断，不计入 ratchet。
- **Debt ratchet / 债务收敛:** `check --emit-baseline` creates reviewable hygiene baseline; add `--only structure` for Python structure. `--ratchet-guard` prevents widening established debt. 配置与基线变更须独立审查。
- **Python structure comparison / Python 按问题审计:** `check --mode ci --only structure --structure-base <base-sha>` compares committed trees using base thresholds and stable finding identities; missing/non-ancestor base and parse failures block. PR merge checkout uses the PR base SHA with full Git history; direct checkout uses merge base. 不允许删一个旧问题抵消另一个新增问题。

## 4. Integration / 接入与交接

| Command / 命令 | Purpose / 用途 |
|---|---|
| `install` | Mount overlay pre-commit hook (`dfs-overlay-hook-version: 4`), chain repo-relative upstream and forwarded hooks via runtime `git rev-parse --show-toplevel` (safe across linked worktrees), resolve `info/exclude` & `info/attributes` via `git rev-parse --git-path`, and print Stop configuration. 不复制脚本，调用 PATH 上的 CLI。 |
| `install --agent claude` | Install project-local Claude Code Stop hook. 不修改全局设置。 |
| `install --agent pi` | Install project-local Pi extension, then restart or `/reload` in a trusted project. 不改全局配置、不覆盖非本工具扩展。 |
| `handoff rotate` / `handoff verify` | Rotate ignored handoff Markdown with `head_sha`/`branch`/`updated_at` (RFC3339) metadata; check freshness and ignored/untracked status. 原子轮转和校验本地交接，不是自动长期记忆。 |
| `--help` / `-C DIR` | Layered CLI help (`dfs-cli <command> --help` prints dedicated subcommand guidance, linking to `inspect --schema`) and repository selection. 更多参数以 CLI 实际帮助为准。 |

Pi checks Stop at `agent_before_settle`; up to three extra continuations per run, subject to the repository retry limit. Noninteractive stderr status `[DFS-PI]` reports `pass`, `blocked` or `unavailable`; absent status is not a pass. It cannot retract streamed replies or change Pi's exit code. Pi 退出码不能代替 Stop 或验收回执。升级后重新安装对应 Agent 钩子；使用 PATH 上的原生 `dfs-cli.exe`，而不是 Windows `.cmd` shim。

## 5. Not yet provided / 当前没有的能力

- Go function-level selection and Node monorepo `workspaces` impact selection. Go package-level, single-project Node (`Vitest >= 3.0` / `Jest`), and Python (`pytest`) impact execution are available; `inspect --impact` remains advisory. 函数级与 Node workspaces 选测仍未落地。
- Historical-duration critical-path scheduler or a new asynchronous task service. 尚无 DFS 自有最长路径调度器；优先使用原生测试并发。
- Environment-hermetic, cross-machine acceptance cache or proof of arbitrary test coverage. 本地回执不是远程可信证明，不承诺任意项目缓存安全。

## Maintenance / 维护约定

When user-visible capabilities or their limits change, update this file in the same PR. Keep version history in [CHANGELOG](CHANGELOG.md), formal design in [ADRs](docs/adr/README.md), and implementation rules in [AGENTS.md](AGENTS.md). 不把外部借鉴、未立项想法和计划中的功能写成已实现能力；未发版的功能单独标注。此文件是功能入口，不复制完整架构与历史。
