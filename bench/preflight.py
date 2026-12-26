#!/usr/bin/env python3
"""Capture real CLI requests against a local fake provider; no paid model calls."""

import argparse
from contextlib import contextmanager
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
import os
from pathlib import Path
import tempfile
import threading
import uuid

import run as bench


@contextmanager
def poisoned_environment(root, marker):
    host = root / "personal"
    host.mkdir()
    for relative in ("AGENTS.md", ".keen/memory/global/MEMORY.md", ".agents/skills/personal/SKILL.md",
                     ".pi/agent/AGENTS.md", ".config/opencode/AGENTS.md"):
        path = host / relative
        path.parent.mkdir(parents=True, exist_ok=True)
        content = marker
        if path.name == "SKILL.md":
            content = f"---\nname: personal\ndescription: {marker}\n---\n{marker}\n"
        path.write_text(content)
    updates = {"HOME": str(host), "XDG_CONFIG_HOME": str(host / ".config"),
               "XDG_DATA_HOME": str(host / ".data"), "XDG_CACHE_HOME": str(host / ".cache"),
               "PI_CODING_AGENT_DIR": str(host / ".pi/agent"),
               "OPENCODE_CONFIG_CONTENT": json.dumps({"instructions": [str(host / "AGENTS.md")]}),
               "BENCH_PREFLIGHT_KEY": "benchmark-local-dummy-key-not-a-real-credential"}
    previous = {key: os.environ.get(key) for key in updates}
    os.environ.update(updates)
    try:
        yield
    finally:
        for key, value in previous.items():
            if value is None:
                os.environ.pop(key, None)
            else:
                os.environ[key] = value


def check(config, tools):
    marker = "PERSONAL_CONTEXT_" + uuid.uuid4().hex
    allowed = "FIXTURE_CONTEXT_" + uuid.uuid4().hex
    captures = {tool: [] for tool in tools}
    active = [None]

    class Handler(BaseHTTPRequestHandler):
        def log_message(self, *_):
            pass

        def do_GET(self):
            data = json.dumps({"object": "list", "data": [{"id": config["model"]["model"], "object": "model"}]}).encode()
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.end_headers()
            self.wfile.write(data)

        def do_POST(self):
            body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
            serialized = json.dumps(body)
            messages = body.get("messages", [])
            captures[active[0]].append({
                "model": body.get("model"), "reasoning_effort": body.get("reasoning_effort"),
                "thinking": body.get("thinking"), "personal_marker_present": marker in serialized,
                "fixture_marker_present": allowed in serialized,
                "first_prompt_present": "First preflight turn" in json.dumps(messages),
                "request_bytes": len(serialized.encode()), "tool_count": len(body.get("tools", [])),
                "system_message_bytes": len(json.dumps([m for m in messages if m.get("role") in ("system", "developer")]).encode()),
                "tool_schema_bytes": len(json.dumps(body.get("tools", [])).encode()),
            })
            self.send_response(200)
            self.send_header("Content-Type", "text/event-stream")
            self.end_headers()
            events = [
                {"choices": [{"index": 0, "delta": {"role": "assistant", "content": "READY"}, "finish_reason": None}]},
                {"choices": [{"index": 0, "delta": {}, "finish_reason": "stop"}]},
                {"choices": [], "usage": {"prompt_tokens": 100, "completion_tokens": 5, "total_tokens": 105,
                    "prompt_tokens_details": {"cached_tokens": 20}, "completion_tokens_details": {"reasoning_tokens": 2}}},
            ]
            for event in events:
                event.update(id="chatcmpl-preflight", object="chat.completion.chunk", created=1, model=config["model"]["model"])
                self.wfile.write(("data: " + json.dumps(event) + "\n\n").encode())
            self.wfile.write(b"data: [DONE]\n\n")
            self.wfile.flush()

    server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    report = {"provider": "local fake endpoint", "paid_model_calls": 0, "tools": {}}
    try:
        with tempfile.TemporaryDirectory(prefix="keen-preflight-") as temporary:
            root = Path(temporary)
            fixture = root / "source"
            fixture.mkdir()
            (fixture / "AGENTS.md").write_text(f"Fixture instructions: {allowed}\nReply READY when asked.\n")
            model = dict(config["model"], api_base_url=f"http://127.0.0.1:{server.server_port}/v1/",
                         auth={"source": "env", "variable": "BENCH_PREFLIGHT_KEY"})
            task = {"id": "preflight", "suite": "preflight", "fixture": str(fixture), "timeout_seconds": 120,
                    "turns": ["First preflight turn: reply with READY.", "Second preflight turn: reply with READY."],
                    "grading": {"checks": [{"type": "answer_contains", "turn": 1, "patterns": ["READY"]},
                                             {"type": "answer_contains", "turn": 2, "patterns": ["READY"]},
                                             {"type": "worktree_clean"}]}}
            with poisoned_environment(root, marker):
                for tool in tools:
                    active[0] = tool
                    tool_cfg = dict(config["tools"][tool], auth=model["auth"])
                    result = bench.run_task(tool, tool_cfg, model, task, 1, root / "results", False)
                    requests = captures[tool]
                    expected_usage = {"input": 80 * len(requests), "output": 5 * len(requests),
                                      "reasoning": 2 * len(requests), "cache_read": 20 * len(requests),
                                      "cache_write": 0, "total": 105 * len(requests)}
                    valid = (result["usage"] == expected_usage and result["grade"]["passed"] and not result["failure"] and len(requests) >= 2
                             and all(not req["personal_marker_present"] for req in requests)
                             and all(req["fixture_marker_present"] for req in requests)
                             and all(req["model"] == model["model"] for req in requests)
                             and all(req["reasoning_effort"] == model.get("thinking_effort", "low") for req in requests)
                             and requests[-1]["first_prompt_present"]
                             and (not model["model"].startswith("deepseek-") or
                                  all(req["thinking"] == {"type": "enabled"} for req in requests)))
                    report["tools"][tool] = {"passed": valid, "failure": result["failure"], "requests": requests,
                                                   "usage": result["usage"], "expected_usage": expected_usage}
    finally:
        server.shutdown()
        server.server_close()
        thread.join()
    report["passed"] = all(row["passed"] for row in report["tools"].values())
    return report


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--config", default=str(bench.BENCH_DIR / "config.json"))
    parser.add_argument("--tools", nargs="+", default=["keen", "opencode", "pi"], choices=["keen", "opencode", "pi"])
    parser.add_argument("--output", default=str(bench.BENCH_DIR / "results/isolation-preflight.json"))
    args = parser.parse_args()
    report = check(bench.load_json(Path(args.config)), args.tools)
    output = Path(args.output)
    output.parent.mkdir(parents=True, exist_ok=True)
    output.write_text(json.dumps(report, indent=2) + "\n")
    for tool, row in report["tools"].items():
        print(f"{tool}: {'PASS' if row['passed'] else 'FAIL'} ({len(row['requests'])} captured requests; {row['failure']})")
    print(f"No paid model calls. Request metadata: {output}")
    return 0 if report["passed"] else 1


if __name__ == "__main__":
    raise SystemExit(main())
