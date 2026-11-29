"""Storage, contract parsing, and scope-whitelist helpers for `.dfs/ledger.json`."""
from __future__ import annotations

import datetime
import fnmatch
import hashlib
import json
import pathlib
import re
from typing import Any

from ..common.fsio import atomic_replace

LEDGER_REL_PATH = pathlib.Path(".dfs") / "ledger.json"
ARCHIVE_REL_DIR = pathlib.Path(".dfs") / "archive"
CONTRACT_REL_PATH = pathlib.Path(".dfs") / "contract.json"
CONTRACT_FILENAMES = {".dfs/ledger.json", "contract.json", ".dfs/contract.json"}
SCHEMA_VERSION = "4.0.0"
SUMMARY_CHAR_CAP = 200
PASS_VERDICTS = {"PASS", "CLEAN PASS", "CLEAN_PASS"}


def now_iso() -> str:
    return datetime.datetime.now().replace(microsecond=0).isoformat()


def normalize_rel(path_str: str) -> str:
    p = path_str.strip().replace("\\", "/")
    while p.startswith("./"):
        p = p[2:]
    return p


def trim_summary(text: str, cap: int = SUMMARY_CHAR_CAP) -> str:
    lines = [ln.strip() for ln in text.splitlines() if ln.strip()]
    tail = lines[-1] if lines else ""
    if len(tail) <= cap:
        return tail
    return tail[: cap - 3] + "..."


def sha256_text(text: str) -> str:
    return hashlib.sha256(text.encode("utf-8", errors="replace")).hexdigest()[:16]


def parse_csv(raw: str | None) -> list[str]:
    if not raw:
        return []
    return [part.strip() for part in raw.split(",") if part.strip()]


def get_ledger_path(workdir: pathlib.Path | None = None) -> pathlib.Path:
    base = workdir if workdir is not None else pathlib.Path.cwd()
    return base / LEDGER_REL_PATH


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
    l_path = get_ledger_path(workdir)
    data["last_updated"] = now_iso()
    payload = (json.dumps(data, ensure_ascii=False, indent=2) + "\n").encode("utf-8")
    atomic_replace(l_path, payload)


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
        "gate_receipt": None,
        "eval_verdict": None,
        "commit_hash": None,
    }


def parse_spec_json(
    spec_path: pathlib.Path, *, branch: str | None, gate_cmd: str | None, rework_limit: int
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
    norm = normalize_rel(path_rel)
    for pat in allow_patterns:
        p = normalize_rel(pat)
        if p.endswith("/") and norm.startswith(p):
            return True
        if norm == p or fnmatch.fnmatch(norm, p):
            return True
    return False


def preceding_passed_allow(data: dict[str, Any], item: dict[str, Any]) -> list[str]:
    target_id = str(item.get("id", "")).lower()
    allowed: list[str] = []
    for prev in get_items(data):
        if prev is item or str(prev.get("id", "")).lower() == target_id:
            break
        if item_passed(prev):
            allowed.extend(prev.get("files_allow") or [])
    return allowed


def ignored_meta_files(data: dict[str, Any]) -> set[str]:
    ignored = set(CONTRACT_FILENAMES)
    spec_file = data.get("spec_file")
    if spec_file:
        ignored.add(normalize_rel(str(spec_file)))
    return ignored
