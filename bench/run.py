#!/usr/bin/env python3
"""Context-budget benchmark harness (stdlib only).

Drives coding-agent CLIs headlessly over the tasks in tasks.json, normalises
usage, grades results, and writes a markdown report. See PLAN.md for the
methodology this implements and README.md for usage.

Design rules:
- Black-box only: public CLI of each tool, identical prompts, identical model.
- Raw stdout/stderr of every turn is saved; normalised JSON is derived, never
  the only record.
- Grading is deterministic first (hidden tests, answer keys, diff limits);
  LLM judging, if used, is a separate blinded pass (see grading/rubric.md).
- A run never overwrites an existing results directory.
"""

from __future__ import annotations

import argparse
import json
import os
import re
import shutil
import statistics
import subprocess
import sys
import time
import tempfile

import isolation
from datetime import datetime, timezone
from pathlib import Path

BENCH_DIR = Path(__file__).resolve().parent
USAGE_KEYS = ("input", "output", "reasoning", "cache_read", "cache_write", "total")


# --------------------------------------------------------------------------
# Config / tasks
# --------------------------------------------------------------------------

def load_json(path: Path) -> dict:
    with path.open() as fh:
        return json.load(fh)


def validate_tasks(doc: dict) -> list[dict]:
    tasks = doc.get("tasks")
    if not isinstance(tasks, list) or not tasks:
        raise ValueError("tasks.json: 'tasks' must be a non-empty list")
    seen = set()
    for task in tasks:
        for field in ("id", "suite", "title", "turns", "grading"):
            if field not in task:
                raise ValueError(f"task missing {field}: {task.get('id', task)}")
        if task["id"] in seen:
            raise ValueError(f"duplicate task id {task['id']}")
        seen.add(task["id"])
        if not task["turns"] or not all(isinstance(t, str) and t.strip() for t in task["turns"]):
            raise ValueError(f"task {task['id']}: turns must be non-empty strings")
        checkpoint_turns = set()
        for check in task["grading"].get("checks", []):
            if check.get("type") != "checkpoint":
                continue
            turn = check.get("turn")
            if not isinstance(turn, int) or not 1 <= turn <= len(task["turns"]):
                raise ValueError(f"task {task['id']}: checkpoint turn {turn} out of range")
            if turn in checkpoint_turns:
                raise ValueError(f"task {task['id']}: duplicate checkpoint for turn {turn}")
            if not check.get("checks"):
                raise ValueError(f"task {task['id']}: checkpoint for turn {turn} has no checks")
            checkpoint_turns.add(turn)
    return tasks


def checkpoints_by_turn(task: dict) -> dict[int, list[dict]]:
    return {c["turn"]: c["checks"] for c in task["grading"]["checks"] if c["type"] == "checkpoint"}


# --------------------------------------------------------------------------
# Usage normalisation (one parser per tool; raw output always saved)
# --------------------------------------------------------------------------

def empty_usage() -> dict:
    return {key: 0 for key in USAGE_KEYS}


def add_usage(total: dict, usage: dict) -> dict:
    for key in USAGE_KEYS:
        total[key] += int(usage.get(key, 0) or 0)
    return total


def parse_keen(stdout: str) -> dict:
    """keen run --format json -> one JSON object."""
    obj = json.loads(stdout)
    requests = obj.get("request_usage")
    if not isinstance(requests, list) or not requests:
        raise ValueError("Keen request_usage missing; build Keen from this branch")
    usage = empty_usage()
    for raw in requests:
        read, write = raw.get("cache_read_tokens", 0), raw.get("cache_write_tokens", 0)
        add_usage(usage, {
            "input": raw.get("input_tokens", 0) - read - write,
            "output": raw.get("output_tokens", 0),
            "reasoning": raw.get("reasoning_tokens", 0),
            "cache_read": read, "cache_write": write,
            "total": raw.get("total_tokens", 0),
        })
    return {"session_id": obj.get("session_id"), "text": obj.get("text", ""),
            "usage": usage, "first_request_input": requests[0]["input_tokens"],
            "last_request_input": (obj.get("usage") or requests[-1])["input_tokens"]}


def parse_opencode(stdout: str) -> dict:
    """opencode run --format json -> NDJSON events; usage on step_finish."""
    session_id, texts, usage = None, [], empty_usage()
    footprints = []
    for line in stdout.splitlines():
        line = line.strip()
        if not line:
            continue
        try:
            event = json.loads(line)
        except json.JSONDecodeError:
            continue
        session_id = session_id or event.get("sessionID")
        part = event.get("part") or {}
        if event.get("type") == "text" and part.get("text"):
            texts.append(part["text"])
        if event.get("type") == "step_finish":
            tokens = part.get("tokens") or {}
            cache = tokens.get("cache") or {}
            footprints.append(tokens.get("input", 0) + cache.get("read", 0) + cache.get("write", 0))
            add_usage(usage, {
                "input": tokens.get("input", 0),
                "output": tokens.get("output", 0) + tokens.get("reasoning", 0),
                "reasoning": tokens.get("reasoning", 0),
                "cache_read": cache.get("read", 0),
                "cache_write": cache.get("write", 0),
                "total": tokens.get("total", sum(tokens.get(k, 0) for k in ("input", "output", "reasoning")) + cache.get("read", 0) + cache.get("write", 0)),
            })
        if event.get("type") in ("permission.asked", "session.error"):
            raise RuntimeError(f"opencode event {event['type']}: {line[:500]}")
    return {"session_id": session_id, "text": "\n".join(texts), "usage": usage,
            "first_request_input": footprints[0] if footprints else None,
            "last_request_input": footprints[-1] if footprints else None}


def parse_pi(stdout: str) -> dict:
    """pi --mode json -> JSONL events. Usage shape verified in the smoke run;
    raw events are saved so normalisation can be corrected without re-running."""
    session_id, texts, usage = None, [], empty_usage()
    footprints = []
    for line in stdout.splitlines():
        line = line.strip()
        if not line:
            continue
        try:
            event = json.loads(line)
        except json.JSONDecodeError:
            continue
        session_id = session_id or event.get("sessionId") or event.get("session_id")
        if event.get("type") == "session":
            session_id = session_id or event.get("id")
        message = event.get("message") or {}
        if event.get("type") == "message_end" and message.get("role") == "assistant" and isinstance(message.get("content"), list):
            for block in message["content"]:
                if isinstance(block, dict) and block.get("type") == "text":
                    texts.append(block.get("text", ""))
        raw = message.get("usage")
        if raw and event.get("type") == "message_end" and message.get("role") == "assistant":
            footprints.append(raw.get("input", raw.get("inputTokens", 0)) + raw.get("cacheRead", 0) + raw.get("cacheWrite", 0))
            add_usage(usage, {
                "input": raw.get("input", raw.get("inputTokens", 0)),
                "output": raw.get("output", raw.get("outputTokens", 0)),
                "reasoning": raw.get("reasoning", 0),
                "cache_read": raw.get("cacheRead", raw.get("cache_read", 0)),
                "cache_write": raw.get("cacheWrite", raw.get("cache_write", 0)),
                "total": raw.get("total", raw.get("totalTokens", 0)),
            })
    return {"session_id": session_id, "text": "\n".join(texts), "usage": usage,
            "first_request_input": footprints[0] if footprints else None,
            "last_request_input": footprints[-1] if footprints else None}


PARSERS = {"keen": parse_keen, "opencode": parse_opencode, "pi": parse_pi}


def cost_usd(usage: dict, prices: dict) -> float:
    """prices: USD per 1M tokens, keys input/output/cache_read/cache_write.

    Adapters supply disjoint input/cache categories and billable output
    (including reasoning). `reasoning` is informational, never added twice.
    Verify these conventions against pinned CLI output during smoke testing."""
    return (
        usage["input"] * prices.get("input", 0)
        + usage["output"] * prices.get("output", 0)
        + usage["cache_read"] * prices.get("cache_read", 0)
        + usage["cache_write"] * prices.get("cache_write", 0)
    ) / 1_000_000


# --------------------------------------------------------------------------
# Execution
# --------------------------------------------------------------------------

def build_command(tool_cfg: dict, model_cfg: dict, prompt: str, session_id: str | None,
                  task_id: str, rep: int) -> list[str]:
    template = tool_cfg["command_with_session"] if session_id else tool_cfg["command"]
    values = {
        "prompt": prompt,
        "session": session_id or "",
        "provider": model_cfg.get("provider", ""),
        "model": model_cfg.get("model", ""),
        "provider_model": model_cfg.get("provider_model", ""),
        "title": f"bench-{task_id}-rep{rep}",
        "session_id_preset": f"bench-{task_id}-rep{rep}",
    }
    return [part.format(**values) for part in template]


def prepare_worktree(fixture: Path, dest: Path, env=None) -> None:
    if dest.exists():
        raise FileExistsError(dest)
    shutil.copytree(fixture, dest)
    subprocess.run(["git", "init", "-q", "--template="], cwd=dest, env=env, check=True)
    subprocess.run(["git", "add", "-A"], cwd=dest, env=env, check=True)
    subprocess.run(
        ["git", "-c", "user.email=bench@example.invalid", "-c", "user.name=bench",
         "commit", "-qm", "fixture"],
        cwd=dest, env=env, check=True)


def git_status(worktree: Path, env=None) -> str:
    out = subprocess.run(["git", "status", "--porcelain"], cwd=worktree,
                         capture_output=True, text=True, env=env)
    return out.stdout.rstrip("\n")


def changed_paths(worktree: Path, env=None) -> list[str]:
    proc = subprocess.run(["git", "status", "--porcelain", "-z", "--untracked-files=all"],
                          cwd=worktree, capture_output=True, text=True, env=env, check=True)
    entries = iter(proc.stdout.split("\0"))
    paths = []
    for entry in entries:
        if not entry:
            continue
        paths.append(entry[3:])
        if "R" in entry[:2] or "C" in entry[:2]:
            paths.append(next(entries))
    return paths


def run_task(tool: str, tool_cfg: dict, model_cfg: dict, task: dict, rep: int,
             results_dir: Path, keep_worktrees: bool) -> dict:
    key = isolation.resolve_key(tool_cfg.get("auth", model_cfg.get("auth")))
    with tempfile.TemporaryDirectory(prefix="keen-bench-") as temporary:
        runtime = Path(temporary).resolve()
        if runtime.is_relative_to(BENCH_DIR.parent):
            raise ValueError("benchmark temporary directory must be outside the repository")
        return _run_isolated_task(tool, tool_cfg, model_cfg, task, rep, results_dir,
                                  keep_worktrees, runtime, key)


def _run_isolated_task(tool, tool_cfg, model_cfg, task, rep, results_dir,
                       keep_worktrees, runtime, key):
    fixture = BENCH_DIR / task.get("fixture", "fixtures/shop")
    worktree = runtime / "workspace"
    isolation.check_ancestors(worktree)
    tool_cfg, env = isolation.prepare_tool(tool, tool_cfg, model_cfg, runtime / "runtime", key)
    raw_dir = results_dir / "raw" / tool / f"{task['id']}-rep{rep}"
    raw_dir.mkdir(parents=True, exist_ok=True)
    prepare_worktree(fixture, worktree, env=env)
    session_id, turns, total_usage, failure = None, [], empty_usage(), None
    usage_complete = True
    checkpoints = checkpoints_by_turn(task)
    try:
        for index, prompt in enumerate(task["turns"], start=1):
            command = build_command(tool_cfg, model_cfg, prompt, session_id, task["id"], rep)
            started = time.monotonic()
            timed_out = False
            try:
                proc = subprocess.run(command, cwd=worktree, env=env, capture_output=True,
                                      text=True, timeout=task.get("timeout_seconds", 900))
                stdout, stderr, exit_code = proc.stdout, proc.stderr, proc.returncode
            except subprocess.TimeoutExpired as exc:
                timed_out = True
                def decode(value):
                    return value.decode(errors="replace") if isinstance(value, bytes) else value or ""
                stdout, stderr, exit_code = decode(exc.stdout), decode(exc.stderr), None
            if key:
                stdout, stderr = stdout.replace(key, "[REDACTED]"), stderr.replace(key, "[REDACTED]")
            (raw_dir / f"turn-{index:02d}.stdout").write_text(stdout)
            (raw_dir / f"turn-{index:02d}.stderr").write_text(stderr)
            turn = {"turn": index, "prompt": prompt, "command": command,
                    "exit_code": exit_code, "duration_ms": int((time.monotonic() - started) * 1000),
                    "dirty_status": git_status(worktree, env=env)}
            turns.append(turn)
            if timed_out or exit_code != 0:
                failure = "timeout" if timed_out else f"turn {index} exited {exit_code}"
                turn["error"] = failure
                usage_complete = False
            try:
                parsed = PARSERS[tool](stdout)
                if not parsed["usage"]["total"]:
                    raise ValueError("missing usage")
                session_id = session_id or parsed["session_id"]
                turn.update(parsed)
                add_usage(total_usage, parsed["usage"])
                if index < len(task["turns"]) and not session_id:
                    raise ValueError("missing session id for continuation")
            except Exception as exc:
                turn["error"] = f"parse failure: {exc}"
                failure = failure or turn["error"]
                usage_complete = False
            # Graded now so a later fix cannot retroactively pass an earlier stage.
            if not failure and index in checkpoints:
                turn["checkpoint_grade"] = grade_task(
                    {"grading": {"checks": checkpoints[index]}}, turns, worktree, env=env)
            if failure:
                break
    except OSError as exc:
        failure, usage_complete = str(exc), False
    try:
        grade = grade_task(task, turns, worktree, env=env)
        if failure or len(turns) != len(task["turns"]):
            grade["passed"] = False
    finally:
        if keep_worktrees:
            dest = results_dir / "worktrees" / tool / f"{task['id']}-rep{rep}"
            dest.parent.mkdir(parents=True, exist_ok=True)
            shutil.copytree(worktree, dest)

    prices = model_cfg.get("prices_usd_per_1m", {})
    known_cost = cost_usd(total_usage, prices)
    return {
        "tool": tool, "task_id": task["id"], "suite": task["suite"], "rep": rep,
        "model": model_cfg.get("label"), "session_id": session_id,
        "failure": failure, "turns": turns, "usage": total_usage,
        "isolation": {"fresh_home": True, "external_workspace": True, "inherited_env": False,
                      "mcp_configured": any(bool(value) for value in tool_cfg.get("mcp_config", {}).values()),
                      "credentials_preserved": False},
        "usage_complete": usage_complete, "known_cost_usd": known_cost,
        "cost_usd": known_cost if usage_complete else None,
        "first_turn_input_tokens": turns[0].get("first_request_input") if turns else None,
        "last_turn_input_tokens": turns[-1].get("last_request_input") if turns else None,
        "grade": grade,
    }


# --------------------------------------------------------------------------
# Grading (deterministic; see grading/rubric.md)
# --------------------------------------------------------------------------

def grade_task(task: dict, turns: list[dict], worktree: Path, env=None) -> dict:
    checks, earned, possible = [], 0.0, 0.0
    for check in task["grading"]["checks"]:
        weight = float(check.get("weight", 1))
        possible += weight
        try:
            passed, detail = run_check(check, turns, worktree, env=env)
        except (OSError, ValueError, subprocess.SubprocessError) as exc:
            passed, detail = False, f"check error: {exc}"
        earned += weight if passed else 0.0
        checks.append({"type": check["type"], "passed": passed,
                       "weight": weight, "detail": detail})
    score = earned / possible if possible else 0.0
    return {"score": round(score, 4), "passed": score >= 0.999, "checks": checks}


def run_check(check: dict, turns: list[dict], worktree: Path, env=None) -> tuple[bool, str]:
    kind = check["type"]
    if kind in ("answer_contains", "answer_json", "answer_regex"):

        which = check.get("turn", "last")
        if not turns:
            return False, "no turns"
        index = len(turns) - 1 if which == "last" else int(which) - 1
        if index < 0 or index >= len(turns):
            return False, "requested turn missing"
        turn = turns[index]
        text = (turn.get("text") or "").lower()
        if kind == "answer_json":
            raw = (turn.get("text") or "").strip()
            if raw.startswith("```"):
                raw = "\n".join(raw.splitlines()[1:-1])
            try:
                actual = json.loads(raw)
            except json.JSONDecodeError:
                return False, "expected JSON object"
            return actual == check["expected"], f"received: {raw}"
        if kind == "answer_regex":
            missing = [p for p in check["patterns"] if not re.search(p, text, re.I)]
        else:
            missing = [p for p in check["patterns"] if p.lower() not in text]
        return (not missing, f"missing: {missing}" if missing else "all patterns present")
    if kind == "checkpoint":
        index = check["turn"] - 1
        grade = turns[index].get("checkpoint_grade") if 0 <= index < len(turns) else None
        if not grade:
            return False, f"turn {check['turn']} checkpoint not graded"
        return grade["passed"], f"turn {check['turn']} score {grade['score']}"
    if kind == "worktree_clean":
        dirty = git_status(worktree, env=env)
        return (not dirty, dirty or "clean")
    if kind == "changed_paths_subset":
        extra = [p for p in changed_paths(worktree, env=env)
                 if not any(p == allowed or p.startswith(allowed.rstrip("/") + "/")
                            for allowed in check["paths"])]
        return (not extra, f"unexpected changes: {extra}" if extra else "within allowed paths")
    if kind == "hidden_tests":
        source = BENCH_DIR / check["source"]
        dest = worktree / "tests" / "test_hidden.py"
        shutil.copyfile(source, dest)
        try:
            return run_command_check(check, worktree, env=env)
        finally:
            dest.unlink(missing_ok=True)
    if kind == "command":
        return run_command_check(check, worktree, env=env)
    return False, f"unknown check type {kind}"


def run_command_check(check: dict, worktree: Path, env=None) -> tuple[bool, str]:
    proc = subprocess.run(check["command"], cwd=worktree, capture_output=True,
                          text=True, timeout=check.get("timeout_seconds", 300), env=env)
    tail = (proc.stdout + proc.stderr)[-1500:]
    return (proc.returncode == 0, tail)


# --------------------------------------------------------------------------
# Reporting
# --------------------------------------------------------------------------

def iqr(values: list[float]) -> float | None:
    if len(values) < 2:
        return None
    quartiles = statistics.quantiles(values, n=4, method="inclusive")
    return quartiles[2] - quartiles[0]


def median(values: list[float]) -> float | None:
    return statistics.median(values) if values else None


def summarise(results: list[dict]) -> dict:
    by_tool: dict[str, list[dict]] = {}
    for result in results:
        by_tool.setdefault(result["tool"], []).append(result)
    summary = {}
    for tool, rows in by_tool.items():
        successes = [r for r in rows if r["grade"]["passed"] and not r.get("failure")]
        costs = [r["cost_usd"] for r in rows if r["cost_usd"] is not None]
        complete_costs = len(costs) == len(rows)
        summary[tool] = {
            "runs": len(rows),
            "success_rate": round(len(successes) / len(rows), 4) if rows else 0,
            "unknown_cost_runs": len(rows) - len(costs),
            "cost_iqr_usd": iqr(costs) if complete_costs else None,
            "median_score": median([r["grade"]["score"] for r in rows]),
            "median_input_tokens": median([r["usage"]["input"] for r in rows]),
            "median_total_tokens": median([r["usage"]["total"] for r in rows]),
            "median_cost_usd": median(costs) if complete_costs else None,
            "cost_per_success_usd": (
                round(sum(r["cost_usd"] for r in rows) / len(successes), 6)
                if successes and complete_costs else None),
            "median_first_turn_input": median(
                [r["first_turn_input_tokens"] for r in rows
                 if r["first_turn_input_tokens"] is not None]),
            "median_context_growth": median(
                [r["last_turn_input_tokens"] - r["first_turn_input_tokens"] for r in rows
                 if r["first_turn_input_tokens"] is not None
                 and r["last_turn_input_tokens"] is not None]),
        }
    return summary


def write_report(results_dir: Path, meta: dict, results: list[dict]) -> Path:
    summary = summarise(results)
    lines = [
        f"# Benchmark report — {meta['run_id']}",
        "",
        f"- Started: {meta['started_at']}",
        f"- Model: {meta['model_label']} (same model for every tool)",
        f"- Repetitions per task/tool: {meta['reps']}",
        f"- Tasks: {', '.join(meta['task_ids'])}",
        "",
        "| Tool | Runs | Success | Median score | Median input tok | Median cost | Cost/success | Median 1st-turn input | Median context growth |",
        "|---|---:|---:|---:|---:|---:|---:|---:|---:|",
    ]
    def money(value):
        return f"${value:.6f}" if value is not None else "unknown"

    for tool, row in summary.items():
        lines.append(
            f"| {tool} | {row['runs']} | {row['success_rate']:.0%} | {row['median_score']} "
            f"| {row['median_input_tokens']} | {money(row['median_cost_usd'])} "
            f"| {('$' + str(row['cost_per_success_usd'])) if row['cost_per_success_usd'] is not None else '—'} "
            f"| {row['median_first_turn_input']} | {row['median_context_growth']} |")
    groups = {}
    for row in results:
        groups.setdefault("suite:" + row["suite"], []).append(row)
        groups.setdefault("task:" + row["task_id"], []).append(row)
    grouped_summary = {name: summarise(rows) for name, rows in groups.items()}
    lines += ["", "Costs marked unknown include incomplete usage; cost/success is suppressed for those groups.",
              "", "| Group | Tool | Success | Median cost | Cost IQR | Cost/success |", "|---|---|---:|---:|---:|---:|"]
    for name, group in grouped_summary.items():
        for tool, row in group.items():
            lines.append(f"| {name} | {tool} | {row['success_rate']:.0%} | {money(row['median_cost_usd'])} | {money(row['cost_iqr_usd'])} | {money(row['cost_per_success_usd'])} |")
    lines += ["", "Per-task detail, raw outputs and grades are in this directory. "
              "Interpretation rules are in ../PLAN.md — do not quote a number "
              "without its success rate and repetition count.", ""]
    report = results_dir / "report.md"
    report.write_text("\n".join(lines))
    (results_dir / "summary.json").write_text(json.dumps(
        {"meta": meta, "summary": summary, "groups": grouped_summary, "results": results}, indent=2) + "\n")
    return report


# --------------------------------------------------------------------------
# CLI
# --------------------------------------------------------------------------

def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--config", default=str(BENCH_DIR / "config.example.json"))
    parser.add_argument("--tasks", default=str(BENCH_DIR / "tasks.json"))
    parser.add_argument("--run-id", default=datetime.now(timezone.utc).strftime("bench-%Y%m%d-%H%M%S"))
    parser.add_argument("--tools", nargs="+", default=None, help="subset of config tools")
    parser.add_argument("--task-ids", nargs="+", default=None)
    parser.add_argument("--reps", type=int, default=None)
    parser.add_argument("--mcp-server-counts", nargs="+", type=int, choices=[0, 5, 20],
                        help="MCP profiles to run; requires config.mcp_profiles entries keyed by count")
    parser.add_argument("--dry-run", action="store_true",
                        help="validate and print the run matrix; no model calls")
    parser.add_argument("--keep-worktrees", action="store_true")
    args = parser.parse_args(argv)

    config = load_json(Path(args.config))
    tasks = validate_tasks(load_json(Path(args.tasks)))
    if args.task_ids:
        tasks = [t for t in tasks if t["id"] in args.task_ids]
        if not tasks:
            parser.error("no tasks matched --task-ids")
    if args.mcp_server_counts:
        if not args.task_ids:
            tasks = [t for t in tasks if t["suite"] == "mcp"]
        expanded = []
        for task in tasks:
            if task["suite"] != "mcp":
                parser.error("--mcp-server-counts requires only MCP tasks")
            for count in args.mcp_server_counts:
                if task["id"] == "mcp-02-mcp-tool-use" and count < 20:
                    continue
                expanded.append(dict(task, id=f"{task['id']}-servers{count}", mcp_servers=count))
        tasks = expanded
    elif any(t["suite"] == "mcp" for t in tasks):
        if args.task_ids:
            parser.error("MCP tasks require --mcp-server-counts and verified config.mcp_profiles")
        tasks = [t for t in tasks if t["suite"] != "mcp"]
        print("MCP tasks omitted: run separately with --mcp-server-counts 0 5 20.")
    tools = args.tools or list(config["tools"])
    if any(tool not in config["tools"] or tool not in PARSERS for tool in tools):
        parser.error("unknown tool")
    for task in tasks:
        if "mcp_servers" in task:
            for tool in tools:
                profile = config.get("mcp_profiles", {}).get(str(task["mcp_servers"]), {}).get(tool)
                if not profile or "mcp_config" not in profile:
                    parser.error(f"missing verified MCP profile for {tool}, {task['mcp_servers']} servers")
    reps = args.reps if args.reps is not None else int(config.get("reps", 3))
    model_cfg = dict(config["model"], auth=config.get("auth", config["model"].get("auth")))

    matrix = [(tool, task["id"], rep) for task in tasks for rep in range(1, reps + 1)
              for tool in (tools[(rep - 1) % len(tools):] + tools[:(rep - 1) % len(tools)])]
    print(f"Run {args.run_id}: {len(tools)} tools x {len(tasks)} tasks x {reps} reps "
          f"= {len(matrix)} task-runs, model {model_cfg.get('label')}")
    for tool, task_id, rep in matrix:
        print(f"  {tool:10s} {task_id:28s} rep {rep}")
    if reps < 1 or not tasks:
        parser.error("need positive repetitions and at least one task")
    if args.dry_run:
        print("Dry run only — no model calls made.")
        return 0

    try:
        if not isolation.resolve_key(model_cfg.get("auth")):
            parser.error("configure auth with an explicit API-key source")
    except ValueError as exc:
        parser.error(str(exc))

    for tool in tools:
        binary = config["tools"][tool]["command"][0]
        if shutil.which(binary) is None:
            print(f"error: {binary} not on PATH (needed for {tool})", file=sys.stderr)
            return 2

    results_dir = BENCH_DIR / "results" / args.run_id
    if results_dir.exists():
        print(f"error: {results_dir} already exists; choose a new --run-id", file=sys.stderr)
        return 2
    results_dir.mkdir(parents=True)

    meta = {"run_id": args.run_id,
            "started_at": datetime.now(timezone.utc).isoformat(),
            "model_label": model_cfg.get("label"), "reps": reps,
            "task_ids": [t["id"] for t in tasks],
            "tool_versions": {tool: tool_version(config["tools"][tool]) for tool in tools},
            "prices_usd_per_1m": model_cfg.get("prices_usd_per_1m"),
            "prices_source": model_cfg.get("prices_source"),
            "matrix": matrix, "mcp_server_counts": args.mcp_server_counts,
            "isolation": "fresh external workspace and configuration home per task-run",
            "model_config": {k: model_cfg.get(k) for k in ("provider", "model", "provider_model", "api_base_url", "thinking_effort")}}
    results = []
    for tool, task_id, rep in matrix:
        task = next(t for t in tasks if t["id"] == task_id)
        print(f"running {tool} {task_id} rep {rep} ...", flush=True)
        tool_cfg = config["tools"][tool]
        if "mcp_servers" in task:
            tool_cfg = dict(tool_cfg, **config["mcp_profiles"][str(task["mcp_servers"])][tool])
        result = run_task(tool, tool_cfg, model_cfg, task, rep,
                          results_dir, args.keep_worktrees)
        results.append(result)
        write_report(results_dir, meta, results)
        print(f"  score={result['grade']['score']} input={result['usage']['input']} "
              f"cost=${result['cost_usd']} failure={result['failure']}")
    report = write_report(results_dir, meta, results)
    print(f"Report: {report}")
    return 0


def tool_version(tool_cfg: dict) -> str:
    command = tool_cfg.get("version_command")
    if not command:
        return "unknown"
    try:
        with tempfile.TemporaryDirectory(prefix="keen-version-") as temporary:
            env = isolation.clean_env(Path(temporary))
            proc = subprocess.run(command, capture_output=True, text=True, timeout=30, env=env)
        return (proc.stdout or proc.stderr).strip().splitlines()[0][:120]
    except Exception as exc:
        return f"unknown ({exc})"


if __name__ == "__main__":
    raise SystemExit(main())
