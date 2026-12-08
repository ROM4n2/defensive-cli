"""Zero-token milestone gate (`dfs-cli gate`) with exit-3 escalation and `dfs-cli verify-stop`."""
from __future__ import annotations

import argparse
import json
import locale
import os
import pathlib
import re
import subprocess
import sys
import threading
import time
from typing import Any

from ..common.fsio import write_text
from ..common.gitops import current_branch, dirty_files, run_git, run_git_bytes
from .store import (
    find_item,
    git_content_state,
    get_items,
    ignored_meta_files,
    invalid_milestone_id_error,
    is_valid_milestone_id,
    item_passed,
    ledger_binding_error,
    ledger_lock,
    load_ledger,
    matches_whitelist,
    milestone_base_sha,
    normalize_git_path,
    normalize_rel,
    now_iso,
    sanitize_ref,
    save_ledger,
    sha256_text,
    trim_summary,
)


def _workdir(args: argparse.Namespace) -> pathlib.Path:
    raw = getattr(args, "workdir", None) or getattr(args, "global_cwd", None)
    return pathlib.Path(raw).resolve() if raw else pathlib.Path.cwd()


def _normalize_windows_cmd(cmd: str) -> str:
    """Convert forward slashes only in leading executable tokens for Windows cmd.exe."""
    stripped = cmd.lstrip()
    if not stripped:
        return cmd

    def _fix_exe(match: re.Match[str]) -> str:
        prefix, token = match.group(1), match.group(2)
        bare = token[1:-1] if len(token) >= 2 and token[0] == token[-1] and token[0] in ('"', "'") else token
        if bare.startswith(("http://", "https://")) or "/" not in bare:
            return match.group(0)
        if bare.startswith("/") and bare.count("/") == 1:
            return match.group(0)
        return f"{prefix}{token.replace('/', chr(92))}"

    return re.sub(r'(^|(?:&&|\|\|)\s*)("[^"]+"|\'[^\']+\'|[^\s"\']+)', _fix_exe, stripped)


_LOCK_SIGNATURES = (
    "being used by another process",
    "另一个程序正在使用此文件",
    "0x80070020",
    "ERROR_SHARING_VIOLATION",
)
_LOCK_RETRY_BACKOFF_S = 1.0


def _lock_retry_enabled() -> bool:
    """Windows-only transient file-lock retry guard (monkeypatchable for cross-platform tests)."""
    return os.name == "nt"


def _decode_subprocess_bytes(raw: bytes | None) -> str:
    """Decode captured bytes as UTF-8, falling back to the locale encoding for localised OS messages."""
    if not raw:
        return ""
    try:
        return raw.decode("utf-8")
    except UnicodeDecodeError:
        return raw.decode(locale.getpreferredencoding(False), errors="replace")


def _is_windows_lock_output(text: str) -> bool:
    lowered = (text or "").lower()
    return any(sig.lower() in lowered for sig in _LOCK_SIGNATURES)


def _invoke_shell_gate_once(cmd: str, workdir: pathlib.Path) -> tuple[int, str]:
    """Run the gate command once, returning (exit_code, decoded combined output)."""
    exec_cmd = _normalize_windows_cmd(cmd) if os.name == "nt" else cmd
    proc = subprocess.run(exec_cmd, cwd=workdir, shell=True, capture_output=True, check=False)
    stdout = _decode_subprocess_bytes(proc.stdout)
    stderr = _decode_subprocess_bytes(proc.stderr)
    combined = ((stdout or "") + "\n" + (stderr or "")).strip()
    return proc.returncode, combined


def _run_shell_gate(cmd: str, workdir: pathlib.Path) -> dict[str, Any]:
    t0 = time.monotonic()
    exit_code, combined = _invoke_shell_gate_once(cmd, workdir)
    if exit_code != 0 and _lock_retry_enabled() and _is_windows_lock_output(combined):
        print(
            "[GATE_RETRY] transient Windows file lock detected; retrying once (retried=true)",
            file=sys.stderr,
        )
        time.sleep(_LOCK_RETRY_BACKOFF_S)
        exit_code, combined = _invoke_shell_gate_once(cmd, workdir)
    elapsed_ms = int((time.monotonic() - t0) * 1000)
    return {
        "cmd": cmd,
        "exit_code": exit_code,
        "duration_ms": elapsed_ms,
        "output_sha256": sha256_text(combined),
        "summary": trim_summary(combined),
        "raw_output": combined,
    }


def detect_vacuous_test_output(output: str) -> str | None:
    """Detect zero-test or all-skipped test runner outputs on exit 0."""
    text = output or ""
    if not text.strip():
        return None

    passed_nums = [int(x) for x in re.findall(r"\b(\d+)\s+passed\b", text, re.IGNORECASE)]
    if any(n > 0 for n in passed_nums):
        return None

    ran_nums = [int(x) for x in re.findall(r"\bRan\s+(\d+)\s+tests?\b", text)]
    if ran_nums:
        if all(n == 0 for n in ran_nums):
            return "Ran 0 tests"
        skipped_nums = [int(x) for x in re.findall(r"OK\s*\(\s*skipped=(\d+)\s*\)", text)]
        if skipped_nums and sum(skipped_nums) >= sum(ran_nums):
            return f"all {sum(ran_nums)} unittest(s) skipped"
        return None

    go_ok_lines = [ln for ln in text.splitlines() if re.match(r"^(?:ok|\?)\s+", ln.strip())]
    real_go_ok = any(
        re.match(r"^ok\s+", ln.strip()) and "[no tests to run]" not in ln
        for ln in go_ok_lines
    )
    if real_go_ok:
        if re.search(r"^\s*---\s*SKIP:", text, re.M) and not re.search(r"^\s*---\s*PASS:", text, re.M):
            return "all Go tests skipped"
        return None

    if passed_nums:
        return "0 tests passed"
    if re.search(r"\[no tests to run\]|testing:\s*warning:\s*no tests to run", text, re.IGNORECASE):
        return "[no tests to run]"
    if go_ok_lines and re.search(r"\[no test files\]", text, re.IGNORECASE):
        return "[no test files]"
    if re.search(r"\bno tests (?:ran|found|to run|collected)\b|\bcollected 0 items\b", text, re.IGNORECASE):
        return "no tests executed"
    if re.search(r"\b[1-9]\d*\s+skipped\b", text, re.IGNORECASE):
        return "all tests skipped (0 passed)"
    if re.search(r"^\s*---\s*SKIP:", text, re.M) and not re.search(r"^\s*---\s*PASS:", text, re.M):
        return "all tests skipped"
    return None


def _bump_rework_and_code(data: dict[str, Any], item: dict[str, Any]) -> int:
    """Increment rework_count; return exit 3 with unmistakable banner when threshold reached."""
    item["rework_count"] = int(item.get("rework_count", 0)) + 1
    item["passes"] = False
    limit = int(data.get("rework_limit", 2))
    if item["rework_count"] >= limit:
        print(
            f"[ESCALATION REQUIRED] rework_count={item['rework_count']} on {item['id']}. "
            "Stop single-thread patching immediately. Read dfs-exec/references/orchestrate.md "
            "and isolate via a fresh subagent."
        )
        return 3
    return 1


def _reset_gate_item(item: dict[str, Any]) -> None:
    item["gate_receipt"] = None
    item["eval_verdict"] = None
    item["passes"] = False
    item["commit_hash"] = None
    item["eval_commit"] = None
    item["commit_tree"] = None
    item["status"] = "in_progress"
    item.pop("pause_reason", None)


def _save_gate_abort(
    workdir: pathlib.Path, item_id: str, receipt: dict[str, Any] | None = None
) -> int:
    try:
        with ledger_lock(workdir):
            fresh, err = load_ledger(workdir)
            fresh_item = find_item(fresh, item_id) if fresh else None
            if err or fresh is None or fresh_item is None:
                print(f"[ERROR] Cannot save gate state: {err or 'ledger or milestone missing'}", file=sys.stderr)
                return 2
            _reset_gate_item(fresh_item)
            if receipt is not None:
                fresh_item["gate_receipt"] = receipt
            fresh["active_milestone_id"] = item_id
            save_ledger(fresh, workdir)
            return 2
    except OSError as exc:
        print(f"[ERROR] Cannot lock ledger while saving gate state: {exc}", file=sys.stderr)
        return 2


def _save_gate_pass(
    workdir: pathlib.Path, item_id: str, receipt: dict[str, Any], auto_complete: bool
) -> int:
    try:
        with ledger_lock(workdir):
            fresh, err = load_ledger(workdir)
            fresh_item = find_item(fresh, item_id) if fresh else None
            if err or fresh is None or fresh_item is None:
                print(f"[ERROR] Cannot save gate pass: {err or 'ledger or milestone missing'}", file=sys.stderr)
                return 2
            _reset_gate_item(fresh_item)
            fresh_item["gate_receipt"] = receipt
            fresh["active_milestone_id"] = item_id
            if auto_complete and not fresh_item.get("eval_required", True):
                fresh_item["passes"] = True
                fresh_item["status"] = "completed"
                fresh["active_milestone_id"] = None
            fresh["last_evaluated_sha"] = receipt["head_sha"]
            save_ledger(fresh, workdir)
            return 0
    except OSError as exc:
        print(f"[ERROR] Cannot lock ledger while saving gate pass: {exc}", file=sys.stderr)
        return 2


def _check_milestone_scope(workdir: pathlib.Path, data: dict[str, Any], item: dict[str, Any]) -> int:
    allow = list(item.get("files_allow") or [])
    if not allow:
        return 0
    base_sha = milestone_base_sha(data, item)
    if not base_sha:
        print("[ERROR] Cannot verify files_allow scope: milestone base_sha is missing.", file=sys.stderr)
        return 2

    changed: set[str] = set()
    commands = (
        ("diff", "--no-renames", "--name-only", "-z", f"{base_sha}..HEAD"),
        ("diff", "--no-renames", "--cached", "--name-only", "-z"),
        ("diff", "--no-renames", "--name-only", "-z"),
        ("ls-files", "--others", "--exclude-standard", "-z"),
    )
    for args in commands:
        proc = run_git_bytes(workdir, *args)
        if proc.returncode != 0:
            message = proc.stderr.decode("utf-8", errors="replace").strip()
            print(f"[ERROR] Cannot verify files_allow scope: {message}", file=sys.stderr)
            return 2
        for raw_path in proc.stdout.split(b"\0"):
            rel = normalize_git_path(os.fsdecode(raw_path))
            if rel and rel != ".dfs" and not rel.startswith(".dfs/"):
                changed.add(rel)

    outside = sorted(p for p in changed if not matches_whitelist(p, allow))
    if not outside:
        return 0
    item["gate_receipt"] = {
        "passed": False,
        "exit_code": 2,
        "summary": f"SCOPE_VIOLATION: {', '.join(outside[:5])}",
    }
    print(f"[SCOPE_VIOLATION] Out-of-whitelist file(s): {', '.join(outside)}", file=sys.stderr)
    return 2


def _record_gate_failure(
    workdir: pathlib.Path,
    item: dict[str, Any],
    cmd: str,
    exit_code: int,
    output_sha256: str,
    summary: str,
) -> int:
    item_id = str(item.get("id", ""))
    try:
        with ledger_lock(workdir):
            fresh, err = load_ledger(workdir)
            fresh_item = find_item(fresh, item_id) if fresh else None
            if err or fresh is None or fresh_item is None:
                print(f"[ERROR] Cannot record gate failure: {err or 'ledger or milestone missing'}", file=sys.stderr)
                return 2
            _reset_gate_item(fresh_item)
            fresh["active_milestone_id"] = item_id
            rc = _bump_rework_and_code(fresh, fresh_item)
            fresh_item["gate_receipt"] = {
                "passed": False,
                "exit_code": exit_code,
                "failed_cmd": cmd,
                "output_sha256": output_sha256,
                "summary": summary,
            }
            save_ledger(fresh, workdir)
            return rc
    except OSError as exc:
        print(f"[ERROR] Cannot lock ledger while recording gate failure: {exc}", file=sys.stderr)
        return 2


_FAILURE_TAIL_LINES = 25
_FAILURE_EXCERPT_CAP = 2500
_FAILURE_KEYWORDS = (
    "FAILED",
    "FAIL:",
    "AssertionError",
    "Exception",
    "ERROR",
    "Traceback",
    "BUILD FAILED",
)


def gate_log_rel(target: str) -> pathlib.Path:
    """Return `.dfs/logs/last-gate-<id>.log`; non-allowlisted targets collapse to a safe slug."""
    label = str(target or "").strip() if is_valid_milestone_id(target) else sanitize_ref(target)
    return pathlib.Path(".dfs") / "logs" / f"last-gate-{label}.log"


def _emit_gate_failure_diagnostics(workdir: pathlib.Path, target: str, raw_output: str) -> None:
    log_rel = gate_log_rel(target)
    write_text(workdir / log_rel, raw_output or "")

    lines = (raw_output or "").splitlines()
    tail_start = max(0, len(lines) - _FAILURE_TAIL_LINES)
    selected = [
        line
        for idx, line in enumerate(lines)
        if idx >= tail_start or any(kw in line for kw in _FAILURE_KEYWORDS)
    ]
    excerpt = "\n".join(selected).strip()
    if len(excerpt) > _FAILURE_EXCERPT_CAP:
        prefix = "...(truncated)...\n"
        excerpt = prefix + excerpt[-(_FAILURE_EXCERPT_CAP - len(prefix)) :]
    if excerpt:
        print(excerpt, file=sys.stderr)
    print(f"Full log: {log_rel.as_posix()}", file=sys.stderr)


def _collect_union_files_allow(data: dict[str, Any]) -> list[str]:
    seen: set[str] = set()
    union: list[str] = []
    for item in get_items(data):
        for pat in item.get("files_allow") or []:
            norm = normalize_rel(str(pat))
            if norm and norm not in seen:
                seen.add(norm)
                union.append(norm)
    return union


def _check_branch_union_scope(workdir: pathlib.Path, data: dict[str, Any]) -> int:
    allow = _collect_union_files_allow(data)
    if not allow:
        return 0
    branch_base = data.get("base_sha")
    if not branch_base:
        print("[ERROR] Cannot verify files_allow scope: ledger base_sha is missing.", file=sys.stderr)
        return 2
    proc = run_git_bytes(workdir, "diff", "--no-renames", "--name-only", "-z", f"{branch_base}..HEAD")
    if proc.returncode != 0:
        message = proc.stderr.decode("utf-8", errors="replace").strip()
        print(f"[ERROR] Cannot verify files_allow scope: {message}", file=sys.stderr)
        return 2
    changed: set[str] = set()
    for raw_path in proc.stdout.split(b"\0"):
        rel = normalize_git_path(os.fsdecode(raw_path))
        if rel and rel != ".dfs" and not rel.startswith(".dfs/"):
            changed.add(rel)
    outside = sorted(p for p in changed if not matches_whitelist(p, allow))
    if not outside:
        return 0
    print(f"[SCOPE_VIOLATION] Out-of-whitelist file(s): {', '.join(outside)}", file=sys.stderr)
    return 2


def _collect_branch_cmd_specs(data: dict[str, Any]) -> list[tuple[str, bool]]:
    specs: list[tuple[str, bool]] = []
    seen: set[tuple[str, bool]] = set()
    for key, is_test in (("test_cmd", True), ("gate_cmd", False)):
        top_cmd = data.get(key)
        candidates = [top_cmd] if top_cmd else [m.get(key) for m in get_items(data)]
        for cmd in candidates:
            if cmd and (cmd, is_test) not in seen:
                seen.add((cmd, is_test))
                specs.append((cmd, is_test))
    return specs


def _save_branch_gate_receipt(workdir: pathlib.Path, receipt: dict[str, Any]) -> int:
    try:
        with ledger_lock(workdir):
            fresh, err = load_ledger(workdir)
            if err or fresh is None:
                print(f"[ERROR] Cannot save branch_gate state: {err or 'ledger missing'}", file=sys.stderr)
                return 2
            fresh["branch_gate"] = receipt
            if receipt.get("passed") and receipt.get("head_sha"):
                fresh["last_evaluated_sha"] = receipt["head_sha"]
            save_ledger(fresh, workdir)
            return 0
    except OSError as exc:
        print(f"[ERROR] Cannot lock ledger while saving branch_gate state: {exc}", file=sys.stderr)
        return 2


def _run_branch_checks(
    workdir: pathlib.Path, cmd_specs: list[tuple[str, bool]]
) -> tuple[list[dict[str, Any]] | None, int]:
    receipts: list[dict[str, Any]] = []
    for cmd, is_test in cmd_specs:
        res = _run_shell_gate(cmd, workdir)
        receipts.append(res)
        kind = "test_cmd" if is_test else "gate_cmd"
        print(f"[CHECK] {kind} ({res['duration_ms'] / 1000:.1f}s, exit={res['exit_code']}): {cmd}")
        if res["exit_code"] != 0:
            _emit_gate_failure_diagnostics(workdir, "all", res["raw_output"])
            _save_branch_gate_receipt(
                workdir,
                {
                    "passed": False,
                    "exit_code": res["exit_code"],
                    "failed_cmd": cmd,
                    "output_sha256": res["output_sha256"],
                    "summary": res["summary"],
                },
            )
            print(f"[GATE_FAIL] '{cmd}' exited {res['exit_code']}: {res['summary']}", file=sys.stderr)
            return None, 1
        if is_test and (vac := detect_vacuous_test_output(res["raw_output"])):
            summary = trim_summary(f"VACUOUS_TEST: {vac} | {res['summary']}")
            _save_branch_gate_receipt(
                workdir,
                {"passed": False, "exit_code": 1, "failed_cmd": cmd, "output_sha256": res["output_sha256"], "summary": summary},
            )
            print(f"[VACUOUS_TEST_FAIL] '{cmd}' exited 0 without running passing tests ({vac}).", file=sys.stderr)
            return None, 1
    return receipts, 0


def _cmd_gate_all(workdir: pathlib.Path, data: dict[str, Any]) -> int:
    content_state, state_err = git_content_state(workdir)
    if state_err or content_state is None:
        print(f"[ERROR] Cannot bind gate to Git state: {state_err}", file=sys.stderr)
        return 2
    if content_state["dirty"]:
        print("[BLOCKED] Working tree is dirty; commit changes before 'dfs-cli gate --all'.", file=sys.stderr)
        return 2
    scope_rc = _check_branch_union_scope(workdir, data)
    if scope_rc != 0:
        return scope_rc
    cmd_specs = _collect_branch_cmd_specs(data)
    if not cmd_specs:
        print("[WARN] test_cmd: NOT RUN (no verification command configured)", file=sys.stderr)
        return 2

    receipts, run_rc = _run_branch_checks(workdir, cmd_specs)
    if run_rc != 0 or receipts is None:
        return run_rc

    post_state, post_err = git_content_state(workdir)
    if post_err or post_state is None or post_state["dirty"]:
        print("[BLOCKED] Working tree became dirty during 'dfs-cli gate --all'.", file=sys.stderr)
        return 2
    if mismatch := ledger_binding_error(workdir, data):
        print(mismatch, file=sys.stderr)
        return 2
    last = receipts[-1]
    branch_receipt = {
        "passed": True,
        "exit_code": 0,
        "checks": len(receipts),
        "duration_ms": sum(r["duration_ms"] for r in receipts),
        "output_sha256": last["output_sha256"],
        "summary": last["summary"],
        "dirty": False,
        "head_sha": post_state["head_sha"],
        "tree_hash": post_state["tree_sha"],
        "tree_sha": post_state["tree_sha"],
        "content_sha": post_state["content_sha"],
        "ts": now_iso(),
    }
    if _save_branch_gate_receipt(workdir, branch_receipt) != 0:
        return 2
    print(
        f"[GATE_PASS] 'all' passed {len(receipts)} check(s) "
        f"(head={post_state['head_sha'][:7]} tree={post_state['tree_sha'][:7]} sha={post_state['content_sha']})."
    )
    return 0


def cmd_gate(args: argparse.Namespace) -> int:
    workdir = _workdir(args)
    data, err = load_ledger(workdir)
    if err or not data:
        print(f"[ERROR] {err or 'Ledger not initialized.'}", file=sys.stderr)
        return 2
    mismatch = ledger_binding_error(workdir, data)
    if mismatch:
        print(mismatch, file=sys.stderr)
        return 2
    if getattr(args, "all", False):
        return _cmd_gate_all(workdir, data)
    item_id = (args.milestone or "").strip()
    if invalid := invalid_milestone_id_error(item_id):
        print(f"[ERROR] {invalid}", file=sys.stderr)
        return 2
    item = find_item(data, item_id)
    if not item:
        print(f"[ERROR] Milestone not found: {item_id}", file=sys.stderr)
        return 2

    _reset_gate_item(item)
    data["active_milestone_id"] = item["id"]

    scope_rc = _check_milestone_scope(workdir, data, item)
    if scope_rc != 0:
        return _save_gate_abort(workdir, item["id"], item.get("gate_receipt"))

    cmd_specs: list[tuple[str, bool]] = []
    effective_test = item.get("test_cmd") or data.get("test_cmd")
    if effective_test:
        cmd_specs.append((effective_test, True))
    effective_gate = item.get("gate_cmd") or data.get("gate_cmd")
    if effective_gate:
        cmd_specs.append((effective_gate, False))
    if not cmd_specs:
        print("[WARN] test_cmd: NOT RUN (no verification command configured)", file=sys.stderr)
        return _save_gate_abort(workdir, item["id"])

    receipts: list[dict[str, Any]] = []
    for cmd, is_test in cmd_specs:
        res = _run_shell_gate(cmd, workdir)
        receipts.append(res)
        kind = "test_cmd" if is_test else "gate_cmd"
        print(f"[CHECK] {kind} ({res['duration_ms'] / 1000:.1f}s, exit={res['exit_code']}): {cmd}")
        if res["exit_code"] != 0:
            _emit_gate_failure_diagnostics(workdir, item["id"], res["raw_output"])
            rc = _record_gate_failure(
                workdir, item, cmd, res["exit_code"], res["output_sha256"], res["summary"]
            )
            print(f"[GATE_FAIL] '{cmd}' exited {res['exit_code']}: {res['summary']}", file=sys.stderr)
            return rc

        if is_test:
            vacuous_reason = detect_vacuous_test_output(res["raw_output"])
            if vacuous_reason:
                summary = trim_summary(f"VACUOUS_TEST: {vacuous_reason} | {res['summary']}")
                rc = _record_gate_failure(workdir, item, cmd, 1, res["output_sha256"], summary)
                print(
                    f"[VACUOUS_TEST_FAIL] '{cmd}' exited 0 without running passing tests ({vacuous_reason}).",
                    file=sys.stderr,
                )
                return rc

    scope_rc = _check_milestone_scope(workdir, data, item)
    if scope_rc != 0:
        return _save_gate_abort(workdir, item["id"], item.get("gate_receipt"))

    content_state, state_err = git_content_state(workdir)
    if state_err or content_state is None:
        print(f"[ERROR] Cannot bind gate to Git state: {state_err}", file=sys.stderr)
        return _save_gate_abort(workdir, item["id"])

    last = receipts[-1]
    item["gate_receipt"] = {
        "passed": True,
        "exit_code": 0,
        "checks": len(receipts),
        "duration_ms": sum(r["duration_ms"] for r in receipts),
        "output_sha256": last["output_sha256"],
        "summary": last["summary"],
        **content_state,
    }
    mismatch = ledger_binding_error(workdir, data)
    if mismatch:
        print(mismatch, file=sys.stderr)
        return _save_gate_abort(workdir, item["id"])
    pass_rc = _save_gate_pass(workdir, item["id"], item["gate_receipt"], args.auto_complete)
    if pass_rc != 0:
        return pass_rc
    print(
        f"[GATE_PASS] '{item['id']}' passed {len(receipts)} check(s) "
        f"(head={content_state['head_sha'][:7]} tree={content_state['tree_sha'][:7]} "
        f"sha={content_state['content_sha']})."
    )
    return 0


_HOOK_STDIN_TIMEOUT_S = 0.2


def _stop_hook_active() -> bool:
    stdin = sys.stdin
    if stdin is None or stdin.isatty():
        return False
    chunks: list[str] = []

    def _read() -> None:
        try:
            chunks.append(stdin.read())
        except Exception:
            chunks.append("")

    reader = threading.Thread(target=_read, daemon=True)
    reader.start()
    reader.join(_HOOK_STDIN_TIMEOUT_S)
    if reader.is_alive() or not chunks:
        return False
    raw = chunks[0].strip()
    if not raw:
        return False
    try:
        payload = json.loads(raw)
    except Exception:
        return False
    return isinstance(payload, dict) and payload.get("stop_hook_active") is True


def _check_post_ledger_drift(workdir: pathlib.Path, data: dict[str, Any], block_code: int) -> int:
    ledger_branch = data.get("branch")
    cur_branch = current_branch(workdir)
    if ledger_branch and cur_branch and cur_branch != ledger_branch:
        return 0
    last_sha = data.get("last_evaluated_sha")
    if not last_sha:
        return 0
    diff_proc = run_git(workdir, "diff", "--name-only", f"{last_sha}..HEAD")
    if diff_proc.returncode != 0:
        return 0
    changed: set[str] = set()
    for line in diff_proc.stdout.splitlines():
        rel = normalize_rel(line)
        if rel and rel != ".dfs" and not rel.startswith(".dfs/"):
            changed.add(rel)
    dirty, git_err = dirty_files(workdir)
    if git_err is None and dirty:
        changed.update(dirty)
    if len(changed) <= 1:
        return 0
    print(
        f"[STOP BLOCKED] {len(changed)} files changed since gated commit {last_sha[:7]}. "
        "Lock a delta milestone via dfs-plan + dfs-cli ledger init/gate, or run dfs-cli ledger close after review.",
        file=sys.stderr,
    )
    return block_code


def cmd_verify_stop(args: argparse.Namespace) -> int:
    if getattr(args, "hook_stdin", False) and _stop_hook_active():
        return 0
    workdir = _workdir(args)
    block_code = 1 if args.ci else 2
    data, err = load_ledger(workdir)
    if err:
        print(f"[STOP_BLOCKED] {err}", file=sys.stderr)
        return 2
    if not data or data.get("status") in {"paused", "closed"}:
        return 0

    items = get_items(data)
    unpassed = [i for i in items if not item_passed(i)]
    if not unpassed:
        return _check_post_ledger_drift(workdir, data, block_code)

    in_prog = [i["id"] for i in unpassed if i.get("status") == "in_progress"]
    if in_prog:
        print(
            f"[STOP_BLOCKED] Unpassed in-progress milestone(s): {', '.join(in_prog)}. Run gate/eval-pass or pause first.",
            file=sys.stderr,
        )
        return block_code

    paused = [i["id"] for i in unpassed if i.get("status") == "paused"]
    if paused:
        return 0

    dirty, git_err = dirty_files(workdir)
    if git_err is not None:
        return 0
    ignored = ignored_meta_files(data)
    dirty = [p for p in (dirty or []) if p not in ignored]
    if dirty:
        pending_ids = [i["id"] for i in unpassed]
        print(
            f"[STOP_BLOCKED] Dirty worktree ({len(dirty)} file(s)) with unpassed milestone(s): {', '.join(pending_ids)}.",
            file=sys.stderr,
        )
        return block_code
    return 0
