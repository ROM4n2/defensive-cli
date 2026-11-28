# dfs-cli (v4.0.0)

Zero-dependency Python 3.11+ CLI implementing the DFS v4.0 deterministic command contract:

- **Ledger & Execution Gates**: `dfs-cli ledger init|start|amend-scope|eval-pass|pause|resume|status|reset`, `dfs-cli gate --milestone <id>`, `dfs-cli verify-stop [--ci]`
- **Repository Governance**: `dfs-cli repo init|doctor|emit-ci|emit-checks|hygiene|structure|scan|map-status`
- **Anti-Leak Engine**: `dfs-cli leak-check --staged|--push`
- **High-Risk Delivery**: `dfs-cli ship ddl-lint|changelog`
- **Profiling & Benchmarks**: `dfs-cli bench`
- **Session Handoff**: `dfs-cli handoff rotate|verify`

## Strict Exit-Code Contract

- `0`: Clean pass / succeeded
- `1`: Deterministic violation, gate failure, stale map, critical DDL hazard, or audit gap
- `2`: Environment error, invalid arguments, corrupt/missing config or ledger, or `verify-stop` block
- `3`: Hard mechanical escalation trigger (`dfs-cli gate --milestone <id>` when `rework_count >= rework_limit`)

## Local Installation (Editable on PATH)

```bash
uv tool install --editable d:/Code/dfs-cli
dfs-cli --help
```
