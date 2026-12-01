# defensive-cli (`dfs-cli` v4.0.0)

[![Companion Skills: ROM4n2/defensive-skills](https://img.shields.io/badge/companion_skills-defensive--skills-blue)](https://github.com/ROM4n2/defensive-skills)
[![Python 3.11+](https://img.shields.io/badge/python-3.11%2B-blue)](https://www.python.org/)
[![License: MIT](https://img.shields.io/badge/license-MIT-green)](https://opensource.org/licenses/MIT)

> **Paired Ecosystem**: `defensive-cli` (`dfs-cli`) is the deterministic execution runtime for [**`ROM4n2/defensive-skills`**](https://github.com/ROM4n2/defensive-skills).
> - **Standalone**: Use `dfs-cli` directly in any repository for fail-closed Git hooks, staged/push secret & PII leak scanning, contract ledgers, DDL lock-hazard linting, and repository hygiene gates.
> - **Full Paired Governance**: Pair with [`defensive-skills`](https://github.com/ROM4n2/defensive-skills) (`dfs-spec`, `dfs-plan`, `dfs-exec`, `dfs-debug`, `dfs-review`, `dfs-repo`, `dfs-ship`, `dfs-handoff`, `dfs-interview`) to enforce end-to-end spec, plan, TDD, and review contracts across AI coding agents.

Zero-dependency Python 3.11+ CLI implementing the **DFS v4.0** deterministic engineering governance, contract ledger, anti-leak, and fail-closed Git hook runtime.

---

## Installation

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

---

## Quickstart

### 1. Repository Governance & Fail-Closed Hooks

```bash
# Initialize fail-closed Git hooks and governance (overlay mode by default)
dfs-cli repo init

# Verify hooks, gates, and run a synthetic secret probe
dfs-cli repo doctor --verify

# Scan staged changes or unpushed commits for secrets, host paths, and PII
dfs-cli leak-check --staged
dfs-cli leak-check --push
```

### 2. Contract Ledger & Milestone Execution Gate

```bash
# Lock a milestone plan into .dfs/ledger.json on an isolated branch
dfs-cli ledger init --milestones m1,m2 --branch feat/my-feature --test-cmd "pytest -q"

# Start a milestone, run the 0-token gate, and record evaluator verdict
dfs-cli ledger start --milestone m1
dfs-cli gate --milestone m1
dfs-cli ledger eval-pass --milestone m1 --verdict PASS

# Verify stop-hook readiness and seal the completed ledger
dfs-cli verify-stop
dfs-cli ledger close
```

---

## Command Overview

| Domain | Commands | Purpose |
|---|---|---|
| **Ledger & Gates** | `dfs-cli ledger init\|start\|amend-scope\|eval-pass\|pause\|resume\|status\|close\|reset` | Manage `.dfs/ledger.json` milestone contracts, scope whitelists, and sealed state |
| **Gate & Stop Hook** | `dfs-cli gate --milestone <id>`, `dfs-cli verify-stop [--ci] [--hook-stdin]` | Run 0-token mechanical gates (exit `3` on rework escalation) and stop-hook checks |
| **Repo Governance** | `dfs-cli repo init\|doctor\|emit-ci\|emit-checks\|hygiene\|structure\|scan\|map-status` | Install fail-closed hooks, audit setup, emit CI checks, and enforce hygiene/AST gates |
| **Anti-Leak Engine** | `dfs-cli leak-check --staged\|--push` | Block secrets, credentials, private host paths, and container/archive leaks |
| **High-Risk Delivery** | `dfs-cli ship ddl-lint\|changelog` | Lint MySQL/Postgres DDL lock hazards and draft Conventional Commits changelogs |
| **Benchmarks** | `dfs-cli bench [--lang auto\|go\|python\|cpp]` | Run multi-language benchmarks and race checks |
| **Session Handoff** | `dfs-cli handoff rotate\|verify` | Rotate `.dfs/handoff.md` and verify Git exclusion hygiene |

---

## Strict Exit-Code Contract

| Exit Code | Meaning |
|---|---|
| `0` | Clean pass / succeeded |
| `1` | Deterministic violation, gate failure, stale map, critical DDL hazard, or audit gap |
| `2` | Environment error, invalid arguments, corrupt/missing config or ledger, or `verify-stop` block |
| `3` | Hard mechanical escalation trigger (`dfs-cli gate --milestone <id>` when `rework_count >= rework_limit`) |
