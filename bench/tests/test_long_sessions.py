import io
import json
from contextlib import redirect_stdout
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
import run as bench


class LongSessionTests(unittest.TestCase):
    def test_default_suite_and_legacy_are_separate(self):
        current = bench.load_json(bench.BENCH_DIR / "tasks.json")
        legacy = bench.load_json(bench.BENCH_DIR / "tasks-legacy.json")
        tasks = bench.validate_tasks(current)
        self.assertEqual(current["edition"], "long-v1")
        self.assertEqual(len(tasks), 12)
        self.assertTrue(all(t["suite"] == "long" and len(t["turns"]) == 12 for t in tasks))
        self.assertFalse({t["id"] for t in tasks} & {t["id"] for t in legacy["tasks"]})
        for task in tasks:
            self.assertEqual([c["turn"] for c in task["grading"]["checks"] if c["type"] == "checkpoint"], [4, 8, 12])
        output = io.StringIO()
        with redirect_stdout(output):
            self.assertEqual(bench.main(["--dry-run"]), 0)
        self.assertIn("108 task-runs", output.getvalue())
        self.assertNotIn("ctx-01", output.getvalue())

    def test_invalid_checkpoints_are_rejected(self):
        task = {"id": "bad", "suite": "long", "title": "bad", "turns": ["one"],
                "grading": {"checks": []}}
        for checkpoints in ([{"type": "checkpoint", "turn": 2, "checks": [{}]}],
                            [{"type": "checkpoint", "turn": 1, "checks": []}],
                            [{"type": "checkpoint", "turn": 1, "checks": [{}]}] * 2):
            task["grading"]["checks"] = checkpoints
            with self.assertRaises(ValueError):
                bench.validate_tasks({"tasks": [task]})

    def test_checkpoint_failure_persists_after_later_fix(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            task = {"id": "staged", "suite": "long", "turns": ["first", "second"],
                    "grading": {"checks": [
                        {"type": "checkpoint", "turn": 1, "checks": [
                            {"type": "command", "command": ["python3", "-c", "raise SystemExit(1)"]}]},
                        {"type": "checkpoint", "turn": 2, "checks": [
                            {"type": "command", "command": ["python3", "-c", "pass"]}]},
                    ]}}
            cfg = {"command": ["fake-keen"], "command_with_session": ["fake-keen"]}
            raw = json.dumps({"session_id": "same-session", "text": "done", "request_usage": [
                {"input_tokens": 100, "output_tokens": 10, "total_tokens": 110}]})
            real_run = subprocess.run
            def execute(command, **kwargs):
                if command[0] == "fake-keen":
                    self.assertFalse((Path(kwargs["cwd"]) / "tests/test_hidden.py").exists())
                    return subprocess.CompletedProcess(command, 0, raw, "")
                return real_run(command, **kwargs)
            with patch.object(bench.subprocess, "run", side_effect=execute):
                result = bench.run_task("keen", cfg, {}, task, 1, root / "results", False)
            self.assertFalse(result["grade"]["passed"])
            self.assertFalse(result["turns"][0]["checkpoint_grade"]["passed"])
            self.assertTrue(result["turns"][1]["checkpoint_grade"]["passed"])
            self.assertEqual(result["usage"]["total"], 220)
            self.assertIsNone(result["failure"])

    def test_missing_checkpoint_cannot_pass(self):
        check = {"type": "checkpoint", "turn": 4}
        with tempfile.TemporaryDirectory() as d:
            self.assertFalse(bench.run_check(check, [{}] * 4, Path(d))[0])


if __name__ == "__main__":
    unittest.main()
