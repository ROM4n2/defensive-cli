# DFS Harness Checks

Zero-dependency (Python 3 stdlib only) evaluation suite for:
- **L1 (`static_budget`)**: Token budget (`approx_tokens`), versioned skill inventory, hygiene and CLI command coverage.
- **L2 (`api_tool_sim` + `routing_grader`)**: Single-hop DFS skill routing via OpenAI-compatible Chat Completions tool calling (`load_skill`).

CLI end-to-end and former L3 scenarios now run as Go tests against the built `dfs-cli`
binary in [`tests/e2e`](../tests/e2e) (`go test ./tests/e2e`), covering real
Git hooks, independent checkout, stale-receipt rejection, and the five L3 scenarios.
Python `tests/e2e_cli.py` and `evals/l3/` are retired; L1/L2 remain here and do not
import L3. None of these suites measure agent task delivery; do not treat their pass
counts as an agent score.

## Skills versions

The default v5 profile uses nine skills, 40 historical cases and `baseline.json`.
Use `--skills-version 6` for seven skills, 30 Chinese cases in `cases/routing_v6.jsonl`
and a separate `baseline_v6.json`. No v6 scores ship with the cases.
Choose the profile explicitly for candidates whose release metadata has not yet changed.
L1 uses the repository command catalog in `FEATURES.md` when no repository
`CLI-CONTRACT.md` exists. Use `--contract-file` to supply an explicit contract.

```bash
python -m unittest evals.test_versions
python evals/run_eval.py --skills-version 6 --skills-dir ../dfs-skills --entry-file path/to/global-rules.md --dry-run
```

Use a sanitized entry file that represents the intended host. Dry runs print sample
prompts and validate inputs offline. They do not establish actual model routing.
The simulator supplies descriptions even if a host initially shows only names.
Tagged baselines require the same profile and case content. Untagged historical
scores apply only to the original full v5 suite. Use separate paths for subsets.

## Environment Variables (L2 Live Runs)

| Variable | Default | Purpose |
|---|---|---|
| `DFS_EVAL_API_KEY` | fallback `DEEPSEEK_API_KEY` | Bearer token (never hardcoded or logged) |
| `DFS_EVAL_BASE_URL` | `https://api.deepseek.com/v1` | OpenAI-compatible API base URL |
| `DFS_EVAL_MODEL` | `deepseek-flash` | Target model name |

## Commands

```bash
# L1 static & token budget gate (offline)
python evals/run_eval.py --level l1

# Go real-binary CLI and L3 contract scenarios (replaces retired Python L3)
go test ./tests/e2e

# L2 offline dry-run (0 network calls; validates schema & prints sample payloads)
python evals/run_eval.py --level l2 --dry-run

# L2 live run (single trial, temp=0.0)
python evals/run_eval.py --level l2

# L2 multi-trial consistency check (pass^3, temp=0.2) + save baseline
python evals/run_eval.py --level l2 --trials 3 --save-baseline

# L2 regression check against saved baseline
python evals/run_eval.py --level l2 --compare-baseline

# Targeted rerun by category or case ID
python evals/run_eval.py --level l2 --category compound
python evals/run_eval.py --level l2 --case-id cmp-01
```

Timestamped JSON and Markdown reports are written to `evals/reports/` (gitignored).
