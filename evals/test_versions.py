"""Offline regression checks for the two skill inventories."""
import json
import shutil
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

from evals import run_eval
from evals.graders.static_budget import SKILLS_BY_VERSION, validate_pack
from evals.runners.api_tool_sim import load_routing_cases, parse_tool_decision

ROOT = Path(__file__).parent


class VersionTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.entry = self.root / "rules.md"
        self.entry.write_text("test rules", encoding="utf-8", newline="\n")

    def pack(self, version, target: Path | None = None):
        dest = target or self.root
        dest.mkdir(parents=True, exist_ok=True)
        for name in SKILLS_BY_VERSION[version]:
            folder = dest / name
            folder.mkdir()
            (folder / "SKILL.md").write_text(
                f"---\nname: {name}\ndescription: test\nmetadata:\n  version: 5.1.0\n---\n",
                encoding="utf-8",
                newline="\n",
            )

    def args(self, *options):
        return run_eval.build_parser().parse_args([
            "--skills-dir", str(self.root), "--entry-file", str(self.entry), *options,
        ])

    def test_v5_defaults(self):
        self.pack(5)
        with patch("builtins.print"):
            _, dry, _ = run_eval._run_l2(self.args("--compare-baseline", "--dry-run"))
        self.assertEqual(dry["case_count"], 40)
        self.assertEqual(len(dry["sample_payloads"][0]["tools"][0]["function"]["parameters"]["properties"]["skill_name"]["enum"]), 9)

    def test_v6_inputs_and_output(self):
        self.pack(6)
        with patch("builtins.print"):
            _, dry, _ = run_eval._run_l2(self.args("--skills-version", "6", "--dry-run"))
        self.assertEqual(dry["case_count"], 30)
        payload = dry["sample_payloads"][0]
        enum = payload["tools"][0]["function"]["parameters"]["properties"]["skill_name"]["enum"]
        self.assertEqual(len(enum), 7)
        names = SKILLS_BY_VERSION[6]
        cases = load_routing_cases(ROOT / "cases/routing_v6.jsonl", names=names)
        self.assertEqual(sum(c["expected_skill"] == "NONE" for c in cases), 8)
        by_id = {c["id"]: c for c in cases}
        for cid in ("ZH03", "ZH10", "ZH19"):
            self.assertEqual(by_id[cid]["expected_skill"], "dfs-exec")
        for cid in ("ZH07", "ZH16", "ZH26"):
            self.assertEqual(by_id[cid]["expected_skill"], "NONE")
        for retired in ("dfs-plan", "dfs-interview"):
            self.assertNotIn(retired, enum)
            self.assertNotIn(retired, payload["messages"][0]["content"])
            fn = {"name": "load_skill", "arguments": json.dumps({"skill_name": retired})}
            resp = {"choices": [{"message": {"tool_calls": [{"function": fn}]}}]}
            self.assertEqual(parse_tool_decision(resp, names)[0], "INVALID:" + retired)
            self.assertEqual(parse_tool_decision(resp)[0], retired)
            for key in ("expected_skill", "forbidden_skills"):
                bad = dict(cases[0])
                bad[key] = retired if key == "expected_skill" else [retired]
                path = self.root / "bad.jsonl"
                path.write_text(json.dumps(bad), encoding="utf-8", newline="\n")
                with self.assertRaises(ValueError):
                    load_routing_cases(path, names=names)

    def test_l1_rejects_stale_routing_and_unknown_commands(self):
        self.pack(6)
        names = SKILLS_BY_VERSION[6]
        contract = ROOT.parent / "FEATURES.md"
        entry = self.root / "dfs-exec/SKILL.md"
        text = entry.read_text(encoding="utf-8")
        cases = (
            ("dfs-cli v5.2 and dfs-cli receipt", True, set()),
            ("dfs-cli missingcmd", False, {"cli_contract_sync"}),
            ("dfs-plan", False, {"exact_7_skills"}),
            ("dfs-interview", False, {"exact_7_skills"}),
        )
        for extra, expected, expected_failed in cases:
            entry.write_text(text + extra, encoding="utf-8", newline="\n")
            result = run_eval.run_static_budget(self.entry, self.root, contract, names)
            failed = {c["name"] for c in result["checks"] if not c["passed"]}
            self.assertEqual(result["passed"], expected, result)
            self.assertEqual(failed, expected_failed, result)

    def test_mixed_or_incomplete_inventory(self):
        self.pack(6)
        names = SKILLS_BY_VERSION[6]
        with self.assertRaises(ValueError):
            validate_pack(self.root, SKILLS_BY_VERSION[5])
        entry = self.root / "dfs-exec/SKILL.md"
        entry.write_text(entry.read_text(encoding="utf-8").replace("5.1.0", "6.0.0"), encoding="utf-8", newline="\n")
        with self.assertRaisesRegex(ValueError, "Mixed"):
            validate_pack(self.root, names)
        entry.parent.rename(self.root / "dfs-plan")
        with self.assertRaisesRegex(ValueError, "Missing"):
            validate_pack(self.root, names)

        missing_root = self.root / "missing"
        self.pack(6, missing_root)
        shutil.rmtree(missing_root / "dfs-spec")
        with self.assertRaisesRegex(ValueError, "Missing"):
            validate_pack(missing_root, names)

        for retired in ("dfs-plan", "dfs-interview"):
            extra_root = self.root / f"extra-{retired}"
            self.pack(6, extra_root)
            folder = extra_root / retired
            folder.mkdir()
            (folder / "SKILL.md").write_text(
                f"---\nname: {retired}\ndescription: retired\nmetadata:\n  version: 5.1.0\n---\n",
                encoding="utf-8",
                newline="\n",
            )
            with self.assertRaisesRegex(ValueError, "Missing or unexpected"):
                validate_pack(extra_root, names)

    def test_cross_version_baseline_rejected_before_live_request(self):
        path = self.root / "history.json"
        old = (ROOT / "baseline.json").read_bytes()
        path.write_bytes(old)
        for flag in ("--save-baseline", "--compare-baseline"):
            args = self.args("--skills-version", "6", flag, "--baseline-file", str(path))
            with patch.object(run_eval, "run_live_trials") as live:
                with self.assertRaisesRegex(ValueError, "Baseline"):
                    run_eval._run_l2(args)
                live.assert_not_called()
            self.assertEqual(path.read_bytes(), old)
