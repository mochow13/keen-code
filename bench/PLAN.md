# Context Budget Benchmark — plan

Status: design + harness + tasks, not yet run. This document is the
pre-registration: hypotheses, tasks, grading and claim rules are fixed here
before any numbers exist, so results cannot be cherry-picked afterwards.
Changes after the first real run must be appended to the changelog at the
bottom with a reason, and previously published numbers must be re-stated if a
change would have altered them.

## 1. Why this benchmark exists

Keen Code's positioning claim is: **the terminal coding agent that treats
context as a budget** (README PR #136). Today that is an assertion. This
benchmark turns it into a measured, reproducible comparison against the two
open-source terminal agents developers actually compare Keen with — OpenCode
and Pi — on the same model, same prompts, same starting code.

It is explicitly not a general "best coding agent" leaderboard. It measures
one thing well: **what a completed task costs in tokens and money, and how
context grows across a multi-turn session, at equal task success.**

## 2. Research questions and hypotheses

Primary endpoint: **cost per successful task** (total spend across all runs of
a task ÷ successful runs), reported only alongside success rate. A tool that
is cheaper because it fails more has not won anything.

- H1 (context growth): Across multi-turn tasks, Keen's per-turn input tokens
  grow more slowly than OpenCode's and Pi's, because raw tool output is not
  retained across turns by default (TurnMemory).
- H2 (cost at equal success): Keen's cost per successful task is lower than
  both comparators on the context suite, with success rate no more than
  10 percentage points lower.
- H3 (MCP idle cost): With N MCP servers connected and no tool called,
  first-turn input tokens grow much more slowly with N for Keen
  (skill-driven MCP) than for tools that preload tool schemas.
- H4 (no free lunch): On recall tasks that need exact earlier tool output,
  Keen either re-reads (paying tokens then) or answers worse. The benchmark
  must surface this cost, not hide it — ctx-02 and long-01 exist for this.
- H5 (edit quality parity): On edit tasks graded by hidden tests, Keen's
  success rate is within noise of the comparators on the same model. If it is
  not, token savings are irrelevant and that is the headline finding instead.

Each hypothesis can fail. Publishing a failed H1/H2 with the data is still
useful (it tells us where to fix the harness); quietly dropping the benchmark
is not an option once numbers exist.

## 3. Tools and models

Tools: Keen, OpenCode, Pi — pinned versions, recorded in run metadata
(`tool_versions`), installed from official channels, default configuration
except: model selection, permission auto-approval for edit tasks, and MCP
config for the MCP suite. No custom system prompts, skills, memory files or
plugins for any tool in the primary configuration. A secondary "stripped"
configuration (all optional context features off where the tool allows) may
be run later to attribute differences; it is not the headline.

Models: the same underlying model for every tool, in two tiers run as
separate benchmark editions:

1. **Cheap tier first** (e.g. a current DeepSeek/Kimi/GLM-class model via its
   own API): this is where context waste hurts most, where Keen's claim is
   strongest, and where a full matrix is affordable.
2. **Frontier tier** (e.g. a current Claude Sonnet/Opus-class model): checks
   the claim survives when the model is strong and caching is aggressive.

Provider route must also match where possible (same API endpoint for all
three tools), because routing layers change caching and token accounting.
Thinking/reasoning effort: each tool's default for that model, recorded; if
defaults differ materially, add a matched-effort edition rather than silently
accepting the difference.

Prices: from the provider's published pricing on the run date, stored in
`config.json` with source URL and date. Cost is computed from normalised
usage × prices for every tool identically — never from a vendor dashboard.
Cache read/write are priced separately; reasoning-token billing convention is
recorded in config.

## 4. Tasks

`tasks.json` now holds the long-v1 edition: 12 twelve-turn tasks, each graded
at checkpoints after turns 4, 8 and 12. A checkpoint's grade is recorded when
it runs, so a later fix cannot pass an earlier stage. The three suites below
are the earlier edition, kept in `tasks-legacy.json` (`--tasks` selects it).
Prompts are sent verbatim, in order, one session per task-run, identical for
every tool.

- **Context suite** (ctx-01…04, long-01): multi-turn read-only exploration,
  recall under tool-output pressure, long-log diagnosis, pricing Q&A, and a
  7-turn session ending in a design note. These are where H1/H4 show up.
- **Edit suite** (edit-01…05): bugfix and feature tasks graded by hidden
  tests the agent never sees (oversell fix, cancel-restock, coupons, search
  ranking, returns). These gate H2/H5: savings only count at equal success.
- **MCP suite** (mcp-01…02): idle-context measurement and one real MCP tool
  call among many connected stub servers (H3).

Fixture: `fixtures/shop`, a small Python package with planted facts
(catalogue SKUs KEEN-017/KEEN-199, a log incident with known trace IDs) and
known bugs. A fixture is deliberately used instead of a famous repo so that
(a) answer keys are exact, (b) nobody has memorised the codebase from
training data, and (c) anyone can re-run it offline. The "home turf"
objection is real, so phase 2 (below) adds pinned public repos.

Task rules: no task may require network access, secrets, or knowledge after
the fixture; read-only tasks must say so in the prompt and are graded on a
clean worktree; edit tasks name the files in scope and forbid test edits.

## 5. Grading

Deterministic first, judgement second. Full rules in `grading/rubric.md`.

- **Hidden tests** (edit suite): copied into the worktree only after the
  agent finishes; the exact test class per task is in `tasks.json`.
- **Answer keys** (context/MCP suites): required substrings per turn,
  case-insensitive, chosen to be facts (numbers, IDs, names), not phrasing.
- **Diff discipline**: read-only tasks must leave a clean tree; edit tasks
  may only change the named paths.
- **Score** is weighted (hidden tests weigh most); a task-run "succeeds"
  only at full score. Partial scores are reported, not rounded up.
- **Rubric/LLM judging** is optional and secondary: if used, transcripts are
  anonymised and shuffled, the judge model differs from the benchmark model,
  and judge scores never override deterministic failures. A human audits at
  least 10% of judged runs.
- Baseline sanity: on the untouched fixture, every edit task's hidden tests
  must fail and visible tests must pass (verified when tasks change).

## 6. Protocol

1. Fresh copy of the fixture per tool/task/repetition, git-initialised, so
   diffs are measurable and no tool inherits another's state.
2. Identical prompts in identical order; session continuity via each tool's
   own session mechanism (Keen `--session`, OpenCode `--session`, Pi preset
   `--session-id`).
3. Repetitions: minimum 3 per task/tool/model for a pilot, 5 for published
   numbers. Report median and spread (IQR), never a single run.
4. Order effects: run tools interleaved (task × rep × tool rotation) in the
   published edition so provider-side changes over time hit all tools
   equally; the harness matrix order is recorded either way.
5. Cache state: report cache read/write separately; do not claim savings
   that are only cache hits. If a provider offers no cache control, say so.
6. Failures count: timeouts, permission prompts, parse failures and crashes
   are recorded as failed runs with their token spend included in cost per
   success. No silent retries; a retry is a new repetition.
7. Raw stdout/stderr for every turn is saved under `results/<run-id>/raw/`
   and published with the report (scrubbed of keys — keys never enter
   prompts or fixture).
8. Environment: same machine, same network, tool versions and config
   templates recorded; command templates verified against each tool's
   `--help` in the smoke phase because CLI flags drift.

## 7. Metrics and statistics

Per task-run: success, score, input/output/reasoning/cache tokens, cost,
duration, first-turn input tokens, last-turn input tokens, context growth
(last − first), turns completed, failure mode.

Per tool (report): success rate, median score, median input/total tokens,
median cost, **cost per successful task**, median first-turn input, median
context growth — overall and per suite. `run.py` already computes these.

Comparisons are paired by task: report per-task median differences, not only
grand totals, so one huge task cannot manufacture the headline. With ≥5 reps,
add bootstrap confidence intervals on cost-per-success ratios before using
words like "significantly". Until then, language stays descriptive
("in this run, on these tasks…").

## 8. MCP idle-context sub-benchmark (H3)

`mcp/stub_server.py` is a dependency-free stdio MCP server exposing a
configurable number of realistically-sized tool schemas. Protocol: connect
0, 5 and 20 stub servers (10 tools each) to each tool, run mcp-01
("Reply with exactly READY, call no tools"), and compare first-turn input
tokens. The slope (tokens per added server) is the headline number; it is
cheap to run, hard to argue with, and directly demos skill-driven MCP.
Then mcp-02 checks that actually calling one tool among many still works —
including whether headless permission handling blocks it, which is itself a
finding worth publishing either way. Per-tool MCP config generation is part
of the smoke phase (formats differ; Keen uses `--mcp-config` JSON).

## 9. Phases and budget

- **Phase 0 — smoke (1 task, 1 rep, all tools):** verify command templates,
  session resume, usage parsing (especially Pi's event shape), permission
  auto-approval, and MCP config formats. Fix parsers against saved raw
  output. Cost: cents. No numbers leave this phase.
- **Phase 1 — pilot (cheap tier):** 10 context/edit tasks × 3 tools ×
  3 reps = 90 runs, plus 36 MCP runs across server-count profiles.
  Estimates token spend from phase 0 before running; abort
  threshold set in advance. Purpose: variance, failure modes, grading bugs.
- **Phase 2 — published edition (5 reps, cheap + frontier tiers, plus 2–3
  pinned public repos with repo-specific tasks added under the same rules):**
  the numbers that may be quoted in README/blog/HN, with raw data published.
- **Phase 3 — repeat on major releases:** same tasks, new tool versions;
  task changes only via the changelog below, with old tasks kept runnable.

Budget guardrail: compute expected cost from pilot medians × matrix size
before phase 2 and get explicit sign-off; a benchmark about saving money
should not quietly burn it.

## 10. Threats to validity (state these in every publication)

- Fixture is small and synthetic; absolute numbers will not transfer to large
  monorepos. Ratios and growth slopes are the claim, not raw totals.
- Same model ≠ same effective agent: system prompts, tool definitions and
  defaults differ by design — that difference is what is being measured, but
  it means results describe products, not isolated mechanisms, except in the
  stripped configuration.
- Token accounting differs per provider/tool (what counts as input, cache,
  reasoning). Normalisation is documented in `run.py`; raw outputs are
  published so anyone can recompute.
- Model behaviour is stochastic and providers change models silently;
  repetitions, dates and model IDs are therefore part of every result.
- The benchmark is run by Keen's maintainer. Mitigations: pre-registered
  plan (this file), identical prompts/model, hidden tests fixed in advance,
  raw data published, failures counted, and an explicit invitation for
  OpenCode/Pi maintainers to correct configuration mistakes and re-run.

## 11. Claim rules (what we may say afterwards)

- A README/blog number must name: model, tool versions, task count, reps,
  success rates, and date — e.g. "On 12 tasks × 5 reps with <model>
  (Dec 2026), Keen cost $X per successful task vs $Y (OpenCode) and $Z (Pi),
  at success rates A/B/C. Raw data: bench/results/<run-id>."
- No percentage without the absolute numbers beside it.
- No claim from pilot/smoke data.
- If H2 or H5 fails, the published post leads with that and what changes in
  Keen as a result; the README claim is softened until a re-run supports it.

## 12. Implementation map

- `run.py` — harness: matrix, adapters (keen/opencode/pi parsers), grading,
  report. Stdlib only. `--dry-run` validates without model calls.
- `tasks.json` — the 12 tasks with verbatim prompts and grading checks.
- `fixtures/shop/` — target codebase with planted facts and bugs.
- `grading/hidden/test_hidden.py` — hidden tests, one class per edit task.
- `grading/rubric.md` — grading rules and optional blind judging protocol.
- `mcp/stub_server.py` — stub MCP server for H3.
- `config.example.json` — model, prices and command templates to fill in.
- `tests/test_run.py` — parser/task-file unit tests (no model calls).

## Changelog

- 2026-12-23: Initial plan, tasks, fixture, stub MCP server and harness.
  Supersedes the May 2026 `feat/basic-benchmark` plan (salvaged: black-box
  CLI comparison, multi-turn sessions, raw + normalised outputs; fixed:
  same model for all tools, cost from usage × prices, task success grading,
  MCP idle-context measurement, repetitions, Pi added).

- 2026-12-26 (before model runs): Corrected path parsing, incomplete-run grading,
  cached-token billing and factual answer checks. Added additive Keen
  `request_usage` JSON so costs cover all requests, including compaction and
  subagent records; preserved the existing final-request `usage` field.
  Failures retain partial outputs and known spend; incomplete spend suppresses
  cost comparisons rather than being treated as zero. Runs interleave tools,
  save results incrementally and report per-task/per-suite costs with IQR.
  Context growth is final-request input of the last turn minus first-request
  input of the first turn, both including cache (not total turn spend).
  MCP now runs separately with required operator-verified 0/5/20 profiles;
  tool use runs only at 20 servers. Default pilot: 90 context/edit task-runs;
  MCP pilot: 36 task-runs. These corrections supersede conflicting initial
  protocol descriptions; no model results existed when they were made.

- 2026-12-26: Strengthened hidden grading for coupon expiry boundaries and
  fixed-discount totals, case-insensitive SKU search and name-versus-tag
  ranking, and repeated returns without extra restocking or history changes.
  Task prompts and the fixture are unchanged.

- 2026-12-26 (smoke validation): Pi emits its session ID as `id` in the
  `session` event. Added that parser mapping and a continuation regression
  test after the first smoke attempt stopped before Pi's second turn.
  Smoke outputs remain diagnostic only, not publishable benchmark results.

- 2026-12-26 (after both diagnostic pilots): Added external temporary workspaces,
  fresh HOME/XDG and agent configuration/session directories per task-run,
  runtime-only environment inheritance, explicit model/thinking and OpenCode
  build agent selection, empty MCP settings for non-MCP runs, and temporary
  API-key configuration. Personal configuration and memory are excluded.
  Local fake-provider preflight checks actual requests for inherited-context
  markers, fixture instructions, session continuity and reasoning fields.
  Earlier pilots were not configuration-isolated and remain separate editions.
  This is configuration isolation; container filesystem isolation is deferred.
