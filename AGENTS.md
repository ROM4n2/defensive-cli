# Project Guidelines

`dfs-cli` is a lightweight progressive gate for AI coding agents. Keep the interface small:
`run`, `check`, `handoff`, `install`.

## Design principles for every agent
- Before changing Go code, read [ADR-0002](docs/adr/0002-go-architecture.md).
  Keep command workflows independent and enforce dependency boundaries with Go tests.
  New packages must have a clear owner. Get an architectural decision before changing
  dependency directions; never weaken a test to admit an unreviewed exception.
- Preserve capabilities, not implementation accidents. The migration ends with one Go CLI,
  Go-owned tests and release tooling, and continued support for users' Python, Go and Node
  projects. A project's test runtime is not a dependency of the CLI itself.
- Preserve workflows, gate decisions, configuration, receipts and hook contracts. Do not
  copy known defects for parity. Record intentional differences with a reproducer, user
  impact and regression test. Get approval before changing a public contract or gate rule;
  keep bug fixes separate from refactors.
- Treat agent attention as a limited resource. Keep success output brief, distinguish the
  scope actually verified, and surface the root cause and one actionable next step on
  failure. Avoid duplicate progress and extra tool calls; never hide a useful diagnostic.
- Measure before optimizing. Compare equivalent workloads, separating CLI overhead from
  Git and test time. Check output volume and retries as well as elapsed time. Remove
  redundant work before adding caches, concurrency or new infrastructure.
- Give each business rule and default one owner. Keep dependencies one-way, separate
  decisions from I/O and rendering, and keep command handlers thin. Do not concentrate
  unrelated responsibilities in one file or a catch-all package. Add abstractions only
  for a concrete variation or test boundary.
- Keep existing integrity checks. Require a concrete failure case and a cost/benefit
  justification for new hashes, cryptography or additional validation passes.
- Verify changed behavior at its boundary, including failure paths. Support performance
  and usability claims with before/after evidence; label unmeasured benefits as hypotheses.

## Verification
- `pytest -q` for the test suite.
- `python -m dfs_cli check --mode ci` (with `PYTHONPATH=src` for an uninstalled checkout)
  for the full hygiene / structure / repo-map / leak audit.
- Keep shell scripts and Git hooks normalized to LF line endings, no BOM.

## Invariants
- Exit codes are binary: `0` allow, `1` block. Never introduce a third code.
- Every blocking path prints exactly two agent-facing lines: `[BLOCK]` cause, `[NEXT]` action.
- Runtime state lives in `<git-dir>/dfs-state.json`; never write receipts into the worktree.
- No third-party runtime dependencies beyond the approved Go exceptions in
  [ADR-0003](docs/adr/0003-go-dependency-waiver.md) (`go-toml/v2` for `.dfs.toml`) and
  [ADR-0004](docs/adr/0004-python-parser-dependency-waiver.md) (Grove + `x/text` for Python structure audit).
  Python config uses `tomllib`.
- Never vendor gate scripts into a target repository; hooks call `dfs-cli` from `PATH`.
