# Context Budget Benchmark

Measures what a completed coding task costs — tokens, money, and context
growth across turns — for Keen Code vs OpenCode vs Pi on the **same model**,
same prompts, same starting code. Methodology, hypotheses and claim rules:
[PLAN.md](PLAN.md). Grading: [grading/rubric.md](grading/rubric.md).

## Quick start

```bash
# 1. Validate tasks/config and see the run matrix (no model calls, no cost)
python3 bench/run.py --dry-run

# 2. Parser and task-file unit tests (no model calls)
python3 -m unittest discover -s bench/tests -v

# 3. Configure: copy and fill in model, prices (with source + date),
#    and verify command templates against each tool's --help
cp bench/config.example.json bench/config.json

# 4. Smoke run: one task, one rep, all tools (see PLAN.md phase 0)
python3 bench/run.py --config bench/config.json \
  --task-ids ctx-04-pricing-qa --reps 1 --run-id smoke-001

# 5. Pilot / full matrix
python3 bench/run.py --config bench/config.json --run-id pilot-001
```

Results land in `bench/results/<run-id>/` (`report.md`, `summary.json`,
`raw/` per-turn stdout/stderr). Results are git-ignored by default; publish a
run by force-adding its directory after scrubbing anything sensitive (keys
should never appear — they are not part of prompts or the fixture).

## Layout

- `PLAN.md` — pre-registered methodology and claim rules
- `tasks.json` — 12 tasks, verbatim prompts, grading checks
- `fixtures/shop/` — target codebase (planted facts, known bugs)
- `grading/` — rubric + hidden tests (copied in only after a run)
- `mcp/stub_server.py` — stub MCP server for idle-context measurement
- `run.py` — stdlib-only harness (keen/opencode/pi adapters)
- `config.example.json` — model/prices/command templates
- `tests/` — harness unit tests

## Fairness in one paragraph

Identical model, prompts, fixture and grading for every tool; failures and
their token spend count; cost is computed from normalised usage × published
prices, never from a vendor dashboard; raw outputs are saved so anyone can
recompute. If you maintain OpenCode or Pi and spot a configuration mistake,
please open an issue — correcting it and re-running is the point.
