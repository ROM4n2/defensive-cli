"""L2 routing grader: pass@1, pass^k, FPR, confusion matrix, and baseline diff."""
from __future__ import annotations

import json
import pathlib
import statistics
from collections import defaultdict
from typing import Any

CATEGORIES = ("l1_positive", "fast_path", "compound", "confusable", "l2_explicit")


def grade_routing_results(
    cases: list[dict[str, Any]], records: list[dict[str, Any]]
) -> dict[str, Any]:
    """Compute pass@1, pass^k, category breakdown, alerts, confusion matrix, and usage."""
    by_case: dict[str, list[dict[str, Any]]] = defaultdict(list)
    for rec in records:
        by_case[rec["id"]].append(rec)

    total_trials = len(records)
    passed_trials = sum(1 for r in records if r["actual"] == r["expected"])
    pass_at_1 = (passed_trials / total_trials) if total_trials else 0.0

    case_pass_rates: dict[str, float] = {}
    all_k_pass = 0
    failed_cases: list[dict[str, Any]] = []
    for c in cases:
        cid = c["id"]
        recs = by_case.get(cid, [])
        if not recs:
            continue
        hits = sum(1 for r in recs if r["actual"] == r["expected"])
        rate = hits / len(recs)
        case_pass_rates[cid] = round(rate, 4)
        if hits == len(recs):
            all_k_pass += 1
        else:
            bad = next(r for r in recs if r["actual"] != r["expected"])
            failed_cases.append({
                "id": cid,
                "category": c["category"],
                "expected": c["expected_skill"],
                "actual": bad["actual"],
                "pass_rate": round(rate, 4),
                "reason": bad.get("reason", ""),
            })

    evaluated_cases = len(case_pass_rates)
    pass_pow_k = (all_k_pass / evaluated_cases) if evaluated_cases else 0.0

    cat_stats: dict[str, dict[str, Any]] = {}
    for cat in CATEGORIES:
        crecs = [r for r in records if r["category"] == cat]
        if crecs:
            chits = sum(1 for r in crecs if r["actual"] == r["expected"])
            cat_stats[cat] = {"total": len(crecs), "passed": chits, "accuracy": round(chits / len(crecs), 4)}

    fp_recs = [r for r in records if r["category"] == "fast_path"]
    fp_fpr = (sum(1 for r in fp_recs if r["actual"] != "NONE") / len(fp_recs)) if fp_recs else 0.0
    cmp_recs = [r for r in records if r["category"] == "compound"]
    cmp_acc = (sum(1 for r in cmp_recs if r["actual"] == r["expected"]) / len(cmp_recs)) if cmp_recs else 1.0
    forbidden_hits = sum(1 for r in records if r["actual"] in r.get("forbidden_skills", []))

    confusion: dict[str, dict[str, int]] = defaultdict(lambda: defaultdict(int))
    for r in records:
        confusion[r["expected"]][r["actual"]] += 1

    latencies = [float(r["latency_ms"]) for r in records if "latency_ms" in r]
    usage_totals = {
        "prompt_tokens": sum(r.get("usage", {}).get("prompt_tokens", 0) for r in records),
        "completion_tokens": sum(r.get("usage", {}).get("completion_tokens", 0) for r in records),
        "prompt_cache_hit_tokens": sum(r.get("usage", {}).get("prompt_cache_hit_tokens", 0) for r in records),
        "avg_latency_ms": round(statistics.mean(latencies), 1) if latencies else 0.0,
    }

    alerts = {
        "fast_path_fpr_fail": fp_fpr > 0.10,
        "compound_priority_fail": cmp_acc < 1.0,
        "forbidden_violations": forbidden_hits,
    }
    return {
        "level": "l2",
        "passed": not (alerts["fast_path_fpr_fail"] or alerts["compound_priority_fail"]),
        "total_cases": evaluated_cases,
        "total_trials": total_trials,
        "pass_at_1": round(pass_at_1, 4),
        "pass_pow_k": round(pass_pow_k, 4),
        "fast_path_fpr": round(fp_fpr, 4),
        "compound_accuracy": round(cmp_acc, 4),
        "alerts": alerts,
        "by_category": cat_stats,
        "confusion_matrix": {k: dict(v) for k, v in sorted(confusion.items())},
        "failed_cases": failed_cases,
        "case_pass_rates": case_pass_rates,
        "usage": usage_totals,
    }


def save_baseline(summary: dict[str, Any], path: pathlib.Path, identity: dict[str, Any]) -> None:
    """Write compact baseline metrics and per-case pass rates to JSON."""
    payload = {
        **identity,
        "pass_at_1": summary["pass_at_1"],
        "pass_pow_k": summary["pass_pow_k"],
        "fast_path_fpr": summary["fast_path_fpr"],
        "compound_accuracy": summary["compound_accuracy"],
        "case_pass_rates": summary["case_pass_rates"],
    }
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(json.dumps(payload, indent=2) + "\n", encoding="utf-8", newline="\n")


def compare_baseline(summary: dict[str, Any], baseline_path: pathlib.Path) -> dict[str, Any]:
    """Compare current L2 summary against saved baseline and detect regressions."""
    base = json.loads(baseline_path.read_text(encoding="utf-8"))
    base_rates = base.get("case_pass_rates", {})
    curr_rates = summary.get("case_pass_rates", {})
    regressed = [
        cid for cid, old_rate in base_rates.items()
        if cid in curr_rates and curr_rates[cid] < old_rate
    ]
    rows = [
        ("pass@1", base.get("pass_at_1", 0.0), summary["pass_at_1"]),
        ("pass^k", base.get("pass_pow_k", 0.0), summary["pass_pow_k"]),
        ("fast_path_fpr", base.get("fast_path_fpr", 0.0), summary["fast_path_fpr"]),
        ("compound_accuracy", base.get("compound_accuracy", 0.0), summary["compound_accuracy"]),
    ]
    hard_breach = (not summary["passed"]) or bool(regressed)
    return {"rows": rows, "regressed_cases": regressed, "regression_failed": hard_breach}


def format_l2_markdown(
    summary: dict[str, Any], diff: dict[str, Any] | None = None
) -> str:
    """Format L2 routing metrics, alerts, confusion matrix, and baseline diff."""
    status = "PASS" if summary["passed"] else "FAIL"
    lines = [
        f"# L2 Skill Routing Report ({status})",
        "",
        f"- **pass@1**: {summary['pass_at_1']:.2%} | **pass^k**: {summary['pass_pow_k']:.2%} "
        f"({summary['total_cases']} cases, {summary['total_trials']} trials)",
        f"- **fast_path FPR**: {summary['fast_path_fpr']:.2%} (limit <= 10%) "
        f"| **compound accuracy**: {summary['compound_accuracy']:.2%} (limit = 100%) "
        f"| **forbidden hits**: {summary['alerts']['forbidden_violations']}",
        f"- **usage**: prompt={summary['usage']['prompt_tokens']}, "
        f"completion={summary['usage']['completion_tokens']}, "
        f"cache_hit={summary['usage']['prompt_cache_hit_tokens']}, "
        f"avg_latency={summary['usage']['avg_latency_ms']}ms",
        "",
        "## Category Breakdown",
        "| Category | Passed | Total | Accuracy |",
        "|---|---|---|---|",
    ]
    for cat, st in summary["by_category"].items():
        lines.append(f"| `{cat}` | {st['passed']} | {st['total']} | {st['accuracy']:.2%} |")

    if summary["failed_cases"]:
        lines.extend(["", "## Failed / Flaky Cases", "| ID | Category | Expected | Actual | Pass Rate | Reason |", "|---|---|---|---|---|---|"])
        for fc in summary["failed_cases"]:
            lines.append(f"| `{fc['id']}` | `{fc['category']}` | `{fc['expected']}` | `{fc['actual']}` | {fc['pass_rate']:.0%} | {fc['reason']} |")

    if diff:
        lines.extend(["", "## Baseline Comparison", "| Metric | Baseline | Current | Delta |", "|---|---|---|---|"])
        for name, old_v, new_v in diff["rows"]:
            lines.append(f"| `{name}` | {old_v:.2%} | {new_v:.2%} | {new_v - old_v:+.2%} |")
        if diff["regressed_cases"]:
            lines.append(f"\nRegressed cases: {', '.join(diff['regressed_cases'])}")
    return "\n".join(lines) + "\n"
