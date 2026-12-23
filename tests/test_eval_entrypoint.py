"""Contract: evals.run_eval L1/L2 entrypoints must not hard-depend on L3 or network."""
from __future__ import annotations

import importlib
import json
import pathlib
import sys

import pytest

REPO_ROOT = pathlib.Path(__file__).resolve().parents[1]
if str(REPO_ROOT) not in sys.path:
    sys.path.insert(0, str(REPO_ROOT))

from evals.graders.static_budget import EXPECTED_SKILLS


class _ForbidL3Finder:
    def __init__(self) -> None:
        self.attempts: list[str] = []

    def find_spec(self, fullname: str, path: object = None, target: object = None) -> None:
        if fullname == "evals.l3" or fullname.startswith("evals.l3."):
            self.attempts.append(fullname)
            raise AssertionError(f"unexpected evals.l3 import during L1/L2: {fullname}")
        return None


def _write_l1_fixtures(tmp_path):
    entry = tmp_path / "entry.md"
    entry.write_text("# Entry rules\nUse four commands.\n", encoding="utf-8", newline="\n")
    skills = tmp_path / "skills"
    for name in EXPECTED_SKILLS:
        skill_file = skills / name / "SKILL.md"
        skill_file.parent.mkdir(parents=True)
        skill_file.write_text(
            f"---\nname: {name}\ndescription: Offline fixture skill {name}\n---\n\n# {name}\n",
            encoding="utf-8",
            newline="\n",
        )
    contract = tmp_path / "CLI-CONTRACT.md"
    contract.write_text("## Commands\n\n| `dfs-cli run` | run tests |\n", encoding="utf-8", newline="\n")
    return entry, skills, contract


def _forbid_network(monkeypatch: pytest.MonkeyPatch) -> None:
    def _blocked(*args: object, **kwargs: object) -> object:
        raise AssertionError("live network call is forbidden in offline eval verification")

    monkeypatch.setattr("evals.runners.api_tool_sim.call_chat_completions", _blocked)


def test_run_eval_l1_and_l2_dry_run_work_without_l3_import(tmp_path, monkeypatch, capsys) -> None:
    entry, skills, contract = _write_l1_fixtures(tmp_path)
    finder = _ForbidL3Finder()
    monkeypatch.setattr(sys, "meta_path", [finder, *sys.meta_path])
    monkeypatch.delitem(sys.modules, "evals.l3", raising=False)
    monkeypatch.delitem(sys.modules, "evals.run_eval", raising=False)
    _forbid_network(monkeypatch)

    run_eval = importlib.import_module("evals.run_eval")
    l1_rc = run_eval.main([
        "--level", "l1", "--dry-run",
        "--entry-file", str(entry), "--skills-dir", str(skills), "--contract-file", str(contract),
    ])
    l1_out = capsys.readouterr().out
    assert l1_rc == 0, l1_out
    assert "L1 Static Budget & Hygiene Report (PASS)" in l1_out

    l2_rc = run_eval.main([
        "--level", "l2", "--dry-run",
        "--entry-file", str(entry), "--skills-dir", str(skills), "--contract-file", str(contract),
    ])
    l2_payload = json.loads(capsys.readouterr().out)
    assert l2_rc == 0
    assert l2_payload["mode"] == "dry-run"
    assert l2_payload["case_count"] > 0
    assert finder.attempts == []


def test_run_eval_lazy_l3_dispatch_still_invokes_suite(tmp_path, monkeypatch, capsys) -> None:
    summary = {
        "level": "l3",
        "passed": True,
        "total": 1,
        "passed_count": 1,
        "scenarios": [{"name": "stub", "passed": True, "duration_ms": 1, "detail": "ok"}],
    }
    monkeypatch.setattr("evals.l3.run_l3_suite", lambda base_dir=None: summary)
    monkeypatch.delitem(sys.modules, "evals.run_eval", raising=False)
    run_eval = importlib.import_module("evals.run_eval")

    rc = run_eval.main(["--level", "l3", "--dry-run"])
    assert rc == 0
    assert "L3 End-to-End Scenarios (PASS: 1/1)" in capsys.readouterr().out
