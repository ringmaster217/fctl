# Benchmarks

A benchmark suite (`benchmarks/<suite>/suite.yaml`) is a set of tasks
(`benchmarks/<suite>/tasks/<slug>.yaml`) that fctl runs in each of the
suite's configurations, to compare models and harness settings on the same
work. Each task gives a prompt, success criteria and the commits to start
from.

```sh
fctl bench run stats-bench --dry-run   # what would run, and what it would start
fctl bench run stats-bench             # run every task in every configuration, judged
fctl bench report stats-bench          # compare the configurations
fctl bench list                        # past bench runs
fctl bench add stats-bench --from-run 0abcdef --criteria "..."   # grow the suite from a real run
```

## Trials

A trial is one task in one configuration. It is an ordinary run, recorded in
the run store like any other and shown by `fctl runs show`, but kept out of
`fctl runs list` so benchmark runs do not crowd out real work (`fctl runs list
--bench <id>` lists one bench run's trials, `--all` every run). Its record
names its bench run, configuration, task and trial number.

The run does what the suite targets:

| Suite | A trial runs |
| --- | --- |
| `worker: <name>` | That worker alone, as `fctl run --worker <name>` would |
| `stage: <name>` | That blueprint stage alone, as `fctl run --stage <name>` would |
| `scopeMode: task` | The whole blueprint, or the foreman when there is none |

The task's `prompt` is the run's task. `--trials N` runs each task N times in
each configuration, since single agent runs are noisy. Trials are
interleaved (every configuration gets each task's first trial before any gets
a second), so a bench run that stops early still compares like with like.
`--jobs N` runs N trials at once.

## Configurations

A configuration names workers and swaps each one's `model`, or its `harness`
as a whole (`type`, `model`, `auth`). It applies as one more resolution
level, `benchmark configuration <name>`, above the worker's own settings;
everything else stays as the factory says. A suite with no configurations
has one, `factory`, which runs the factory as it is. `fctl bench run
--dry-run` and `fctl validate --explain` show each configuration's effective
models with where they come from. Judges never take a configuration's
models: a configuration that changes the foreman's model does not change who
judges it.

## Pins

Each task pins its repositories to commits (`startingRepoRefs`), and every
trial starts there instead of at the default branch, so trials of different
configurations, and of different days, start from the same code. A pin must
name a repository the factory declares (`policy.bench-pin-repo-undeclared`);
a pinned repository declared with `deferred: true` is cloned for that task's
trials. Repositories a task does not pin start from their default branch, and
`fctl bench report` lists them as unpinned.

## Delivery and gates

Trials deliver as `report` (the default) or `local` (`--deliver local`, with
`--out <dir>` putting each trial in `<dir>/<configuration>/<task>/<trial>/`).
They never push a branch or open a pull request, whatever the factory's
delivery settings say.

Trials never ask a person. A task answers the blueprint's gates in advance
with `x-fctl.gateAnswers` ([x-fctl.md](x-fctl.md#gateanswers)); a trial that
reaches a gate with no answer stops and counts as incomplete.

## The correctness scorer

Each finished trial is judged first by fctl's built-in `correctness` scorer:
did the trial meet the task's `successCriteria`? Its labels are `pass` (1),
`partial` (0.5) and `fail` (0), and it passes only on `pass`. A trial passes
when its correctness verdict passes.

The rubric is fctl's, written around the task's title, prompt and success
criteria. It tells the judge to check every criterion against the code and
the run, to run the repository's tests when a criterion is about behaviour,
that the trial's own claims (its summary, `result.json`, transcript and
commit messages) are not evidence, and to answer `partial` when some criteria
hold and others do not.

The correctness judge always runs sandboxed, on the trial's final code. Its
model is the suite's `correctnessScorer.model`, then `scorerDefaults.model`,
then the foreman's; its runner is `correctnessScorer.runner`, then
`scorerDefaults.runner`, then the runner of the worker the suite targets, so
it has the same toolchain as the trial. A factory with suites cannot have a
scorer of its own named `correctness` (`policy.scorer-name-reserved`).

After correctness, the factory's scorers that target the suite's worker or
stage (task-scope scorers for a `scopeMode: task` suite, plus the foreman's
scorers when the factory has no blueprint, since the trial is then the
foreman's run alone) judge the trial too,
ignoring `samplingRate`. All of a trial's verdicts form one scoring pass with
trigger `bench` ([scoring.md](scoring.md)).

## `fctl bench run`

```sh
fctl bench run <suite> [--config <name>]... [--task <slug>]... [--tag <tag>]...
               [--trials N] [--jobs N] [--deliver local [--out <dir>]]
               [--dry-run] [--yes] [--resume <bench-id>]
```

The suite is named by directory or display name. `--config`, `--task` and
`--tag` pick part of it. Before any trial starts, fctl runs the preflight
(tokens, images, secrets) once per configuration. `--dry-run` prints the
matrix, each configuration's effective models, the pins and gate answers,
the judges, and the number of agent runs and judges, and starts nothing. A
bench run of more than 20 trials asks first on a terminal, and needs `--yes`
otherwise.

Each trial ends as:

| Status | Meaning |
| --- | --- |
| `passed` | Its correctness verdict passed |
| `failed` | The run failed, or its correctness verdict did not pass |
| `incomplete` | It stopped at a gate its task does not answer |
| `errored` | It could not start, or could not be judged |

fctl prints a line as each trial starts and ends, with its correctness
verdict, its cost and the running total, then a task × configuration table.
Ctrl-C lets the running trials clean up, marks the bench run cancelled and
prints the command that resumes it: `--resume <bench-id>` runs only the
trials that did not finish, and refuses when the factory has changed since
the bench run started. `fctl bench run` exits 0 when every trial ran,
whatever it scored, 1 when a trial errored, and 130 on Ctrl-C.

## `fctl bench report`

```sh
fctl bench report <suite>                          # the latest finished bench run
fctl bench report <suite> --run 0abc --run 0def    # pick or combine bench runs of one suite
fctl bench report <suite> --by-task                # add a task × configuration table
fctl bench report <suite> --format markdown        # tables to paste into a pull request
```

Per configuration: trials, pass rate, mean correctness score (± its standard
deviation over several trials), each other scorer's mean and pass rate,
incomplete and errored trials, median duration, mean tokens, and mean and
total estimated cost, with what judging cost. An incomplete trial counts as
not passing and scores 0; an errored trial is left out of every rate and mean
and counted apart. The header names the bench runs, the factory commit (and
whether it had uncommitted changes) and any unpinned repositories, and warns
when combined bench runs used different factories. `--output json` prints
every figure.

A cost is `unknown` (`null` in JSON) when any run or judge it covers reported
none, such as a Copilot CLI session that was cancelled. fctl never shows a
partial sum, so do not compare configurations by a cost it does not have; the
report warns. Copilot CLI's cost is its AI credits at USD 0.01 each
([harnesses.md](harnesses.md)).

`fctl bench list [<suite>]` lists bench runs, newest first, with their status,
duration, configurations, trials ended out of planned, passed and errored
trials, and total cost.

## `fctl bench add --from-run`

`fctl bench add <suite> --from-run <run-id>` turns a finished run into a task
pinned to the commits it started from: the run's task becomes the prompt, and
the slug is added to the suite's `tasks` list, keeping `suite.yaml`'s
comments and layout. Give the success criteria with `--criteria` or
`--criteria-file`, or ask the foreman's model for a draft to review with
`--draft-criteria`. It is the cheapest way to grow a suite from real work.

## Keeping a suite cheap

Every trial is a full agent run plus a sandboxed correctness judge, so a
bench run costs roughly twice its agent runs, more with sandboxed factory
scorers. To keep it down:

- Run `--dry-run` first: it counts the agent runs and judges.
- Start with `--trials 1` and a few tasks (`--task`, `--tag`); add trials
  where the results are close.
- Point `correctnessScorer.runner` at a light runner when the tests need
  little, and set `correctnessScorer.model` to a model that is strong enough
  but no stronger.
- Keep tasks small: a task the target can finish in a few turns measures the
  same differences for less.
- Prefer classification scorers (no `runner`) for factory scorers that only
  need the transcript.
