import json
import os
from pathlib import Path
import stat
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
import isolation
import run as bench


class IsolationTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name).resolve()
        self.model = {"provider": "opencode-go", "model": "deepseek-v4.1-flash",
                      "provider_model": "opencode-go/deepseek-v4.1-flash",
                      "api_base_url": "http://127.0.0.1:1234/v1/", "thinking_effort": "low"}

    def test_environment_rejects_personal_overrides(self):
        with patch.dict(os.environ, {"HOME": "/personal", "OPENCODE_CONFIG_CONTENT": "personal",
                                    "PI_CODING_AGENT_DIR": "/personal/pi", "BASH_ENV": "/personal/bashrc",
                                    "PYTHONPATH": "/personal/modules", "OPENAI_API_KEY": "secret"}):
            env = isolation.clean_env(self.root)
        self.assertNotEqual(env["HOME"], "/personal")
        self.assertTrue(Path(env["HOME"]).is_relative_to(self.root))
        for key in ("OPENCODE_CONFIG_CONTENT", "BASH_ENV", "PYTHONPATH", "OPENAI_API_KEY"):
            self.assertNotIn(key, env)
        self.assertNotEqual(env["PI_CODING_AGENT_DIR"], "/personal/pi")

    def test_ancestor_instructions_are_rejected(self):
        for name in isolation.INSTRUCTION_FILES:
            with self.subTest(name=name):
                path = self.root / name
                path.write_text("PARENT")
                with self.assertRaises(ValueError):
                    isolation.check_ancestors(self.root / "workspace")
                path.unlink()

    def test_minimal_configs_pin_model_thinking_and_protect_credentials(self):
        for tool in ("keen", "opencode", "pi"):
            with self.subTest(tool=tool):
                root = self.root / tool
                cfg, env = isolation.prepare_tool(tool, {"command": [tool], "env": {"HOME": "/personal"}},
                                                  self.model, root, "test-only-key")
                command = bench.build_command(cfg, self.model, "hello", None, "task", 1)
                self.assertNotIn("test-only-key", json.dumps(command))
                self.assertTrue(Path(env["HOME"]).is_relative_to(root))
                if tool == "keen":
                    config = json.loads((root / "config/keen.json").read_text())
                    self.assertEqual(config["thinking_effort"], "low")
                    self.assertEqual(config["providers"]["opencode-go"]["api_key"], "test-only-key")
                    self.assertEqual(json.loads((root / "config/mcp.json").read_text()), {"servers": {}})
                elif tool == "opencode":
                    config = json.loads((root / "config/opencode.json").read_text())
                    body = config["providers"]["opencode-go"]["models"]["deepseek-v4.1-flash"]["body"]
                    self.assertEqual(body, {"reasoning_effort": "low", "thinking": {"type": "enabled"}})
                    self.assertEqual(command[command.index("--agent") + 1], "build")
                else:
                    self.assertIn("--no-mcp", command)
                    self.assertEqual(command[command.index("--thinking") + 1], "low")
                for path in root.rglob("*.json"):
                    self.assertEqual(stat.S_IMODE(path.stat().st_mode), 0o600)

    def test_native_key_resolution_does_not_copy_other_configuration(self):
        path = self.root / "native.json"
        path.write_text(json.dumps({"providers": {"opencode-go": {"api_key": "dummy-key", "headers": {"private": "ignored"}}}}))
        key = isolation.resolve_key({"source": "keen", "path": str(path), "provider": "opencode-go"})
        self.assertEqual(key, "dummy-key")
        with self.assertRaises(ValueError):
            isolation.resolve_key({"source": "env", "variable": "BENCH_ABSENT_KEY_FOR_TEST"})

    def test_task_runs_share_home_between_turns_but_not_repetitions(self):
        records = []
        task = {"id": "isolated", "suite": "context", "turns": ["one", "two"],
                "grading": {"checks": [{"type": "answer_contains", "patterns": ["READY"]}]}}
        real_run = subprocess.run
        def run(command, **kwargs):
            if command[0] == "fake-keen":
                records.append((kwargs["cwd"], kwargs["env"]["HOME"]))
                isolation.check_ancestors(kwargs["cwd"])
                self.assertFalse(Path(kwargs["cwd"]).is_relative_to(bench.BENCH_DIR.parent))
                raw = {"session_id": "same-session", "text": "READY",
                       "request_usage": [{"input_tokens": 100, "output_tokens": 5, "total_tokens": 105}]}
                return subprocess.CompletedProcess(command, 0, json.dumps(raw), "")
            return real_run(command, **kwargs)
        results = self.root / "results"
        with patch.object(bench.subprocess, "run", side_effect=run):
            for rep in (1, 2):
                result = bench.run_task("keen", {"command": ["fake-keen"]}, self.model, task, rep, results, True)
                self.assertTrue(result["grade"]["passed"])
        self.assertEqual(records[0], records[1])
        self.assertEqual(records[2], records[3])
        self.assertNotEqual(records[0], records[2])
        for workspace, home in records:
            self.assertFalse(Path(workspace).exists())
            self.assertFalse(Path(home).exists())
        self.assertTrue((results / "worktrees/keen/isolated-rep1/shop").is_dir())
        self.assertFalse(list(results.rglob("auth.json")))
        self.assertFalse(list(results.rglob("keen.json")))

    def test_timeout_removes_credentials_and_redacts_partial_output(self):
        key = "dummy-private-preflight-key"
        homes = []
        real_run = subprocess.run

        def run(command, **kwargs):
            if command[0] == "fake-keen":
                homes.append(Path(kwargs["env"]["HOME"]))
                raise subprocess.TimeoutExpired(command, 1, output=key.encode(), stderr=key.encode())
            return real_run(command, **kwargs)

        task = {"id": "timeout", "suite": "context", "turns": ["hello"],
                "grading": {"checks": [{"type": "answer_contains", "patterns": ["READY"]}]}}
        model = dict(self.model, auth={"source": "env", "variable": "BENCH_ISOLATION_TEST_KEY"})
        results = self.root / "results"
        with patch.dict(os.environ, {"BENCH_ISOLATION_TEST_KEY": key}), \
                patch.object(bench.subprocess, "run", side_effect=run):
            result = bench.run_task("keen", {"command": ["fake-keen"]}, model, task, 1, results, True)
        self.assertFalse(result["grade"]["passed"])
        self.assertIn("timeout", result["failure"])
        for path in results.rglob("turn-01.*"):
            self.assertNotIn(key, path.read_text())
            self.assertIn("[REDACTED]", path.read_text())
        self.assertTrue(all(not home.exists() for home in homes))


if __name__ == "__main__":
    unittest.main()
