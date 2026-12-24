<div align="center">

# defensive-cli (`dfs-cli`)

**A lightweight progressive gate for AI coding agents — an invisible checkpoint that costs the model almost no attention**

[![Version](https://img.shields.io/badge/version-v5.0.1-blue?style=flat-square)](https://github.com/ROM4n2/defensive-cli/releases/tag/v5.0.1)
[![Go](https://img.shields.io/badge/go-1.26%2B%20%7C%20Single%20Binary-00ADD8?style=flat-square&logo=go&logoColor=white)](https://go.dev/)
[![License](https://img.shields.io/badge/license-MIT-green?style=flat-square)](https://opensource.org/licenses/MIT)
[![Companion](https://img.shields.io/badge/companion-defensive--skills-6e40c9?style=flat-square)](https://github.com/ROM4n2/defensive-skills)

[简体中文](README.md) | **English**

</div>

> [!NOTE]
> v4.2.0 is a structural slimming pass: the `ledger` state machine, `ship`, `bench`, the standalone `scan`
> command, and the script-vendoring layer are gone. What remains is **four commands** and **three
> progressive gate layers**, with a binary `0` (allow) / `1` (block) exit contract.
> Released under a minor version at the maintainer's request, but **not backward compatible** —
> read the [Breaking changes section](CHANGELOG.md) before upgrading.

---

## Design principles

| Principle | How it is enforced |
|---|---|
| **One command to remember** | `dfs-cli run` is the only high-frequency command; everything else fires from Git/agent hooks |
| **Binary exit codes** | `0` allow / `1` block everywhere — no code table to memorise |
| **Blocks carry the next move** | Every block prints `[BLOCK]` (cause) + `[NEXT]` (the exact command to run), and a stop directive at the retry ceiling |
| **Zero config** | Without `.dfs.toml`, the engine is detected from repo shape (`pytest -q` / `go test ./...` / `npm test`) |
| **Single binary, no runtime deps** | Native Go binary (Windows x64 / Linux x64) — Python is not required |
| **No worktree pollution** | Receipts live in `<git-dir>/dfs-state.json`, so parallel `git worktree` checkouts never collide |
| **Read-only tree hashing** | A throwaway `GIT_INDEX_FILE` + `git add -A` + `git write-tree`; the user's index is never touched |

---

## Three progressive layers

| Layer | Caller | Cost | Coverage |
|---|---|---|---|
| `check --mode stop` | Agent `Stop` hook (default) | ms–s | Instant pass on a clean tree; protected paths, diff budget, newly added skip markers, tree-hash receipt; stop directive after 3 consecutive blocks |
| `check --mode pre-commit` | Git `pre-commit` hook | seconds | Staged anti-leak, `.dfs/` isolation, staged hygiene (size/lines/conflicts/host paths/AST/EOL) |
| `check --mode ci` | Remote CI | full | Whole-tree hygiene, full Python AST structure, repo-map freshness, whole-tree anti-leak |

---

## Quick start

```bash
# Option 1: download a prebuilt binary from GitHub Releases, verify SHA256SUMS, and place on PATH as dfs-cli
#   - Linux x64:   dfs-cli-linux-amd64   -> ~/.local/bin/dfs-cli (chmod +x)
#   - Windows x64: dfs-cli-windows-amd64.exe -> PATH directory as dfs-cli.exe
#
# Option 2: build from source (Go 1.26+)
go install github.com/ROM4n2/defensive-cli/cmd/dfs-cli@v5.0.1

# Mount the overlay pre-commit hook and print the agent Stop-hook snippet
dfs-cli install
# or write the Stop hook straight into .claude/settings.json
dfs-cli install --agent claude

# The only command an agent must remember
dfs-cli run
dfs-cli run tests/test_api.py

# Manual pre-flight (hooks usually do this for you)
dfs-cli check --mode stop
dfs-cli check --mode pre-commit
dfs-cli check --mode ci
```

**Upgrade from Python v4.5.0 / Rollback:** Remove or shadow the old Python `dfs-cli` and place the v5.0.0 binary on `PATH`. Standard `.dfs.toml` files, hooks, and `schema_version = "1"` receipts are bidirectional. Frozen `v4.5.0` remains available on GitHub Releases for rollback; repositories enabling `[tests.scopes]` must remove that table and commit `.dfs.toml` before rolling back (`v4.5.0` rejects unknown keys under `[tests]`).

`install` copies **no scripts** into the target repository: the hook calls the `dfs-cli` on `PATH`.

After upgrading, rerun `dfs-cli install --agent claude` in repositories using the legacy Stop hook.

**Pi Coding Agent (verified with 1.10.0):** Run `dfs-cli install --agent pi` in your repository, then restart Pi or use `/reload` in the trusted project. Installation writes `.pi/extensions/dfs-cli.ts` and repository-local Git configuration only. It does not modify `~/.pi` or overwrite an unrelated extension. The generated extension is excluded locally by Git. Pi must be able to run `dfs-cli` from PATH (on Windows use the native `dfs-cli.exe` launcher from `uv tool install`, not a shell alias or a `.cmd` shim).

The extension checks the same Stop rules at Pi's `agent_before_settle` boundary and allows up to three extra continuations per Pi run, not counting the initial request. Repository `[gate].max_stop_failures` is a separate limit: with the default of 3 and a fresh counter, continuous blocks usually stop after two continuations; a previous block count or a nonretryable verdict can stop sooner. An unresolved verdict is reported; Pi cannot retract streamed output or change its process exit code through this event. Non-interactive runs emit `[DFS-PI] {"status":"pass|blocked|unavailable",…}` on **stderr**. A disabled or untrusted extension emits no status; a command or protocol failure emits `unavailable`. Neither is a pass. This reports the Stop check only, not independent repository acceptance.

This migrates the old command in project settings without changing other hooks or global settings.

---

## Command matrix

| Command | Key flags | Responsibility |
|---|---|---|
| `dfs-cli run [target]` | `target` must be an existing test file/dir/package inside the repo | Runs the locked array template (`shell=False`); a green run with 0 executed cases is a failure; on success writes a `<git-dir>/dfs-state.json` receipt |
| `dfs-cli inspect` | `--toml\|--impact` | Statically report test entrypoints and optionally print a reviewable full-command proposal; never run tests or write configuration |
| `dfs-cli check` | `--mode stop\|pre-commit\|ci\|pre-push`, `--only hygiene\|structure\|map-status\|leak`, `--emit-baseline`, `--ratchet-guard`, `--budget-s`, `--range` | Unified progressive gate; `pre-push` is an optional push-time anti-leak layer |
| `dfs-cli handoff rotate` | `--target`, `--json` | Atomically rotates `.dfs/handoff.md` → `.dfs/handoff.prev.md` and writes a `head_sha`/`branch`-only frontmatter |
| `dfs-cli handoff verify` | `--target` | Verifies existence, untracked + ignored state, and frontmatter parity with `HEAD`/branch (short SHA prefixes accepted) |
| `dfs-cli receipt` | `--format text\|markdown`, `--markdown` | Read-only receipt export: a terminal summary or PR-pasteable Markdown, distinguishing full / scoped / independent acceptance and current / expired / no evidence; matching cache metadata does not establish provenance. Markdown omits argv; review labels before sharing. Runs no tests, issues no receipt and does not replace CI or Flow independent verification |
| `dfs-cli install` | `--target`, `--agent none\|claude\|pi`, `--dry-run`, `--print` | Mounts `check --mode pre-commit` in overlay mode (chaining existing hooks) and wires the agent Stop hook |

---

`dfs-cli run` and `dfs-cli run --acceptance` are non-interactive: child commands see EOF on stdin and do not receive piped input from the caller. Pass test or acceptance data through files or arguments, and make acceptance commands exit nonzero when required input is missing rather than passing without checks.

During long runs, `dfs-cli run` emits a heartbeat line to stderr every 10 seconds with the latest engine output and its silence duration (`[RUN] <command> still running (elapsed Ns, last output Ms ago: "<latest output>")`, or `no output yet`); partial output without a trailing newline is tracked as well, so a stalled suite shows where it stopped and how long it has been quiet. Runs shorter than that keep their existing output. The heartbeat provides progress and surviving progress if the caller kills the process, but it does not extend a hard caller timeout: if the full suite can exceed an agent shell tool's default timeout (for example 120 seconds), pass a larger timeout explicitly or use a scoped target / `fast_command` during iteration.

### New repositories: inspect the test entrypoint first

Run `dfs-cli inspect` for Go, pytest and Node root/nested candidates, reusable native capabilities and tool presence on PATH. With exactly one unambiguous root entrypoint, `dfs-cli inspect --toml` prints a proposal containing only the existing `[tests].command` schema to stdout. Review it before creating a config; never redirect into an existing `.dfs.toml` (the shell truncates it before the command executes).

This is static read-only inspection: it does not execute runners, configuration scripts, package managers or tests, install dependencies, write receipts, or enable scopes/cache. Go uses the go.mod marker; Python uses pytest markers or explicit dependencies; Node proposes only known Jest/Vitest/node --test scripts with npm/pnpm/yarn entrypoints. Existing configuration, mixed/nested projects, custom scripts, conflicting lockfiles, unknown entries and nonempty PYTEST_ADDOPTS require review; `--toml` blocks rather than guesses. Presence is not proof of runnability or full verification. Existing `run --discover` is unchanged.

For Go only, explicit `dfs-cli inspect --impact` reports shadow candidates from the last full receipt tree and current native import graph. It does not execute or reduce full verification. See [impact shadow plan](docs/impact-shadow.md).

### Opt-in scoped verification

`[tests.scopes]` maps explicit paths to test commands and is off by default. Selection compares the current worktree with the last full or scoped verified receipt tree, not HEAD. First runs, shared/unmatched paths, unavailable baselines, `--fresh`, and CI do not use scoped selection; do not combine it with `fast_command`. Scoped receipts bind the full current tree while honestly identifying `scoped:<name>`, not `all`.

This repository's [`.dfs.toml`](.dfs.toml) enables conservative rules: named prose-only documents need no tests; package-local `*_test.go` edits run that package's entire suite; production, shared, and unknown inputs fall back to the full suite. Use targeted runs for iteration and one bare run at handoff for the actual verification receipt. CI still independently runs `go test -count=1 ./...`. Define scope rules according to each repository's real dependencies rather than copying this file blindly.

### Optional shard resume and soft timeout for long suites

With `[tests] resume = true` in `.dfs.toml`, bare `dfs-cli run` splits a pytest suite by test file (from collection or the diff-derived changed test files) and a Go suite by packages that actually contain test files. Each passing shard is checkpointed immediately to `<git-dir>/dfs-run-progress.json`, bound to the current worktree tree hash and effective test command. After a caller hard timeout kills the process, the next bare `dfs-cli run` on the same tree and command skips completed shards and runs only the rest; a Stop receipt is written only after every shard is covered, and the progress file is cleared. Any tree or test-command change invalidates old progress. `resume` is disabled by default and does not apply to `fast_command`, targeted runs, or `--acceptance`.

`run_timeout_s` sets a soft wall-clock budget for the whole `run` (in seconds, including discovery/collection; unset or `0` disables it). When it expires, `dfs-cli` terminates the current child, keeps the progress of completed shards, and prints completed/pending shard lists plus the `[BLOCK]`/`[NEXT]` lines to stderr; the next bare `dfs-cli run` resumes the remaining shards. A caller hard timeout can still kill the process first, in which case resume relies on the progress written incrementally as each shard completes; keep `run_timeout_s` below the caller timeout.

Like the local receipt, resume binds only the worktree and command: it does not prove the environment is unchanged, that tests have no cross-file state dependencies, or that the whole suite passed in one process. A single shard that exceeds the budget still cannot finish, so split large test files or raise `run_timeout_s`. CI should still run the full suite independently.

### Reuse the last local full pass (Go only, off by default)

Set `reuse_full = true` under `[tests]` in `.dfs.toml` for a Go suite the repository owner can treat as repeatable. This supports bare runs of `go test ./...` or `go test -count=1 ./...`. A hit prints `reused … (not rerun)` and preserves the original verification time. `dfs-cli run --fresh` bypasses the cache; on a miss the eligible suite runs with Go's own test-result cache disabled.

Only the latest verified full success is stored in each worktree's `<git-dir>/dfs-run-last-pass.json`. Worktree, effective command, Go toolchain or process-environment changes invalidate it. Targets, fast commands, shard resume, acceptance and common CI environments do not reuse it. Uncertain inputs, such as a Go workspace, nonempty GOFLAGS or an external local module replacement, use the normal path. Do not enable reuse for suites that depend on time, external services, ignored files, mutable external inputs or a locally modified Go module cache. Keep independent CI.


### Optional repository acceptance receipt

Add `acceptance_command = ["python", "scripts/run_acceptance.py"]` under `[tests]` in `.dfs.toml`,
using your repository's full acceptance entry point. This option runs the repository acceptance command rather than the ordinary test command.

- `dfs-cli run --acceptance` runs only that configured command. It takes no path target.
- `dfs-cli check --require-acceptance` checks the local receipt without running tests or updating the Stop
  retry counter. A clean tree still needs a matching acceptance receipt. Quick and legacy receipts do not count.

Acceptance is tied to the worktree and command, not the execution environment or a merge decision.
Have CI run the repository's acceptance independently rather than trusting an agent's local receipt.

Without a root manifest or an explicit command, bare `dfs-cli run` can still run an unambiguous flat pytest project, such as a root containing `calc.py` and `test_calc.py`. Inference inspects a bounded number of root entries, without scanning subdirectories. Ignored Python files, unrecognized directories or project files, and nonempty `PYTEST_ADDOPTS` prevent inference. This path runs the entire pytest suite rather than the changed-file shortcut. Set `[tests].command` when the scope is unclear. For nested projects, `dfs-cli run --discover` lists candidates without running tests or writing receipts. A scoped Go path such as `dfs-cli run server/...` does not issue a full-suite receipt.

## Configuration: optional `.dfs.toml`

Without the file, detected defaults apply.

```toml
# Lock the test engine (array form; always executed with shell=False)
[tests]
command = ["pytest", "-q"]
fast_command = ["pytest", "-q", "-x"]       # optional fast layer for `run` with no target;
                                             # otherwise changed test files are derived from the diff
resume = true                               # optional: shard bare runs by pytest file / Go package (default false)
run_timeout_s = 90                          # optional: soft budget in seconds for the whole run (0/unset disables)

[gate]
protected_paths = [".github/workflows/**", ".dfs.toml", ".githooks/**", ".git/hooks/**"]
max_files = 30                               # changed files vs HEAD
max_changed_lines = 900                      # added + deleted lines vs HEAD
max_stop_failures = 3                        # consecutive stop blocks before the stop directive
skip_markers = ["pytest.mark.skip", "pytest.mark.skipif", "@unittest.skip", "t.Skip("]
map_max_stale_commits = 20                   # allowed lag for .dfs/repo-map.md

[leak]
extra_patterns = ["INTERNAL-[0-9]{4}"]        # extra regexes appended to the secret scan
```

Debt baselines for the hygiene/structure gates stay in reviewable JSON (`data/repo_hygiene.json`,
`data/repo_structure.json`), measured by `dfs-cli check --emit-baseline`
(`--emit-baseline --only structure` for the AST gate); `--ratchet-guard` only allows them to shrink.

Source file line limits use the same optional `data/repo_hygiene.json`: more than 500 lines
produces an advisory, and more than 1000 lines triggers the hard `[BLOAT]` gate by default.
Set `warn_source_lines` to a positive integer (e.g. 300) and explicitly review higher or lower
hard limits for paths such as declaration files:

```json
{
  "warn_source_lines": 500,
  "max_source_lines_patterns": {"*.d.ts": 2000, "web/types.ts": 1500}
}
```

Use repository-relative paths with `/`. A full exact path wins; otherwise the strictest matching
glob wins (matches path segments; `**` is not recursive). Unmatched files use the global
`max_source_lines` (1000 by default); no generated files are exempt automatically.
Advisories do not block or count toward the ratchet and show at most ten file paths; LARGE,
MODULE_BUDGET and other rules are unchanged. Review configuration changes separately.
For unstaged edits to tracked files, run `dfs-cli check --mode ci --only hygiene`; after staging,
run `dfs-cli check --mode pre-commit --only hygiene` without waiting for the commit hook.

A PR can opt into a **finding-by-finding** Python structure gate:

```sh
dfs-cli check --mode ci --only structure --structure-base "$PR_BASE_SHA"
```

Fetch Git history (`fetch-depth: 0` for GitHub Actions checkout). With a PR merge checkout, pass
`github.event.pull_request.base.sha`; when checking out the PR branch directly, pass its merge base
with the target branch. The gate compares committed trees, ignoring local changes and untracked files.
Finding identities use paths, qualified symbols or import edges, not line numbers: fixing one issue
cannot pay for a new one elsewhere. Renames count as new locations; a change to an already over-limit
symbol is not a new finding. Both trees use base thresholds, not `allowed_*`; review policy changes
separately. A missing/non-ancestor base or unparseable Python blocks the comparison. Without
the flag, the full audit reads the working tree. It excludes root `.dfs/` only when Git ignores
the directory and tracks no entries there. Other ignored paths are not newly excluded.


---

## Runtime state and isolation

```jsonc
// <git-dir>/dfs-state.json
{
  "schema_version": "1",        // receipt format, independent of the package version
  "tree_hash": "8f1c…",          // worktree tree hash at the last passing run
  "target": "all",               // verification target summary
  "verified_at": "2026-12-10T...",
  "fail_count": 0                 // consecutive Stop blocks
}
```

- It lives inside the Git directory (`.git/` for a normal checkout, the per-worktree dir otherwise):
  nothing to ignore, nothing to clean.
- When shard resume is enabled, completed shard progress lives beside it in `dfs-run-progress.json`
  and is cleared after a verified run.
- Each `git worktree` gets its own receipt, so parallel checkouts never overwrite each other.
- When the worktree has no changes vs `HEAD` (untracked, non-ignored files included), `stop` passes
  silently — a read-only or Q&A turn is never blocked.

---

## Exit-code contract

| Code | Meaning |
|---|---|
| `0` | Allow: checks passed, or the operation completed cleanly |
| `1` | Block: gate failure, corrupt config, bad arguments, unusable environment (usage errors included) |

Every block is two lines:

```
[BLOCK] worktree does not match the last verified tree (verified=8f1c2a90bb, now=9d3e4f01cc)
[NEXT] run `dfs-cli run` (or `dfs-cli run <target>`) to re-verify before ending the turn
```

At the retry ceiling (`max_stop_failures`, default 3):

```
[BLOCK] … — 3 consecutive blocks
[NEXT] do not modify files again; stop and report the blocker to the user now.
```

---

## Minimum agent rule (one sentence)

> Before ending a turn with any worktree change, run `dfs-cli run`; fix failures instead of skipping
> tests, never touch `.dfs.toml`, hooks, or CI config on your own, and stop to report after three blocks.

---

## Relation to `defensive-skills`

`defensive-skills` owns intent routing and progressive disclosure; `dfs-cli` owns mechanical gating and
receipts. v4.2.0 removed the ledger state machine, so skills must no longer call
`ledger` / `gate` / `verify-stop` / `ship` / `bench` / `repo *`.

---

## Companion and license

- **Companion skills**: [`ROM4n2/defensive-skills`](https://github.com/ROM4n2/defensive-skills)
- **License**: MIT, see [`LICENSE`](LICENSE)
