# Project Guidelines

`dfs-cli` is a lightweight progressive gate for AI coding agents. Keep the interface small:
`run`, `check`, `handoff`, `install`.

## Verification
- `pytest -q` for the test suite.
- `python -m dfs_cli check --mode ci` (with `PYTHONPATH=src` for an uninstalled checkout)
  for the full hygiene / structure / repo-map / leak audit.
- Keep shell scripts and Git hooks normalized to LF line endings, no BOM.

## Invariants
- Exit codes are binary: `0` allow, `1` block. Never introduce a third code.
- Every blocking path prints exactly two agent-facing lines: `[BLOCK]` cause, `[NEXT]` action.
- Runtime state lives in `<git-dir>/dfs-state.json`; never write receipts into the worktree.
- No third-party runtime dependencies; stdlib only (config via `tomllib`).
- Never vendor gate scripts into a target repository; hooks call `dfs-cli` from `PATH`.
