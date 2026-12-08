# Changelog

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
