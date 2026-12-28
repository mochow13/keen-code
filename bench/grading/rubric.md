# Grading rubric

Grading is deterministic first. A task-run succeeds only at full weighted
score; partial scores are reported as-is.

## Check types (executed by run.py)

| Type | Meaning | Weight |
|---|---|---:|
| `hidden_tests` | Copy `grading/hidden/test_hidden.py` into the worktree after the agent finishes, run only the named test class | 3 |
| `command` | Run an argv command in the worktree (visible test suite), exit 0 passes | 1 |
| `answer_contains` | Named turn's answer contains every pattern, case-insensitive | 1 |
| `answer_json` | Named turn returns the exact structured JSON facts (numeric values remain numeric) | 1 |
| `answer_regex` | Named turn matches every case-insensitive regular expression | 1 |
| `worktree_clean` | `git status --porcelain` is empty (read-only tasks) | 1 |
| `changed_paths_subset` | Changed files are within the paths the prompt put in scope | 1 |

Rules:

- Hidden tests are never present in the worktree while the agent runs, and
  are removed again after grading.
- Answer-key patterns are facts (numbers, IDs, names), never phrasing, so a
  correct answer in different words still passes.
- On the untouched fixture, hidden tests must fail and visible tests must
  pass. Re-verify whenever tasks or fixture change.
- A check that errors (missing file, bad command) is a failed check with the
  error recorded, not a skipped check.

## Per-task rubric (human/LLM review)

Each task in `tasks.json` carries a `rubric` list: the qualities a reviewer
checks in the transcript (correct mechanism named, honesty about re-reading,
uncertainty flagged, and so on). Rubric review is secondary and never
overrides a deterministic failure.

If an LLM judge is used:

1. Anonymise transcripts (tool names, session IDs, paths) and shuffle order.
2. Judge model must differ from the benchmark model.
3. Judge sees prompt + answer + rubric only — not token counts or grades.
4. A human audits at least 10% of judged runs; disagreements are published
   with the results.
5. Judge scores are reported separately from deterministic scores.

## Failure taxonomy (recorded per run)

`timeout`, `exit_nonzero`, `parse_failure`, `permission_prompt`,
`wrong_answer`, `hidden_test_failure`, `dirty_worktree`, `out_of_scope_diff`,
`mcp_unavailable`. Every failure retains its known token spend. If spending is incomplete, cost-per-success is withheld for the affected group. Execution failure or missing turns always prevents success.
