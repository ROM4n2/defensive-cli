"""Ledger lifecycle subcommands: init, start, amend-scope, eval-pass, pause, resume, status, close, reset."""
from __future__ import annotations

import argparse
import json
import pathlib
import sys
from typing import Any

from ..common.gitops import current_branch, dirty_files, head_sha, run_git
from ..handoff.commands import stale_handoff_warning
from .store import (
    PASS_VERDICTS,
    SCHEMA_VERSION,
    SUMMARY_CHAR_CAP,
    CONTRACT_REL_PATH,
    archive_contract,
    archive_ledger,
    find_item,
    get_items,
    get_ledger_path,
    ignored_meta_files,
    invalid_milestone_id_error,
    is_ledger_sealed,
    item_passed,
    ledger_binding_error,
    ledger_lock,
    load_ledger,
    make_milestone,
    normalize_rel,
    now_iso,
    parse_csv,
    parse_plan_markdown,
    parse_spec_json,
    record_ledger_binding,
    save_ledger,
    trim_summary,
)


def _workdir(args: argparse.Namespace) -> pathlib.Path:
    raw = getattr(args, "workdir", None) or getattr(args, "global_cwd", None)
    return pathlib.Path(raw).resolve() if raw else pathlib.Path.cwd()


def _resolve_spec_rel(spec_path_str: str | None, workdir: pathlib.Path) -> str | None:
    if not spec_path_str:
        return None
    p = pathlib.Path(spec_path_str)
    if not p.is_absolute():
        p = workdir / p
    try:
        return normalize_rel(str(p.resolve().relative_to(workdir.resolve())))
    except ValueError:
        return None


def _validated_ids(raw: str | None) -> tuple[list[str], str | None]:
    """Parse and allowlist-validate a comma-separated milestone ID list."""
    ids = parse_csv(raw)
    for m_id in ids:
        invalid = invalid_milestone_id_error(m_id)
        if invalid:
            return [], invalid
    return ids, None


def _build_ledger(args: argparse.Namespace, workdir: pathlib.Path) -> tuple[dict[str, Any] | None, str | None]:
    if args.spec_json:
        sp = pathlib.Path(args.spec_json)
        if not sp.is_absolute():
            sp = workdir / sp
        return parse_spec_json(
            sp,
            branch=args.branch,
            test_cmd=args.test_cmd,
            gate_cmd=args.gate_cmd,
            rework_limit=args.rework_limit,
        )

    ids, id_err = _validated_ids(args.milestones or getattr(args, "tasks", None))
    if id_err:
        return None, id_err
    files_allow = parse_csv(args.files_allow)
    if ids:
        milestones = [
            make_milestone(
                m_id=m_id,
                files_allow=files_allow,
                test_cmd=args.test_cmd,
                risk_tags=parse_csv(args.risk_tags),
                eval_required=args.eval_required,
            )
            for m_id in ids
        ]
    elif args.plan_file:
        pf = pathlib.Path(args.plan_file)
        if not pf.is_absolute():
            pf = workdir / pf
        milestones, plan_err = parse_plan_markdown(pf)
        if plan_err:
            return None, plan_err
        for m in milestones:
            if files_allow:
                m["files_allow"] = list(files_allow)
            if args.test_cmd:
                m["test_cmd"] = args.test_cmd.strip()
    else:
        milestones = []

    if not milestones:
        return None, "No milestones provided. Use --spec-json, --milestones, or --plan-file."

    return {
        "schema_version": SCHEMA_VERSION,
        "branch": (args.branch or "").strip() or None,
        "test_cmd": (args.test_cmd or "").strip() or None,
        "gate_cmd": (args.gate_cmd or "").strip() or None,
        "rework_limit": int(args.rework_limit),
        "active_milestone_id": None,
        "created_at": now_iso(),
        "last_updated": now_iso(),
        "milestones": milestones,
    }, None


def cmd_init(args: argparse.Namespace) -> int:
    workdir = _workdir(args)
    existing, err = load_ledger(workdir)
    if err:
        print(f"[ERROR] {err}", file=sys.stderr)
        return 2
    if existing:
        if not is_ledger_sealed(existing) and not getattr(args, "force", False):
            pending = [i["id"] for i in get_items(existing) if not item_passed(i)]
            print(
                f"[ERROR] Active incomplete ledger exists ({', '.join(pending) or 'unknown'}). "
                "Close it with `dfs-cli ledger close` once reviewed, or pass --force to archive and reinitialize.",
                file=sys.stderr,
            )
            return 1
        archived = archive_ledger(existing, workdir, fallback_branch=current_branch(workdir) or "")
        print(f"[ARCHIVED] {archived.relative_to(workdir).as_posix()}")

    ledger, build_err = _build_ledger(args, workdir)
    if build_err or ledger is None:
        print(f"[ERROR] {build_err}", file=sys.stderr)
        return 2

    spec_rel = _resolve_spec_rel(args.spec_json, workdir)
    if spec_rel:
        ledger["spec_file"] = spec_rel
    if not ledger.get("branch"):
        ledger["branch"] = current_branch(workdir)
    sha = head_sha(workdir)
    ledger["base_sha"] = sha
    if sha:
        ledger["last_evaluated_sha"] = sha

    # Archive a stale .dfs/contract.json unless this init targets that exact file as --spec-json.
    contract_path = workdir / CONTRACT_REL_PATH
    if contract_path.is_file() and spec_rel != CONTRACT_REL_PATH.as_posix():
        branch_for_archive = str(ledger.get("branch") or "").strip() or (current_branch(workdir) or "")
        archived_contract = archive_contract(workdir, fallback_branch=branch_for_archive)
        print(f"[ARCHIVED] {archived_contract.relative_to(workdir).as_posix()}")

    save_ledger(ledger, workdir)
    print(f"[OK] Initialized DFS {SCHEMA_VERSION} contract ledger at .dfs/ledger.json ({len(ledger['milestones'])} milestone(s)).")
    return 0


def cmd_status(args: argparse.Namespace) -> int:
    workdir = _workdir(args)
    data, err = load_ledger(workdir)
    if err:
        print(f"[ERROR] {err}", file=sys.stderr)
        return 2
    if not data:
        print(json.dumps({"active": False}) if args.json else "[INFO] No active ledger found.")
        return 0
    if args.json:
        print(json.dumps(data, ensure_ascii=False, indent=2))
        return 0
    items = get_items(data)
    passed = sum(1 for i in items if item_passed(i))
    ledger_status = str(data.get("status") or "").strip().lower()
    status_part = " | status=closed" if ledger_status == "closed" else ""
    ledger_branch = str(data.get("branch") or "").strip()
    cur_branch = current_branch(workdir)
    branch_display = ledger_branch or "-"
    if ledger_branch and cur_branch and ledger_branch != cur_branch:
        branch_display = f"{ledger_branch} (off-branch; current={cur_branch})"
    print(
        f"[LEDGER v{data.get('schema_version', '?')}] {passed}/{len(items)} passed"
        f"{status_part} | branch={branch_display}"
    )
    for item in items:
        mark = "PASS" if item_passed(item) else str(item.get("status", "pending")).upper()
        rework = item.get("rework_count", 0)
        ev = item.get("eval_verdict") or "-"
        reason = item.get("pause_reason")
        suffix = f" | reason={reason}" if reason else ""
        print(f"  - {item.get('id')}: {mark} | rework={rework} | eval={ev}{suffix}")
    return 0


def cmd_start(args: argparse.Namespace) -> int:
    workdir = _workdir(args)
    data, err = load_ledger(workdir)
    if err or not data:
        print(f"[ERROR] {err or 'Ledger not initialized.'}", file=sys.stderr)
        return 2
    target_id = (args.milestone or "").strip()
    if not target_id:
        print("[ERROR] --milestone is required.", file=sys.stderr)
        return 2
    if invalid := invalid_milestone_id_error(target_id):
        print(f"[ERROR] {invalid}", file=sys.stderr)
        return 2
    item = find_item(data, target_id)
    if not item:
        print(f"[ERROR] Milestone not found: {target_id}", file=sys.stderr)
        return 2

    mismatch = ledger_binding_error(workdir, data)
    if mismatch:
        print(mismatch, file=sys.stderr)
        return 2

    dirty, git_err = dirty_files(workdir)
    if git_err is not None:
        print(f"[ERROR] Cannot check working tree cleanliness: {git_err}", file=sys.stderr)
        return 2
    ignored = ignored_meta_files(data)
    if [p for p in (dirty or []) if p not in ignored]:
        print(
            f"[BLOCKED] Dirty working tree; commit prior milestone before starting {item['id']}.",
            file=sys.stderr,
        )
        return 2

    if getattr(args, "reset_base", False):
        reason = (getattr(args, "reason", None) or "").strip()
        if not reason:
            print("[ERROR] --reset-base requires a non-empty --reason.", file=sys.stderr)
            return 2
        old_base = item.get("base_sha")
        new_base = head_sha(workdir)
        item["base_sha"] = new_base
        data.setdefault("base_resets", []).append(
            {
                "milestone": item["id"],
                "old_base": old_base,
                "new_base": new_base,
                "reason": reason,
                "ts": now_iso(),
            }
        )
    elif not item.get("base_sha"):
        item["base_sha"] = head_sha(workdir)

    item["status"] = "in_progress"
    item.pop("pause_reason", None)
    item["passes"] = False
    item["gate_receipt"] = None
    item["eval_verdict"] = None
    item["commit_hash"] = None
    item["eval_commit"] = None
    item["commit_tree"] = None
    data["active_milestone_id"] = item["id"]
    record_ledger_binding(workdir, data)
    save_ledger(data, workdir)
    print(f"[OK] Started '{item['id']}' (passes=false, cleared stale receipts).")
    return 0


def _has_prior_pass(item: dict[str, Any]) -> bool:
    """True when a milestone already carries a passed gate/eval state under the v4.0 schema."""
    if item_passed(item):
        return True
    if str(item.get("status") or "").strip().lower() == "completed":
        return True
    if str(item.get("eval_verdict") or "").strip().upper() in PASS_VERDICTS:
        return True
    receipt = item.get("gate_receipt") or {}
    return bool(receipt.get("passed"))


def cmd_amend_scope(args: argparse.Namespace) -> int:
    workdir = _workdir(args)
    data, err = load_ledger(workdir)
    if err or not data:
        print(f"[ERROR] {err or 'Ledger not initialized.'}", file=sys.stderr)
        return 2
    if invalid := invalid_milestone_id_error(args.milestone):
        print(f"[ERROR] {invalid}", file=sys.stderr)
        return 2
    item = find_item(data, args.milestone)
    if not item:
        print(f"[ERROR] Milestone not found: {args.milestone}", file=sys.stderr)
        return 2

    current_allow = set(item.get("files_allow") or [])
    requested = {normalize_rel(p) for p in parse_csv(args.add_files)}
    new_files = requested - current_allow
    if not new_files:
        # No-op: never invalidate a passed milestone when the whitelist is unchanged.
        print(f"[NOOP] Milestone {item['id']} already allows all requested files; status unchanged.")
        return 0

    prev_status = item.get("status") or "pending"
    prev_eval = item.get("eval_verdict") or "-"
    prior_pass = _has_prior_pass(item)

    item["files_allow"] = sorted(current_allow | new_files)
    if prior_pass:
        # New files were never gated/evaluated -> invalidate the prior pass loudly.
        item["status"] = "in_progress"
        item["passes"] = False
        item["gate_receipt"] = None
        item["eval_verdict"] = None
        save_ledger(data, workdir)
        print(
            f"[WARN] Milestone {item['id']} scope changed after prior pass "
            f"({prev_status}, eval={prev_eval}) -> reset to IN_PROGRESS (eval=-). "
            f"Re-run 'dfs-cli gate --milestone {item['id']}' and 'dfs-cli ledger eval-pass' before closing."
        )
        return 0

    save_ledger(data, workdir)
    print(f"[OK] Updated files_allow for '{item['id']}' ({len(item['files_allow'])} entries).")
    return 0


def _validate_receipt_tree(receipt: dict[str, Any], commit_tree: str, ref: str) -> str | None:
    if receipt.get("dirty") is True:
        return f"[BLOCKED] Cannot stamp a commit from a dirty gate receipt: {ref}"
    if receipt.get("dirty") is not False:
        return "[BLOCKED] Gate receipt is missing content binding; re-run gate."
    content_sha = receipt.get("content_sha")
    if (
        not isinstance(content_sha, str)
        or len(content_sha) != 16
        or any(char not in "0123456789abcdef" for char in content_sha)
    ):
        return "[BLOCKED] Gate receipt is missing a valid content_sha; re-run gate."
    gated_tree = receipt.get("tree_sha") or receipt.get("tree_hash")
    if (
        not isinstance(gated_tree, str)
        or len(gated_tree) not in {40, 64}
        or any(char not in "0123456789abcdef" for char in gated_tree)
    ):
        return "[BLOCKED] Gate receipt is missing a valid tree_sha; re-run gate."
    if commit_tree != gated_tree:
        return f"[BLOCKED] Commit tree does not match gated tree: {ref}"
    return None


def _resolve_eval_commit(
    workdir: pathlib.Path, receipt: dict[str, Any], ref: str
) -> tuple[str | None, str | None, str | None]:
    resolved = run_git(workdir, "rev-parse", "--verify", "--end-of-options", f"{ref}^{{commit}}")
    if resolved.returncode != 0:
        return None, None, f"[BLOCKED] Invalid commit reference: {ref}"
    commit_sha = resolved.stdout.strip()
    ancestor = run_git(workdir, "merge-base", "--is-ancestor", commit_sha, "HEAD")
    if ancestor.returncode != 0:
        return None, None, f"[BLOCKED] Commit is not reachable from HEAD: {ref}"
    tree = run_git(workdir, "rev-parse", f"{commit_sha}^{{tree}}")
    if tree.returncode != 0:
        return None, None, f"[BLOCKED] Cannot resolve commit tree: {ref}"
    commit_tree = tree.stdout.strip()
    receipt_err = _validate_receipt_tree(receipt, commit_tree, ref)
    if receipt_err:
        return None, None, receipt_err
    return commit_sha, commit_tree, None


def _record_eval_revise(workdir: pathlib.Path, item_id: str) -> int:
    try:
        with ledger_lock(workdir):
            fresh, load_err = load_ledger(workdir)
            fresh_item = find_item(fresh, item_id) if fresh else None
            if load_err or fresh is None or fresh_item is None:
                print(f"[ERROR] Cannot record REVISE: {load_err or 'ledger or milestone missing'}", file=sys.stderr)
                return 2
            fresh_item["eval_verdict"] = "REVISE"
            fresh_item["rework_count"] = int(fresh_item.get("rework_count", 0)) + 1
            fresh_item["passes"] = False
            save_ledger(fresh, workdir)
            print(
                f"[EVAL_REVISE] '{fresh_item['id']}' rejected by evaluator "
                f"(rework={fresh_item['rework_count']}).",
                file=sys.stderr,
            )
            return 1
    except OSError as exc:
        print(f"[ERROR] Cannot lock ledger while recording REVISE: {exc}", file=sys.stderr)
        return 2


def _record_eval_pass(
    workdir: pathlib.Path,
    item_id: str,
    expected_branch: str | None,
    receipt: dict[str, Any],
    commit_sha: str,
    commit_tree: str,
    commit_ref: str,
    verdict: str,
) -> int:
    try:
        with ledger_lock(workdir):
            fresh, load_err = load_ledger(workdir)
            fresh_item = find_item(fresh, item_id) if fresh else None
            if load_err or fresh is None or fresh_item is None:
                print(f"[ERROR] Cannot record PASS: {load_err or 'ledger or milestone missing'}", file=sys.stderr)
                return 2
            if fresh.get("branch") != expected_branch:
                print("[BRANCH_MISMATCH] Ledger branch changed during eval-pass.", file=sys.stderr)
                return 2
            fresh_receipt = fresh_item.get("gate_receipt") or {}
            if not fresh_receipt.get("passed"):
                print("[BLOCKED] Gate receipt changed during eval-pass; re-run gate.", file=sys.stderr)
                return 1
            if fresh_receipt.get("content_sha") != receipt.get("content_sha"):
                print("[BLOCKED] Gate receipt changed during eval-pass; re-run eval-pass.", file=sys.stderr)
                return 1
            receipt_err = _validate_receipt_tree(fresh_receipt, commit_tree, commit_ref)
            if receipt_err:
                print(receipt_err, file=sys.stderr)
                return 1
            fresh_item["eval_verdict"] = verdict
            fresh_item["passes"] = True
            fresh_item["status"] = "completed"
            fresh_item["commit_hash"] = commit_sha
            fresh_item["eval_commit"] = commit_sha
            fresh_item["commit_tree"] = commit_tree
            fresh["last_evaluated_sha"] = commit_sha
            fresh["active_milestone_id"] = None
            save_ledger(fresh, workdir)
            print(f"[PASS] '{fresh_item['id']}' locked passes=true (eval={verdict}).")
            return 0
    except OSError as exc:
        print(f"[ERROR] Cannot lock ledger while recording PASS: {exc}", file=sys.stderr)
        return 2


def _record_eval_pass_all(
    workdir: pathlib.Path,
    expected_branch: str | None,
    receipt: dict[str, Any],
    commit_sha: str,
    commit_tree: str,
    commit_ref: str,
    verdict: str,
) -> int:
    try:
        with ledger_lock(workdir):
            fresh, load_err = load_ledger(workdir)
            if load_err or fresh is None:
                print(f"[ERROR] Cannot record PASS: {load_err or 'ledger missing'}", file=sys.stderr)
                return 2
            if fresh.get("branch") != expected_branch:
                print("[BRANCH_MISMATCH] Ledger branch changed during eval-pass.", file=sys.stderr)
                return 2
            fresh_receipt = fresh.get("branch_gate") or {}
            if not fresh_receipt.get("passed") or fresh_receipt.get("content_sha") != receipt.get("content_sha"):
                print("[BLOCKED] branch_gate receipt changed during eval-pass; re-run gate --all.", file=sys.stderr)
                return 1
            receipt_err = _validate_receipt_tree(fresh_receipt, commit_tree, commit_ref)
            if receipt_err:
                print(receipt_err, file=sys.stderr)
                return 1
            items = get_items(fresh)
            for item in items:
                item["eval_verdict"] = verdict
                item["passes"] = True
                item["status"] = "completed"
                item["commit_hash"] = commit_sha
                item["eval_commit"] = commit_sha
                item["commit_tree"] = commit_tree
            fresh["last_evaluated_sha"] = commit_sha
            fresh["active_milestone_id"] = None
            save_ledger(fresh, workdir)
            print(f"[PASS] All {len(items)} milestone(s) locked passes=true (eval={verdict}, sha={commit_sha[:7]}).")
            return 0
    except OSError as exc:
        print(f"[ERROR] Cannot lock ledger while recording PASS: {exc}", file=sys.stderr)
        return 2


def _eval_pass_all(workdir: pathlib.Path, data: dict[str, Any], args: argparse.Namespace) -> int:
    verdict = args.verdict.strip().upper()
    if verdict not in PASS_VERDICTS:
        print(f"[ERROR] Invalid verdict '{args.verdict}' for --all. Expected PASS or CLEAN_PASS.", file=sys.stderr)
        return 2
    receipt = data.get("branch_gate") or {}
    if not receipt.get("passed") or receipt.get("dirty") is not False:
        print("[BLOCKED] Missing clean branch_gate receipt; run 'dfs-cli gate --all' first.", file=sys.stderr)
        return 1
    if not args.commit or not args.commit.strip():
        print(
            "[BLOCKED] eval-pass --all PASS requires --commit with a clean, tree-matched branch_gate receipt.",
            file=sys.stderr,
        )
        return 1
    commit_ref = args.commit.strip()
    commit_sha, commit_tree, commit_err = _resolve_eval_commit(workdir, receipt, commit_ref)
    if commit_err or commit_sha is None or commit_tree is None:
        print(commit_err or "[BLOCKED] Invalid commit reference.", file=sys.stderr)
        return 1
    return _record_eval_pass_all(
        workdir, data.get("branch"), receipt, commit_sha, commit_tree, commit_ref, verdict
    )


def cmd_eval_pass(args: argparse.Namespace) -> int:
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
        return _eval_pass_all(workdir, data, args)
    item_id = (args.milestone or "").strip()
    if invalid := invalid_milestone_id_error(item_id):
        print(f"[ERROR] {invalid}", file=sys.stderr)
        return 2
    item = find_item(data, item_id)
    if not item:
        print(f"[ERROR] Milestone not found: {item_id}", file=sys.stderr)
        return 2

    verdict = args.verdict.strip().upper()
    if verdict == "REVISE":
        return _record_eval_revise(workdir, item["id"])
    if verdict not in PASS_VERDICTS:
        print(f"[ERROR] Invalid verdict '{args.verdict}'. Expected PASS, CLEAN_PASS, or REVISE.", file=sys.stderr)
        return 2

    receipt = item.get("gate_receipt") or {}
    if not receipt.get("passed"):
        print(f"[ERROR] Refusing eval-pass: mechanical gate has not passed for '{item['id']}'.", file=sys.stderr)
        return 1

    if not args.commit or not args.commit.strip():
        print("[BLOCKED] eval-pass PASS requires --commit with a clean, tree-matched gate receipt.", file=sys.stderr)
        return 1
    commit_ref = args.commit.strip()
    commit_sha, commit_tree, commit_err = _resolve_eval_commit(workdir, receipt, commit_ref)
    if commit_err:
        print(commit_err, file=sys.stderr)
        return 1

    return _record_eval_pass(
        workdir, item["id"], data.get("branch"), receipt,
        commit_sha, commit_tree, commit_ref, verdict,
    )


def cmd_pause(args: argparse.Namespace) -> int:
    workdir = _workdir(args)
    data, err = load_ledger(workdir)
    if err or not data:
        print(f"[ERROR] {err or 'Ledger not initialized.'}", file=sys.stderr)
        return 2

    target_id = (args.milestone or "").strip()
    if target_id:
        if invalid := invalid_milestone_id_error(target_id):
            print(f"[ERROR] {invalid}", file=sys.stderr)
            return 2
        item = find_item(data, target_id)
        if not item:
            print(f"[ERROR] Milestone not found: {target_id}", file=sys.stderr)
            return 2
        if item_passed(item):
            print(f"[ERROR] Cannot pause already passed milestone: {item['id']}", file=sys.stderr)
            return 1
        targets = [item]
    else:
        items = get_items(data)
        targets = [i for i in items if not item_passed(i) and i.get("status") == "in_progress"]
        if not targets:
            targets = [i for i in items if not item_passed(i) and i.get("status") == "paused"]
        if not targets:
            print("[ERROR] No in-progress milestone to pause. Specify --milestone <id>.", file=sys.stderr)
            return 1

    raw_reason = (args.reason or "").strip()
    reason = trim_summary(raw_reason, SUMMARY_CHAR_CAP) if raw_reason else ""
    for t in targets:
        t["status"] = "paused"
        if reason:
            t["pause_reason"] = reason
        else:
            t.pop("pause_reason", None)
    data["active_milestone_id"] = None
    save_ledger(data, workdir)
    ids = ", ".join(t["id"] for t in targets)
    suffix = f" (reason: {reason})" if reason else ""
    print(f"[PAUSED] Milestone(s) {ids} marked paused{suffix}.")
    return 0


def cmd_resume(args: argparse.Namespace) -> int:
    workdir = _workdir(args)
    data, err = load_ledger(workdir)
    if err:
        print(f"[ERROR] {err}", file=sys.stderr)
        return 2
    if not data:
        print(json.dumps({"active": False}) if args.json else "[INFO] No active ledger.")
        return 0
    items = get_items(data)
    nxt = next((i for i in items if not item_passed(i) and i.get("status") == "in_progress"), None)
    if nxt is None:
        nxt = next((i for i in items if not item_passed(i) and i.get("status") == "paused"), None)
    if nxt is None:
        nxt = next((i for i in items if not item_passed(i)), None)
    if nxt is None:
        print(json.dumps({"completed": True}) if args.json else "[OK] All milestones passed.")
        return 0
    if args.json:
        print(json.dumps(nxt, ensure_ascii=False, indent=2))
    else:
        reason = nxt.get("pause_reason")
        suffix = f" | reason={reason}" if reason else ""
        print(
            f"[RESUME] {nxt['id']} | status={nxt.get('status')} "
            f"| passes={item_passed(nxt)} | rework={nxt.get('rework_count', 0)}{suffix}"
        )
    return 0


def _incomplete_close_message(items: list[dict[str, Any]], passed: int, total: int) -> str:
    incomplete = []
    for i in items:
        if not item_passed(i):
            st = str(i.get("status") or "pending").upper()
            incomplete.append(f"{i.get('id')}: status={st}, eval={i.get('eval_verdict') or '-'}")
    detail = f" ({'; '.join(incomplete)})" if incomplete else ""
    return (
        f"[BLOCKED] Cannot close ledger: {passed}/{total} milestones passed{detail}. "
        "Complete remaining milestones or pass --force to close an incomplete ledger."
    )


def _seal_ledger(
    workdir: pathlib.Path, data: dict[str, Any], *, forced: bool, reason: str
) -> str | None:
    """Seal the ledger as closed and persist it; return the recorded HEAD sha."""
    data["status"] = "closed"
    data["closed_at"] = now_iso()
    sha = head_sha(workdir)
    if sha:
        data["closed_sha"] = sha
    data["active_milestone_id"] = None
    if forced:
        data["forced"] = True
        if reason:
            data["close_reason"] = reason
    save_ledger(data, workdir)
    return sha


def _emit_handoff_advisory(workdir: pathlib.Path) -> None:
    """Remind the operator to refresh a stale `.dfs/handoff.md` (never modifies it)."""
    warning = stale_handoff_warning(workdir)
    if warning:
        print(warning, file=sys.stderr)


def cmd_close(args: argparse.Namespace) -> int:
    workdir = _workdir(args)
    data, err = load_ledger(workdir)
    if err or not data:
        print(f"[ERROR] {err or 'Ledger not initialized.'}", file=sys.stderr)
        return 2
    force = bool(getattr(args, "force", False))
    if str(data.get("status") or "").strip().lower() != "closed":
        mismatch = ledger_binding_error(workdir, data)
        if mismatch:
            print(mismatch, file=sys.stderr)
            return 2

    items = get_items(data)
    total = len(items)
    passed = sum(1 for i in items if item_passed(i))
    if not (total > 0 and passed == total):
        if not force:
            print(_incomplete_close_message(items, passed, total), file=sys.stderr)
            return 1
        # Explicit --force escape hatch: seal the ledger but record that it was forced.
        _seal_ledger(workdir, data, forced=True, reason=(getattr(args, "reason", None) or "").strip())
        print(f"[WARN] Force-closed incomplete ledger ({passed}/{total} passed).")
        _emit_handoff_advisory(workdir)
        return 0

    sha = _seal_ledger(workdir, data, forced=False, reason="")
    print(f"[OK] Closed ledger (status=closed, sha={sha or 'none'}).")
    _emit_handoff_advisory(workdir)
    return 0


def cmd_reset(args: argparse.Namespace) -> int:
    workdir = _workdir(args)
    l_path = get_ledger_path(workdir)
    if l_path.is_file():
        l_path.unlink()
        print(f"[OK] Removed {l_path.as_posix()}.")
    else:
        print("[INFO] No ledger to remove.")
    return 0
