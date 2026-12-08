<div align="center">

# defensive-cli (`dfs-cli`)

**Deterministic Engineering Governance, Contract Ledger & Fail-Closed Hook Runtime for AI Coding Agents**

[![Version](https://img.shields.io/badge/version-v4.1.0-blue?style=flat-square)](https://github.com/ROM4n2/defensive-cli/releases/tag/v4.1.0)
[![Changelog](https://img.shields.io/badge/changelog-v4.1.0-lightgrey?style=flat-square)](CHANGELOG.md)
[![Python](https://img.shields.io/badge/python-3.11%2B%20%7C%20Zero%20External%20Deps-3776AB?style=flat-square&logo=python&logoColor=white)](https://www.python.org/)
[![License](https://img.shields.io/badge/license-MIT-green?style=flat-square)](https://opensource.org/licenses/MIT)
[![Companion](https://img.shields.io/badge/companion-defensive--skills-6e40c9?style=flat-square)](https://github.com/ROM4n2/defensive-skills)

[简体中文](README.md) | **English**

</div>

> [!NOTE]
> **Paired Ecosystem**: `defensive-cli` (`dfs-cli`) is the deterministic execution runtime for [**`ROM4n2/defensive-skills`**](https://github.com/ROM4n2/defensive-skills).
> - **Standalone**: Run `dfs-cli` directly in any repository for fail-closed Git hooks, staged/push secret & PII leak scanning, contract ledgers, DDL lock-hazard linting, and repository hygiene gates.
> - **Full Paired Governance**: Pair with [`defensive-skills`](https://github.com/ROM4n2/defensive-skills) (`dfs-spec`, `dfs-plan`, `dfs-exec`, `dfs-debug`, `dfs-review`, `dfs-repo`, `dfs-ship`, `dfs-handoff`, `dfs-interview`) to enforce end-to-end spec, plan, TDD, and review contracts across AI coding agents.

---

## Why `defensive-cli`?

Prompt-only agent workflows rely on voluntary compliance—making them prone to scope drift, false-green test claims, and accidental secret leaks across long sessions. `dfs-cli` moves enforcement into a zero-dependency, exit-code-driven deterministic runtime:

| Dimension | Prompt-Only Agent Workflows | DFS v4.0 Deterministic Harness (`dfs-cli`) |
|---|---|---|
| **Scope Enforcement** | Honor-system instructions; agents frequently touch out-of-scope files | Enforces `files_allow` across `<base_sha>..HEAD`, staged, unstaged, and untracked files (rename detection disabled so both source and destination are checked); exits `2` on violation |
| **Test Integrity & Anti-False-Green** | Agents may claim tests pass or skip failing checks before committing | `gate` binds receipts to `HEAD^{tree}`, `content_sha`, and `dirty` state; `eval-pass` requires a reachable `--commit` matching a clean `gate_receipt.tree_sha` |
| **Branch & State Machine** | State lives in chat history and drifts across sessions or onto `main` | Persists state in untracked `.dfs/ledger.json` (`passes: false` default-fail), enforces exact `ledger.branch` match, and escalates with exit `3` at `rework_count >= rework_limit` |
| **Git Hook Chaining** | Overwrites existing hooks or silently skips non-executable scripts | Supports `overlay` (preserves and chains `.dfs/upstream-hooks.json`) and `owned` modes, failing closed on non-executable or orphaned adopted hooks |
| **Secret & Path Leak Prevention** | Manual review easily misses tokens, PII, or hardcoded local paths | `leak-check --staged` and `--push` enforce `[LINE]`, `[NAME]`, `[MAGIC]`, `[EOL]`, and `[ABS_PATH]` rules with a fail-closed time budget |

---

## System Architecture

`defensive-skills` handles semantic intent routing and progressive disclosure, while `dfs-cli` enforces the execution state machine, content-bound gate receipts, and fail-closed Git hooks:

```mermaid
flowchart LR
    Skills["defensive-skills<br/>(Intent Routing &amp; Progressive Disclosure)"] <-->|"JSON / Exit Codes (0,1,2,3)"| CLI["dfs-cli Runtime"]

    subgraph CLI ["dfs-cli Deterministic Harness"]
        direction TB
        Ledger[".dfs/ledger.json<br/>State Machine &amp; Branch Lock"] --> Scope["&lt;base_sha&gt;..HEAD + Worktree<br/>files_allow Scope Guard"]
        Scope --> Gate["gate &amp; eval-pass<br/>HEAD^{tree} Content-Bound Receipt"]
        Gate --> Hooks["Fail-Closed Git Hooks<br/>(owned / overlay) &amp; leak-check"]
    end
```

---

## 5-Minute Quickstart

### 1. Install (Python 3.11+, Zero External Runtime Dependencies)

```bash
# Install globally on PATH with uv
uv tool install git+https://github.com/ROM4n2/defensive-cli

# Or install editable from a local clone
git clone https://github.com/ROM4n2/defensive-cli.git
cd defensive-cli
uv tool install --editable .

# Verify installation
dfs-cli --version
dfs-cli --help
```

### 2. Initialize Repository Governance & Anti-Leak Hooks

```bash
# Initialize fail-closed Git hooks and governance (overlay mode preserves existing hooks)
dfs-cli repo init

# Audit hook chains and run a synthetic secret probe in a scratch repo
dfs-cli repo doctor --verify

# Scan staged changes or unpushed commits for secrets, host paths, and PII
dfs-cli leak-check --staged
dfs-cli leak-check --push
```

### 3. Drive a Milestone Contract Ledger

```bash
# Lock a milestone plan into .dfs/ledger.json on an isolated branch
dfs-cli ledger init --milestones m1,m2 --branch feat/my-feature --test-cmd "pytest -q"

# Start a milestone, run the 0-token gate, and record a read-only evaluator verdict
dfs-cli ledger start --milestone m1
dfs-cli gate --milestone m1
dfs-cli ledger eval-pass --milestone m1 --verdict PASS --commit <head-sha>

# Verify stop-hook readiness and seal the completed ledger
dfs-cli verify-stop
dfs-cli ledger close
```

> [!IMPORTANT]
> All runtime state lives under the untracked `.dfs/` Private Zone (excluded via `.git/info/exclude`, never written to project `.gitignore` or committed), keeping your repository clean.

---

## CLI Command Matrix

Synchronized with `CLI-CONTRACT.md` (all commands support `-C <dir>` to run against a target directory):

| Domain | Command & Canonical Flags | Consumers | Purpose & Behavior | Exit Codes |
|---|---|---|---|---|
| **Ledger** | `dfs-cli ledger init (--spec-json \| --milestones --branch --files-allow --test-cmd [--gate-cmd] [--force])` | `dfs-plan`, `dfs-exec` | Initialize `.dfs/ledger.json` (`passes: false`); auto-archives sealed ledgers to `.dfs/archive/` and refuses active incomplete ones without `--force` | `0` / `1` / `2` |
| **Ledger** | `dfs-cli ledger start --milestone <id>` | `dfs-exec` | Mark milestone `in_progress` and lock `base_sha`; branch mismatch emits `[BRANCH_MISMATCH]` | `0` / `2` |
| **Ledger** | `dfs-cli ledger amend-scope --milestone <id> --add-files <paths>` | `dfs-exec` | Explicitly expand `files_allow`; prints `[NOOP]` if unchanged, or resets an already-passed milestone for re-gating | `0` / `2` |
| **Ledger** | `dfs-cli ledger eval-pass --milestone <id> --verdict PASS --commit <sha>` | `dfs-exec`, `dfs-review` | Record read-only Evaluator verdict; `PASS` requires a reachable `--commit` matching a clean `gate_receipt.tree_sha` | `0` / `1` / `2` |
| **Ledger** | `dfs-cli ledger pause\|resume\|status\|close\|reset` | `dfs-exec`, `dfs-handoff`, `dfs-review` | Pause active milestone, resume context, inspect status, seal completed ledger (`close`), or reset | `0` / `1` / `2` |
| **Gate** | `dfs-cli gate --milestone <id>` | `dfs-exec`, `dfs-review` | Enforce branch + `files_allow` scope, run `test_cmd`/`gate_cmd`, bind tree-hash receipt; exits `3` at `rework_limit` | `0` / `1` / `2` / **`3`** |
| **Stop Hook** | `dfs-cli verify-stop [--ci] [--hook-stdin]` | `dfs-exec` | Fail-closed check blocking unverified dirty worktrees or unpassed in-progress milestones (`--ci` maps block to `1`) | `0` / `2` (`1`) |
| **Repo** | `dfs-cli repo init [--target] [--mode overlay\|owned] [--dry-run] [--no-gates] [--adopt \| --force-hook] [--take-hooks-path]` | `dfs-repo` | Install fail-closed Git hooks and governance gates; refuses subdirectory targets | `0` / `2` |
| **Repo** | `dfs-cli repo doctor [--target] [--mode auto\|overlay\|owned] [--verify]` | `dfs-repo` | Read-only hook-chain audit (`--verify` runs a synthetic secret probe in a scratch repo) | `0` / `1` / `2` |
| **Repo** | `dfs-cli repo emit-ci --provider github` / `emit-checks` | `dfs-repo` | Emit reviewed GitHub CI gate steps or sourceable shell checks to `stdout` | `0` / `2` |
| **Repo** | `dfs-cli repo hygiene\|structure [--staged \| --all] [--emit-baseline] [--ratchet-guard] [--json] [--explain]` | `dfs-repo` | Per-file hygiene (`ABS_PATH`, `CONFLICT`, `EOL_PIN`, `SYNTAX`) and whole-graph Python AST structure gates | `0` / `1` / `2` |
| **Repo** | `dfs-cli repo scan --scan-dir <dir> [--no-check-defects] [--fail-fast] [--banned-pattern <re>]` | `dfs-repo` | Static defect (`VACUOUS_TEST`) and hardcoded host-path scanner (exits `2` on 0 targets) | `0` / `1` / `2` |
| **Repo** | `dfs-cli repo map-status [--target] [--max-stale-commits 20]` | `dfs-repo` | Check `.dfs/repo-map.md` `generated_at_sha` commit distance from `HEAD` | `0` / `1` / `2` |
| **Anti-Leak** | `dfs-cli leak-check (--staged \| --push) [--allowlist .dfs/leak-allowlist] [--budget-s 180]` | `dfs-repo` | Block secrets, credentials, host paths, and archive/magic-byte leaks (`--push` reads pre-push stdin refs) | `0` / `1` / `2` |
| **Ship** | `dfs-cli ship ddl-lint <sql_file> [--dialect auto\|mysql\|postgres]` | `dfs-ship` | Static MySQL/Postgres DDL lock-hazard and Expand/Contract linter | `0` / `1` / `2` |
| **Ship** | `dfs-cli ship changelog --version <X.Y.Z> [--write] [--version-file <path>]` | `dfs-ship` | Generate Conventional Commits changelog draft (dry-run by default) | `0` / `2` |
| **Bench** | `dfs-cli bench [--dir] [--lang auto\|go\|python\|cpp] [--race] [--bench <pattern>]` | `dfs-debug` | Multi-language benchmark and `-race` profiling runner | `0` / `1` / `2` |
| **Handoff** | `dfs-cli handoff rotate\|verify [--target]` | `dfs-handoff` | Atomically rotate `.dfs/handoff.md` -> `.dfs/handoff.prev.md` and verify `head_sha` + Git exclusion | `0` / `1` / `2` |

---

## Strict Exit-Code Contract

| Exit Code | Meaning | Contract Rule |
|---|---|---|
| `0` | **Clean Pass** | All checks passed or operation completed cleanly. |
| `1` | **Deterministic Violation** | Gate failure, hygiene/structure violation, stale repo map, critical DDL hazard, or audit gap with actionable `stderr` diagnostics. |
| `2` | **Environment / Policy Block** | Invalid CLI args, missing/corrupt config or ledger, `[BRANCH_MISMATCH]`, `[SCOPE_VIOLATION]`, or `verify-stop` block. Policy blocks do **not** increment `rework_count`. |
| `3` | **Hard Mechanical Escalation** | Emitted strictly by `dfs-cli gate --milestone <id>` when `rework_count >= rework_limit` (default `2`). |

---

## Companion & License

- **Companion Skills**: [`ROM4n2/defensive-skills`](https://github.com/ROM4n2/defensive-skills) — 9 orthogonal Markdown skills for coding agents (`dfs-spec`, `dfs-plan`, `dfs-exec`, `dfs-debug`, `dfs-review`, `dfs-repo`, `dfs-ship`, `dfs-handoff`, `dfs-interview`).
- **License**: MIT License; see [`LICENSE`](LICENSE).
