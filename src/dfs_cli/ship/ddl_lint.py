"""Zero-downtime DDL lock-hazard linter (`dfs-cli ship ddl-lint`)."""
from __future__ import annotations

import argparse
import pathlib
import re
import sys

DANGEROUS_PATTERNS: tuple[dict[str, str], ...] = (
    {
        "pattern": r"(?i)ALTER\s+TABLE\s+\w+\s+ADD\s+(?:COLUMN\s+)?\w+\s+[^,;\n]+NOT\s+NULL(?!\s+DEFAULT)",
        "name": "ADD_COLUMN_NOT_NULL_NO_DEFAULT",
        "severity": "CRITICAL",
        "message": "Adding a NOT NULL column without DEFAULT locks the table and breaks legacy writes.",
        "ladder": "Phase 1: Add nullable -> Phase 2: Backfill -> Phase 3: Add NOT NULL constraint.",
    },
    {
        "pattern": r"(?i)ALTER\s+TABLE\s+\w+\s+DROP\s+(?:COLUMN\s+)?\w+",
        "name": "DROP_COLUMN_SYNC",
        "severity": "HIGH",
        "message": "Direct DROP COLUMN breaks running application instances reading that column.",
        "ladder": "Phase 4: Stop reads/writes -> Phase 5: Drop column after stabilization.",
    },
    {
        "pattern": r"(?i)ALTER\s+TABLE\s+\w+\s+(?:RENAME|CHANGE)(?:\s+COLUMN)?\s+\w+\s+(?:TO\s+)?\w+",
        "name": "RENAME_COLUMN_SYNC",
        "severity": "CRITICAL",
        "message": "Direct RENAME COLUMN breaks any running instance querying the old column name.",
        "ladder": "Phase 1: Add new column -> Phase 2: Dual-write -> Phase 3: Switch reads -> Phase 5: Drop old.",
    },
    {
        "pattern": r"(?i)CREATE\s+(?:UNIQUE\s+)?INDEX\s+(?!CONCURRENTLY)\w+\s+ON",
        "name": "SYNC_CREATE_INDEX",
        "severity": "MEDIUM",
        "message": "CREATE INDEX without CONCURRENTLY (PG) or ALGORITHM=INPLACE, LOCK=NONE (MySQL) blocks writes.",
        "ladder": "Use CREATE INDEX CONCURRENTLY (PG) or ALGORITHM=INPLACE, LOCK=NONE (MySQL).",
    },
    {
        "pattern": r"(?i)DROP\s+TABLE\s+(?:IF\s+EXISTS\s+)?\w+",
        "name": "DROP_TABLE_DANGEROUS",
        "severity": "CRITICAL",
        "message": "Direct DROP TABLE is irreversible without PITR and acquires heavy metadata locks.",
        "ladder": "Decommission traffic, rename to _deprecated_<ts>, verify zero queries, then drop.",
    },
)


def lint_sql_content(content: str) -> list[dict[str, object]]:
    violations: list[dict[str, object]] = []
    for rule in DANGEROUS_PATTERNS:
        for match in re.finditer(rule["pattern"], content):
            line_no = content[: match.start()].count("\n") + 1
            violations.append(
                {
                    "line": line_no,
                    "rule": rule["name"],
                    "severity": rule["severity"],
                    "message": rule["message"],
                    "ladder": rule["ladder"],
                    "snippet": match.group(0).strip().replace("\n", " "),
                }
            )
    return violations


def cmd_ddl_lint(args: argparse.Namespace) -> int:
    sql_file = pathlib.Path(args.file)
    if not sql_file.is_absolute() and getattr(args, "global_cwd", None):
        sql_file = pathlib.Path(args.global_cwd) / sql_file
    if not sql_file.is_file():
        print(f"[ERROR] SQL file not found: {sql_file}", file=sys.stderr)
        return 2

    content = sql_file.read_text(encoding="utf-8", errors="replace")
    violations = lint_sql_content(content)
    if not violations:
        print(f"[PASS] Zero dangerous DDL patterns in {sql_file.name} (dialect={args.dialect}).")
        return 0

    critical = sum(1 for v in violations if v["severity"] == "CRITICAL")
    print(f"[DDL_LINT] Found {len(violations)} violation(s) ({critical} CRITICAL) in {sql_file}:", file=sys.stderr)
    for v in violations:
        print(f"  [{v['severity']}] Line {v['line']}: {v['rule']} -> {v['snippet']}", file=sys.stderr)
        print(f"    Hazard: {v['message']}", file=sys.stderr)
        print(f"    Ladder: {v['ladder']}", file=sys.stderr)
    return 1 if critical > 0 else 0
