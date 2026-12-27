import json
import io
from contextlib import redirect_stdout
import sys
import subprocess
import tempfile
from unittest.mock import patch
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
import run as bench  # noqa: E402


class ParserTests(unittest.TestCase):
    def test_parse_keen(self):
        out = json.dumps({
            "session_id": "s1", "text": "hello",
            "request_usage": [{"input_tokens": 100, "output_tokens": 20, "reasoning_tokens": 5,
                      "total_tokens": 120, "cache_read_tokens": 40, "cache_write_tokens": 10}],
        })
        parsed = bench.parse_keen(out)
        self.assertEqual(parsed["session_id"], "s1")
        self.assertEqual(parsed["usage"]["input"], 50)
        self.assertEqual(parsed["usage"]["cache_read"], 40)

    def test_parse_opencode_sums_step_finish(self):
        lines = [
            {"type": "step_start", "sessionID": "ses_1", "part": {}},
            {"type": "text", "sessionID": "ses_1", "part": {"text": "done"}},
            {"type": "step_finish", "sessionID": "ses_1",
             "part": {"tokens": {"input": 100, "output": 20, "reasoning": 5,
                                 "total": 125, "cache": {"read": 40, "write": 10}},
                      "cost": 0.01}},
            {"type": "step_finish", "sessionID": "ses_1",
             "part": {"tokens": {"input": 50, "output": 10, "reasoning": 0,
                                 "total": 60, "cache": {"read": 0, "write": 0}},
                      "cost": 0.005}},
        ]
        parsed = bench.parse_opencode("\n".join(json.dumps(x) for x in lines))
        self.assertEqual(parsed["session_id"], "ses_1")
        self.assertEqual(parsed["text"], "done")
        self.assertEqual(parsed["usage"]["input"], 150)
        self.assertEqual(parsed["usage"]["cache_read"], 40)

    def test_parse_opencode_permission_event_fails(self):
        with self.assertRaises(RuntimeError):
            bench.parse_opencode(json.dumps({"type": "permission.asked", "sessionID": "s"}))

    def test_parse_pi_session_event(self):
        events = [
            {"type": "session", "version": 3, "id": "bench-session"},
            {"type": "message_end", "message": {
                "role": "assistant", "content": [{"type": "text", "text": "done"}],
                "usage": {"input": 100, "output": 20, "totalTokens": 120},
            }},
        ]
        parsed = bench.parse_pi("\n".join(json.dumps(event) for event in events))
        self.assertEqual(parsed["session_id"], "bench-session")
        config = {"command": ["new"], "command_with_session": ["resume", "{session}"]}
        self.assertEqual(bench.build_command(config, {}, "prompt", parsed["session_id"], "task", 1),
                         ["resume", "bench-session"])

    def test_cost(self):
        usage = {"input": 1_000_000, "output": 500_000, "reasoning": 0,
                 "cache_read": 0, "cache_write": 0, "total": 1_500_000}
        self.assertAlmostEqual(
            bench.cost_usd(usage, {"input": 2.0, "output": 8.0}), 6.0)


class RegressionTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.worktree = self.root / "fixture"
        bench.prepare_worktree(bench.BENCH_DIR / "fixtures/shop", self.worktree)
        self.tasks = bench.load_json(bench.BENCH_DIR / "tasks-legacy.json")["tasks"]

    def task(self, prefix):
        return next(t for t in self.tasks if t["id"].startswith(prefix))

    def test_allowed_edit_and_multiple_untracked_paths(self):
        path = self.worktree / "shop/inventory.py"
        path.write_text(path.read_text() + "\n")
        check = {"type": "changed_paths_subset", "paths": ["shop/inventory.py"]}
        self.assertTrue(bench.run_check(check, [], self.worktree)[0])
        (self.worktree / "new directory").mkdir()
        (self.worktree / "new directory/unexpected.py").touch()
        self.assertFalse(bench.run_check(check, [], self.worktree)[0])

    def test_correct_edit_passes_full_grading(self):
        path = self.worktree / "shop/inventory.py"
        path.write_text(path.read_text().replace("quantity > self.stock.get(sku, 0)", "quantity > self.available(sku)"))
        self.assertTrue(bench.grade_task(self.task("edit-01"), [], self.worktree)["passed"])

    def test_mcp_matrix_requires_profiles_and_expands_counts(self):
        config = bench.load_json(bench.BENCH_DIR / "config.example.json")
        config["tools"] = {"keen": config["tools"]["keen"]}
        path = self.root / "config.json"
        path.write_text(json.dumps(config))
        args = ["--config", str(path), "--tasks", str(bench.BENCH_DIR / "tasks-legacy.json"), "--mcp-server-counts", "0", "5", "20", "--reps", "1", "--dry-run"]
        with redirect_stdout(io.StringIO()), patch("sys.stderr", io.StringIO()), self.assertRaises(SystemExit):
            bench.main(args)
        config["mcp_profiles"] = {str(n): {"keen": {"mcp_config": {"servers": {}}}} for n in (0, 5, 20)}
        path.write_text(json.dumps(config))
        output = io.StringIO()
        with redirect_stdout(output):
            self.assertEqual(bench.main(args), 0)
        self.assertIn("4 task-runs", output.getvalue())
        self.assertIn("mcp-01-idle-context-servers0", output.getvalue())
        self.assertIn("mcp-02-mcp-tool-use-servers20", output.getvalue())
        self.assertNotIn("mcp-02-mcp-tool-use-servers5", output.getvalue())

    def test_report_contains_suite_and_task_spread(self):
        rows = [{"tool": "keen", "task_id": "ctx", "suite": "context", "failure": None,
                 "cost_usd": cost, "grade": {"passed": True, "score": 1},
                 "usage": {"input": 100, "total": 120},
                 "first_turn_input_tokens": 60, "last_turn_input_tokens": 80}
                for cost in (1, 3, 5)]
        meta = {"run_id": "test", "started_at": "test", "model_label": "test", "reps": 3, "task_ids": ["ctx"]}
        report = bench.write_report(self.root, meta, rows)
        self.assertIn("suite:context", report.read_text())
        saved = bench.load_json(self.root / "summary.json")
        self.assertEqual(saved["groups"]["task:ctx"]["keen"]["cost_iqr_usd"], 2)
        self.assertEqual(saved["summary"]["keen"]["median_context_growth"], 20)

    def test_missing_turn_and_grading_timeout_fail_without_raising(self):
        grade = bench.grade_task(self.task("ctx-04"), [{"text": "21% 75 4.95"}], self.worktree)
        self.assertFalse(grade["passed"])
        with patch.object(bench, "run_command_check", side_effect=subprocess.TimeoutExpired("test", 1)):
            grade = bench.grade_task(self.task("edit-01"), [], self.worktree)
        self.assertFalse(grade["passed"])
        self.assertFalse((self.worktree / "tests/test_hidden.py").exists())

    def test_recall_requires_associated_values(self):
        check = self.task("ctx-02")["grading"]["checks"][0]
        wrong = {"KEEN-017": {"price": 42.17, "stock": 999},
                 "KEEN-199": {"price": 199.99, "stock": 33}}
        self.assertFalse(bench.run_check(check, [{"text": json.dumps(wrong)}], self.worktree)[0])
        self.assertTrue(bench.run_check(check, [{"text": json.dumps(check["expected"])}], self.worktree)[0])

    def test_log_incident_checked_on_first_turn(self):
        check = self.task("ctx-03")["grading"]["checks"][0]
        turns = [{"text": "pay-example trace-431 trace-432 circuit breaker"}, {"text": "warnings"}]
        self.assertTrue(bench.run_check(check, turns, self.worktree)[0])

    def test_keen_all_requests_and_disjoint_cache_billing(self):
        raw = {"input_tokens": 1_000_000, "output_tokens": 0, "total_tokens": 1_000_000,
               "cache_read_tokens": 900_000, "cache_write_tokens": 0}
        parsed = bench.parse_keen(json.dumps({"request_usage": [raw, raw]}))
        self.assertEqual(parsed["usage"]["input"], 200_000)
        self.assertAlmostEqual(bench.cost_usd(parsed["usage"], {"input": 2, "cache_read": .2}), .76)
        with self.assertRaises(ValueError):
            bench.parse_keen(json.dumps({"usage": raw}))

    def test_pi_does_not_count_agent_end_again(self):
        msg = {"role": "assistant", "content": [{"type": "text", "text": "ok"}],
               "usage": {"input": 100, "output": 20, "totalTokens": 120,
                         "cost": {"input": .001, "output": .002}}}
        events = [{"type": "message_end", "message": msg},
                  {"type": "agent_end", "messages": [msg]}]
        self.assertEqual(bench.parse_pi("\n".join(map(json.dumps, events)))["usage"]["input"], 100)

    def test_timeout_keeps_partial_usage_but_cannot_pass(self):
        task = self.task("ctx-04")
        raw = json.dumps({"session_id": "s", "text": "21% 75 4.95 108.9",
                          "request_usage": [{"input_tokens": 100, "output_tokens": 20, "total_tokens": 120}]})
        responses = [subprocess.CompletedProcess([], 0, raw, ""),
                     subprocess.CompletedProcess([], 0, raw, ""),
                     subprocess.TimeoutExpired("keen", 1, output=raw.encode(), stderr=b"partial")]
        real_run = subprocess.run
        def run(command, **kwargs):
            if command[0] == "fake-keen":
                result = responses.pop(0)
                if isinstance(result, Exception):
                    raise result
                return result
            return real_run(command, **kwargs)
        cfg = {"command": ["fake-keen"], "command_with_session": ["fake-keen"]}
        with patch.object(bench.subprocess, "run", side_effect=run):
            result = bench.run_task("keen", cfg, {}, task, 1, self.root / "results", False)
        self.assertFalse(result["grade"]["passed"])
        self.assertEqual(result["usage"]["input"], 300)
        self.assertIsNone(result["cost_usd"])
        self.assertFalse(result["usage_complete"])
        saved = self.root / "results/raw/keen" / (task["id"] + "-rep1/turn-03.stdout")
        self.assertEqual(saved.read_text(), raw)
        summary = bench.summarise([result])["keen"]
        self.assertEqual(summary["success_rate"], 0)
        self.assertIsNone(summary["cost_per_success_usd"])


class TaskFileTests(unittest.TestCase):
    def test_tasks_valid_and_graded(self):
        doc = bench.load_json(bench.BENCH_DIR / "tasks.json")
        tasks = bench.validate_tasks(doc)
        self.assertGreaterEqual(len(tasks), 10)
        for task in tasks:
            self.assertTrue(task["grading"]["checks"], task["id"])
            self.assertTrue(task["grading"]["rubric"], task["id"])


if __name__ == "__main__":
    unittest.main()
