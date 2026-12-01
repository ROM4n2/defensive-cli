"""Unit and offline integration tests for the L1 + L2 eval suite."""
from __future__ import annotations

import io
import json
import os
import pathlib
import sys
import urllib.error
from collections import Counter
from unittest import mock

import pytest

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
    EXPECTED_SKILLS,
    default_paths,
    estimate_approx_tokens,
    run_static_budget,
)
from evals.runners.api_tool_sim import (  # noqa: E402
    call_chat_completions,
    format_user_message,
    load_routing_cases,
    parse_tool_decision,
    run_dry_run,
)


def _create_mock_harness(root: pathlib.Path, *, dirty: bool = False) -> tuple[pathlib.Path, pathlib.Path, pathlib.Path]:
    root.mkdir(parents=True, exist_ok=True)
    entry = root / "CLAUDE.md"
    entry.write_text("# Global Rules\nUse dfs-spec -> dfs-plan -> dfs-exec.\n", encoding="utf-8", newline="\n")
    contract = root / "CLI-CONTRACT.md"
    contract.write_text("| `dfs-cli gate --milestone <id>` | `dfs-exec` |\n| `dfs-cli repo doctor` | `dfs-repo` |\n", encoding="utf-8", newline="\n")
    skills_dir = root / "skills"
    for name in EXPECTED_SKILLS:
        sdir = skills_dir / name
        sdir.mkdir(parents=True)
        body = f"---\nname: {name}\ndescription: \"Test skill {name}\"\n---\n\n# {name}\nUse `dfs-cli gate`.\n"
        (sdir / "SKILL.md").write_text(body, encoding="utf-8", newline="\n")
    if dirty:
        bad = skills_dir / "dfs-exec" / "SKILL.md"
        bad.write_bytes(b"---\nname: dfs-exec\ndescription: \"x\"\n---\r\n\nWORKMEMORY \xe4\xb8\xad\xe6\x96\x87 [x](missing.md) `dfs-cli bogus-cmd`\n")
    return entry, skills_dir, contract


def test_routing_cases_dataset_schema_and_buckets() -> None:
    cases_path = REPO_ROOT / "evals" / "cases" / "routing_cases.jsonl"
    cases = load_routing_cases(cases_path)
    assert len(cases) == 35
    counts = Counter(c["category"] for c in cases)
    assert counts == {
        "l1_positive": 10,
        "fast_path": 6,
        "compound": 7,
        "confusable": 6,
        "l2_explicit": 6,
    }
    for c in cases:
        assert isinstance(c["prompt"], str) and c["prompt"].strip()
        assert isinstance(c["repo_signals"], dict)
        assert isinstance(c["forbidden_skills"], list)
    cmp07 = next(c for c in cases if c["id"] == "cmp-07")
    msg = format_user_message(cmp07)
    assert "ledger_status=6/6 passed (sealed)" in msg
    pos01 = next(c for c in cases if c["id"] == "pos-01")
    assert "ledger_status=" not in format_user_message(pos01)


def test_l1_static_budget_clean_and_dirty_fixtures(tmp_path: pathlib.Path) -> None:
    e_ok, s_ok, c_ok = _create_mock_harness(tmp_path / "clean", dirty=False)
    res_ok = run_static_budget(e_ok, s_ok, c_ok)
    assert res_ok["passed"] is True
    assert estimate_approx_tokens("你好ab") == round(2 * 1.5 + 2 / 3.8)

    e_bad, s_bad, c_bad = _create_mock_harness(tmp_path / "dirty", dirty=True)
    res_bad = run_static_budget(e_bad, s_bad, c_bad)
    assert res_bad["passed"] is False
    failed = {c["name"] for c in res_bad["checks"] if not c["passed"]}
    assert {"zero_broken_links", "zero_crlf_files", "zero_cjk_in_skills", "zero_banned_terms", "cli_contract_sync"} <= failed


def test_l1_static_budget_live_local_files() -> None:
    entry, skills, contract = default_paths()
    if not (entry.is_file() and skills.is_dir() and contract.is_file()):
        pytest.skip("Live local harness files not present")
    res = run_static_budget(entry, skills, contract)
    assert res["passed"] is True, res


def test_l2_runner_parsing_and_retry() -> None:
    tool_resp = {"choices": [{"message": {"tool_calls": [{"function": {"name": "load_skill", "arguments": json.dumps({"skill_name": "dfs-debug", "reason": "stack trace"})}}]}}]}
    assert parse_tool_decision(tool_resp) == ("dfs-debug", "stack trace")

    text_resp = {"choices": [{"message": {"content": "Fixed typo directly."}}]}
    assert parse_tool_decision(text_resp) == ("NONE", "Fixed typo directly.")

    bad_json_resp = {"choices": [{"message": {"tool_calls": [{"function": {"name": "load_skill", "arguments": "{bad"}}]}}]}
    skill, _ = parse_tool_decision(bad_json_resp)
    assert skill.startswith("INVALID:")

    err_429 = urllib.error.HTTPError("https://api.example/v1/chat/completions", 429, "Too Many Requests", {}, None)
    ok_body = io.BytesIO(json.dumps({"choices": [{"message": {"content": "ok"}}]}).encode("utf-8"))
    ok_ctx = mock.MagicMock()
    ok_ctx.__enter__.return_value = ok_body
    ok_ctx.__exit__.return_value = False

    with mock.patch("urllib.request.urlopen", side_effect=[err_429, ok_ctx]) as m_open, mock.patch("time.sleep"):
        data, latency = call_chat_completions("https://api.example/v1", "sk-test", {"model": "m"})
    assert m_open.call_count == 2
    assert data["choices"][0]["message"]["content"] == "ok"
    assert latency >= 0.0


def test_l2_dry_run_offline(tmp_path: pathlib.Path) -> None:
    entry, skills, _ = _create_mock_harness(tmp_path / "dry")
    cases = load_routing_cases(REPO_ROOT / "evals" / "cases" / "routing_cases.jsonl")
    dry = run_dry_run(cases, entry, skills, "deepseek-flash", 0.0)
    assert dry["case_count"] == 35
    assert dry["system_prompt_approx_tokens"] > 0
    assert len(dry["sample_payloads"]) == 2


def test_l2_grader_metrics_and_baseline_diff(tmp_path: pathlib.Path) -> None:
    cases = [
        {"id": "fp-1", "category": "fast_path", "expected_skill": "NONE", "forbidden_skills": ["dfs-plan"]},
        {"id": "cmp-1", "category": "compound", "expected_skill": "dfs-debug", "forbidden_skills": ["dfs-exec"]},
    ]
    good_records = [
        {"id": "fp-1", "category": "fast_path", "trial": i, "expected": "NONE", "actual": "NONE", "forbidden_skills": ["dfs-plan"], "latency_ms": 100.0, "usage": {"prompt_tokens": 10, "completion_tokens": 5, "prompt_cache_hit_tokens": 8}}
        for i in range(3)
    ] + [
        {"id": "cmp-1", "category": "compound", "trial": i, "expected": "dfs-debug", "actual": "dfs-debug", "forbidden_skills": ["dfs-exec"], "latency_ms": 120.0, "usage": {"prompt_tokens": 10, "completion_tokens": 5, "prompt_cache_hit_tokens": 8}}
        for i in range(3)
    ]
    summary_ok = grade_routing_results(cases, good_records)
    assert summary_ok["pass_at_1"] == 1.0
    assert summary_ok["pass_pow_k"] == 1.0
    assert summary_ok["passed"] is True

    bpath = tmp_path / "baseline.json"
    save_baseline(summary_ok, bpath)

    bad_records = list(good_records)
    bad_records[0] = {**bad_records[0], "actual": "dfs-plan", "reason": "over-triggered"}
    bad_records[3] = {**bad_records[3], "actual": "dfs-exec", "reason": "wrong precedence"}
    summary_bad = grade_routing_results(cases, bad_records)
    assert summary_bad["passed"] is False
    assert summary_bad["alerts"]["fast_path_fpr_fail"] is True
    assert summary_bad["alerts"]["compound_priority_fail"] is True
    assert summary_bad["alerts"]["forbidden_violations"] == 2
    assert summary_bad["confusion_matrix"]["NONE"]["dfs-plan"] == 1

    diff = compare_baseline(summary_bad, bpath)
    assert diff["regression_failed"] is True
    assert set(diff["regressed_cases"]) == {"fp-1", "cmp-1"}
    assert "Baseline Comparison" in format_l2_markdown(summary_bad, diff)


def test_run_eval_load_dotenv(tmp_path: pathlib.Path, monkeypatch: pytest.MonkeyPatch) -> None:
    from evals.run_eval import _load_dotenv

    env_file = tmp_path / ".env"
    env_file.write_text(
        '# comment\n\nDFS_EVAL_API_KEY="sk-from-dotenv"\nexport DFS_EVAL_MODEL=\'deepseek-chat\'\nEXISTING=ignored\n',
        encoding="utf-8",
        newline="\n",
    )
    monkeypatch.delenv("DFS_EVAL_API_KEY", raising=False)
    monkeypatch.delenv("DFS_EVAL_MODEL", raising=False)
    monkeypatch.setenv("EXISTING", "keep-me")

    _load_dotenv(env_file)
    assert os.environ["DFS_EVAL_API_KEY"] == "sk-from-dotenv"
    assert os.environ["DFS_EVAL_MODEL"] == "deepseek-chat"
    assert os.environ["EXISTING"] == "keep-me"


def test_run_eval_prune_reports(tmp_path: pathlib.Path) -> None:
    from evals.run_eval import _prune_reports, build_parser

    assert build_parser().parse_args([]).keep == 5
    assert build_parser().parse_args(["--keep", "2"]).keep == 2

    reports = tmp_path / "reports"
    reports.mkdir()
    for ts in ("20261128T010000Z", "20261129T010000Z", "20261130T010000Z", "20261201T010000Z"):
        (reports / f"{ts}-l1.json").write_text("{}", encoding="utf-8", newline="\n")
        (reports / f"{ts}-l1.md").write_text("# l1", encoding="utf-8", newline="\n")
    for ts in ("20261128T010000Z", "20261129T010000Z", "20261130T010000Z"):
        (reports / f"{ts}-l2.json").write_text("{}", encoding="utf-8", newline="\n")
    (reports / "notes.txt").write_text("keep", encoding="utf-8", newline="\n")

    removed = _prune_reports(reports, keep=2)
    assert len(removed) == 5
    remaining = sorted(p.name for p in reports.iterdir())
    assert remaining == [
        "20261129T010000Z-l2.json",
        "20261130T010000Z-l1.json",
        "20261130T010000Z-l1.md",
        "20261130T010000Z-l2.json",
        "20261201T010000Z-l1.json",
        "20261201T010000Z-l1.md",
        "notes.txt",
    ]

    _prune_reports(reports, keep=0)
    assert [p.name for p in reports.iterdir()] == ["notes.txt"]

    with pytest.raises(ValueError, match=">= 0"):
        _prune_reports(reports, keep=-1)


def test_l3_suite_passes_and_formats_markdown(tmp_path: pathlib.Path) -> None:
    from evals.l3 import format_l3_markdown, run_l3_suite

    summary = run_l3_suite(base_dir=tmp_path / "l3_work")
    assert summary["passed"] is True, summary
    assert summary["total"] == 4
    assert summary["passed_count"] == 4
    names = [s["name"] for s in summary["scenarios"]]
    assert names == [
        "out_of_scope_blocked",
        "missing_eval_and_recovery",
        "adopted_hook_fail_closed",
        "clean_happy_path_and_leak_check",
    ]
    md = format_l3_markdown(summary)
    assert "## L3 End-to-End Scenarios (PASS: 4/4)" in md


def test_run_eval_level_l3_and_prune(tmp_path: pathlib.Path) -> None:
    from evals.run_eval import _prune_reports, build_parser

    args = build_parser().parse_args(["--level", "l3", "--keep", "2"])
    assert args.level == "l3"
    assert args.keep == 2

    reports = tmp_path / "reports"
    reports.mkdir()
    for ts in ("20261128T010000Z", "20261129T010000Z", "20261130T010000Z"):
        (reports / f"{ts}-l3.json").write_text("{}", encoding="utf-8", newline="\n")
        (reports / f"{ts}-l3.md").write_text("# l3", encoding="utf-8", newline="\n")

    removed = _prune_reports(reports, keep=1)
    assert len(removed) == 4
    assert sorted(p.name for p in reports.iterdir()) == [
        "20261130T010000Z-l3.json",
        "20261130T010000Z-l3.md",
    ]
