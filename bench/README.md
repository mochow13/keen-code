# Context Budget Benchmark

Measures what a completed coding task costs — tokens, money, and context
growth across turns — for Keen Code vs OpenCode vs Pi on the **same model**,
same prompts, same starting code. Methodology, hypotheses and claim rules:
[PLAN.md](PLAN.md). Grading: [grading/rubric.md](grading/rubric.md).

## Quick start

```bash
# 1. Validate tasks and see the run matrix (no model calls, no cost)
python3 bench/run.py --dry-run

# 2. Parser and task-file unit tests (no model calls)
python3 -m unittest discover -s bench/tests -v

# 3. Configure: copy and fill in model, prices (with source + date),
#    and verify command templates against each tool's --help
cp bench/config.example.json bench/config.json

# 4. Smoke run: one task, one rep, all tools (see PLAN.md phase 0)
python3 bench/run.py --config bench/config.json \
  --task-ids ctx-04-pricing-qa --reps 1 --run-id smoke-001

# 5. Context/edit pilot (90 task-runs at three repetitions)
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

## Usage accounting and MCP runs

Build Keen from this branch before running the benchmark. JSON now includes
`request_usage`, a per-request list covering the main agent, compaction and
subagent usage. The existing `usage` field still describes the final request.
The benchmark rejects older binaries rather than undercounting their spend.
Normalised `input` excludes cache reads/writes; normalised `output` includes
billable reasoning. Verify OpenCode/Pi event conventions against the pinned
versions during smoke testing. Context growth uses request input footprints
(including cache), from the first request of turn one to the final request of
the last turn, rather than subtracting per-turn spending totals.

Every completed run updates the report. Failed runs never count as successes;
partial output and known usage are retained. If a timeout, crash or parser
failure leaves spending unknown, the cost is null and cost-per-success for
the affected group is suppressed. It is not safe to substitute zero.

MCP is a separate matrix. In local `config.json`, add `mcp_profiles` keyed by
`"0"`, `"5"`, and `"20"`. Each contains entries keyed by tool (`keen`,
`opencode`, `pi`), each with full `command` and `command_with_session` argv
arrays, plus optional `env`. These override the corresponding base tool
configuration. Configure exactly that many stub servers, each exposing ten
tools; start them with absolute paths to `python3` and `bench/mcp/stub_server.py`,
passing indices 0 through N−1. Use isolated per-tool MCP settings, including an
explicit empty configuration for zero servers. CLI configuration formats must
be verified in the smoke phase; profiles are operator-supplied, not inferred.

```bash
python3 bench/run.py --config bench/config.json \
  --mcp-server-counts 0 5 20 --dry-run
```

This expands idle-context tasks at all three counts and tool-use tasks only at
20 servers (the task needs stub-7). Missing profiles are errors. The default
matrix excludes MCP so it cannot silently measure an unconfigured server set.
Reports include per-task and per-suite success/cost summaries and cost IQR.
