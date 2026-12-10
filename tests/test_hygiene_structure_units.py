"""Direct unit coverage for the migrated hygiene and structure modules."""
from __future__ import annotations

import json
import pathlib

from dfs_cli import hygiene, structure


def _plain_tree(tmp_path: pathlib.Path) -> pathlib.Path:
    root = tmp_path / "tree"
    root.mkdir()
    (root / "ok.py").write_text("def add(a, b):\n    return a + b\n", encoding="utf-8", newline="\n")
    return root


def test_hygiene_no_git_mode_passes_a_clean_tree(tmp_path: pathlib.Path, capsys) -> None:
    root = _plain_tree(tmp_path)
    assert hygiene.run_audit(root, no_git=True) == 0
    out = capsys.readouterr().out
    assert "[PASS] hygiene" in out


def test_hygiene_detects_host_path_and_conflict(tmp_path: pathlib.Path, capsys) -> None:
    root = _plain_tree(tmp_path)
    (root / "doc.md").write_text("D:/" + "Code/legacy\n", encoding="utf-8", newline="\n")
    (root / "conflict.py").write_text("<" * 7 + " HEAD\n", encoding="utf-8", newline="\n")
    assert hygiene.run_audit(root, no_git=True) == 1
    err = capsys.readouterr().err
    assert "[ABS_PATH]" in err and "[CONFLICT]" in err


def test_hygiene_json_and_explain(tmp_path: pathlib.Path, capsys) -> None:
    root = _plain_tree(tmp_path)
    assert hygiene.audit_json(root, no_git=True) == 0
    payload = json.loads(capsys.readouterr().out)
    assert payload["verdict"] == "pass"
    assert payload["files_checked"] == 1

    assert hygiene.explain_config(root) == 0
    assert "ratchet categories" in capsys.readouterr().out


def test_structure_flags_cycle_stub_vacuous_and_nesting(tmp_path: pathlib.Path, capsys) -> None:
    root = tmp_path / "struct"
    pkg = root / "pkg"
    pkg.mkdir(parents=True)
    (pkg / "__init__.py").write_text("", encoding="utf-8", newline="\n")
    (pkg / "a.py").write_text("import pkg.b\n\n\ndef f():\n    pass\n", encoding="utf-8", newline="\n")
    (pkg / "b.py").write_text("import pkg.a\n", encoding="utf-8", newline="\n")
    (pkg / "test_x.py").write_text("def test_nothing():\n    pass\n", encoding="utf-8", newline="\n")

    cfg = structure.load_config(root)
    failures, modules, _skipped = structure.collect_failures(root, cfg)
    assert modules == 4
    joined = "\n".join(failures)
    assert "[CYCLE]" in joined
    assert "[STUB]" in joined
    assert "[VACUOUS_TEST]" in joined

    assert structure.run_audit(root) == 1
    assert "[VACUOUS_TEST]" in capsys.readouterr().err


def test_structure_opt_in_checks_are_off_by_default(tmp_path: pathlib.Path) -> None:
    root = tmp_path / "optin"
    src = root / "src"
    src.mkdir(parents=True)
    (src / "lonely.py").write_text("def exported_helper():\n    return 1\n", encoding="utf-8", newline="\n")
    (src / "copy.py").write_text("def exported_twin():\n    return 1\n", encoding="utf-8", newline="\n")

    cfg = structure.load_config(root)
    failures, _modules, _skipped = structure.collect_failures(root, cfg)
    joined = "\n".join(failures)
    assert "[DEAD]" not in joined
    assert "[DUP]" not in joined
    assert "[TEST_GAP]" not in joined


def test_structure_baseline_round_trip(tmp_path: pathlib.Path, capsys) -> None:
    root = tmp_path / "baseline"
    (root / "pkg").mkdir(parents=True)
    (root / "pkg" / "__init__.py").write_text("", encoding="utf-8", newline="\n")
    (root / "pkg" / "a.py").write_text("import pkg.b\n", encoding="utf-8", newline="\n")
    (root / "pkg" / "b.py").write_text("import pkg.a\n", encoding="utf-8", newline="\n")

    assert structure.run_audit(root) == 1
    capsys.readouterr()
    assert structure.emit_baseline(root) == 0
    capsys.readouterr()
    assert structure.run_audit(root) == 0
    cfg = json.loads((root / "data" / "repo_structure.json").read_text(encoding="utf-8"))
    assert cfg["allowed_cycle"] == 1
