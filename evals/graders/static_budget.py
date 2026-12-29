"""L1 static budget, skill hygiene, and CLI contract sync grader."""
from __future__ import annotations

import os
import pathlib
import re
from typing import Any

EXPECTED_SKILLS: tuple[str, ...] = (
    "dfs-debug",
    "dfs-exec",
    "dfs-handoff",
    "dfs-interview",
    "dfs-plan",
    "dfs-repo",
    "dfs-review",
    "dfs-ship",
    "dfs-spec",
)
SKILLS_BY_VERSION = {
    5: EXPECTED_SKILLS,
    6: tuple(name for name in EXPECTED_SKILLS if name not in {"dfs-plan", "dfs-interview"}),
}
BANNED_TERMS: tuple[str, ...] = (
    "WORKMEMORY",  # dfs-leak-ignore
    "dfs-team",
    "dfs-grill",
    "coding-vault-search",  # dfs-leak-ignore
    "vault_exec_state.py",
)
TWO_WORD_NAMESPACES = frozenset({"handoff"})
CJK_RE = re.compile(r"[\u4e00-\u9fff\u3400-\u4dbf\u3000-\u303f\uff00-\uffef]")
MD_LINK_RE = re.compile(r"\[[^\]]+\]\(([^)\s]+)\)")
CLI_REF_RE = re.compile(r"\bdfs-cli\s+(?!v\d)([a-z][a-z-]*)(?:\s+([a-z][a-z-]*))?")


def default_paths() -> tuple[pathlib.Path, pathlib.Path, pathlib.Path]:
    """Return default (entry_file, skills_dir, contract_file) paths."""
    home = pathlib.Path.home()
    entry = pathlib.Path(os.environ["DFS_ENTRY_FILE"]) if os.environ.get("DFS_ENTRY_FILE") else home / ".claude" / "CLAUDE.md"
    skills = pathlib.Path(os.environ["DFS_SKILLS_DIR"]) if os.environ.get("DFS_SKILLS_DIR") else home / ".gemini" / "config" / "skills"
    repo_contract = pathlib.Path(__file__).resolve().parents[2] / "CLI-CONTRACT.md"
    catalog = repo_contract.with_name("FEATURES.md")
    contract = repo_contract if repo_contract.is_file() else catalog
    return entry, skills, contract


def estimate_approx_tokens(text: str) -> int:
    """Deterministic stdlib token heuristic: CJK * 1.5 + non-CJK / 3.8."""
    cjk_count = len(CJK_RE.findall(text))
    non_cjk_count = len(text) - cjk_count
    return round(cjk_count * 1.5 + non_cjk_count / 3.8)


def parse_frontmatter(text: str) -> tuple[dict[str, str], str]:
    """Extract simple YAML frontmatter (name, description) and body."""
    if not text.startswith("---"):
        return {}, text
    parts = text.split("---", 2)
    if len(parts) < 3:
        return {}, text
    meta: dict[str, str] = {}
    for line in parts[1].splitlines():
        m = re.match(r"^(name|description)\s*:\s*(.+)$", line.strip())
        if m:
            val = m.group(2).strip()
            if len(val) >= 2 and val[0] == val[-1] and val[0] in ('"', "'"):
                val = val[1:-1]
            meta[m.group(1)] = val
    return meta, parts[2].lstrip("\r\n")


def _extract_contract_commands(contract_file: pathlib.Path) -> set[str]:
    text = contract_file.read_text(encoding="utf-8")
    commands: set[str] = set()
    for line in text.splitlines():
        if contract_file.name == "FEATURES.md" and line.startswith("|"):
            for cmd in re.findall(r"`(run|inspect|receipt|check|install|handoff (?:rotate|verify))(?= |`)", line):
                commands.add(cmd)
        if "`dfs-cli " not in line:
            continue
        for top, sub in CLI_REF_RE.findall(line):
            cmd = f"{top} {sub}" if top in TWO_WORD_NAMESPACES and sub else top
            commands.add(cmd)
    return commands


def _check_skill_files(
    skill_dir: pathlib.Path, declared_cmds: set[str]
) -> dict[str, Any]:
    broken_links: list[str] = []
    crlf_files: list[str] = []
    cjk_files: list[str] = []
    banned_hits: list[str] = []
    unknown_cmds: list[str] = []

    for path in sorted(skill_dir.rglob("*")):
        if not path.is_file():
            continue
        raw = path.read_bytes()
        rel = path.relative_to(skill_dir).as_posix()
        if b"\r\n" in raw:
            crlf_files.append(rel)
        if path.suffix.lower() not in {".md", ".py", ".sh", ".yml", ".yaml", ".json", ".txt"}:
            continue
        text = raw.decode("utf-8", errors="replace")
        if CJK_RE.search(text):
            cjk_files.append(rel)
        for term in BANNED_TERMS:
            if term in text:
                banned_hits.append(f"{rel}:{term}")
        if path.suffix.lower() == ".md":
            _scan_md_file(path, skill_dir, text, declared_cmds, broken_links, unknown_cmds)

    return {
        "broken_links": broken_links,
        "crlf_files": crlf_files,
        "cjk_files": cjk_files,
        "banned_hits": banned_hits,
        "unknown_cmds": unknown_cmds,
    }


def _scan_md_file(
    path: pathlib.Path,
    skill_dir: pathlib.Path,
    text: str,
    declared_cmds: set[str],
    broken_links: list[str],
    unknown_cmds: list[str],
) -> None:
    rel = path.relative_to(skill_dir).as_posix()
    for target in MD_LINK_RE.findall(text):
        if target.startswith(("http://", "https://", "mailto:", "#", "{", "<")):
            continue
        clean = target.split("#", 1)[0]
        if clean and not (path.parent / clean).exists():
            broken_links.append(f"{rel}->{target}")
    if path.name == "SKILL.md" or path.parent.name == "references":
        for top, sub in CLI_REF_RE.findall(text):
            if top in TWO_WORD_NAMESPACES and not sub:
                if not any(c.startswith(f"{top} ") for c in declared_cmds):
                    unknown_cmds.append(f"{rel}:dfs-cli {top}")
                continue
            cmd = f"{top} {sub}" if top in TWO_WORD_NAMESPACES and sub else top
            if cmd not in declared_cmds:
                unknown_cmds.append(f"{rel}:dfs-cli {cmd}")


def _make_check(name: str, passed: bool, detail: str, metric: Any) -> dict[str, Any]:
    return {"name": name, "passed": passed, "detail": detail, "metric": metric}


def validate_pack(root: pathlib.Path, names: tuple[str, ...]) -> None:
    found = {p.name for p in root.glob("dfs-*") if p.is_dir()}
    if found != set(names):
        raise ValueError(f"Missing or unexpected skills: {sorted(found ^ set(names))}")
    versions = set()
    for name in names:
        text = (root / name / "SKILL.md").read_text(encoding="utf-8")
        meta, _ = parse_frontmatter(text)
        version = re.search(r"(?m)^ +version: +([^\s]+)", text.split("---", 2)[1]) if meta else None
        if meta.get("name") != name or not meta.get("description") or not version:
            raise ValueError(f"Invalid skill metadata: {name}")
        if names == SKILLS_BY_VERSION[6] and re.search(r"\bdfs-(?:plan|interview)\b", text):
            raise ValueError(f"Retired skill reference in {name}")
        versions.add(version[1])
    if len(versions) != 1:
        raise ValueError("Mixed skill release metadata")


def run_static_budget(
    entry_file: pathlib.Path,
    skills_dir: pathlib.Path,
    contract_file: pathlib.Path,
    names: tuple[str, ...] = EXPECTED_SKILLS,
) -> dict[str, Any]:
    """Run all L1 static budget, hygiene, and CLI contract checks."""
    checks: list[dict[str, Any]] = []
    entry_text = entry_file.read_text(encoding="utf-8") if entry_file.is_file() else ""
    entry_tokens = estimate_approx_tokens(entry_text)
    checks.append(_make_check(
        "entry_token_budget",
        entry_file.is_file() and entry_tokens < 1500,
        f"{entry_tokens} < 1500 approx_tokens ({entry_file})",
        entry_tokens,
    ))

    declared_cmds = _extract_contract_commands(contract_file) if contract_file.is_file() else set()
    dfs_dirs = sorted(
        p for p in skills_dir.iterdir() if p.is_dir() and p.name.startswith("dfs-")
    ) if skills_dir.is_dir() else []
    found_names = tuple(p.name for p in dfs_dirs)
    try:
        validate_pack(skills_dir, names)
        detail = f"found={len(names)}"
        valid = True
    except (ValueError, OSError) as exc:
        detail, valid = str(exc), False
    checks.append(_make_check(f"exact_{len(names)}_skills", valid, detail, list(found_names)))

    fm_tokens = 0
    over_120: list[str] = []
    agg = {"broken_links": [], "crlf_files": [], "cjk_files": [], "banned_hits": [], "unknown_cmds": []}
    for sdir in dfs_dirs:
        sm = sdir / "SKILL.md"
        if sm.is_file():
            meta, body = parse_frontmatter(sm.read_text(encoding="utf-8"))
            fm_tokens += estimate_approx_tokens(f"{meta.get('name', '')}\n{meta.get('description', '')}")
            body_lines = len(body.splitlines())
            if body_lines > 120:
                over_120.append(f"{sdir.name}:{body_lines}")
        else:
            over_120.append(f"{sdir.name}:missing_SKILL.md")
        res = _check_skill_files(sdir, declared_cmds)
        for k, vals in res.items():
            agg[k].extend(f"{sdir.name}/{v}" for v in vals)

    checks.append(_make_check("frontmatter_token_budget", fm_tokens < 1800, f"{fm_tokens} < 1800 approx_tokens", fm_tokens))
    checks.append(_make_check("skill_body_max_120_lines", not over_120, ", ".join(over_120) or "all <= 120", len(over_120)))
    checks.append(_make_check("zero_broken_links", not agg["broken_links"], ", ".join(agg["broken_links"]) or "0 broken", len(agg["broken_links"])))
    checks.append(_make_check("zero_crlf_files", not agg["crlf_files"], ", ".join(agg["crlf_files"]) or "0 CRLF", len(agg["crlf_files"])))
    checks.append(_make_check("zero_cjk_in_skills", not agg["cjk_files"], ", ".join(agg["cjk_files"]) or "0 CJK", len(agg["cjk_files"])))
    checks.append(_make_check("zero_banned_terms", not agg["banned_hits"], ", ".join(agg["banned_hits"]) or "0 banned", len(agg["banned_hits"])))
    checks.append(_make_check(
        "cli_contract_sync",
        bool(declared_cmds) and not agg["unknown_cmds"],
        ", ".join(agg["unknown_cmds"]) or f"all refs in {len(declared_cmds)} contract cmds",
        len(agg["unknown_cmds"]),
    ))

    return {
        "level": "l1",
        "passed": all(c["passed"] for c in checks),
        "approx_tokens": {"entry_file": entry_tokens, "frontmatter_total": fm_tokens},
        "checks": checks,
    }


def format_l1_markdown(result: dict[str, Any]) -> str:
    """Format L1 static budget result as a concise Markdown table."""
    status = "PASS" if result["passed"] else "FAIL"
    lines = [
        f"# L1 Static Budget & Hygiene Report ({status})",
        "",
        "| Check | Status | Detail |",
        "|---|---|---|",
    ]
    for c in result["checks"]:
        tag = "PASS" if c["passed"] else "FAIL"
        lines.append(f"| `{c['name']}` | {tag} | {c['detail']} |")
    return "\n".join(lines) + "\n"
