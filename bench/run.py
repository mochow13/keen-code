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
import shutil
import statistics
import subprocess
import sys
import time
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
    return tasks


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
    raw = obj.get("usage") or {}
    usage = {
        "input": raw.get("input_tokens", 0),
        "output": raw.get("output_tokens", 0),
        "reasoning": raw.get("reasoning_tokens", 0),
        "cache_read": raw.get("cache_read_tokens", raw.get("cached_tokens", 0)),
        "cache_write": raw.get("cache_write_tokens", 0),
        "total": raw.get("total_tokens", 0),
    }
    return {"session_id": obj.get("session_id"), "text": obj.get("text", ""), "usage": usage}


def parse_opencode(stdout: str) -> dict:
    """opencode run --format json -> NDJSON events; usage on step_finish."""
    session_id, texts, usage = None, [], empty_usage()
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
            add_usage(usage, {
                "input": tokens.get("input", 0),
                "output": tokens.get("output", 0),
                "reasoning": tokens.get("reasoning", 0),
                "cache_read": cache.get("read", 0),
                "cache_write": cache.get("write", 0),
                "total": tokens.get("total", 0),
            })
        if event.get("type") in ("permission.asked", "session.error"):
            raise RuntimeError(f"opencode event {event['type']}: {line[:500]}")
    return {"session_id": session_id, "text": "\n".join(texts), "usage": usage}


def _find_usage(obj) -> dict | None:
    """Best-effort: last usage-shaped dict in a nested structure (Pi events)."""
    found = None
    if isinstance(obj, dict):
        keys = {k.lower() for k in obj}
        if {"input", "output"} <= keys or {"inputtokens", "outputtokens"} <= keys:
            found = obj
        for value in obj.values():
            found = _find_usage(value) or found
    elif isinstance(obj, list):
        for value in obj:
            found = _find_usage(value) or found
    return found


def parse_pi(stdout: str) -> dict:
    """pi --mode json -> JSONL events. Usage shape verified in the smoke run;
    raw events are saved so normalisation can be corrected without re-running."""
    session_id, texts, usage = None, [], empty_usage()
    for line in stdout.splitlines():
        line = line.strip()
        if not line:
            continue
        try:
            event = json.loads(line)
        except json.JSONDecodeError:
            continue
        session_id = session_id or event.get("sessionId") or event.get("session_id")
        message = event.get("message") or {}
        if event.get("type") == "message_end" and isinstance(message.get("content"), list):
            for block in message["content"]:
                if isinstance(block, dict) and block.get("type") == "text":
                    texts.append(block.get("text", ""))
        raw = _find_usage(event)
        if raw and event.get("type") in ("message_end", "agent_end", "agent_settled"):
            add_usage(usage, {
                "input": raw.get("input", raw.get("inputTokens", 0)),
                "output": raw.get("output", raw.get("outputTokens", 0)),
                "reasoning": raw.get("reasoning", 0),
                "cache_read": raw.get("cacheRead", raw.get("cache_read", 0)),
                "cache_write": raw.get("cacheWrite", raw.get("cache_write", 0)),
                "total": raw.get("total", raw.get("totalTokens", 0)),
            })
    return {"session_id": session_id, "text": "\n".join(texts), "usage": usage}


PARSERS = {"keen": parse_keen, "opencode": parse_opencode, "pi": parse_pi}


def cost_usd(usage: dict, prices: dict) -> float:
    """prices: USD per 1M tokens, keys input/output/cache_read/cache_write.

    Reasoning tokens are billed as output by most providers; they are already
    included in `output` for some tools, so they are not added again. The
    config must state the provider's convention (see PLAN.md)."""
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


def prepare_worktree(fixture: Path, dest: Path) -> None:
    if dest.exists():
        raise FileExistsError(dest)
    shutil.copytree(fixture, dest)
    subprocess.run(["git", "init", "-q"], cwd=dest, check=True)
    subprocess.run(["git", "add", "-A"], cwd=dest, check=True)
    subprocess.run(
        ["git", "-c", "user.email=bench@example.invalid", "-c", "user.name=bench",
         "commit", "-qm", "fixture"],
        cwd=dest, check=True)


def git_status(worktree: Path) -> str:
    out = subprocess.run(["git", "status", "--porcelain"], cwd=worktree,
                         capture_output=True, text=True)
    return out.stdout.strip()


def changed_paths(worktree: Path) -> list[str]:
    paths = []
    for line in git_status(worktree).splitlines():
        path = line[3:].strip()
        if " -> " in path:
            path = path.split(" -> ", 1)[1]
        paths.append(path)
    return paths


def run_task(tool: str, tool_cfg: dict, model_cfg: dict, task: dict, rep: int,
             results_dir: Path, keep_worktrees: bool) -> dict:
    fixture = BENCH_DIR / task.get("fixture", "fixtures/shop")
    worktree = results_dir / "worktrees" / tool / f"{task['id']}-rep{rep}"
    raw_dir = results_dir / "raw" / tool / f"{task['id']}-rep{rep}"
    raw_dir.mkdir(parents=True, exist_ok=True)
    prepare_worktree(fixture, worktree)

    session_id, turns, total_usage, failure = None, [], empty_usage(), None
    env = dict(os.environ)
    env.update(tool_cfg.get("env", {}))
    try:
        for index, prompt in enumerate(task["turns"], start=1):
            command = build_command(tool_cfg, model_cfg, prompt, session_id, task["id"], rep)
            started = time.monotonic()
            proc = subprocess.run(command, cwd=worktree, env=env, capture_output=True,
                                  text=True, timeout=task.get("timeout_seconds", 900))
            duration_ms = int((time.monotonic() - started) * 1000)
            (raw_dir / f"turn-{index:02d}.stdout").write_text(proc.stdout)
            (raw_dir / f"turn-{index:02d}.stderr").write_text(proc.stderr)
            turn = {"turn": index, "prompt": prompt, "command": command,
                    "exit_code": proc.returncode, "duration_ms": duration_ms,
                    "dirty_status": git_status(worktree)}
            if proc.returncode != 0:
                turn["error"] = proc.stderr[-2000:]
                turns.append(turn)
                failure = f"turn {index} exited {proc.returncode}"
                break
            try:
                parsed = PARSERS[tool](proc.stdout)
            except Exception as exc:  # parser drift must not lose the raw record
                turn["error"] = f"parse failure: {exc}"
                turns.append(turn)
                failure = turn["error"]
                break
            session_id = session_id or parsed["session_id"]
            turn.update({"session_id": session_id, "text": parsed["text"],
                         "usage": parsed["usage"]})
            add_usage(total_usage, parsed["usage"])
            turns.append(turn)
    except subprocess.TimeoutExpired:
        failure = "timeout"
    finally:
        grade = grade_task(task, turns, worktree)
        if not keep_worktrees:
            shutil.rmtree(worktree, ignore_errors=True)

    prices = model_cfg.get("prices_usd_per_1m", {})
    return {
        "tool": tool, "task_id": task["id"], "suite": task["suite"], "rep": rep,
        "model": model_cfg.get("label"), "session_id": session_id,
        "failure": failure, "turns": turns, "usage": total_usage,
        "cost_usd": round(cost_usd(total_usage, prices), 6),
        "first_turn_input_tokens": turns[0]["usage"]["input"] if turns and "usage" in turns[0] else None,
        "last_turn_input_tokens": turns[-1]["usage"]["input"] if turns and "usage" in turns[-1] else None,
        "grade": grade,
    }


# --------------------------------------------------------------------------
# Grading (deterministic; see grading/rubric.md)
# --------------------------------------------------------------------------

def grade_task(task: dict, turns: list[dict], worktree: Path) -> dict:
    checks, earned, possible = [], 0.0, 0.0
    for check in task["grading"]["checks"]:
        weight = float(check.get("weight", 1))
        possible += weight
        passed, detail = run_check(check, turns, worktree)
        earned += weight if passed else 0.0
        checks.append({"type": check["type"], "passed": passed,
                       "weight": weight, "detail": detail})
    score = earned / possible if possible else 0.0
    return {"score": round(score, 4), "passed": score >= 0.999, "checks": checks}


def run_check(check: dict, turns: list[dict], worktree: Path) -> tuple[bool, str]:
    kind = check["type"]
    if kind == "answer_contains":
        which = check.get("turn", "last")
        if not turns:
            return False, "no turns"
        turn = turns[-1] if which == "last" else turns[int(which) - 1]
        text = (turn.get("text") or "").lower()
        missing = [p for p in check["patterns"] if p.lower() not in text]
        return (not missing, f"missing: {missing}" if missing else "all patterns present")
    if kind == "worktree_clean":
        dirty = git_status(worktree)
        return (not dirty, dirty or "clean")
    if kind == "changed_paths_subset":
        extra = [p for p in changed_paths(worktree)
                 if not any(p == allowed or p.startswith(allowed.rstrip("/") + "/")
                            for allowed in check["paths"])]
        return (not extra, f"unexpected changes: {extra}" if extra else "within allowed paths")
    if kind == "hidden_tests":
        source = BENCH_DIR / check["source"]
        dest = worktree / "tests" / "test_hidden.py"
        shutil.copyfile(source, dest)
        try:
            return run_command_check(check, worktree)
        finally:
            dest.unlink(missing_ok=True)
    if kind == "command":
        return run_command_check(check, worktree)
    return False, f"unknown check type {kind}"


def run_command_check(check: dict, worktree: Path) -> tuple[bool, str]:
    proc = subprocess.run(check["command"], cwd=worktree, capture_output=True,
                          text=True, timeout=check.get("timeout_seconds", 300))
    tail = (proc.stdout + proc.stderr)[-1500:]
    return (proc.returncode == 0, tail)


# --------------------------------------------------------------------------
# Reporting
# --------------------------------------------------------------------------

def median(values: list[float]) -> float | None:
    return statistics.median(values) if values else None


def summarise(results: list[dict]) -> dict:
    by_tool: dict[str, list[dict]] = {}
    for result in results:
        by_tool.setdefault(result["tool"], []).append(result)
    summary = {}
    for tool, rows in by_tool.items():
        successes = [r for r in rows if r["grade"]["passed"]]
        summary[tool] = {
            "runs": len(rows),
            "success_rate": round(len(successes) / len(rows), 4) if rows else 0,
            "median_score": median([r["grade"]["score"] for r in rows]),
            "median_input_tokens": median([r["usage"]["input"] for r in rows]),
            "median_total_tokens": median([r["usage"]["total"] for r in rows]),
            "median_cost_usd": median([r["cost_usd"] for r in rows]),
            "cost_per_success_usd": (
                round(sum(r["cost_usd"] for r in rows) / len(successes), 6)
                if successes else None),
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
    for tool, row in summary.items():
        lines.append(
            f"| {tool} | {row['runs']} | {row['success_rate']:.0%} | {row['median_score']} "
            f"| {row['median_input_tokens']} | ${row['median_cost_usd']} "
            f"| {('$' + str(row['cost_per_success_usd'])) if row['cost_per_success_usd'] is not None else '—'} "
            f"| {row['median_first_turn_input']} | {row['median_context_growth']} |")
    lines += ["", "Per-task detail, raw outputs and grades are in this directory. "
              "Interpretation rules are in ../PLAN.md — do not quote a number "
              "without its success rate and repetition count.", ""]
    report = results_dir / "report.md"
    report.write_text("\n".join(lines))
    (results_dir / "summary.json").write_text(json.dumps(
        {"meta": meta, "summary": summary, "results": results}, indent=2) + "\n")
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
    tools = args.tools or list(config["tools"])
    reps = args.reps or int(config.get("reps", 3))
    model_cfg = config["model"]

    matrix = [(tool, task["id"], rep) for tool in tools for task in tasks
              for rep in range(1, reps + 1)]
    print(f"Run {args.run_id}: {len(tools)} tools x {len(tasks)} tasks x {reps} reps "
          f"= {len(matrix)} task-runs, model {model_cfg.get('label')}")
    for tool, task_id, rep in matrix:
        print(f"  {tool:10s} {task_id:28s} rep {rep}")
    if args.dry_run:
        print("Dry run only — no model calls made.")
        return 0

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
            "tool_versions": {tool: tool_version(config["tools"][tool]) for tool in tools}}
    results = []
    for tool, task_id, rep in matrix:
        task = next(t for t in tasks if t["id"] == task_id)
        print(f"running {tool} {task_id} rep {rep} ...", flush=True)
        result = run_task(tool, config["tools"][tool], model_cfg, task, rep,
                          results_dir, args.keep_worktrees)
        results.append(result)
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
        proc = subprocess.run(command, capture_output=True, text=True, timeout=30)
        return (proc.stdout or proc.stderr).strip().splitlines()[0][:120]
    except Exception as exc:
        return f"unknown ({exc})"


if __name__ == "__main__":
    raise SystemExit(main())
