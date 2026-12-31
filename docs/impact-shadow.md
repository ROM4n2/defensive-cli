# Go impact preview (`dfs-cli inspect --impact`)

`dfs-cli inspect --impact [--json]` is explicit, read-only, and advisory. It
executes no tests, issues no receipt, writes no telemetry events, installs no
dependencies, and never modifies `.git/index` or `.git/objects/`.

## Two read-only modes

1. **Unified baseline preview (`baseline_source: "impact_baseline"`)**:
   When `<git-dir>/dfs-impact-baseline.json` holds a valid Go baseline (single-
   or multi-module Go repository), `inspect --impact` runs the same decision
   pipeline as `dfs-cli run`:
   - Computes the current worktree hash, `--no-renames` status delta, and blob
     SHAs through an isolated throwaway `GIT_INDEX_FILE` +
     `GIT_OBJECT_DIRECTORY` backed by `GIT_ALTERNATE_OBJECT_DIRECTORIES` and
     `GIT_OPTIONAL_LOCKS=0` (`git.DiffWorktreeFromTreeReadOnly`).
   - Checks full-suite LRU cache (`decision: "reuse_full"`) and verifies the
     Go toolchain/environment fingerprint.
   - Probes the live Go package graph across all discovered in-repo Go modules
     (including validated in-repo relative `replace` directives) and calls
     `testplan.SelectGoImpact` with `AutoMode` / triggers / `always_run` /
     `last_failed_units` / `max_affected_ratio`.
   - Classifies each selected package as `"execute"` or `"reuse"` using the
     existing `<git-dir>/dfs-unit-cache.json` proofs (`decision: "impact"`).
2. **Legacy shadow fallback (`baseline_source: "receipt_only"` or `"none"`)**:
   When no `dfs-impact-baseline.json` exists yet, `inspect --impact` inspects
   the last verified `target=all` receipt tree with `git.ImpactChangedPaths`
   and reports current reverse-import candidates (`action: "candidate"`) while
   keeping `decision: "fallback"` because the verified previous graph and
   toolchain identity are not recorded.

Python (`pytest`), Node (`Vitest`/`Jest`), mixed repositories, disabled impact
modes (`mode = "off"`), corrupt baselines, custom `GOFLAGS`/flags, and CI
environments return `exit 0` with `decision: "fallback"` and a descriptive
`fallback_reason`. Malformed `.dfs.toml` or invocations outside a Git worktree
fail closed with `exit 1` (`[BLOCK]` / `[NEXT]` on `stderr`, empty `stdout`).

## Machine-readable output (`--json`)

`dfs-cli inspect --impact --json` emits `schema_version: 1` with:
`read_only: true`, `advisory: true`, `adapter`, `mode`
(`auto | reviewed | off | full_only | unknown`), `decision`
(`impact | reuse_full | fallback`), `baseline_source`
(`impact_baseline | receipt_only | none`), `baseline_tree`, `current_tree`,
`modules[]`, `changed_files_count`, `total_testable`, `selected_count`,
`run_count`, `reuse_count`, `matched_triggers[]`, `units[]` (each with `id`,
`module_dir`, `action`, `cacheable`, `reason`; capped at 200 with
`units_truncated`), `fallback_reason`, `changed_env_keys[]` (sorted live env
key names added or changed since the baseline; capped at 50, values never shown,
raw names never persisted or logged), and `removed_env_keys_count`.

When session-scoped variables (such as agent harness or terminal vars) bust the
default full-env baseline, text mode adds an advisory hint to declare
`[tests.cache].env_keys` (optionally with `strict_env = true`) to stabilize
cache hits across sessions; the default full-env fingerprint policy remains
fail-closed.

## Probe limits

Each Go graph probe runs offline (`GOTOOLCHAIN=local`, `GOPROXY=off`,
`GOSUMDB=off`, `GOVCS=*:off`, `GONOPROXY=none`, `GOENV=off`, `GOWORK=off`,
`GOFLAGS=""`) using scratch copies of module files, bounded to 15 seconds,
8 MiB per stream, and 20,000 package records. Errors never expose raw tool or
environment diagnostics.
