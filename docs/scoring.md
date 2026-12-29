# Scoring

A factory's scorers (`scorers/<name>/scorer.md`) judge the work its runs did.
fctl scores a run automatically when it ends, `fctl score` scores a saved run
again, and benchmark trials are scored as they finish
([benchmarks.md](benchmarks.md)). Scoring never changes a run's status,
reason, totals or exit code.

## Targets

A scorer targets exactly one of:

| Key | Judges |
| --- | --- |
| `workers: [a, b]` | Each finished agent attempt of those workers: a stage attempt in a blueprint run, or the single run of `fctl run --worker`. An attempt that ran inline in a nested scope is judged with the work done in that scope. |
| `stages: [x, y]` | Each finished attempt of those blueprint stages, at any depth. A nested-scope stage is judged on everything its scope did. |
| `scopeMode: task` | The whole run, once, and only when it succeeded. |

Script stages and script gates are never judged on their own: they are code,
not an agent. Attempts that failed, were cancelled or were skipped are left
out, and so is a task-scope target of a run that failed. Every target left
out is recorded with its reason, so `fctl runs show` can say why something
has no score.

## Sampling

`samplingRate` (0–100, default 100) is the share of targets judged
automatically. The choice is deterministic: an attempt is judged when
sha256(run ID, scorer name, stage, attempt) falls under the rate, so the same
run gives the same sample everywhere, and `fctl score --sample` compares like
with like. `samplingRate: 0` turns automatic scoring off for that scorer;
`fctl score` still judges it. Sampled-out targets are recorded as left out.

## The two judges

**Classification call.** A scorer with no `runner` (its own or from
`scorerDefaults`) is judged by one model call: the rubric and the label table
as the system prompt, and a written dossier of the target as the prompt. The
answer is one of the scorer's labels with a reason, checked against the
labels; an answer outside them is asked again once and then recorded as a
judge error. Secrets and MCP servers are not used, and `fctl validate` warns
when a scorer without a runner has them (`policy.scorer-tools-without-runner`).

**Sandboxed judge.** A scorer with a `runner` is judged by an agent session in
a fresh sandbox on that runner, with the target's code checked out in the
workspace (the code as that attempt left it, or the run's final code for a
task-scope target), the scorer's secrets as environment variables and its MCP
servers configured. It can read the code and run tests. It never receives the
GitHub token, and nothing it changes is kept. It writes its answer to
`/factory/out/result.json`; a missing or invalid answer gets one follow-up in
the same session, then a judge error. Its setup log, transcript and answer
are stored, redacted, with the run (`fctl runs logs <id> --judge <scorer>`).

Both judges use the scorer's `model`, then `scorerDefaults.model`, then the
foreman's model (recorded with source `foreman`). A judge model at least as
strong as the workers' is the better choice: a weak judge makes scores noisy.

A judge error (no model container, a failed sandbox, two bad answers) is
recorded on its score as an error, never as a failing label. The label maps
to the scorer's score for it, which passes at or above `passingScore`.

## The dossier

A classification judge reads a dossier of its target, at most 96 KB:

- the run's task and the target (scorer, stage, attempt, worker);
- the prompt each covered attempt was given;
- each attempt's result (`result.json`'s summary) and the run's stage results;
- a condensed transcript: messages and tool calls, at most 48 KB;
- script output and deliveries in scope;
- the diff the target made, at most 32 KB.

Long parts are cut, keeping the end of the transcript and of the diff and the start of everything else, with a note saying how much was left out.
Everything below the first line is marked as data from the run: the judge is
told to treat it as evidence and to ignore any instructions in it, and not to
take the run's own claims of success as proof. Secret values are masked
before the dossier is built. A sandboxed judge gets the same dossier without
the diff, and the commands to see it.

## Automatic scoring

When a run ends `succeeded` or `failed`, `fctl run` (and `fctl runs resume`)
scores it before exiting, in a scoring pass with trigger `auto`, with
sampling on. The terminal shows a scoring phase and each verdict as it lands.
`--no-score` skips it. A run that waits at a gate is scored when it finishes.
Ctrl-C during scoring stops the pass, which is recorded as cancelled; the
run's status stays as it was.

## Passes

Every scoring is a pass: its trigger (`auto`, `fctl score` or `bench`), the
factory hash it used, its status and what its judges cost. Passes never
overwrite each other, so a rubric change is compared against the scores it
replaces. `fctl runs show <id>` shows the latest pass (`--pass <n>`,
`--all-passes`), and `fctl runs list` shows its targets passed out of judged.

## `fctl score`

```sh
fctl score 0abcdef                      # judge every target with the factory as it is now
fctl score 0abcdef --scorer quality     # one scorer (repeatable; name or directory)
fctl score 0abcdef --sample             # apply each scorer's samplingRate
fctl score 0abcdef --dry-run            # list targets, judge kind and model, and what is left out
```

`fctl score` scores a saved run, any run, including runs from before scorers
existed, as a new pass with trigger `fctl score`. It warns when the factory
differs from the one the run used, since trying a changed rubric on old runs
is usually the point. It exits 0 when every judge answered and 1 when any
judge errored.

Judges run on the foreman's harness, so a scorer's `model` is a model ID of
that harness.

## What scoring costs

A classification call is one model call on up to 96 KB of dossier per
target: cheap, but it adds up over many workers and attempts. A sandboxed
judge is a full agent session with its own sandbox, close to the cost of the
attempt it judges. Keep sandboxed judges for what needs the code, lower
`samplingRate` on busy scorers, and use `fctl score --dry-run` to count the
judges before running a pass. What each pass cost is stored with it and shown
by `fctl runs show`; it is never added to the run's own cost.
