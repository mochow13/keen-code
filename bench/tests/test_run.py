import json
import sys
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
import run as bench  # noqa: E402


class ParserTests(unittest.TestCase):
    def test_parse_keen(self):
        out = json.dumps({
            "session_id": "s1", "text": "hello",
            "usage": {"input_tokens": 100, "output_tokens": 20, "reasoning_tokens": 5,
                      "total_tokens": 125, "cache_read_tokens": 40, "cache_write_tokens": 10},
        })
        parsed = bench.parse_keen(out)
        self.assertEqual(parsed["session_id"], "s1")
        self.assertEqual(parsed["usage"]["input"], 100)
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

    def test_cost(self):
        usage = {"input": 1_000_000, "output": 500_000, "reasoning": 0,
                 "cache_read": 0, "cache_write": 0, "total": 1_500_000}
        self.assertAlmostEqual(
            bench.cost_usd(usage, {"input": 2.0, "output": 8.0}), 6.0)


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
