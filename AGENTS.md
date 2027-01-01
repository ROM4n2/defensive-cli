# Project Guidelines

`dfs-cli` is a lightweight progressive gate for AI coding agents. Keep the interface small:
`run`, `check`, `handoff`, `install`, `receipt`, and read-only `inspect`.
See [FEATURES.md](FEATURES.md) for the maintained user-facing capability catalog.
Update it with changes to visible behavior or limits; record release history in [CHANGELOG.md](CHANGELOG.md).

## Architecture Reading Route (Progressive Disclosure — Read Before Editing)
Before editing Go code, adding files/packages, introducing dependencies, or changing public contracts, follow this route in order:
1. **Structure & Boundaries (Mandatory)**: [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) — 4-layer dependency DAG, package ownership, anti-god-file split thresholds (do NOT append new features to files >= 450 LOC), extension interfaces, and Reuse-First ladder.
2. **Decision Records**: [docs/adr/README.md](docs/adr/README.md) — specifically [ADR-0002](docs/adr/0002-go-architecture.md) (monolith layers) and [ADR-0005](docs/adr/0005-next-wave-scoped-testing-concurrency-and-reuse.md) (pre-push, `#39` scoped run, `#43` concurrency, modularization & reuse).
3. **Mechanical Gate**: `go test -count=1 ./tests/architecture` enforces layer rules and package classification on every change.

## Repo-Specific Engineering Rules
- Preserve capabilities and gate, receipt, and hook contracts—never copy known defects for parity. Record intentional differences with a reproducer, user impact, and regression test; get approval before changing a public contract or gate rule.
- **Agent-First Output & TTY Split**: Non-TTY pipes persist lines into LLM context and truncation windows. Keep routine non-TTY progress silent/ultra-sparse, interrupt only on high-signal anomalies (first failure, real stall, phase anomaly), keep success brief, distinguish verified scope, and report root cause + one actionable next step.
- **Cross-Variant Regression Matrix**: Shared feedback, redaction, or gate rules need regression tests for every governed engine and output mode (e.g., Go/pytest/Node, TTY/non-TTY), not only the triggering variant.
- **Back-Trace Safety Invariants**: Before removing locks, adding caching, or taking latency shortcuts, grep existing E2E/regression guards (e.g., `#103`/`#117` fail-closed invalidation); never trade receipt or gate integrity for convenience.

## Verification
- During iteration, use `dfs-cli run ./internal/<package>` or the narrowest native Go test for feedback.
  A targeted run does not update the Stop receipt.
- At handoff, run bare `dfs-cli run` once for the actual worktree. The checked-in `.dfs.toml`
  selects changed package-local test files or approved prose-only edits from the last verified receipt.
  First run, production/shared/unknown changes and missing baselines fall back to the full suite.
  Do not widen scope rules to make a gate pass; update them only in a reviewed change.
- Full validation for architectural/feature changes and before release (CI remains full):
- `go vet ./...` and `go vet -tags pi_e2e ./...`
- `go test -count=1 ./tests/architecture`
- `go test -count=1 ./...`
- `dfs-cli check --mode ci` (built from `go build ./cmd/dfs-cli`) for the full hygiene / structure / repo-map / leak audit.
- Keep shell scripts and Git hooks normalized to LF line endings, no BOM.

## Invariants
- Exit codes are binary: `0` allow, `1` block. Never introduce a third code.
- Every blocking path prints exactly two agent-facing lines: `[BLOCK]` cause, `[NEXT]` action.
- Runtime state lives in `<git-dir>/dfs-state.json`; never write receipts into the worktree.
- No third-party runtime dependencies beyond the approved Go exceptions in
  [ADR-0003](docs/adr/0003-go-dependency-waiver.md) (`go-toml/v2` for `.dfs.toml`) and
  [ADR-0004](docs/adr/0004-python-parser-dependency-waiver.md) (Grove + `x/text` for Python structure audit).
- Never vendor gate scripts into a target repository; hooks call `dfs-cli` from `PATH`.

## CLI Observation (4 Triggers)
Watch for local `dfs-cli` friction without derailing the active task or weakening gates:
1. **Unknown config key / version mismatch**: Check `dfs-cli --version` and inspect `[NEXT]` before editing `.dfs.toml`.
2. **Unexpected fallback or discarded state**: Review `CLI notices` in terminal `dfs-cli receipt` (never in `--markdown`).
3. **Slow check or stalled heartbeat**: Inspect active remaining packages in `[RUN]` lines and check `dfs-cli inspect --events`.
4. **Incomplete cleanup or corrupt local telemetry**: Run `dfs-cli inspect --events` (works even if `.dfs.toml` fails to parse) and report reproducible CLI bugs separately after finishing the current step.
