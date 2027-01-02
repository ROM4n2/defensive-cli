# Changelog

## v5.7.1 (2027-01-02)

### Added

- **Host-platform filtering for multi-module Go repositories (`[[tests.go_modules]]`, `#157`):** added optional `[[tests.go_modules]]` in `.dfs.toml` (`path`, `platforms` accepting validated Go `GOOS` or `GOOS/GOARCH`, optional single-line `reason` <= 160 chars) so cross-platform multi-module Go repositories can skip OS-specific sub-modules on non-matching host platforms without blocking `dfs-cli run`. Fails closed on unknown keys, invalid platforms, duplicate/non-normalized/glob paths, non-Go test commands, unmatched module paths, and configs that skip every discovered module. Applied consistently across bare `run`, impact selection, `reuse_full`, `resume`, `go.work` active-module coverage validation, targeted proof write-through, and `inspect --impact [--json]`. Skipped modules are surfaced transparently via `[NOTE] skipped go module(s): ...`, `skipped_modules=N` on `verified:`/`reused:` lines, `dfs-state.json` (`skipped_modules`, `omitempty`), and `receipt` (text / Markdown / JSON) with path redaction and control-char stripping. Documented in `dfs-cli inspect --schema` and `FEATURES.md`.

### Fixed

- **Skipped-scopes fallback leakage in `dfs-run-stats.json` (`#156`):** stopped `runScoped` from eagerly setting fallback categories before `runAdmittedImpact` / `runWithLocalReuse` ran, eliminating bogus `fallback_category` entries (`other` / `unowned_file`) on `full_reused` and `impact_*` runs while keeping genuine scopes-only fallback recording intact.

### Known Limitations

- Explicit targeted runs (`dfs-cli run ./<module>/...`), `--acceptance`, and matching `[tests.scopes]` rules stay unfiltered so explicit user intent always runs.
- Modifying files inside a platform-skipped module conservatively falls back to running all active modules (while still reporting the skipped module in output and receipt).
- Cross-worktree shared immutable CAS (PR-5) remains on `HOLD` pending empirical multi-session drift data under `[tests.cache].strict_env = true`.

### Rollback Procedure

1. **Artifact:** downgrade to `v5.7.0` from GitHub Releases (`dfs-cli-windows-amd64.exe` / `dfs-cli-linux-amd64` with `SHA256SUMS`) or `go install github.com/ROM4n2/defensive-cli/v5/cmd/dfs-cli@v5.7.0`.
2. **Data / Schema:** `skipped_modules` in `dfs-state.json` (`schema_version: "1"`) and `receipt --json` / `inspect --impact --json` (`schema_version: 1`) uses `omitempty` and is safely ignored by `v5.7.0`.
3. **Config / Channel:** remove `[[tests.go_modules]]` from `.dfs.toml` if configured before downgrading to `v5.7.0`; Git hook overlay remains `dfs-overlay-hook-version: 4`.

## v5.7.0 (2027-01-02)

### Added

- **Multi-language `inspect --impact [--json]` & safe `pytest` targeted `UnitProof` write-through:** extended `dfs-cli inspect --impact [--json]` to Python (`pytest`) and Node (`Vitest >= 3.0` / `Jest`) using read-only worktree diffs (`git.DiffWorktreeFromTreeReadOnly`), `*WithBlobs` fingerprint helpers, and isolated temp directories outside `.git/` (zero writes to `.git/`). Added safe `pytest` targeted `UnitProof` write-through via ephemeral `--junitxml` (cleaned via `defer`), preserving `#103`/`#104` fail-closed guards, never clearing `LastFailedUnits`/`dfs-scope-invalidated`, and never updating Stop receipts.
- **Zero-config `go.work` multi-module workspace auto-impact:** added support for `go.work` workspaces (with or without root `go.mod`) across auto-admission, `run`, `inspect --impact`, and targeted Go `UnitProof` write-through. Probing uses an isolated `<tmp>/go.work` with `GOWORK` + `-mod=readonly` without mutating repository manifests; `GoImpactModule.Dir` (`Module.Dir`) derives `ModuleDir` so cross-module `-deps` imports avoid false duplicate-import failures. Fails closed to full suite on external `use`, external local `replace`, omitted repo `go.mod`, or custom `GOWORK` env values.
- **Archived empirical investigation specs:** added `#152` static correctness investigation (`docs/specs/2027-01-01-static-correctness-investigation.md`, status quo retained) and ADR-0008 PR-4 cross-worktree CAS & env-drift assessment (`docs/specs/2027-01-02-cross-worktree-cas-pr4-assessment.md`, PR-5 held on `HOLD` pending multi-session `strict_env` drift evidence).

### Changed

- **Anti-god-file hotspot splits (`#155` follow-up):** split execution domain out of `internal/run/run.go` (`#155`) and split `internal/cli/cli.go`, `internal/audit/structure/analyze.go`, `internal/run/resume.go`, and `internal/run/impact_run.go` below 450 LOC each with zero contract or behavior changes.
- **Bounded parallel E2E and split heavy `internal/run` integration tests:** added bounded parallel execution (`GOMAXPROCS` clamped to `[2, 6]`) to isolated `tests/e2e` and env-free `internal/run` tests, and extracted pure black-box integration suites into `tests/runimpact` and `tests/runproof` so full verification finishes comfortably below Go's default `10m0s` per-package timeout on Windows and CI (zero changes to `.dfs.toml` or production code).

### Known Limitations

- Node black-box adapters (`Vitest`/`Jest`) remain outside single-file `UnitProof` reuse.
- External `go.work` `use` / local `replace` directives pointing outside the repository root, omitted repo `go.mod` modules, and custom `GOWORK` values fall back to the full suite.
- Cross-worktree shared immutable CAS (PR-5) remains on `HOLD` pending empirical multi-session drift data under `[tests.cache].strict_env = true`.

### Rollback Procedure

1. **Artifact:** downgrade to `v5.6.0` from GitHub Releases (`dfs-cli-windows-amd64.exe` / `dfs-cli-linux-amd64` with `SHA256SUMS`) or `go install github.com/ROM4n2/defensive-cli/v5/cmd/dfs-cli@v5.6.0`.
2. **Data / Schema:** `dfs-state.json` (`schema_version: "1"`), `dfs-impact-baseline.json` (`schema: 1`, env policy `v3`), `dfs-unit-cache.json` (`schema: 1`), and `dfs-run-stats.json` (`schema: 1`) remain backward-compatible.
3. **Config / Channel:** `.dfs.toml` schema is unchanged; Git hook overlay remains `dfs-overlay-hook-version: 4`.

## v5.6.0 (2027-01-01)

### Added

- **Safe reuse of complete targeted Go `UnitProof` entries & high-SNR Go summaries (#153):** when an unambiguous Go impact baseline exists (and is not invalidated), explicit `dfs-cli run <pkg>` / `dfs-cli run <dir>/...` executes fresh (`go test -json -count=1`) and writes eligible positive non-zero `UnitProof` entries into `<git-dir>/dfs-unit-cache.json` (`(proof saved: N unit[s])`) without updating Stop receipts or clearing `LastFailedUnits`/`dfs-scope-invalidated`. Subsequent bare `dfs-cli run` reuses valid proofs and runs only remaining affected units. Strictly excludes `--filter`, single `.go` file targets, custom commands, `fast_command`, native `(cached)` streams, `always_run`, non-cacheable triggers, auto-suspect packages, `LastFailedUnits`, and disqualified changes. Fixed transitive dependency blob hashing parity and `ForTest` xtest-cycle backfill so single-package `go list -deps -test` hashes match full `./...` runs. Impact summaries now include explicit `ran=<X>, reused=<Y>`, and non-verbose failing Go runs collapse passing packages and passing/skipped sibling tests while preserving build errors, failing/unfinished packages, and failing tests (plus ancestor subtests).
- **Declarative `[gate.hygiene]` filename and per-glob line rules (#151):** added optional `[gate.hygiene]` in `.dfs.toml` supporting `forbid_filenames` (OS-independent globs `**`/`*`/`?`/`[...]` or `re:<regex>`, non-ratchetable `[FORBID_NAME]` on all tracked/staged files including binaries) and `max_lines_by_glob` (per-glob `[BLOAT]` caps merged with `data/repo_hygiene.json`, where exact literal paths override globs and the strictest matching cap wins). Enforced in `check --mode pre-commit` and `check --mode ci`; documented in `dfs-cli inspect --schema`.

### Fixed

- **Go module `/v5` major-version suffix (#150):** updated `go.mod` to `module github.com/ROM4n2/defensive-cli/v5`, updated internal Go imports and `.github/workflows/release.yml` `-ldflags -X` version injection to the `/v5` path, added `tests/architecture/module_version_policy_test.go` to keep `go.mod`, `internal/cli.version`, and release `ldflags` aligned, and documented `go install github.com/ROM4n2/defensive-cli/v5/cmd/dfs-cli@latest` alongside GitHub Releases. Existing immutable tags (`v5.5.0` and earlier) remain installable via GitHub Releases; `go install .../v5/cmd/dfs-cli@v5.x.y` takes effect from `v5.6.0`.
- **Go `isSelfTest` edge isolation & compact preview `/vN` stripping:** routed internal test compilation `<pkg> [<pkg>.test]` imports/deps into `node.TestImports` instead of polluting production `node.Imports`/`node.Deps` (eliminating closure mismatches and over-selected dependents); stripped Go `/vN` (`N >= 2`) major-version segments in compact `go test -json` heartbeat previews.

### Known Limitations

- Targeted `UnitProof` write-through currently covers Go directory/package targets only; `pytest` and Node black-box adapters remain outside targeted proof reuse.
- `go.work` workspaces and external `replace` directives pointing outside the repository root fall back to the full suite.
- Cross-worktree shared immutable CAS (PR-5) remains gated on empirical cross-session hit rates under `strict_env = true` / `env_keys`.

### Rollback Procedure

1. **Artifact:** downgrade to `v5.5.0` from GitHub Releases (`dfs-cli-windows-amd64.exe` / `dfs-cli-linux-amd64` with `SHA256SUMS`). Note that `v5.5.0` and earlier do not carry the `/v5` module suffix and should be installed from GitHub Releases rather than `go install .../v5/...`.
2. **Data:** `dfs-unit-cache.json` remains `schema: 1`; `dfs-impact-baseline.json` remains `schema: 1` with env policy domain `v3`; `dfs-state.json` remains `schema_version: "1"`.
3. **Config / Channel:** remove `[gate.hygiene]` from `.dfs.toml` if configured before downgrading to `v5.5.0`; Git hook overlay remains `dfs-overlay-hook-version: 4`.

## v5.5.0 (2026-12-31)

### Added

- **Read-only `--json` output, `--no-tree` metadata mode, and zero-write worktree snapshots (#143, #144, #145):** added `schema_version: 1` strictly-additive JSON output across `receipt --json` (`--format json`), `inspect --stats --json`, `inspect --events --json`, and `inspect --impact --json`; added `receipt --no-tree` for fast cold-start metadata reads without live tree hashing; switched read-only tree hashing and diffing to isolated throwaway index + object dirs (`GIT_OPTIONAL_LOCKS=0`) so `.git/index` and `.git/objects/` remain untouched.
- **Unified single/multi-module Go `inspect --impact` preview (#146):** unified `dfs-cli inspect --impact [--json]` with the live single- and multi-module Go impact selection pipeline (`dfs-impact-baseline.json`, `testplan.SelectGoImpact`, unit-cache reuse classification), keeping legacy `receipt_only` shadow candidates as fallback when no baseline exists.
- **Opt-in `[tests.cache].strict_env = true` execution/fingerprint parity (#147):** strips undeclared `agent_harness`, `shell_terminal`, hidden Windows drive entries, and `other` env vars from both cache fingerprints and ordinary/impact/scoped/resume/targeted test subprocesses (`--acceptance` retains full env; default `false` keeps `#115` full-env policy unchanged).
- **Changed env key diagnostics in `inspect --impact` (#148):** baselines now persist additive salted 16-hex SHA-256 prefixes (`env_key_digests`, zero raw names or values; `schema: 1` unchanged). On fingerprint mismatch, `inspect --impact --json` reports `changed_env_keys[]` (live process env key names only, capped at 50; never persisted or logged in `fallback_reason`, receipts, events, or stats) and `removed_env_keys_count`; text mode prints changed keys (values omitted) and an advisory hint for stabilizing session-scoped keys via `[tests.cache].env_keys` / `strict_env = true`. The default full-env policy remains fail-closed.

### Fixed

- **Advisory `inspect --toml` with existing `.dfs.toml` and `version` subcommand alias (#149):** `dfs-cli inspect --toml` now emits a read-only proposal (exit `0`) or commented template when declined (exit `1`) prefixed with an advisory header pointing to `dfs-cli inspect --schema` even when `.dfs.toml` already exists, without ever modifying the existing file. Added `dfs-cli version` as an alias for `--version`.

### Known Limitations

- `go.work` workspaces and external `replace` directives pointing outside the repository root fall back to the full suite.
- `inspect --impact` currently supports Go repositories only; Python/Node adapters return `decision: "fallback"`.
- Cross-worktree shared immutable CAS (PR-5) remains gated on empirical cross-session hit rates under `strict_env = true` / `env_keys`.

### Rollback Procedure

1. **Artifact:** downgrade to `v5.4.0` from GitHub Releases (`dfs-cli-windows-amd64.exe` / `dfs-cli-linux-amd64` with `SHA256SUMS`).
2. **Data:** `env_key_digests` in `dfs-impact-baseline.json` uses `omitempty` and is safely ignored by `v5.4.0`.
3. **Schema:** `dfs-state.json` remains `schema_version: "1"`; `dfs-impact-baseline.json` remains `schema: 1` with env policy domain `v3`.
4. **Config / Channel:** remove `[tests.cache].strict_env` from `.dfs.toml` if enabled before downgrading to `v5.4.0`; Git hook overlay remains `dfs-overlay-hook-version: 4`.

## v5.4.0 (2026-12-30)

### Added

- **Single-source `.dfs.toml` schema introspection (`dfs-cli inspect --schema`), layered subcommand `--help`, and permission-split `[NEXT]` affordances (#141):** added `config.ConfigSchemaTOML()` (mechanically tested against all `allowed*Keys` maps so schema output never drifts), read-only `dfs-cli inspect --schema` (works anywhere, even outside a Git repository or when `.dfs.toml` already exists or fails to parse), dedicated per-subcommand help for `run`, `check`, `receipt`, `handoff`, and `install`, and updated `[NEXT]` guidance on config errors, mixed/nested blocks, and `inspect --toml` to separate immediate agent-runnable commands (`run <target>`) from protected `.dfs.toml` edits requiring user approval.
- **Zero-config multi-module Go joint-graph auto-impact & Stop receipt signing (#137, #142):** pure multi-module Go repositories now auto-admit `AdmissionAutoImpact` without manual `.dfs.toml`. Adds optional `module_dir` (`omitempty`, keeping `Schema = 1` backward-compatible) to `BaselineGraphNode` / `GoGraphNode`, supports zero-`replace` and validated in-repo relative `replace` directives (rewritten safely inside `<scratch>/go.mod` via `go mod edit -modfile`), scopes the zero-config Auto-Suspect guard to affected modules and reverse-dependent modules so isolated child-module edits skip unrelated root `e2e` tests, groups execution by `ModuleDir` (`go test` / `go -C <moduleDir> test`), merges native `go test -json` evidence across groups, and signs `impact:<selected>/<total>` Stop receipts.

### Known Limitations

- `go.work` workspaces and external `replace` directives pointing outside the repository root fall back to the full suite.
- Cross-module implicit non-import guards (e.g., root `tests/architecture` scanning sibling modules) require explicit `[tests.impact.triggers]` or `[tests.scopes]` (CI remains full).
- Cross-worktree shared immutable CAS (PR-5 / Direction D) remains gated on empirical PR-4 drift data collected across real multi-session and linked-worktree runs.

### Rollback Procedure

1. **Artifact:** downgrade to `v5.3.1` from GitHub Releases (`dfs-cli-windows-amd64.exe` / `dfs-cli-linux-amd64` with `SHA256SUMS`).
2. **Data:** `module_dir` in `dfs-impact-baseline.json` uses `omitempty` and is ignored cleanly by `v5.3.1` (multi-module repos simply fall back to full runs on `v5.3.1`).
3. **Schema:** `dfs-state.json` remains `schema_version: "1"` unchanged; `dfs-impact-baseline.json` remains `schema: 1` with env policy domain `v3`.
4. **Config / Channel:** `.dfs.toml` schema is unchanged; Git hook overlay remains `dfs-overlay-hook-version: 4`.

## v5.3.1 (2026-12-29)

### Fixed

- **Runtime-only nested `package.json` admission & commented `inspect --toml` templates (#136, #140):** `testplan.Discover` now marks bounded, valid nested `package.json` subdirectories with no `test`/`pretest`/`posttest` scripts, no workspaces, no known JS/TS test runner dependencies, and no test files/`__tests__` as `RuntimeOnly`, ignoring them for auto-admission blocking (failing closed on symlinks, malformed JSON, or scan-limit hits). When `dfs-cli inspect --toml` declines auto-inference on a valid repository without an existing `.dfs.toml`, it now prints a valid commented-only `.dfs.toml` template (including detected candidates, safe defaults, and commented `[tests.scopes]` rules for multi-module layouts) to stdout while keeping exit `1` and the 2-line `[BLOCK]`/`[NEXT]` diagnostic on stderr.
- **High-SNR `receipt` `CLI notices` and `check --mode ci` output (#138, #140):** terminal `dfs-cli receipt` now filters `CLI notices` to the current CLI version and last 7 days (`inspect --events` retains full bounded history; `--markdown` unchanged); `unmatched_diff_runner` ignores untracked local cache/db artifacts (`*.db*`, `*.sqlite*`, `*.log`, `.dfs/`, etc.) while preserving warnings for tracked edits and untracked source files; whole-tree `check --mode ci` hygiene audits show individual `[BLOAT-WARN]` lines only for changed files and collapse unchanged tracked files into 1 summary line; full `check --mode ci` omits irrelevant `structure: no Python modules found` `[SKIP]` lines (`--only structure` preserves `[SKIP]`).
- **RFC3339 `updated_at` in `handoff rotate` (#139, #140):** `dfs-cli handoff rotate` now writes `updated_at` automatically in `.dfs/handoff.md` frontmatter, stdout, and `--json` output while keeping `handoff verify` backward-compatible with legacy handoffs.

### Known Limitations

- Issue `#137`: explicit multi-module Go `[tests.scopes]` (`go -C <module> test ./...`) is now templated by `inspect --toml` and verified by E2E to sign a Stop receipt without running the root module, while automatic zero-config multi-module Go impact selection remains open for separate design/ADR.
- Cross-worktree shared immutable CAS (PR-5 / Direction D) remains gated on empirical PR-4 drift data collected across real multi-session and linked-worktree runs.

### Rollback Procedure

1. **Artifact:** downgrade to `v5.3.0` from GitHub Releases (`dfs-cli-windows-amd64.exe` / `dfs-cli-linux-amd64` with `SHA256SUMS`).
2. **Data:** `dfs-cli-events.jsonl` schema and bounds are unchanged; `v5.3.0` safely reads `.dfs/handoff.md` files containing `updated_at`.
3. **Schema:** `dfs-state.json` remains `schema_version: "1"` unchanged; `dfs-impact-baseline.json` env policy domain remains `v3`.
4. **Config / Channel:** `.dfs.toml` schema is unchanged; Git hook overlay remains `dfs-overlay-hook-version: 4`.

## v5.3.0 (2026-12-29)

### Added

- **ADR-0008 default auto-impact and trusted incremental verification contract (#131):** recorded the approved P0 architecture decision amending ADR-0006/0007 opt-in defaults for unambiguous single-root repositories, locking Q1 (mixed/nested fail-closed block), Q2 (Auto-Suspect guard), bounded run observability, hot-path spawn deduplication, Windows env key-case normalization (v3), and gated cross-worktree CAS boundaries.
- **Default zero-config auto-admission, mixed/nested honesty, and Auto-Suspect guard (#132):** bare `dfs-cli run` now auto-enables Tier 1 full-tree LRU caching and Tier 2 anchored impact selection on unambiguous single-root Go, Python (`pytest`), Vitest (`>= 3.0`), and Jest repositories (`[tests.impact].mode = "auto" | "on" | "off"`, retaining explicit `enabled = false` / `mode = "off"` opt-out and rejecting contradictory combinations). Unconfigured repositories with multiple root ecosystems (including `Cargo.toml`, `build.gradle*`, `settings.gradle*`, `pom.xml`, `*.sln`, `*.csproj`) or uncovered nested projects fail closed (exit `1`) instead of signing fake `all` (exempting pure multi-module Go and explicit `[tests].command`). In auto mode (`!Reviewed`), production edits automatically force-include non-cacheable test units importing `os/exec` (Go `DirectTestExec`), `subprocess`/`os.system`/`os.popen` (Python `SubprocessRisk`), or matching `e2e`/`integration` paths (falling back full past `max_affected_ratio = 0.6`). First-time cold baseline creation is silent (no `[NOTE]` or `impact_fallback`), and `unmatched_diff_runner` / `output_snr_fallback` now run consistently across all three full-run helpers.
- **Independent bounded run observability (`dfs-run-stats.json` and `dfs-cli inspect --stats`, #133):** added `<git-dir>/dfs-run-stats.json` (Schema v1, hard cap `64 KiB`, atomic replace, 32-entry `recent` ring, cumulative counters, 9 strategy fields, 13 whitelisted `fallback_counts` keys, `phase_ms` for `git_hash`/`probe`/`select`/`exec`, and planned/executed/reused unit totals) with strict privacy (zero env names/values, source snippets, raw argv, or file paths) and complete isolation from `dfs-cli-events.jsonl` so routine runs never evict anomalies. Added strictly read-only `dfs-cli inspect --stats` (works even when `.dfs.toml` fails to parse, omitted from `receipt --markdown`).
- **7-category leak-free environment drift diagnostics (#134):** partitioned normalized environment entries into 7 fixed public categories (`agent_harness`, `ci`, `locale`, `os_system`, `other`, `shell_terminal`, `toolchain`) stored as `env_category_hashes` (`omitempty`) in `dfs-impact-baseline.json` and surfaced only changed category names (<= 200 B, no `/`) on mismatch diagnostics without logging env names or values.

### Changed

- **Windows full-mode environment key-case normalization and policy domain `v3` (#134):** canonicalized environment variable keys to uppercase under Windows `full` mode while preserving values byte-exact and hidden `=X:` drive-directory prefixes (Linux/macOS remain case-sensitive), and bumped Go/Node/Python env policy domains to `dfs-cli-{go,node,python}-env-policy-v3` while keeping the default 100% full-env policy (`#115`).
- **Hot-path Git/Go spawn deduplication (#135):** added `git.WorktreeSnapshotSession` (scoped to one `Run()`, preserving all `internal/git/tree_test.go` invariants, falling back to full `WorktreeTreeHashForRoot` on any real-index change or failure, and reusing `stagedSet` for manifest visibility), threaded a single `git.ResolveRepoContext` through `run_context.go`, short-circuited same-tree diffs in `scope.go`, and added a bounded (1 MiB) read-only `go.mod` `replace` scanner skipping `go mod edit -json` when no `replace` directive exists. Measured on Windows (single-module Go fixture, 5 warm same-tree runs): `auto-go` wall median `1663.4ms → 840.1ms` (`-49.5%`, `inspect --stats` total `1536ms → 711ms`, `git_hash` `925ms → 496ms`, `probe` `222ms → 68ms`); `reuse-full-go` wall median `1553.8ms → 871.7ms` (`-43.9%`).

### Known Limitations

- Cross-worktree shared immutable CAS (PR-5 / Direction D) remains gated on empirical PR-4 drift data collected across real multi-session and linked-worktree runs; each worktree continues to isolate baselines, caches, locks, pending markers, and receipts.
- Heavy-test tiering (P1), historical-duration LPT/DAG scheduling (P2), Node monorepo `workspaces` auto-impact, and Go function-level selection remain deferred.
- Because `v5.3.0` bumps env policy domains to `v3`, existing `v5.2.x` baselines and cache entries cleanly miss and rebuild once on the first run.

### Rollback Procedure

1. **Artifact:** downgrade to `v5.2.2` from GitHub Releases (`dfs-cli-windows-amd64.exe` / `dfs-cli-linux-amd64` with `SHA256SUMS`).
2. **Data:** `dfs-run-stats.json` is optional and safely ignored by `v5.2.2`; `v5.2.2` safely misses `v3` `dfs-impact-baseline.json` fingerprints and rebuilds its own `v2` baseline cleanly.
3. **Schema:** `dfs-state.json` remains `schema_version: "1"` unchanged; `omitempty` extensions in `dfs-impact-baseline.json` (`subprocess_risk`, `direct_test_exec`, `env_category_hashes`) are ignored cleanly by `v5.2.2`.
4. **Config / Channel:** remove `[tests.impact].mode` from `.dfs.toml` if configured before downgrading to `v5.2.2`; Git hook overlay remains `dfs-overlay-hook-version: 4`.

## v5.2.2 (2026-12-29)

### Fixed

- **Leak-free impact baseline fingerprint change diagnostics (#128):** added component-hash `FingerprintParts` and `DescribeFingerprintChange` across Go, Node, and Python adapters while preserving ADR-0006/0007 default full-env hashing and `schema_version: "1"` `omitempty` compatibility; fixed missing Node `CLIEventImpactFallback` parity.
- **Linked-worktree overlay and forwarded hook resolution (#129, #130):** bumped `pre-commit-overlay.sh` to `dfs-overlay-hook-version: 4` with `classifyHookTarget` storing repo-internal upstream hooks as `UPSTREAM_HOOK_REL` resolved dynamically via `git rev-parse --show-toplevel` (external hooks remain absolute); updated all 7 forwarded hooks in `mirrorExtraHooks()` to resolve `REPO_TOP` at runtime with `-x` / `exec sh` fallback for non-executable hooks on Unix; switched `applyGitConfig()` to `git.GitPath` for `info/exclude` and `info/attributes`; and added non-blocking `diagnoseOverlayHook` in `check --mode pre-commit` to log `hook_upstream_anomaly` on missing or legacy cross-worktree hooks.
- **Deduplicated linked-worktree `receipt` identifier (#129, #130):** `worktreeID` no longer emits `<name>/<name>` when a linked worktree's checkout directory and Git dir share the same basename (case-insensitive on Windows).
- **Linked-worktree `info/attributes` lookup in `pre-commit` hygiene (#129, #130):** `readAttributeLines` in `internal/check/hygiene_audit.go` now resolves `info/attributes` via `git.GitPath` instead of literal `.git/info/attributes`, preventing false `[EOL_PIN]` blocks inside secondary linked worktrees.

### Changed

- **Single-writer receipt provenance (`runner`, `command`, mandatory `source`, #129, #130):** extended `dfs-state.json` (`schema_version: "1"`, `omitempty`) with `runner` and `command`, replaced legacy `recordPass()` / `recordPassWithProvenance()` with a single fail-closed `recordPassEvidence()` across all 6 receipt-issuing paths, surfaced `runner=<runner>` in `verified:` / `reused:` stdout lines, and emitted non-blocking `receipt_degraded` on `check --mode stop` when passing on a legacy receipt missing `source` or `command`.
- **Agent-First high-SNR outputs (#129, #130):** compacted `dfs-cli receipt` text output to 5–6 key-value lines (0 `unknown` on fresh receipts, removed duplicated disclaimers and hardcoded external product name `Flow`, collapsed terminal `CLI notices` to 1 line pointing to `dfs-cli inspect --events`); updated `receipt --markdown` to add `runner` and remove `Flow` while omitting raw argv and notices; compressed non-verbose passing Go output into a single `go: <ok>/<total> ok (<cached> cached, <ran> ran[, <no-tests> no-tests])` line; suppressed per-shard `[RUN] shard passed` spam in non-TTY `resume` pipes and capped `ShardSummary` to 5 items; and added `unmatched_diff_runner` guidance/telemetry for bare full runs whose changed files have zero language overlap with the executed runner (still fail-closed, never skipping tests).
- **Expanded bounded local anomaly events log (`dfs-cli-events.jsonl`, #129, #130):** raised caps from `20 / 16 KiB` to `50 / 32 KiB`, added normalized `severity` (`warn`/`error`), and added `hook_upstream_anomaly`, `receipt_degraded`, `unmatched_diff_runner`, and `output_snr_fallback`.

### Known Limitations

- Zero-config polyglot repositories remain fail-closed: `dfs-cli` does not auto-skip Go tests when `.dfs.toml` is absent (it reports `runner=go`, logs `unmatched_diff_runner`, and emits a 1-line `[NOTE]` pointing to `dfs-cli inspect --toml` or `[tests.impact]` / `[tests.scopes]`).
- Upstream `pre-commit` hooks cannot sign or bypass `dfs-cli` Stop receipts.
- Automatic Node monorepo `workspaces` impact selection remains deferred per `docs/specs/2026-12-26-node-monorepo-workspaces-research.md`.

### Rollback Procedure

1. **Artifact:** downgrade to `v5.2.1` from GitHub Releases (`dfs-cli-windows-amd64.exe` / `dfs-cli-linux-amd64` with `SHA256SUMS`).
2. **Data:** `dfs-cli-events.jsonl` remains forward- and backward-compatible (`severity` is optional; older binaries ignore extra JSONL entries or unknown event kinds safely).
3. **Schema:** `dfs-state.json` remains `schema_version: "1"` with `omitempty` extensions (`runner`, `command`); `v5.2.1` ignores unknown JSON fields cleanly.
4. **Config / Channel:** `.dfs.toml` schema is unchanged; if rolling back after running `v5.2.2`'s `dfs-cli install`, re-run `v5.2.1`'s `dfs-cli install` to restore `dfs-overlay-hook-version: 3` hooks.

## v5.2.1 (2026-12-26)

### Changed

- **Hot-path Git subprocess deduplication (`stop`, `pre-commit`, `receipt`, `--require-acceptance`, #127):** added `git.ResolveRepoContext`, `git.AddedLinesWithEntries`, and `git.WorktreeTreeHashForRoot` to collapse repeated `rev-parse` and `status` invocations; shared a single `stagedSnapshot` (`git diff --cached` + `git cat-file --batch`) across `pre-commit` leak and hygiene checks; and skipped redundant `diff` / tree-hash spawns in `check --mode stop` when the filtered status is already empty (`BasisClean`, preserving `FailCount` reset and receipt-lock invariants). Verified on Windows (`git 2.56.0`, 314 tracked files, 15 warm runs): clean `stop` `11 → 2` spawns (p50 `991.1ms → 153.8ms`, `-84.5%`), dirty `stop` `11 → 8` (`1033.7ms → 777.5ms`), `pre-commit` `9 → 5` (`630.5ms → 334.6ms`, `-46.9%`), `receipt` `9 → 6` (`784.2ms → 559.0ms`, `-28.7%`).

### Fixed

- **Fail-closed guard for `pnpm-workspace.yaml` and monorepo/nested Node shared configs (#126):** `DetectNodeRunner` now marks repositories with a root `pnpm-workspace.yaml` as ambiguous (matching `package.json.workspaces`) so pnpm monorepos cannot silently enter single-package Node impact selection; `NodeSharedPaths` now covers `pnpm-workspace.yaml`, `turbo.json`, `nx.json`, `lerna.json`, and nested `**/package.json`, `**/tsconfig*.json`, `**/jsconfig.json`, `**/vitest.config.*`, `**/vitest.workspace.*`, `**/vite.config.*`, `**/jest.config.*`, `**/jest.setup.*`, and `**/babel.config.*` (single source shared with `nodeImpactFingerprint`). Research brief persisted at `docs/specs/2026-12-26-node-monorepo-workspaces-research.md`.

### Known Limitations

- Automatic Node monorepo `workspaces` impact selection remains deferred per `docs/specs/2026-12-26-node-monorepo-workspaces-research.md`; monorepos should continue using reviewed whole-repository commands or `[tests.scopes]`.
- `govulncheck` was not installed on the local Windows release host (`go.mod` and `go.sum` are unchanged since `v5.0.1`).

### Rollback Procedure

1. **Artifact:** downgrade to `v5.2.0` from GitHub Releases (`dfs-cli-windows-amd64.exe` / `dfs-cli-linux-amd64` with `SHA256SUMS`).
2. **Data:** N/A — `v5.2.1` introduces no new `<git-dir>/` runtime files or state format changes.
3. **Schema:** N/A — no external or database schema migrations; `dfs-state.json` is unchanged.
4. **Config / Channel:** N/A — `.dfs.toml` schema is unchanged; note that pnpm monorepos declaring `pnpm-workspace.yaml` without `package.json.workspaces` are now fail-closed as ambiguous on `v5.2.1`.

## v5.2.0 (2026-12-25)

### Added

- **Cross-language `--filter <pattern>` for targeted `dfs-cli run` (#122, #125):** maps `--filter` safely to `go test -run`, `pytest -k`, `vitest`/`jest -t`, and `node --test --test-name-pattern` (including unambiguous `npm`/`pnpm`/`yarn test` scripts via `DetectNodeRunner`). Always stays `targeted` (`RecordReceipt = false`, even with `./...`), bypasses scopes/impact/reuse/resume/`fast_command`, rejects flag-like patterns and duplicate/unsupported commands fail-closed, preserves `#103` failure invalidation and `#104` zero-test blocking, and guides mistaken `-run`/`-k`/`-t` flags to `--filter <pattern>`.
- **Python `pytest` static-graph impact selection and cache (ADR-0007 Phase 2, #123):** adds static-graph impact selection via the approved `grove` Python AST parser with ancestor `conftest.py` BFS tracking and fail-closed fallback on dynamic imports, syntax errors, or unowned `.py` files; stdlib `encoding/xml` JUnit XML positive per-file evidence (blocking missing XML, exit 5, and skipped-only runs); `dfs-cli-python-env-policy-v2` environment fingerprinting (`PYTHONPATH`, `VIRTUAL_ENV`, and Python toolchain/env keys); full-tree LRU and input-bound `UnitProof` caching (`always_run` and `last_failed_units` bypass full-cache hits); and cross-platform stubbed E2E contract tests.

### Changed

- **Clarified lock-conflict `[NEXT]` guidance on targeted runs (#122, #125):** preserves per-worktree `dfs-state.lock` serialization (`#103`/`#117` fail-closed invalidation) and points concurrent diagnostic attempts to native test commands or separate worktrees.
- **TTY/non-TTY split heartbeats, structured Go progress, and post-exit pipe-leak guard (#122, #124):** non-TTY stderr (agent harnesses and CI) now sends ultra-sparse keepalives (`60s`, then every `120s`) while interrupting immediately on first failure (throttled `>= 10s` per distinct failure), real stall (`>= 60s`), `MainExited` post-exit phase, or withheld output; interactive TTY keeps `10s -> 30s -> 60s` backoff without resetting on routine progress. Go `go test -json` previews track absolute `done`/`active`/`failed` package counts (without falsely claiming completion during sequential package gaps) and suppress misleading `heartbeat_stalled` telemetry once `MainExited` is true. `process.Request.PostExitWaitDelay` (default `5s` in `run`, `0` at the low-level `process` boundary) reclaims descendants holding stdout/stderr open after main process exit and fails closed with `cleanup_incomplete`.
- **Replaced slow PowerShell Python impact test stubs with compiled `tests/enginestub` (#125):** eliminates Windows CI cold-start timeouts during `--version` probes without changing production timeout semantics.

### Documentation

- Added heartbeat and process-exit primary-source research brief (`docs/specs/2026-12-25-run-heartbeat-and-process-exit-research.md`), recorded four durable verification rules in `AGENTS.md`, and updated [FEATURES.md](FEATURES.md) for released Python `pytest` impact execution, `--filter`, and split heartbeats (#124, #125).

### Known Limitations

- Go function-level selection and Node monorepo `workspaces` impact selection are not implemented in `v5.2.0`.
- `--filter <pattern>` is strictly targeted (`RecordReceipt = false`, even with `./...`) and rejects opaque custom commands, unmapped Node scripts, or flag-like patterns fail-closed.
- Python `pytest` impact selection requires canonical `pytest` / `python -m pytest` commands, static AST-analyzable imports (falling back to full on dynamic imports, syntax errors, or unowned `.py` files), and positive JUnit XML test evidence; CI contract tests run against deterministic local stubs.
- `govulncheck` was not installed on the local Windows release host (`go.mod` and `go.sum` are unchanged since `v5.0.1`).

### Rollback Procedure

1. **Artifact:** downgrade to the previous `v5.1.0` release binary from GitHub Releases (`dfs-cli-windows-amd64.exe` / `dfs-cli-linux-amd64` with `SHA256SUMS`).
2. **Data:** delete `<git-dir>/dfs-impact-baseline.json` and `<git-dir>/dfs-unit-cache.json` if a Python `pytest` impact baseline was written, then run `dfs-cli run --fresh` to regenerate a clean `v5.1.0` receipt.
3. **Schema:** N/A for database/external schemas (no external schema migrations; `dfs-state.json` and `dfs-cli-events.jsonl` remain additive and backward-compatible with `v5.1.0`).
4. **Config / Channel:** if `.dfs.toml` sets `adapter = "pytest"`, switch back to `adapter = "auto"` or disable `[tests.impact]` before downgrading to `v5.1.0` (which does not execute Python `pytest` impact selection).

## v5.1.0 (2026-12-25)

### Added

- **Go package-level impact execution and bounded local cache (`[tests.impact]`, `[tests.cache]`, ADR-0006, #110):** static scopes remain separate; execution uses the last verified full baseline and reports selected scope and recorded provenance rather than claiming `all`. Review non-import triggers and always-run packages; unsupported or uncertain plans fall back to full execution. Default full-cache capacity is 8, maximum 32.
- **CLI repository impact policy (#111, #112):** enables `[tests.impact]` and `[tests.cache]` for this repository, including an explicit non-cacheable E2E dependency on `cmd/**` and `internal/**`. CI still executes the full Go suite independently.
- **Vitest and Jest impact selection and full-tree cache (ADR-0007 Phase 1, #120):** adds optional `adapter = "auto" | "go" | "vitest" | "jest" | "pytest"` and neutral `targets` on triggers, unified Node runner detection shared between `inspect` and `run`, `vitest/node` `createVitest` → `getRelevantTestSpecifications()` (`>= 3.0`) and `jest --listTests --json --findRelatedTests` discovery (blocking `--changed`/`--onlyChanged` and unallowlisted scripts), strict JSON positive per-file evidence parsing (accepting Jest `"focused"` only when `failed == 0`), and tiered caching (full-tree LRU enabled for Node; black-box single-file `UnitProof` reuse disabled).
- **L1 diagnostics and bounded CLI friction events (#119):** adds `<git-dir>/dfs-cli-events.jsonl` (max 20 entries, 16 KiB file, 200 B sanitized detail), config-independent `dfs-cli inspect --events`, active remaining Go package tracking in heartbeat previews, unknown-key version-mismatch hints, terminal `dfs-cli receipt` `CLI notices` (omitted in `--markdown`), and slow-check (`>= 2s`) / stalled-heartbeat (`>= 60s`) events.

### Fixed

- Failed or unsettled ordinary runs retire uncertain impact proofs and require a genuine ordinary full baseline before static scopes can sign again (#113, #117).
- Cacheable explicit trigger targets bind the complete current tree, preventing non-import input changes from reusing stale package results (#114).
- Cache fingerprints include the entire environment by default; only a reviewed explicit environment allowlist can omit keys, and mandatory toolchain/CI keys (including Node/locale keys) are retained (#115, #120).
- On the Go impact/cache path, fresh/full execution does not accept native cached results as newly executed evidence; always-run and previously failed units bypass full-cache hits (#116).
- A failed same-tree re-verification retires contradictory Stop/cache evidence; an interrupted receipt transaction and concurrent writers fail closed until recovery (#103, #106). Independent acceptance and different-tree historical baselines remain separately scoped.
- Live test heartbeats and successful output now use the same known-secret redaction rules as failure logs. Partial lines with possible secret prefixes and unknown redaction state are withheld; raw engine evidence still determines the verdict (#107).
- Failure diagnostics and spilled logs now redact entire recognized PEM private-key blocks before truncation or display. Invalid custom leak patterns withhold captured failure output instead of persisting incompletely redacted logs; failure verdicts remain unchanged (#102).
- Native Go and Node test runs no longer sign receipts on package-only/zero/fully skipped evidence. Go uses native JSON test events without rerunning the suite; native Node requires a spec or TAP positive count, and explicit Jest/Vitest/Mocha zero summaries remain blocked. Old Go resume progress and local full-pass cache keys are rechecked under the stronger evidence contract. Existing explicit opaque checks keep their configured command semantics (#108).

### Documentation

- Streamlined entrypoint documentation and introduced the maintained [FEATURES.md](FEATURES.md) capability catalog alongside ADR-0006/ADR-0007 and CLI observation rules (#109, #118, #119, #120).

### Known Limitations

- Python `pytest` static-graph impact execution (ADR-0007 Phase 2), Go function-level selection, and Node monorepo `workspaces` impact selection are not implemented in `v5.1.0`.
- Default `[tests.cache]` hashes the full process environment; transient env changes cause cache misses unless an explicit reviewed `env_keys` allowlist is configured.
- Node Vitest/Jest CI contract tests run against deterministic local stubs; black-box Node adapters do not perform single-file `UnitProof` caching across runs.
- `govulncheck` was not installed on the local Windows release host (`go.mod` and `go.sum` are unchanged since `v5.0.1`).

### Rollback Procedure

1. **Artifact:** downgrade to the previous `v5.0.1` release binary from GitHub Releases (`dfs-cli-windows-amd64.exe` / `dfs-cli-linux-amd64` with `SHA256SUMS`).
2. **Data:** delete newly added `<git-dir>/` runtime files if downgrading (`dfs-impact-baseline.json`, `dfs-unit-cache.json`, `dfs-scope-invalidated`, `dfs-cli-events.jsonl`, `dfs-run-pending.json`, `dfs-state.lock`) and run `dfs-cli run --fresh` to regenerate a clean `v5.0.1` receipt.
3. **Schema:** N/A for database/external schemas (no external schema migrations; `dfs-state.json` remains additive, though `v5.0.1` does not read `v5.1.0` impact/cache fields).
4. **Config / Channel:** remove `[tests.impact]` and `[tests.cache]` from `.dfs.toml` before running `v5.0.1`, because `v5.0.1` rejects unknown keys under `[tests]`.

## v5.0.1 (2026-12-24)

### Receipt export

- **Read-only test receipt export (`dfs-cli receipt`, #45):** terminal summary and Markdown report of scope (full / scoped / independent acceptance), worktree and tree-match status. Matching last-pass metadata cannot distinguish fresh execution from reuse; provenance is unknown. Historical fields are validated, terminal argv masks obvious absolute paths but is not a secret scanner, and Markdown omits arguments. The viewer runs no tests, modifies no receipt or real index, and does not replace CI or independent acceptance.

### Added

- **State-change-first heartbeat deduplication (#41, #89):** strips ANSI CSI sequences, classifies pytest dot-matrix/percentage progress noise separately from diagnostic lines, emits immediately on state or stalled (`>= 20s` idle) transitions, and backs off repeats (`10s -> 30s -> 60s`).

- **Failure-anchor summary & on-demand run log spill (#41, #100):** preserves buried Go/pytest failure anchors alongside final summary lines within `< 4 KiB`, spills oversized blocked/timeout outputs (`> 40` lines or `> 4 KiB`) to `<git-dir>/dfs-last-run.log` (1 MiB UTF-8-safe cap, secret-redacted via `audit/leak`) with a one-line `[NOTE]` pointer on `stdout`.

- Go-only advisory `inspect --impact` computes native reverse-import candidates from the last full receipt tree, but keeps the full suite mandatory; no graph receipt, test execution, or automatic scoped selection.

- Read-only `inspect [--toml]` reports static Go, pytest and Node runner candidates and reusable native capabilities. An unambiguous root entrypoint can yield a reviewable full-command TOML proposal; existing configuration, mixed/nested or unsupported projects require review. No tests, dependency installs, receipts, automatic scoped selection or writes.

- Hygiene now reports nonblocking source-length advisories above 500 lines by default (configurable), retains the 1000-line hard BLOAT gate, and supports explicitly reviewed per-path/glob hard caps in `data/repo_hygiene.json`.

### Fixed

- Pre-push anti-leak scans now block on failed Git commit enumeration, message or diff reads, malformed or incomplete ref input, and a budget exhausted during the final read. Genuine empty input and ref deletion still pass; incomplete scans no longer report successful verification.

## v5.0.0 (2026-12-24)

### Breaking Changes

- **Single Go binary replaces the Python CLI.** `dfs-cli` is now distributed as native Go binaries for Windows x64 (`dfs-cli-windows-amd64.exe`) and Linux x64 (`dfs-cli-linux-amd64`) with `SHA256SUMS` on GitHub Releases. The Go module lives at the repository root (`go.mod`).
- **Python CLI retired.** Removed `src/`, Python `tests/`, `pyproject.toml`, and `uv.lock`; CI and Release workflows now run on the Go toolchain only. `evals/` (L1/L2) is preserved. Users' Python, Go, and Node project test runtimes continue to be supported as external test engines without requiring Python for `dfs-cli` itself.

### Added

- **Go `check --mode pre-push`:** ported the full pre-push anti-leak scan (batched commit messages, zero-context diffs, parent-tree move exemption, non-blocking stdin pipe handling on Windows/Unix, `--range`, fail-closed `--budget-s`), clearing the final Go `CoverageGaps` entry.
- **Opt-in fail-closed scoped test selection (`[tests.scopes]`):** declare path-to-command rules (and optional `allow_no_tests = true` + `no_test_paths`) in `.dfs.toml`. Changes are diffed from the previous `all`/`scoped:*` receipt tree via `git diff --name-only -z --no-renames`; any unmatched, shared/root, invalid-baseline, `--fresh`, `--acceptance`, or CI case falls back to the full suite with a `[NOTE]` reason. Passing scoped runs record honest `scoped:<names>` / `scoped:docs-only` receipts.
- **Bounded CI concurrency:** `check --mode ci` runs its four read-only audit steps with 2-worker bounded parallelism and deterministic slot-ordered output.
- **Explicit Pi Stop verdict protocol (`dfs-stop/1`):** `--pi-hook` emits structured four-state verdicts (`pass`, `retry`, `blocked`, `unavailable`) so empty/malformed guard outputs never silently pass.
- **Architecture governance:** added `docs/ARCHITECTURE.md` and ADR-0005 documenting the 4-layer DAG, anti-god-file thresholds, and reuse-first ladder.

### Fixed

- Tracked-but-ignored files are now included in worktree tree-hash snapshots (reading the real index read-only into a throwaway snapshot index).
- Deterministic `manualDeadline` test triggers eliminate Windows 200ms startup timeout races in `internal/run` and `internal/process`.

### Rollback to v4.5.0

- Frozen Python `v4.5.0` remains available on GitHub Releases as the rollback target. Standard `.dfs.toml` files, hooks, and schema-v1 receipts are bidirectional.
- **Important:** repositories that enable `[tests.scopes]` must remove that table (and commit `.dfs.toml`) before rolling back, because `v4.5.0` rejects unknown keys under `[tests]`.

## v4.5.0 (2026-12-21)

### Added

- Optional local reuse of the last verified full Go suite, stored as one JSON record per worktree and bound to the effective inputs. Hits are labeled and `run --fresh` bypasses reuse.

### Fixed

- Bare `dfs-cli run` recognizes unambiguous flat pytest repositories with root-level test files and no manifest. It runs the entire pytest suite before signing the receipt. Mixed and unknown layouts still require an explicit command; `--discover` remains read-only.

## v4.4.0 (2026-12-21)

### Added

- Live progress heartbeat: `dfs-cli run` drains child stdout/stderr concurrently in chunks (including partial lines without a trailing newline) and prints a `[RUN] <command> still running (elapsed Ns, last output Ms ago: "<latest output>")` line to stderr every 10 seconds, or `no output yet` before any output, so long suites are no longer silent and a stalled or hanging engine shows its latest output and how long it has been quiet. Short runs keep their existing output; exit codes, tail printing, empty-run detection, receipts, and the `[BLOCK]`/`[NEXT]` contract are unchanged.

- Opt-in shard resume: with `[tests] resume = true`, bare `dfs-cli run` shards pytest suites by test file and Go suites by packages with tests. Passing shards are checkpointed in `<git-dir>/dfs-run-progress.json` keyed by tree hash and effective command; after a timeout the next run skips completed shards and continues, writes the Stop receipt only once every shard is covered, and clears progress. Tree or command changes invalidate progress.

- Soft timeout: `[tests] run_timeout_s` bounds the whole `run` (including shard discovery). On expiry the current child is terminated, completed shard progress is preserved, and stderr reports completed/pending shard lists plus the `[BLOCK]`/`[NEXT]` lines for the next resume run.

### Documentation

- Document that the progress heartbeat does not prevent hard caller timeouts and that agents should raise the shell tool timeout for full suites that may exceed the default.

## v4.3.4 (2026-12-20)

### Fixed

- Full Python structure audits no longer read the root `.dfs/` directory if it is Git-ignored and has no tracked entries. Commit-to-commit audits are unchanged.

- Without a root test manifest or an explicit test command, bare `dfs-cli run` now asks you to configure `[tests].command` immediately. Use `dfs-cli run --discover` for a read-only, bounded manifest scan; scoped Go paths resolve their nearest module without a full-suite receipt.

### Documentation

- Clarify that the Pi adapter's three extra continuations per run are separate from the repository Stop-failure limit; add a native Pi regression for both limits.

## v4.3.3 (2026-12-20)

### Fixed

- **Nested Go modules:** `dfs-cli run <go target>` now resolves the target against its nearest `go.mod` and runs `go -C <module> test ...` for nested modules; `dfs-cli -C <subdir> run <target>` anchors relative targets at that subdirectory; bare `dfs-cli run` discovers nested `go.mod` modules (skipping `vendor`, `testdata`, dependency and hidden directories), runs each module's suite, and writes the `all` receipt only when every module passes. Go's test cache is left untouched. Nested wildcard targets such as `desktop/...` remain targeted passes without a full-suite receipt.
- **Zero-test heuristics:** the generic engine fallback no longer treats `[no test files]` as an empty run when `ok` lines exist, and Go failures with `FAIL` output are not misclassified as empty runs.

## v4.3.2 (2026-12-19)

### Fixed

- **Non-interactive child processes:** `dfs-cli run` and `dfs-cli run --acceptance` now attach child stdin to `DEVNULL`, so spawned commands immediately see EOF instead of hanging on an inherited caller pipe. Repository acceptance commands that require stdin now fail clearly instead of blocking; the README documents both commands as non-interactive.

## v4.3.1 (2026-12-17)

### Fixed

- **Clearer targeted run output:** `dfs-cli run <target>` no longer prints `verified:` when no Stop-gate receipt is written; it prints `targeted pass (no stop-gate receipt)` plus a `[NEXT]` reminder to run bare `dfs-cli run`.
- **Explicit Stop-gate guidance:** `dfs-cli check --mode stop` now instructs running bare `dfs-cli run` (with no target path) to record a receipt before ending the turn.
- **Strict `.dfs.toml` schema validation:** Unknown top-level sections (with an explicit `[run]` → `[tests]` hint) and unknown keys inside `[tests]`, `[gate]`, or `[leak]` now fail closed with `ConfigError` instead of being silently ignored.
- **Auto `PYTHONPATH` for `src/`-layout Python repos:** `dfs-cli run` automatically includes repo `src/` on `PYTHONPATH` for `pytest` runs while preserving explicit `PYTHONPATH` precedence and symmetric `realpath` deduplication.
- **Aligned Pi Stop hook retries:** `pi-stop.ts` now honors `dfs-cli`'s `continue: false` circuit breaker with a `MAX_RETRIES = 3` safety cap instead of hardcoding a single retry.

## v4.3.0 (2026-12-17)

### Added

- **Pi Stop checks:** `dfs-cli install --agent pi` installs a project-local extension for trusted projects. It uses Pi's completion boundary, reuses DFS receipt checks, and requests at most one retry when allowed. The final verdict is reported separately; it does not change Pi's exit code or retract streamed output. Verified with Pi 1.10.0.
- **Explicit repository acceptance:** `dfs-cli run --acceptance` runs the configured command and issues a receipt tied to that command and the worktree tree. Use `dfs-cli check --require-acceptance` to check it; a quick or legacy receipt does not count.
- **Incremental Python structure checks:** `dfs-cli check --mode ci --structure-base REV` blocks new findings relative to a committed base without forcing projects to clear existing debt first.

### Fixed

- Normalize explicit Go file and package targets, including Windows paths. A focused Go run no longer refreshes the general Stop receipt; an explicit repository-wide `./...` run still can.
- Keep pre-push checks from hanging when non-terminal stdin is left open.

## v4.2.3 (2026-12-15)

- Refuse to issue a new test receipt when the Git worktree tree differs before and after a passing test run. This does not isolate test execution.

## v4.2.2 (2026-12-15)

- Wire Claude Code Stop hooks to its JSON protocol: retry recoverable blocks and report exhausted retries without re-entering the loop. Re-run `dfs-cli install --agent claude` to migrate the old project hook. Direct DFS commands keep their 0/1 exit codes.

## v4.2.1 (2026-12-10)

Patch release for two silent regressions that 4.2.0's move to `core.hooksPath` introduced in
`dfs-cli install`, plus the eval-fixture cleanup that followed the release.

### Fixed

- **Adopted hooks are chained again.** A repository whose own pre-commit had been parked as
  `.githooks/pre-commit.adopted` (the 4.1 owned-mode layout) ended up with `upstream=none`
  once the DFS wrapper was removed, so its secret scanners and scope gates stopped running
  while every commit still reported success. `_detect_upstream` now falls back to
  `pre-commit.adopted` and refuses scaffolds tagged `repo-hook-version` / `repo-gate-version`.
- **Non-pre-commit hooks are forwarded.** `core.hooksPath` redirects *every* hook, not only
  pre-commit, so repositories that kept `pre-push` / `commit-msg` / ... in `.githooks/` lost
  them silently. `install` now writes a forwarder for each standard hook it finds there.

### Changed

- `leak/staged.py` and `leak/push.py` docstrings point at `check --mode pre-commit|pre-push`
  instead of the removed `leak-check` command.
- Routing eval fixtures and the tool simulator use `has_receipt` instead of the deleted
  `has_ledger` / `ledger_status` signals, and `TWO_WORD_NAMESPACES` is now `{"handoff"}`, so a
  surviving `dfs-cli ledger|repo|ship ...` reference is reported as an unknown command.

## v4.2.0 (2026-12-10)

Structural slimming pass: the tool is now an invisible checkpoint with four commands and a
binary exit contract. Published under a minor version at the maintainer's request — treat it as
a breaking release and read the migration notes below before upgrading.

### Breaking changes

- **Removed commands**: `ledger *`, `gate`, `verify-stop`, `ship *`, `bench`, `repo *`, and the
  top-level `leak-check`. Use `check --mode pre-commit` (was `leak-check --staged`) and
  `check --mode pre-push` (was `leak-check --push`).
- **Exit codes**: `0/1/2/3` collapsed to `0` (allow) / `1` (block or error), usage errors
  included. Callers that tested `rc == 2` to detect a gate block must switch to `rc != 0`.
- **Runtime state moved**: `.dfs/ledger.json` (worktree, trackable) is gone; receipts now live in
  `<git-dir>/dfs-state.json`. Repos whose `core.hooksPath` still points at the removed
  `.githooks/` proxy will find no hook at all — re-run `dfs-cli install` after upgrading.
- **Removed vendoring**: `data/gates/`, the injected `.githooks/*` proxy, and
  `scripts/check_repo_*.py` copies are gone. Hooks call the `dfs-cli` on `PATH`, so upgrading the
  tool no longer requires re-vendoring scripts into every repository.

### Added

- `dfs-cli run [target]`: locked array-form test template (`shell=False`), path-only targets,
  empty-run rejection (a green run with 0 executed cases is a failure), and a worktree tree-hash
  receipt.
- `dfs-cli check --mode stop|pre-commit|ci`: one progressive gate. `stop` enforces protected paths,
  a diff budget, newly added skip markers, and receipt parity, with a bounded 3-strike stop directive.
- `dfs-cli check --mode pre-push` (optional): the former pre-push anti-leak layer, reachable through
  the same command surface.
- Optional `.dfs.toml` (`[tests]`, `[gate]`, `[leak]`) with zero-config engine detection.
- `[VACUOUS_TEST]` merged into the structure gate (empty `test_*` bodies).
- `<git-dir>/dfs-state.json` receipts via a throwaway `GIT_INDEX_FILE`; per-worktree isolation.

### Changed

- Exit codes collapsed to `0` allow / `1` block, including usage errors.
- Every blocking path prints exactly two lines: `[BLOCK]` cause, `[NEXT]` next action.
- `hygiene` and `structure` are normal package modules; `repo gate`-style script vendoring is gone.
- `install` mounts an overlay `pre-commit` hook that calls `dfs-cli check --mode pre-commit`
  directly and chains existing hooks; it also prints/writes the agent Stop hook.
- `handoff` is decoupled from the ledger: frontmatter carries only `head_sha` and `branch`.
- Hygiene EOL pin is only enforced when the repo actually uses `.githooks`.

### Removed

- `ledger` (init/start/eval-pass/close/pause/resume/status/amend-scope/reset), `gate`, `verify-stop`.
- `ship` (`ddl-lint`, `changelog`) and `bench`.
- `repo` command family (`init`, `doctor`, `emit-ci`, `emit-checks`, `hygiene`, `structure`, `scan`,
  `map-status`) and the top-level `leak-check` command.
- `data/gates/` script forwarding layer, `repo/gates_cli.py`, `_install_owned_gates`, and
  `# repo-gate-version` copy-overwrite logic.
- `.dfs/ledger.json`, the four-step state machine, and the pre-emptive `files_allow` whitelist.

## v4.1.0 (2026-12-08)

Minor release: contract-ledger and gate hardening, plus deterministic end-to-end evaluations.

### Added

- `gate --all` and `eval-pass --all`: verify the union of branch changes against a clean worktree and `branch_gate.tree_hash`, then mark all milestones as passed in one step.
- Wave-namespaced milestone IDs (`M0-1`, `M1-2`, `D1-2`) alongside the flat `M1`/`D1` form, validated consistently across CLI entry points and spec files.
- Deterministic L3 end-to-end evaluation scenarios and harness, with `--keep` retention pruning for old evaluation reports.

### Changed

- `ledger start` now requires a clean worktree and locks an immutable `base_sha`; resetting it requires explicit `--reset-base --reason` and is audited.
- A ledger records its branch and normalized worktree git-dir on start; gate, eval-pass, close, and start hard-fail when the ledger is reused from another worktree or branch instead of silently rebinding.
- All `.dfs` state writes go through a shared atomic UTF-8/LF helper (unique sibling temp file, flush + fsync, `os.replace`, cleanup on failure); gate failure logs are no longer written in place.
- Hook diagnostics are emitted on stderr so stdout stays machine-readable; the owned pre-commit hook enforces staged hygiene.
- Gate failure output now uses a high-signal tail summary, and `ledger close` only advises refreshing a stale handoff via stderr without rewriting it.

### Fixed

- Test git config is isolated from the host, with a regression test for gitignore scope.

### Commits

`1dab0f8`, `24ae06f`, `c5b5842`, `bbcfb62`, `47a0ccd`, `b7e6195`
