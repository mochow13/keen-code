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
#    authentication source, and installed binary paths
cp bench/config.example.json bench/config.json

# 4. Capture requests against a local fake API (no paid model calls)
python3 bench/preflight.py --config bench/config.json

# 5. Paid smoke run: one task, one rep, all tools (see PLAN.md phase 0)
python3 bench/run.py --config bench/config.json \
  --task-ids ctx-04-pricing-qa --reps 1 --run-id smoke-001

# 6. Context/edit pilot (90 task-runs at three repetitions)
python3 bench/run.py --config bench/config.json --run-id pilot-001
```

Results land in `bench/results/<run-id>/` (`report.md`, `summary.json`,
`raw/` per-turn stdout/stderr). Results are git-ignored by default; publish a
run by force-adding its directory after scrubbing anything sensitive (keys
should never appear — they are not part of prompts or the fixture).

## Layout

- `PLAN.md` — pre-registered methodology and claim rules
- `tasks.json` — long-v1 edition: 12 twelve-turn tasks with checkpoints after turns 4, 8 and 12
- `tasks-legacy.json` — earlier context/edit/MCP edition (`--tasks tasks-legacy.json`)
- `validate_long.py` — checks staged graders against the fixture and reference solution; no model calls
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
`opencode`, `pi`), each with an `mcp_config` containing that tool's native server
configuration: `{"servers": {...}}` for Keen, `{"mcp": {...}}` for OpenCode,
or `{"mcpServers": {...}}` for Pi. The runner writes it into the isolated home;
it never loads personal MCP settings. Configure exactly that many stub servers,
each exposing ten tools, with absolute executable/script paths and server
indices 0 through N−1. Use empty server maps for zero servers. Verify native
formats and actual connections during MCP smoke testing.

```bash
python3 bench/run.py --config bench/config.json \
  --mcp-server-counts 0 5 20 --dry-run
```

This expands idle-context tasks at all three counts and tool-use tasks only at
20 servers (the task needs stub-7). Missing profiles are errors. The default
matrix excludes MCP so it cannot silently measure an unconfigured server set.
Reports include per-task and per-suite success/cost summaries and cost IQR.

## Per-task isolation

Each task-run executes in a fresh system temporary directory outside this
repository. The runner rejects workspaces with ancestor `AGENTS.md`, `CLAUDE.md`
or `GEMINI.md` files. Instructions inside the fixture are preserved. All turns
share the same workspace and runtime home; each repetition gets a new one.

The child receives a small runtime environment allowlist (PATH, locale and TLS
certificate paths), fresh HOME/XDG directories, and explicit Pi config/session
paths. Personal memory, skills, plugins, shell startup variables, Git config,
MCP settings and OpenCode server settings are not inherited. Bundled agent
defaults remain enabled. OpenCode uses a private server and the explicit `build`
agent. Non-MCP tasks receive empty MCP configurations, with Pi MCP disabled.
Model, endpoint and reasoning are supplied from `model` to every adapter.

The isolation adapters generate CLI arguments. `tools.<name>.command[0]`
selects the installed binary; old command arguments and `env` overrides are
not applied. This prevents a personal config path or server variable from
bypassing isolation. CLI formats are version-dependent: run the preflight when
updating an agent. The adapters currently target API-key authentication and
chat-completions models; they do not configure subscription OAuth sessions.

Authentication is configured separately. The example uses an existing
`BENCH_API_KEY` environment variable. Alternatively, read only the API-key
field from a native credential store:

```json
"auth": {"source": "keen", "provider": "opencode-go"}
```

Supported sources are `env`, `keen`, `opencode` and `pi`; native sources accept
an optional `path`. The key is resolved before starting the child, then written
to minimal mode-0600 configuration/auth files in the temporary runtime. Entire
personal configurations are never copied. Runtime homes and credentials are
removed even when `--keep-worktrees` is used. That flag copies only the finished
workspace back into the results directory after grading. Raw output is scrubbed
of the resolved key before it is saved.

`preflight.py` uses dummy credentials and a local fake chat-completions API.
It runs two turns with each real CLI, plants personal-context markers in a fake
home and inherited configuration, and checks that requests exclude those
markers, include fixture instructions, retain session history, and send the
configured model and reasoning effort. For DeepSeek it also checks the explicit
thinking toggle. Its report contains request metadata, not request bodies or
authorization headers. Synthetic usage from this check is not benchmark data.

This controls configuration discovery and local state; it is **not an OS
filesystem sandbox**. Hidden tests are supplied after the agent finishes, but a
shell process can still access other host files. Container execution is needed
before treating grader material as inaccessible. Provider-side cache state also
remains uncontrolled and must be reported separately. Results from older,
non-isolated editions should not be pooled with this edition.
