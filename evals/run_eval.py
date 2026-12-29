"""Unified CLI entrypoint for L1 static budget and L2 routing evaluations."""
from __future__ import annotations

import argparse
import datetime
import hashlib
import json
import os
import pathlib
import re
import sys
from typing import Any

REPO_ROOT = pathlib.Path(__file__).resolve().parent.parent
if str(REPO_ROOT) not in sys.path:
    sys.path.insert(0, str(REPO_ROOT))

from evals.graders.routing_grader import (  # noqa: E402
    compare_baseline,
    format_l2_markdown,
    grade_routing_results,
    save_baseline,
)
from evals.graders.static_budget import (  # noqa: E402
    SKILLS_BY_VERSION,
    default_paths,
    format_l1_markdown,
    run_static_budget,
)
from evals.runners.api_tool_sim import (  # noqa: E402
    load_routing_cases,
    resolve_api_config,
    run_dry_run,
    run_live_trials,
)


def build_parser() -> argparse.ArgumentParser:
    """Build CLI argument parser."""
    entry_def, skills_def, contract_def = default_paths()
    p = argparse.ArgumentParser(description="DFS L1 + L2 Personal Harness Eval Suite")
    p.add_argument("--level", choices=["l1", "l2", "all"], default="all")
    p.add_argument("--entry-file", type=pathlib.Path, default=entry_def)
    p.add_argument("--skills-dir", type=pathlib.Path, default=skills_def)
    p.add_argument("--contract-file", type=pathlib.Path, default=contract_def)
    p.add_argument("--skills-version", type=int, choices=SKILLS_BY_VERSION, default=5)
    p.add_argument("--cases-file", type=pathlib.Path)
    p.add_argument("--model", default=None)
    p.add_argument("--base-url", default=None)
    p.add_argument("--trials", type=int, default=1)
    p.add_argument("--temperature", type=float, default=None)
    p.add_argument("--concurrency", type=int, default=4)
    p.add_argument("--category", default=None)
    p.add_argument("--case-id", default=None)
    p.add_argument("--dry-run", action="store_true")
    p.add_argument("--save-baseline", action="store_true")
    p.add_argument("--compare-baseline", action="store_true")
    p.add_argument("--baseline-file", type=pathlib.Path)
    p.add_argument("--keep", type=int, default=5, help="Max report pairs to retain per level (default: 5)")
    return p


REPORT_NAME_RE = re.compile(r"^(\d{8}T\d{6}Z)-([A-Za-z0-9_-]+)\.(json|md)$")


def _prune_reports(reports_dir: pathlib.Path, keep: int) -> list[pathlib.Path]:
    """Prune older report sets per level, retaining at most `keep` newest stems."""
    if keep < 0:
        raise ValueError("--keep must be >= 0")
    if not reports_dir.is_dir():
        return []
    grouped: dict[str, dict[str, list[pathlib.Path]]] = {}
    for entry in reports_dir.iterdir():
        if not entry.is_file():
            continue
        match = REPORT_NAME_RE.match(entry.name)
        if not match:
            continue
        ts, level, _ = match.groups()
        grouped.setdefault(level, {}).setdefault(f"{ts}-{level}", []).append(entry)

    removed: list[pathlib.Path] = []
    for stems in grouped.values():
        ordered = sorted(stems.keys())
        stale = ordered if keep == 0 else ordered[:-keep]
        for stem in stale:
            for path in sorted(stems[stem]):
                path.unlink()
                removed.append(path)
    return removed


def _write_reports(
    level: str,
    payload: dict[str, Any],
    markdown: str,
    keep: int = 5,
) -> tuple[pathlib.Path, pathlib.Path]:
    reports_dir = REPO_ROOT / "evals" / "reports"
    reports_dir.mkdir(parents=True, exist_ok=True)
    ts = datetime.datetime.now(datetime.timezone.utc).strftime("%Y%m%dT%H%M%SZ")
    json_path = reports_dir / f"{ts}-{level}.json"
    md_path = reports_dir / f"{ts}-{level}.md"
    json_path.write_text(json.dumps(payload, indent=2, ensure_ascii=False) + "\n", encoding="utf-8", newline="\n")
    md_path.write_text(markdown, encoding="utf-8", newline="\n")
    _prune_reports(reports_dir, keep)
    return json_path, md_path


def baseline_identity(args: argparse.Namespace, cases: list[dict[str, Any]]) -> dict[str, Any]:
    data = json.dumps(cases, sort_keys=True).encode()
    identity = {"skills_version": args.skills_version, "cases_sha256": hashlib.sha256(data).hexdigest()}
    path = args.baseline_file
    if path.exists():
        old = json.loads(path.read_text(encoding="utf-8"))
        if "skills_version" not in old:
            # Historical scores predate version tags and belong to the original v5 suite.
            original = load_routing_cases(REPO_ROOT / "evals/cases/routing_cases.jsonl")
            matches = args.skills_version == 5 and cases == original
        else:
            matches = all(old.get(k) == v for k, v in identity.items())
        if not matches:
            raise ValueError("Baseline belongs to another skills version or case set")
    elif args.compare_baseline:
        raise ValueError("No matching baseline exists")
    return identity


def _run_l2(args: argparse.Namespace) -> tuple[bool, dict[str, Any], str]:
    api_key, base_url, model = resolve_api_config(args.model, args.base_url)
    temp = args.temperature if args.temperature is not None else (0.2 if args.trials > 1 else 0.0)
    version = args.skills_version
    names = SKILLS_BY_VERSION[version]
    root = REPO_ROOT / "evals"
    args.cases_file = args.cases_file or root / "cases" / ("routing_cases.jsonl" if version == 5 else "routing_v6.jsonl")
    args.baseline_file = args.baseline_file or root / ("baseline.json" if version == 5 else "baseline_v6.json")
    cases = load_routing_cases(args.cases_file, args.category, args.case_id, names)
    identity = baseline_identity(args, cases) if args.compare_baseline or args.save_baseline else {}
    if args.dry_run:
        dry = run_dry_run(cases, args.entry_file, args.skills_dir, model, temp, names)
        dry["skills_version"] = version
        print(json.dumps(dry, indent=2, ensure_ascii=False))
        return True, dry, ""

    records = run_live_trials(
        cases, args.entry_file, args.skills_dir, base_url, api_key, model,
        trials=args.trials, temperature=temp, concurrency=args.concurrency, names=names,
    )
    summary = grade_routing_results(cases, records)
    diff = None
    if args.compare_baseline:
        diff = compare_baseline(summary, args.baseline_file)
    if args.save_baseline:
        save_baseline(summary, args.baseline_file, identity)
    md = format_l2_markdown(summary, diff)
    passed = summary["passed"] and not (diff and diff["regression_failed"])
    return passed, {"summary": summary, "diff": diff, "records": records}, md


def _load_dotenv(env_path: pathlib.Path) -> None:
    """Load key=value pairs from `.env` into `os.environ` without overwriting existing vars."""
    if not env_path.is_file():
        return
    for raw in env_path.read_text(encoding="utf-8", errors="replace").splitlines():
        line = raw.strip()
        if not line or line.startswith("#") or "=" not in line:
            continue
        if line.startswith("export "):
            line = line[7:].strip()
        key, val = line.split("=", 1)
        key = key.strip()
        val = val.strip()
        if not key:
            continue
        if len(val) >= 2 and val[0] == val[-1] and val[0] in ('"', "'"):
            val = val[1:-1]
        os.environ.setdefault(key, val)


def main(argv: list[str] | None = None) -> int:
    """CLI entrypoint returning 0 on pass and 1 on failure."""
    _load_dotenv(REPO_ROOT / ".env")
    args = build_parser().parse_args(argv)
    all_passed = True
    report_data: dict[str, Any] = {"skills_version": args.skills_version}
    md_sections: list[str] = []

    if args.level in ("l1", "all"):
        l1_res = run_static_budget(args.entry_file, args.skills_dir, args.contract_file, SKILLS_BY_VERSION[args.skills_version])
        l1_md = format_l1_markdown(l1_res)
        print(l1_md)
        report_data["l1"] = l1_res
        md_sections.append(l1_md)
        all_passed = all_passed and l1_res["passed"]

    if args.level in ("l2", "all"):
        try:
            l2_ok, l2_data, l2_md = _run_l2(args)
        except (OSError, ValueError) as exc:
            print(f"L2: {exc}", file=sys.stderr)
            return 1
        if l2_md:
            print(l2_md)
            md_sections.append(l2_md)
        report_data["l2"] = l2_data
        all_passed = all_passed and l2_ok

    if not args.dry_run and md_sections:
        jpath, mpath = _write_reports(args.level, report_data, "\n".join(md_sections), keep=args.keep)
        print(f"Reports written: {jpath} | {mpath}")

    return 0 if all_passed else 1


if __name__ == "__main__":
    raise SystemExit(main())
