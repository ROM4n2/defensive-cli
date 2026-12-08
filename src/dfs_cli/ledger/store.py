"""Storage, contract parsing, and scope-whitelist helpers for `.dfs/ledger.json`."""
from __future__ import annotations

import contextlib
import datetime
import fnmatch
import hashlib
import json
import os
import pathlib
import re
import stat
from collections.abc import Iterator
from typing import Any

from ..common.fsio import write_text
from ..common.gitops import branch_label, branch_labels_match, git_dir, run_git, run_git_bytes

LEDGER_REL_PATH = pathlib.Path(".dfs") / "ledger.json"
ARCHIVE_REL_DIR = pathlib.Path(".dfs") / "archive"
CONTRACT_REL_PATH = pathlib.Path(".dfs") / "contract.json"
CONTRACT_FILENAMES = {".dfs/ledger.json", "contract.json", ".dfs/contract.json"}
SCHEMA_VERSION = "4.0.0"
SUMMARY_CHAR_CAP = 200
PASS_VERDICTS = {"PASS", "CLEAN PASS", "CLEAN_PASS"}
# Wave-namespaced IDs (`M0-1`, `D1-2`) extend the flat `M1` / `D1` form; `Task-<n>` is what
# `parse_plan_markdown` emits for `## Task <n>` headings, so it stays allowlisted.
MILESTONE_ID_RE = re.compile(r"^(?:M|D|Task-)\d+(?:-\d+)?$", re.IGNORECASE)
MILESTONE_ID_HINT = "M1, M0-1, D1, D0-1, or Task-<n>"


def now_iso() -> str:
    return datetime.datetime.now().replace(microsecond=0).isoformat()


def normalize_rel(path_str: str) -> str:
    p = path_str.strip().replace("\\", "/")
    while p.startswith("./"):
        p = p[2:]
    return p


def normalize_git_path(path_str: str) -> str:
    return path_str


def trim_summary(text: str, cap: int = SUMMARY_CHAR_CAP) -> str:
    lines = [ln.strip() for ln in text.splitlines() if ln.strip()]
    tail = lines[-1] if lines else ""
    if len(tail) <= cap:
        return tail
    return tail[: cap - 3] + "..."


def sha256_text(text: str) -> str:
    return hashlib.sha256(text.encode("utf-8", errors="replace")).hexdigest()[:16]


def is_valid_milestone_id(raw: str | None) -> bool:
    """True when `raw` matches the milestone-ID allowlist (no separators, spaces, or traversal)."""
    return bool(MILESTONE_ID_RE.match(str(raw or "").strip()))


def invalid_milestone_id_error(raw: str | None) -> str | None:
    """Return a bare diagnostic for an unsafe/unlisted milestone ID, else None."""
    value = str(raw or "").strip()
    if not value:
        return "Milestone ID must not be empty."
    if is_valid_milestone_id(value):
        return None
    return (
        f"Invalid milestone ID {value!r}: expected {MILESTONE_ID_HINT}. "
        "IDs allow only letters, digits, and single hyphens (no path separators, "
        "spaces, or '..' segments), so they can never escape the .dfs/ directory."
    )


def normalize_git_dir(raw: str | pathlib.Path | None) -> str:
    """Return an absolute, symlink-resolved, case-normalized git-dir string for comparison."""
    text = str(raw or "").strip()
    if not text:
        return ""
    try:
        resolved = pathlib.Path(text).expanduser().resolve()
    except OSError:
        resolved = pathlib.Path(text).absolute()
    return os.path.normcase(str(resolved))


def worktree_git_dir(workdir: pathlib.Path) -> str:
    """Return the normalized absolute git directory of `workdir` (`''` when unresolvable)."""
    resolved = git_dir(workdir)
    return normalize_git_dir(resolved) if resolved is not None else ""


def branch_mismatch(workdir: pathlib.Path, expected: str | None) -> str | None:
    expected = str(expected or "").strip()
    if not expected:
        return None
    current = branch_label(workdir)
    if branch_labels_match(current, expected):
        return None
    return (
        f"[BRANCH_MISMATCH] Ledger expects branch '{expected}', current HEAD is '{current}'. "
        "Ledger state is never rebound automatically; switch back or re-init the ledger."
    )


def ledger_binding_error(workdir: pathlib.Path, data: dict[str, Any] | None) -> str | None:
    """Hard-fail when `.dfs/ledger.json` belongs to another worktree or branch (never rebinds)."""
    if not data:
        return None
    recorded_dir = str(data.get("worktree_git_dir") or "").strip()
    if recorded_dir:
        current_dir = worktree_git_dir(workdir)
        if current_dir and normalize_git_dir(recorded_dir) != current_dir:
            return (
                "[WORKTREE_MISMATCH] .dfs/ledger.json belongs to another git worktree "
                f"(recorded={recorded_dir}; current={current_dir}). .dfs/ must NOT be shared across "
                "git worktrees (for example via junction/symlink); give each worktree its own "
                ".dfs/ directory."
            )
    return branch_mismatch(workdir, data.get("branch"))


def record_ledger_binding(workdir: pathlib.Path, data: dict[str, Any]) -> None:
    """Fill (never overwrite) the ledger's branch and worktree binding before a state write."""
    if not str(data.get("branch") or "").strip():
        data["branch"] = branch_label(workdir)
    if not str(data.get("worktree_git_dir") or "").strip():
        current_dir = worktree_git_dir(workdir)
        if current_dir:
            data["worktree_git_dir"] = current_dir


def milestone_base_sha(data: dict[str, Any], item: dict[str, Any]) -> str | None:
    if item.get("base_sha"):
        return str(item["base_sha"])
    previous_commit = None
    for previous in get_items(data):
        if previous is item:
            break
        if item_passed(previous) and previous.get("eval_commit"):
            previous_commit = str(previous["eval_commit"])
    return previous_commit or data.get("base_sha")


def _hash_worktree_path(path: pathlib.Path, digest: Any, *, missing_ok: bool) -> str | None:
    try:
        info = path.lstat()
    except FileNotFoundError:
        if missing_ok:
            digest.update(b"missing")
            return None
        return f"file disappeared while binding Git state: {path}"
    except OSError as exc:
        return f"cannot stat '{path}': {exc}"
    if stat.S_ISLNK(info.st_mode):
        try:
            content = os.fsencode(os.readlink(path))
        except OSError as exc:
            return f"cannot read symlink '{path}': {exc}"
        digest.update(b"symlink")
        digest.update(len(content).to_bytes(8, "big"))
        digest.update(content)
        return None
    if stat.S_ISDIR(info.st_mode):
        digest.update(b"directory")
        return None
    if not stat.S_ISREG(info.st_mode):
        digest.update(b"other")
        digest.update(str(info.st_mode).encode("ascii"))
        return None
    digest.update(b"file")
    digest.update(str(info.st_mode).encode("ascii"))
    digest.update(info.st_size.to_bytes(8, "big"))
    try:
        with path.open("rb") as handle:
            read = 0
            while chunk := handle.read(1024 * 1024):
                digest.update(chunk)
                read += len(chunk)
    except OSError as exc:
        return f"cannot read '{path}': {exc}"
    try:
        after = path.stat()
    except OSError as exc:
        return f"cannot re-stat '{path}': {exc}"
    if read != info.st_size or after.st_size != info.st_size or after.st_mtime_ns != info.st_mtime_ns:
        return f"file changed while binding Git state: {path}"
    return None


def _hash_tracked_worktree(workdir: pathlib.Path, digest: Any) -> str | None:
    proc = run_git_bytes(workdir, "ls-files", "--stage", "-z")
    if proc.returncode != 0:
        return proc.stderr.decode("utf-8", errors="replace").strip() or "git ls-files --stage failed"
    for entry in proc.stdout.split(b"\0"):
        if not entry:
            continue
        meta, raw_path = entry.split(b"\t", 1)
        rel = normalize_git_path(os.fsdecode(raw_path))
        if not rel or rel == ".dfs" or rel.startswith(".dfs/"):
            continue
        digest.update(b"tracked")
        digest.update(len(entry).to_bytes(8, "big"))
        digest.update(entry)
        if meta.startswith(b"160000 "):
            digest.update(b"gitlink")
            continue
        error = _hash_worktree_path(workdir / rel, digest, missing_ok=True)
        if error:
            return error
    return None


def _resolve_git_head_tree(workdir: pathlib.Path) -> tuple[str | None, str | None, str | None]:
    head_proc = run_git(workdir, "rev-parse", "HEAD")
    tree_proc = run_git(workdir, "rev-parse", "HEAD^{tree}")
    if head_proc.returncode != 0 or tree_proc.returncode != 0:
        return None, None, (head_proc.stderr or tree_proc.stderr or "cannot resolve HEAD tree").strip()
    return head_proc.stdout.strip(), tree_proc.stdout.strip(), None


def git_content_state(workdir: pathlib.Path) -> tuple[dict[str, Any] | None, str | None]:
    head, tree, state_err = _resolve_git_head_tree(workdir)
    if state_err or head is None or tree is None:
        return None, state_err
    digest = hashlib.sha256()
    dirty = False
    excluded = (".", ":(exclude).dfs", ":(exclude).dfs/**")
    for label, args in (
        ("staged", ("diff", "--cached", "--binary", "--no-ext-diff", "--no-color", "--", *excluded)),
        ("unstaged", ("diff", "--binary", "--no-ext-diff", "--no-color", "--", *excluded)),
    ):
        proc = run_git_bytes(workdir, *args)
        if proc.returncode != 0:
            message = proc.stderr.decode("utf-8", errors="replace").strip()
            return None, message or f"git {label} diff failed"
        raw = proc.stdout
        dirty = dirty or bool(raw)
        digest.update(label.encode("ascii"))
        digest.update(len(raw).to_bytes(8, "big"))
        digest.update(raw)

    state_err = _hash_tracked_worktree(workdir, digest)
    if state_err:
        return None, state_err

    untracked_proc = run_git_bytes(
        workdir, "ls-files", "--others", "--exclude-standard", "-z", "--", *excluded
    )
    if untracked_proc.returncode != 0:
        message = untracked_proc.stderr.decode("utf-8", errors="replace").strip()
        return None, message or "git ls-files failed"
    for raw_path in untracked_proc.stdout.split(b"\0"):
        rel = normalize_git_path(os.fsdecode(raw_path))
        if not rel or rel == ".dfs" or rel.startswith(".dfs/"):
            continue
        dirty = True
        digest.update(b"untracked")
        digest.update(len(raw_path).to_bytes(8, "big"))
        digest.update(raw_path)
        error = _hash_worktree_path(workdir / rel, digest, missing_ok=False)
        if error:
            return None, error

    final_head, final_tree, state_err = _resolve_git_head_tree(workdir)
    if state_err or final_head != head or final_tree != tree:
        return None, state_err or "Git HEAD/tree changed while binding gate state; re-run gate."

    dirty_digest = digest.hexdigest()
    content_sha = hashlib.sha256(
        f"head={head}\ntree={tree}\ndirty={dirty_digest}\n".encode("utf-8")
    ).hexdigest()[:16]
    return {
        "head_sha": head,
        "tree_sha": tree,
        "dirty": dirty,
        "content_sha": content_sha,
    }, None


def parse_csv(raw: str | None) -> list[str]:
    if not raw:
        return []
    return [part.strip() for part in raw.split(",") if part.strip()]


def get_ledger_path(workdir: pathlib.Path | None = None) -> pathlib.Path:
    base = workdir if workdir is not None else pathlib.Path.cwd()
    return base / LEDGER_REL_PATH


@contextlib.contextmanager
def ledger_lock(workdir: pathlib.Path) -> Iterator[None]:
    lock_path = get_ledger_path(workdir).with_suffix(".lock")
    lock_path.parent.mkdir(parents=True, exist_ok=True)
    fd = os.open(lock_path, os.O_RDWR | os.O_CREAT, 0o600)
    locked = False
    try:
        if os.fstat(fd).st_size == 0:
            os.write(fd, b"\0")
        if os.name == "nt":
            import msvcrt

            os.lseek(fd, 0, os.SEEK_SET)
            msvcrt.locking(fd, msvcrt.LK_LOCK, 1)
        else:
            import fcntl

            fcntl.flock(fd, fcntl.LOCK_EX)
        locked = True
        yield
    finally:
        if locked:
            if os.name == "nt":
                import msvcrt

                os.lseek(fd, 0, os.SEEK_SET)
                msvcrt.locking(fd, msvcrt.LK_UNLCK, 1)
            else:
                import fcntl

                fcntl.flock(fd, fcntl.LOCK_UN)
        os.close(fd)


def load_ledger(workdir: pathlib.Path | None = None) -> tuple[dict[str, Any] | None, str | None]:
    """Return `(data, error_msg)`. Missing file -> `(None, None)`; corrupt -> `(None, err)`."""
    l_path = get_ledger_path(workdir)
    if not l_path.is_file():
        return None, None
    try:
        data = json.loads(l_path.read_text(encoding="utf-8"))
    except Exception as exc:
        return None, f"corrupt ledger '{LEDGER_REL_PATH.as_posix()}': {exc}"
    if not isinstance(data, dict):
        return None, f"corrupt ledger '{LEDGER_REL_PATH.as_posix()}': root must be JSON object"
    return data, None


def save_ledger(data: dict[str, Any], workdir: pathlib.Path | None = None) -> None:
    """Persist `.dfs/ledger.json` atomically as UTF-8 with LF-only newlines."""
    l_path = get_ledger_path(workdir)
    data["last_updated"] = now_iso()
    write_text(l_path, json.dumps(data, ensure_ascii=False, indent=2) + "\n")


def get_items(data: dict[str, Any]) -> list[dict[str, Any]]:
    if "milestones" in data:
        return list(data.get("milestones") or [])
    return list(data.get("tasks") or [])


def find_item(data: dict[str, Any], item_id: str) -> dict[str, Any] | None:
    target = item_id.strip().lower()
    items = data.get("milestones") if "milestones" in data else data.get("tasks", [])
    for item in items or []:
        if str(item.get("id", "")).lower() == target:
            return item
    return None


def item_passed(item: dict[str, Any]) -> bool:
    if "passes" in item:
        return bool(item["passes"])
    return item.get("status") == "completed"


def active_milestone_id(data: dict[str, Any] | None) -> str:
    """Return active/next unpassed milestone ID, or 'none' when ledger is absent or finished."""
    if not data:
        return "none"
    explicit = data.get("active_milestone_id")
    if explicit:
        return str(explicit)
    items = get_items(data)
    for status in ("in_progress", "paused"):
        for item in items:
            if not item_passed(item) and item.get("status") == status:
                return str(item.get("id"))
    for item in items:
        if not item_passed(item):
            return str(item.get("id"))
    return "none"


def is_ledger_sealed(data: dict[str, Any] | None) -> bool:
    """A ledger is sealed when explicitly closed or when every milestone already passed."""
    if not data:
        return False
    if str(data.get("status") or "").strip().lower() == "closed":
        return True
    items = get_items(data)
    return bool(items) and all(item_passed(item) for item in items)


def sanitize_ref(raw: str) -> str:
    """Reduce a branch name to a filename-safe fragment (never empty)."""
    cleaned = re.sub(r"[^A-Za-z0-9._-]+", "-", (raw or "").strip())
    return cleaned.strip("-._") or "unknown"


def archive_ledger(
    data: dict[str, Any], workdir: pathlib.Path, fallback_branch: str = ""
) -> pathlib.Path:
    """Move `.dfs/ledger.json` into `.dfs/archive/ledger-<UTC>-<branch>.json`; return the archive path."""
    branch = str(data.get("branch") or "").strip() or fallback_branch
    stamp = datetime.datetime.now(datetime.timezone.utc).strftime("%Y%m%dT%H%M%SZ")
    stem = f"ledger-{stamp}-{sanitize_ref(branch)}"
    archive_dir = workdir / ARCHIVE_REL_DIR
    archive_dir.mkdir(parents=True, exist_ok=True)
    dest = archive_dir / f"{stem}.json"
    counter = 2
    while dest.exists():
        dest = archive_dir / f"{stem}-{counter}.json"
        counter += 1
    get_ledger_path(workdir).replace(dest)
    return dest


def archive_contract(workdir: pathlib.Path, fallback_branch: str = "") -> pathlib.Path:
    """Move `.dfs/contract.json` into `.dfs/archive/contract-<UTC>-<branch>.json`; return the archive path."""
    branch = fallback_branch
    stamp = datetime.datetime.now(datetime.timezone.utc).strftime("%Y%m%dT%H%M%SZ")
    stem = f"contract-{stamp}-{sanitize_ref(branch)}"
    archive_dir = workdir / ARCHIVE_REL_DIR
    archive_dir.mkdir(parents=True, exist_ok=True)
    dest = archive_dir / f"{stem}.json"
    counter = 2
    while dest.exists():
        dest = archive_dir / f"{stem}-{counter}.json"
        counter += 1
    (workdir / CONTRACT_REL_PATH).replace(dest)
    return dest


def ledger_state_label(data: dict[str, Any] | None, current: str) -> str:
    """Exact ledger snapshot for handoff frontmatter: none | closed | off-branch | completed | <milestone>."""
    if not data:
        return "none"
    items = get_items(data)
    passed = sum(1 for item in items if item_passed(item))
    total = len(items)
    ledger_branch = str(data.get("branch") or "").strip()
    if str(data.get("status") or "").strip().lower() == "closed":
        return f"closed ({ledger_branch or '-'})"
    if ledger_branch and ledger_branch != current:
        return f"off-branch ({ledger_branch} != {current}, {passed}/{total})"
    if items and passed == total:
        return f"completed ({passed}/{total}, unclosed)"
    return f"{active_milestone_id(data)} ({passed}/{total})"


def make_milestone(
    m_id: str,
    files_allow: list[str] | None = None,
    test_cmd: str | None = None,
    gate_cmd: str | None = None,
    risk_tags: list[str] | None = None,
    eval_required: bool = True,
) -> dict[str, Any]:
    return {
        "id": m_id.strip(),
        "files_allow": [normalize_rel(p) for p in (files_allow or []) if p.strip()],
        "test_cmd": (test_cmd or "").strip() or None,
        "gate_cmd": (gate_cmd or "").strip() or None,
        "risk_tags": [t.strip() for t in (risk_tags or []) if t.strip()],
        "eval_required": bool(eval_required),
        "status": "pending",
        "passes": False,
        "rework_count": 0,
        "base_sha": None,
        "gate_receipt": None,
        "eval_verdict": None,
        "commit_hash": None,
        "eval_commit": None,
        "commit_tree": None,
    }


def parse_spec_json(
    spec_path: pathlib.Path,
    *,
    branch: str | None,
    test_cmd: str | None,
    gate_cmd: str | None,
    rework_limit: int,
) -> tuple[dict[str, Any] | None, str | None]:
    if not spec_path.is_file():
        return None, f"spec file not found: {spec_path}"
    try:
        spec = json.loads(spec_path.read_text(encoding="utf-8"))
    except Exception as exc:
        return None, f"invalid spec JSON: {exc}"
    raw_items = spec.get("milestones")
    if not isinstance(raw_items, list) or not raw_items:
        return None, "spec JSON must contain non-empty 'milestones' array"
    milestones: list[dict[str, Any]] = []
    for idx, entry in enumerate(raw_items, 1):
        if not isinstance(entry, dict) or not entry.get("id"):
            return None, f"spec milestone #{idx} must be an object with non-empty 'id'"
        invalid = invalid_milestone_id_error(str(entry["id"]))
        if invalid:
            return None, f"spec milestone #{idx}: {invalid}"
        milestones.append(
            make_milestone(
                m_id=str(entry["id"]),
                files_allow=list(entry.get("files_allow") or []),
                test_cmd=entry.get("test_cmd"),
                gate_cmd=entry.get("gate_cmd"),
                risk_tags=list(entry.get("risk_tags") or []),
                eval_required=entry.get("eval_required", True),
            )
        )
    return {
        "schema_version": SCHEMA_VERSION,
        "branch": str(spec.get("branch") or branch or "").strip() or None,
        "test_cmd": str(spec.get("test_cmd") or test_cmd or "").strip() or None,
        "gate_cmd": str(spec.get("gate_cmd") or gate_cmd or "").strip() or None,
        "rework_limit": int(spec.get("rework_limit", rework_limit)),
        "active_milestone_id": None,
        "created_at": now_iso(),
        "last_updated": now_iso(),
        "milestones": milestones,
    }, None


def parse_plan_markdown(plan_path: pathlib.Path) -> tuple[list[dict[str, Any]], str | None]:
    if not plan_path.is_file():
        return [], f"plan file not found: {plan_path}"
    content = plan_path.read_text(encoding="utf-8", errors="replace")
    milestones: list[dict[str, Any]] = []
    seen: set[str] = set()
    for line in content.splitlines():
        stripped = line.strip()
        m_task = re.match(r"^#{2,3}\s+(?:Task|Milestone)\s+(\d+)\b", stripped, re.IGNORECASE)
        m_short = re.match(r"^#{2,3}\s+(M\d+)\b", stripped, re.IGNORECASE)
        if m_task:
            prefix = "M" if stripped.lower().lstrip("# ").startswith("milestone") else "Task-"
            m_id = f"{prefix}{m_task.group(1)}"
        elif m_short:
            m_id = m_short.group(1).upper()
        else:
            continue
        if m_id.lower() in seen:
            continue
        seen.add(m_id.lower())
        milestones.append(make_milestone(m_id=m_id))
    return milestones, None


def matches_whitelist(path_rel: str, allow_patterns: list[str]) -> bool:
    norm = normalize_git_path(path_rel)
    for pat in allow_patterns:
        p = normalize_rel(pat)
        if p.endswith("/") and norm.startswith(p):
            return True
        if norm == p or fnmatch.fnmatch(norm, p):
            return True
    return False


def ignored_meta_files(data: dict[str, Any]) -> set[str]:
    ignored = set(CONTRACT_FILENAMES)
    spec_file = data.get("spec_file")
    if spec_file:
        ignored.add(normalize_rel(str(spec_file)))
    return ignored
