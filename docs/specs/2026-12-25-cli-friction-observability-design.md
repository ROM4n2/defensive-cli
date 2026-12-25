# CLI Friction Observability & Self-Diagnostics Design

> **Status**: Implementing (`feat/cli-friction-observability`)
> **Decision**: Option A+ (no 7th top-level command; progressive disclosure on existing `receipt` and `inspect` surfaces)
> **Scope**: Workflow rule (`AGENTS.md`), L1 diagnostics (unknown-key version hint + active-package Go heartbeat), L2 bounded `<git-dir>/dfs-cli-events.jsonl` ring buffer with read-only disclosure via terminal `receipt` and config-independent `inspect --events`.

## Goals

1. Make local `dfs-cli` friction visible during ordinary agent sessions without polluting PR/review artifacts.
2. Keep the 6-command surface (`run`, `check`, `handoff`, `install`, `receipt`, `inspect`).
3. Preserve binary exit codes (`0` allow, `1` block), the `[BLOCK]`/`[NEXT]` contract, and zero third-party runtime dependencies.
4. Keep event telemetry strictly best-effort: storage failures or corrupt JSONL lines never alter gate verdicts or receipt settlement.

## Non-Goals

- Adding a 7th top-level command.
- Exporting local CLI friction events in `dfs-cli receipt --markdown`.
- Sending telemetry over the network or writing runtime state into the worktree.
- Weakening `.dfs.toml` unknown-key validation (unknown keys remain exit `1`).

## Design

### L1 Diagnostics (Immediate, Zero Persistence)

1. **Unknown-Key Version Hint**:
   - `config.ConfigError` carries `UnknownKey bool`.
   - Unknown sections and unknown keys in `.dfs.toml` (`validateSchema`, `decodeScopes`, `decodeScopeRules`, `decodeImpact`, `decodeImpactTriggers`, `decodeCache`) set `UnknownKey: true`.
   - Syntax, type, and value validation errors leave `UnknownKey: false`.
   - `internal/cli/version_hint.go` owns the single `[NEXT]` version-hint formatter using `cli.version` (preserved in `internal/cli/cli.go` for `.github/workflows/release.yml` `-ldflags -X`).
2. **Active-Package Go Heartbeat**:
   - `engine.GoEventLifecycle(line)` extracts `Action`, `Package`, `Test`, and `Output` from valid `go test -json` events (returning `false` for malformed JSON).
   - `run.goPreview` tracks running packages (`running map[string]bool`) from package-level `start` / `pass` / `fail` / `skip` events.
   - When the last output came from a package that has already completed while other packages remain active, preview output switches to `running: <active packages>` instead of repeating the finished package's `ok` line.
   - Malformed or oversized JSON events still fail closed and withhold preview output.

### L2 Bounded Event Ring Buffer (`<git-dir>/dfs-cli-events.jsonl`)

- Single owner in `internal/storage/cli_events.go`:
  - `CLIEventsFileName = "dfs-cli-events.jsonl"`
  - `CLIEventsMaxEntries = 20`
  - `CLIEventsMaxBytes = 16 * 1024`
  - `CLIEventMaxDetailBytes = 200` (UTF-8-safe truncation)
  - Schema: `CLIEvent{Timestamp, Kind, Command, Version, Detail}`
  - Atomic replace via `fsio.AtomicReplace`; corrupt/truncated lines skipped cleanly on read.
- Whitelisted event kinds:
  - `impact_fallback`
  - `corrupt_state_discarded`
  - `cleanup_incomplete`
  - `config_version_mismatch`
  - `slow_check` (threshold `> 2s`)
  - `heartbeat_stalled` (threshold `>= 60s`)
- Ordinary test failures do NOT emit CLI events.
- Application-layer sanitization strips absolute host paths and runs `audit/leak` secret redaction before calling `storage.AppendCLIEvent`.
- Telemetry writes execute synchronously with bounded atomic replace and ignore failures so cancelled contexts or unwritable git-dirs never block teardown or alter verdicts.

### Read-Only Progressive Disclosure

1. **`dfs-cli receipt` (terminal text)**:
   - Byte-for-byte unchanged when zero CLI events exist.
   - Appends a compact `CLI notices (last N): ...` section (at most 5 entries shown, pointing to `dfs-cli inspect --events`) when events exist.
2. **`dfs-cli receipt --markdown`**:
   - Strictly excludes local CLI events even when events exist.
3. **`dfs-cli inspect --events`**:
   - Resolves `gitDir` only; does NOT call `config.Load(root)` so it works even when `.dfs.toml` is broken or uses newer keys.
   - Mutually exclusive with `--toml` and `--impact`.
   - Displays up to 20 redacted events and never mutates the worktree, index, or state files.
