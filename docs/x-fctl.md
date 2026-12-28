# The `x-fctl` extension

The Open Factory Spec lets core objects carry keys that start with `x-` and
leaves their meaning to each runtime. fctl reads its own settings from the
`x-fctl` key. Other tools ignore it, and fctl ignores every other `x-` key.

`fctl validate` checks these settings, `fctl validate --explain` shows what
each blueprint stage ends up with, and `fctl run` applies them. How a run uses
them is in [blueprints.md](blueprints.md).

## Where it goes

| Place | Keys |
| --- | --- |
| Top of `factory.yaml` | `delivery.default`, `maxStageVisits`, `backlog.label` |
| Top of a worker's frontmatter (`worker.md`) | `delivery` |
| Any blueprint stage, at any depth (leaf or nested scope) | `delivery`, `parallel`, `readOnly`, `script`, `timeout` |
| A gate on any stage (`gates.<name>`) | `script`, `timeout` |
| A conditional edge of a stage (an item of a stage's `to` list) | `exitCode` |
| Top of a benchmark task file (`benchmarks/<suite>/tasks/<slug>.yaml`) | `gateAnswers` |

`x-fctl` anywhere else is an error (`xfctl.misplaced`): on `workerDefaults`, the
`blueprint` object, `start` and its edges, `harness`, automations, runners and so
on. fctl would ignore it, and a silently ignored setting could push a pull
request you meant to keep local or skip a check you meant to run. To set a
default for every worker, use `delivery.default` on the factory.

Unknown keys under `x-fctl` are errors. `x-fctl: {}` and `delivery: {}` are
valid and mean "not set". `x-fctl:` with no value is `null`, which is a wrong
type; delete the key instead.

## Delivery modes

| Mode | What happens to the result |
| --- | --- |
| `report` | A written answer in the run record; changes are discarded |
| `local` | Commits are exported to the host as a patch or bundle |
| `draft-pr` | The branch is pushed and a draft pull request opened (the default) |
| `pr` | The branch is pushed and a pull request opened for review |
| `update-pr` | Commits are pushed to an existing pull request |

A task's mode resolves from most to least specific: the `fctl run --deliver
<mode>` flag, the blueprint stage (its own `delivery`, else the nearest
enclosing scope stage's), the stage's worker, the factory default, then
`draft-pr`. Benchmark trials ignore all of these and run as `report`, or as
`local` with `fctl bench run --deliver local` ([benchmarks.md](benchmarks.md)).

In a blueprint run, fctl delivers after each stage whose mode is not `report`
and whose run has changed code since the last delivery. The first PR-mode
delivery pushes the run's branch and opens the pull request; later ones push
to the same branch (fast-forward only) and comment on the pull request with
the stage's name and summary. `local` exports again, replacing its earlier
files. A `readOnly` stage's changes are discarded, so it never delivers. When
the run ends with changes no stage delivered, the run record says so.

`update-pr` needs a target pull request, which only a run can name
(`--deliver update-pr --pr <number>`), so it is rejected anywhere in the factory
(`xfctl.delivery-update-pr`). Mode names are lower case and exact.

## `maxStageVisits`

A whole number of at least 1; the default is 5. It is how many times **one
stage** may start within a single run before fctl stops the run, which guards
against runaway loops. There is no upper limit. Each job of a parallel scope
counts as one start of that job's stage.

## `backlog.label`

The label that marks a GitHub issue as ready for [`fctl backlog`](backlog.md);
the default is `fctl`. It is up to 40 letters, digits, spaces, dots, slashes,
dashes or underscores, starting with a letter or digit and not ending in a
space. fctl adds `<label>:running`, `:waiting`, `:done` and `:failed` to the
issues it works.

```yaml
# factory.yaml
x-fctl:
  backlog:
    label: agent-ready
```

## Example

```yaml
# factory.yaml
x-fctl:
  delivery:
    default: draft-pr
  maxStageVisits: 8
blueprint:
  stages:
    triage:
      worker: foreman
      prompt: Triage the issue.
      to: end
      x-fctl: { delivery: report }
```

```markdown
---
workerRole: implement
x-fctl:
  delivery: local
---
You build.
```

On a worker or a stage, `delivery` is the mode itself. Only `factory.yaml`
nests it under `default`.

## Parallel scopes

`parallel: true` on a nested-scope stage runs every direct child of that scope
at the same time. Each child is one job: a leaf stage, or a nested scope that
runs its own stages in order (or in parallel). The scope finishes when every
job has finished, then follows its own `to`.

```yaml
checks:
  worker: builder
  x-fctl: { parallel: true }
  start: { to: lint }
  stages:
    lint:
      worker: linter
      prompt: Report lint problems.
      to: security
      x-fctl: { readOnly: true }
    security:
      worker: reviewer
      prompt: Review the change for security problems.
      to: fix
      x-fctl: { readOnly: true }
    fix:
      worker: builder
      prompt: Fix the failing tests.
      to: end
  to: review
```

- **Write the children as a chain.** `start` and the children's `to` must form
  one chain of single targets, `start → a → b → … → end`, that visits every
  direct child exactly once, in any order (`xfctl.parallel-not-chain`). fctl
  ignores the order and starts them all at once. A runtime that does not read
  `x-fctl` follows the chain and runs the same jobs one after another.
- **Only on a nested scope.** `parallel` on a leaf or an imported stage is an
  error (`xfctl.parallel-not-scope`). `parallel: false` means "not parallel".
- **One writer.** Every job starts from the same code. At most one direct child
  may change code (`xfctl.parallel-writers`); mark the others
  `readOnly: true`. Script stages never change code.
- **No gates on the jobs.** A direct child of a parallel scope may not have
  gates (`xfctl.parallel-gate`), because its edges are ignored and a gate could
  not route. Put gates on the parallel scope stage itself, where they run after
  every job has finished, or inside a job's nested scope.
- **Always child runs.** Each job runs in its own sandbox and session, even
  when its worker is the scope's worker. `fctl graph` draws them that way.
- If any job fails, fctl stops the others and the stage fails.

## `readOnly`

`readOnly: true` on a stage throws away the code changes that stage makes; its
`result.json` and outputs still reach later stages. On a nested scope it covers
every stage inside. It is valid on any stage, and it is how a parallel scope
keeps to one writer.

## Scripts

`script` runs a deterministic check, with no person and no model involved. It
goes on a gate or on a leaf stage.

```yaml
implement:
  worker: builder
  prompt: Implement the spec.
  gates:
    tests:
      prompt: The unit tests must pass.
      outputs: pass or fail
      x-fctl:
        script: { file: scripts/test.sh }
        timeout: 20m
  to:
    - { stage: review, when: the tests pass, x-fctl: { exitCode: 0 } }
    - { stage: implement, when: the tests fail, x-fctl: { exitCode: any } }
lint:
  worker: builder
  prompt: Run make lint and say whether it passed.
  x-fctl: { script: make lint }
  to:
    - { stage: review, when: lint passes, x-fctl: { exitCode: 0 } }
    - { stage: implement, when: lint fails, x-fctl: { exitCode: any } }
```

- **The value.** A string is a shell command, run with `sh -c`. `{file: path}`
  names a file relative to the factory root, which is run directly, so it needs
  its executable bit set and a `#!` line. The path follows the same rules as a
  stage's `{file}` prompt: it must not be absolute (`xfctl.script-path-absolute`),
  must not leave the factory root (`xfctl.script-path-escapes`), and must exist
  without passing through a symlink (`xfctl.script-file-missing`). A file
  without its executable bit is `xfctl.script-not-executable`.
- **`timeout`** is a duration such as `90s`, `20m` or `1h`; the default is `30m`.
  It is only valid next to `script`.
- **Script gates** run after the stage's work, in order with its other gates,
  and never wait for a person. They take no `when` (`xfctl.script-gate-when`):
  a script gate always runs. The spec still requires `prompt` and `outputs`;
  they are what a runtime without `x-fctl` shows a person instead.
- **Script stages** start no agent. The stage's `worker` picks the runner and
  secrets the script runs with. The spec still requires a `prompt`; write one
  that tells an agent how to do the same check, for runtimes without `x-fctl`.
  A script stage must be a leaf (`xfctl.script-not-leaf`).
- **One script per stage.** A stage has at most one script: its own, or one
  script gate (`xfctl.script-multiple`). Its edges route on that script's exit
  code.
- **Where it runs.** In a sandbox from the worker's runner, on the code as the
  stage left it, after the runner's `setupCommands`, with the worker's secrets.
  Changes the script makes are thrown away. Its exit code and the end of its
  output are kept, and later stages see them.

## `exitCode`

`exitCode` on a conditional edge routes on the exit code of the stage's script
instead of asking a model about `when`. Edges are checked in order and the
first one that matches is taken. `when` is still required by the spec and
serves as the edge's label.

| Value | Matches |
| --- | --- |
| `0` | exit code 0 |
| `[1, 2]` | exit code 1 or 2 |
| `any` | every exit code |

Exit codes are whole numbers from 0 to 255. A list must not be empty or repeat
a code.

- A stage with a script either has a single `to`, which is always taken, or
  puts `exitCode` on every conditional edge (`xfctl.exit-code-missing`).
- `exitCode` on an edge of a stage without a script is an error
  (`xfctl.exit-code-without-script`). On a `start` edge it is `xfctl.misplaced`.
- An edge whose codes are all matched by earlier edges never fires
  (`xfctl.exit-code-unreachable`, a warning).
- If some exit codes match no edge, a run that gets one fails
  (`xfctl.exit-codes-incomplete`, a warning). End the list with `any` to
  avoid it.

## `gateAnswers`

Benchmark trials never ask a person. A task answers the blueprint's gates in
advance, by gate name, at the top of its task file:

```yaml
title: Ship the change after sign-off
prompt: Rename the retry flag to --retries and update the docs.
successCriteria: The flag is renamed everywhere and the tests pass.
x-fctl:
  gateAnswers:
    signoff: approved
```

When a trial's run opens a gate, fctl answers it with the text written here,
recorded with source `bench`. A trial that reaches a gate with no answer ends as
incomplete: its run is cancelled and the trial counts as not passing. Each
answer must be non-empty text, and each name must be a gate of the blueprint
(`xfctl.gate-answer-unknown`); a factory without a blueprint takes no gate
answers. The factory itself is not changed, so the same task runs the same way
in every configuration. See [benchmarks.md](benchmarks.md).

## Diagnostics

| Code | Meaning |
| --- | --- |
| `xfctl.unknown-key` | A key x-fctl does not define at that place |
| `xfctl.wrong-type` | A value of the wrong type, including `x-fctl: null` |
| `xfctl.invalid-value` | The right type but not allowed: `maxStageVisits` below 1, an exit code outside 0–255, an empty or repeated exit-code list, a string other than `any`, a bad timeout, `script: {}` without `file`, or `timeout` without `script` |
| `xfctl.delivery-unknown` | A delivery mode fctl does not know |
| `xfctl.delivery-update-pr` | `update-pr` set in the factory; it is only a run flag |
| `xfctl.misplaced` | `x-fctl` on an object fctl does not read it from |
| `xfctl.gate-answer-unknown` | A benchmark task's `gateAnswers` names no gate of the blueprint, or the factory has no blueprint |
| `xfctl.parallel-not-scope` | `parallel: true` on a leaf or imported stage |
| `xfctl.parallel-not-chain` | A parallel scope's children are not one chain of single targets through every child |
| `xfctl.parallel-gate` | A gate on a direct child of a parallel scope |
| `xfctl.parallel-writers` | More than one direct child of a parallel scope may change code |
| `xfctl.script-not-leaf` | `script` on a nested-scope or imported stage |
| `xfctl.script-multiple` | A stage with more than one script (its own and a gate's, or two gates') |
| `xfctl.script-gate-when` | A script gate with `when` |
| `xfctl.script-path-absolute` | A `{file}` script with an absolute path |
| `xfctl.script-path-escapes` | A `{file}` script path that leaves the factory root |
| `xfctl.script-file-missing` | A `{file}` script that does not exist, or is reached through a symlink |
| `xfctl.script-not-executable` | A `{file}` script without its executable bit |
| `xfctl.exit-code-without-script` | `exitCode` on an edge of a stage with no script |
| `xfctl.exit-code-missing` | A conditional edge without `exitCode` on a stage with a script |
| `xfctl.exit-code-unreachable` | An edge whose exit codes are all matched by earlier edges (warning) |
| `xfctl.exit-codes-incomplete` | Exit codes that match no edge (warning) |
