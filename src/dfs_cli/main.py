"""Top-level CLI router implementing the frozen DFS v4.0 command contract."""
from __future__ import annotations

import argparse
import pathlib
import sys

from . import __version__
from .bench.runner import cmd_bench
from .common.report import configure_stdio
from .handoff.commands import cmd_handoff_rotate, cmd_handoff_verify
from .leak.patterns import load_allowlist
from .leak.push import run_push_check
from .leak.staged import run_staged_check
from .ledger.commands import (
    cmd_amend_scope,
    cmd_close,
    cmd_eval_pass,
    cmd_init,
    cmd_pause,
    cmd_reset,
    cmd_resume,
    cmd_start,
    cmd_status,
)
from .ledger.gate import cmd_gate, cmd_verify_stop
from .repo.doctor import cmd_repo_doctor
from .repo.gates_cli import cmd_repo_hygiene, cmd_repo_structure
from .repo.init_cmd import cmd_emit_checks, cmd_emit_ci, cmd_repo_init
from .repo.map_status import cmd_repo_map_status
from .repo.scan import cmd_repo_scan
from .ship.changelog import cmd_changelog
from .ship.ddl_lint import cmd_ddl_lint


def _cmd_leak_check(args: argparse.Namespace) -> int:
    root = pathlib.Path(args.global_cwd).resolve() if getattr(args, "global_cwd", None) else pathlib.Path.cwd()
    allowlist, err = load_allowlist(root, args.allowlist)
    if err or allowlist is None:
        print(f"[ERROR] {err}", file=sys.stderr)
        return 2
    if args.staged:
        return run_staged_check(root, allowlist)
    if args.push:
        return run_push_check(root, allowlist, budget_s=args.budget_s, rev_range=args.range)
    print("[ERROR] leak-check requires --staged or --push.", file=sys.stderr)
    return 2


def _add_ledger_parser(sub: argparse._SubParsersAction[argparse.ArgumentParser]) -> None:
    p = sub.add_parser("ledger", help="Manage .dfs/ledger.json execution state")
    p.add_argument("--workdir", help="Target repository directory")
    lsub = p.add_subparsers(dest="ledger_action", required=True)

    p_init = lsub.add_parser("init", help="Initialize .dfs/ledger.json")
    p_init.add_argument("--workdir", help="Target repository directory")
    p_init.add_argument("--spec-json", help="Path to structural contract JSON")
    p_init.add_argument("--milestones", help="Comma-separated milestone IDs")
    p_init.add_argument("--tasks", help=argparse.SUPPRESS)
    p_init.add_argument("--plan-file", help="Markdown milestone plan file")
    p_init.add_argument("--branch", help="Expected isolated feature branch")
    p_init.add_argument("--gate-cmd", help="Repo-level mechanical gate command")
    p_init.add_argument("--test-cmd", help="Default milestone test command")
    p_init.add_argument("--files-allow", help="Comma-separated file whitelist")
    p_init.add_argument("--risk-tags", help="Comma-separated risk tags")
    p_init.add_argument("--rework-limit", type=int, default=2, help="Escalation rework threshold (default: 2)")
    p_init.add_argument("--eval-required", action=argparse.BooleanOptionalAction, default=True)
    p_init.add_argument("--force", action="store_true", help="Archive existing ledger (even active) and reinitialize")
    p_init.set_defaults(func=cmd_init)

    p_start = lsub.add_parser("start", help="Start a milestone and verify branch isolation")
    p_start.add_argument("--workdir", help="Target repository directory")
    p_start.add_argument("--milestone", required=True, help="Milestone ID")
    p_start.add_argument(
        "--reset-base",
        action="store_true",
        help="Reset milestone base_sha to HEAD (requires clean tree and --reason)",
    )
    p_start.add_argument("--reason", help="Audit reason required with --reset-base")
    p_start.set_defaults(func=cmd_start)

    p_amend = lsub.add_parser("amend-scope", help="Add allowed paths to milestone files_allow")
    p_amend.add_argument("--workdir", help="Target repository directory")
    p_amend.add_argument("--milestone", required=True, help="Milestone ID")
    p_amend.add_argument("--add-files", required=True, help="Comma-separated paths to add")
    p_amend.set_defaults(func=cmd_amend_scope)

    p_eval = lsub.add_parser("eval-pass", help="Record read-only Evaluator verdict")
    p_eval.add_argument("--workdir", help="Target repository directory")
    eval_target = p_eval.add_mutually_exclusive_group(required=True)
    eval_target.add_argument("--milestone", help="Milestone ID")
    eval_target.add_argument("--all", action="store_true", help="Stamp all milestones using clean branch_gate receipt")
    p_eval.add_argument("--verdict", required=True, help="PASS | CLEAN_PASS | REVISE")
    p_eval.add_argument("--commit", help="Commit hash")
    p_eval.set_defaults(func=cmd_eval_pass)

    p_pause = lsub.add_parser("pause", help="Pause active milestone so verify-stop exits cleanly")
    p_pause.add_argument("--workdir", help="Target repository directory")
    p_pause.add_argument("--milestone", help="Milestone ID (defaults to active in_progress milestone)")
    p_pause.add_argument("--reason", help="Short pause reason")
    p_pause.set_defaults(func=cmd_pause)

    p_res = lsub.add_parser("resume", help="Show active or next unpassed milestone")
    p_res.add_argument("--workdir", help="Target repository directory")
    p_res.add_argument("--json", action="store_true")
    p_res.set_defaults(func=cmd_resume)

    p_st = lsub.add_parser("status", help="Show read-only ledger status")
    p_st.add_argument("--workdir", help="Target repository directory")
    p_st.add_argument("--json", action="store_true")
    p_st.set_defaults(func=cmd_status)

    p_cl = lsub.add_parser("close", help="Close and seal completed ledger after review")
    p_cl.add_argument("--workdir", help="Target repository directory")
    p_cl.add_argument("--force", action="store_true", help="Close even if not all milestones passed")
    p_cl.add_argument("--reason", help="Reason recorded when force-closing an incomplete ledger")
    p_cl.set_defaults(func=cmd_close)

    p_rst = lsub.add_parser("reset", help="Delete .dfs/ledger.json")
    p_rst.add_argument("--workdir", help="Target repository directory")
    p_rst.set_defaults(func=cmd_reset)


def _add_repo_parser(sub: argparse._SubParsersAction[argparse.ArgumentParser]) -> None:
    p = sub.add_parser("repo", help="Repository governance, hooks, onboarding, and mechanical gates")
    rsub = p.add_subparsers(dest="repo_action", required=True)

    p_init = rsub.add_parser("init", help="Initialize repository governance (default: overlay)")
    p_init.add_argument("--target", default=".", help="Target repository root")
    p_init.add_argument("--mode", choices=("overlay", "owned", "owner"), default="overlay", help="Governance mode")
    p_init.add_argument("--dry-run", action="store_true", help="Preview changes without writing")
    p_init.add_argument("--no-gates", action="store_true", help="Skip installing standalone scripts in owned mode")
    p_init.add_argument("--adopt", action="store_true", help="Adopt project-owned hook (rename to .adopted and chain)")
    p_init.add_argument("--force-hook", action="store_true", help="Force overwrite existing hook")
    p_init.add_argument("--take-hooks-path", action="store_true", help="Allow repointing custom core.hooksPath")
    p_init.set_defaults(func=cmd_repo_init)

    p_doc = rsub.add_parser("doctor", help="Audit hooks, gates, and optional synthetic secret probe")
    p_doc.add_argument("--target", default=".", help="Target repository root")
    p_doc.add_argument("--mode", choices=("auto", "overlay", "owned", "owner"), default="auto")
    p_doc.add_argument("--verify", action="store_true", help="Run synthetic secret (and adopted hook-chain) probes in scratch repo")
    p_doc.set_defaults(func=cmd_repo_doctor)

    p_ci = rsub.add_parser("emit-ci", help="Print GitHub CI wiring and guard test to stdout")
    p_ci.add_argument("--provider", choices=("github",), default="github")
    p_ci.set_defaults(func=cmd_emit_ci)

    p_chk = rsub.add_parser("emit-checks", help="Print sourceable shell gate checks to stdout")
    p_chk.set_defaults(func=cmd_emit_checks)

    p_hyg = rsub.add_parser("hygiene", help="Run repository hygiene gate")
    p_hyg.add_argument("--root", help="Target repository root")
    p_hyg.add_argument("--staged", action="store_true")
    p_hyg.add_argument("--all", action="store_true")
    p_hyg.add_argument("--no-git", action="store_true")
    p_hyg.add_argument("--emit-baseline", action="store_true")
    p_hyg.add_argument("--ratchet-guard", action="store_true")
    p_hyg.add_argument("--json", action="store_true")
    p_hyg.add_argument("--explain", action="store_true")
    p_hyg.set_defaults(func=cmd_repo_hygiene)

    p_str = rsub.add_parser("structure", help="Run Python AST repository structure gate")
    p_str.add_argument("--root", help="Target repository root")
    p_str.add_argument("--staged", action="store_true")
    p_str.add_argument("--all", action="store_true")
    p_str.add_argument("--emit-baseline", action="store_true")
    p_str.add_argument("--ratchet-guard", action="store_true")
    p_str.add_argument("--json", action="store_true")
    p_str.add_argument("--explain", action="store_true")
    p_str.set_defaults(func=cmd_repo_structure)

    p_scan = rsub.add_parser("scan", help="Run standalone static vacuous-test and host-path scanner")
    p_scan.add_argument("--scan-dir", required=True, help="Directory to scan")
    p_scan.add_argument("--check-defects", action=argparse.BooleanOptionalAction, default=True)
    p_scan.add_argument("--fail-fast", action="store_true")
    p_scan.add_argument("--banned-pattern", default=None)
    p_scan.set_defaults(func=cmd_repo_scan)

    p_map = rsub.add_parser("map-status", help="Check .dfs/repo-map.md staleness vs HEAD")
    p_map.add_argument("--target", default=".", help="Target repository root")
    p_map.add_argument("--max-stale-commits", type=int, default=20)
    p_map.set_defaults(func=cmd_repo_map_status)


def _add_ship_parser(sub: argparse._SubParsersAction[argparse.ArgumentParser]) -> None:
    p = sub.add_parser("ship", help="High-risk delivery utilities (DDL lint and changelog)")
    ssub = p.add_subparsers(dest="ship_action", required=True)

    p_ddl = ssub.add_parser("ddl-lint", help="Static zero-downtime DDL lock-hazard linter")
    p_ddl.add_argument("file", help="Path to migration SQL file")
    p_ddl.add_argument("--dialect", choices=("auto", "mysql", "postgres"), default="auto")
    p_ddl.set_defaults(func=cmd_ddl_lint)

    p_cl = ssub.add_parser("changelog", help="Conventional-commits changelog draft generator")
    p_cl.add_argument("--version", required=True, help="Target SemVer version (e.g. 1.4.0)")
    p_cl.add_argument("--write", action="store_true", help="Write draft into CHANGELOG.md (default: dry-run)")
    p_cl.add_argument("--version-file", default=None, help="Optional SSOT version file to cross-check")
    p_cl.set_defaults(func=cmd_changelog)


def _add_handoff_parser(sub: argparse._SubParsersAction[argparse.ArgumentParser]) -> None:
    p = sub.add_parser("handoff", help="Session handoff rotation and verification")
    hsub = p.add_subparsers(dest="handoff_action", required=True)

    p_rot = hsub.add_parser("rotate", help="Rotate .dfs/handoff.md -> .dfs/handoff.prev.md and print state")
    p_rot.add_argument("--target", default=".", help="Target repository root")
    p_rot.add_argument("--json", action="store_true")
    p_rot.set_defaults(func=cmd_handoff_rotate)

    p_ver = hsub.add_parser("verify", help="Verify .dfs/handoff.md parity and Git exclusion")
    p_ver.add_argument("--target", default=".", help="Target repository root")
    p_ver.set_defaults(func=cmd_handoff_verify)


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(prog="dfs-cli", description="DFS v4.0 deterministic engineering CLI")
    parser.add_argument("--version", action="version", version=f"dfs-cli {__version__}")
    parser.add_argument("-C", dest="global_cwd", default=None, help="Run as if started in this directory")
    sub = parser.add_subparsers(dest="command", required=True)

    _add_ledger_parser(sub)

    p_gate = sub.add_parser("gate", help="Run 0-token milestone gate (exit 3 on escalation)")
    p_gate.add_argument("--workdir", help="Target repository directory")
    gate_target = p_gate.add_mutually_exclusive_group(required=True)
    gate_target.add_argument("--milestone", help="Milestone ID")
    gate_target.add_argument(
        "--all", action="store_true", help="Gate entire branch against union of milestone files_allow"
    )
    p_gate.add_argument("--auto-complete", action="store_true")
    p_gate.set_defaults(func=cmd_gate)

    p_vs = sub.add_parser("verify-stop", help="Zero-token stop-hook verifier")
    p_vs.add_argument("--workdir", help="Target repository directory")
    p_vs.add_argument("--ci", action="store_true", help="Exit 1 instead of 2 on block")
    p_vs.add_argument(
        "--hook-stdin", action="store_true", help="Read stop-hook JSON from stdin with a 0.2s timeout"
    )
    p_vs.set_defaults(func=cmd_verify_stop)

    p_bench = sub.add_parser("bench", help="Multi-language benchmark and race detector")
    p_bench.add_argument("--dir", default=".", help="Target workspace directory")
    p_bench.add_argument("--lang", choices=("auto", "go", "python", "cpp"), default="auto")
    p_bench.add_argument("--race", action="store_true", help="Enable race detector (Go)")
    p_bench.add_argument("--bench", default=".", help="Benchmark pattern")
    p_bench.set_defaults(func=cmd_bench)

    _add_repo_parser(sub)

    p_leak = sub.add_parser("leak-check", help="Anti-leak check for staged commits and pushes")
    mode = p_leak.add_mutually_exclusive_group(required=True)
    mode.add_argument("--staged", action="store_true", help="Scan staged index paths and blobs")
    mode.add_argument("--push", action="store_true", help="Scan unpushed commits and messages")
    p_leak.add_argument("--allowlist", default=None, help="Path to allowlist file (default: .dfs/leak-allowlist)")
    p_leak.add_argument("--budget-s", type=int, default=180, help="Fail-closed scan time budget in seconds")
    p_leak.add_argument("--range", default=None, help="Explicit git rev range for --push")
    p_leak.set_defaults(func=_cmd_leak_check)

    _add_ship_parser(sub)
    _add_handoff_parser(sub)
    return parser


def main(argv: list[str] | None = None) -> int:
    configure_stdio()
    parser = build_parser()
    args = parser.parse_args(argv)
    return int(args.func(args))


if __name__ == "__main__":
    sys.exit(main())
