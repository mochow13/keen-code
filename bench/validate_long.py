#!/usr/bin/env python3
"""Validate staged graders against the unchanged fixture and independent reference solutions.

No agents or provider credentials are used. Reference files are only applied to
temporary copies here; the benchmark runner never installs them for an agent.
"""

import argparse
import json
from pathlib import Path
import shutil
import tempfile

import run as bench


def validate():
    tasks = bench.validate_tasks(bench.load_json(bench.BENCH_DIR / "tasks.json"))
    results = []
    for task in tasks:
        with tempfile.TemporaryDirectory(prefix="keen-long-validation-") as temporary:
            worktree = Path(temporary) / "workspace"
            bench.prepare_worktree(bench.BENCH_DIR / task["fixture"], worktree)
            checkpoints = [c for c in task["grading"]["checks"] if c["type"] == "checkpoint"]
            for checkpoint in checkpoints:
                check = checkpoint["checks"][0]
                passed, detail = bench.run_check(check, [], worktree)
                if passed:
                    raise AssertionError(f"{task['id']} turn {checkpoint['turn']}: untouched fixture passed")
            for name in task["reference_files"]:
                source = bench.BENCH_DIR / "grading/reference_solution/shop" / name
                shutil.copyfile(source, worktree / "shop" / name)
            turns = [{} for _ in task["turns"]]
            for checkpoint in checkpoints:
                grade = bench.grade_task({"grading": {"checks": checkpoint["checks"]}}, [], worktree)
                if not grade["passed"]:
                    raise AssertionError(f"{task['id']} turn {checkpoint['turn']}: reference failed: {grade}")
                turns[checkpoint["turn"] - 1]["checkpoint_grade"] = grade
            grade = bench.grade_task(task, turns, worktree)
            if not grade["passed"]:
                raise AssertionError(f"{task['id']}: reference final grading failed: {grade}")
            if (worktree / "tests/test_hidden.py").exists():
                raise AssertionError("hidden acceptance file leaked")
            results.append({"task_id": task["id"], "turns": len(turns),
                            "checkpoints": [c["turn"] for c in checkpoints],
                            "untouched_fixture_rejected": True, "reference_passed": True})
            print(f"{task['id']}: PASS (baseline rejected; reference passes all checkpoints)", flush=True)
    return results


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output", type=Path)
    args = parser.parse_args()
    results = validate()
    if args.output:
        args.output.parent.mkdir(parents=True, exist_ok=True)
        args.output.write_text(json.dumps({"paid_model_calls": 0, "results": results}, indent=2) + "\n")
    print(f"Validated {len(results)} tasks and {sum(len(r['checkpoints']) for r in results)} checkpoints.")


if __name__ == "__main__":
    main()
