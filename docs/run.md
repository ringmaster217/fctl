# Running a task

`fctl run` gives a task to one worker and runs it in a Docker sandbox on your
machine. It clones the factory's repositories, runs the runner's setup, lets the
agent work, commits what it changed and delivers the result as a pull request,
a local bundle or a report.

```sh
fctl run "Fix the flaky date test in utils"
fctl run --file task.md
echo "What does the retry middleware do?" | fctl run --deliver report
```

Before your first run, sign in and give fctl GitHub access ([auth.md](auth.md)),
and check that everything is in place:

```sh
claude setup-token          # in a terminal where Claude Code is signed in
fctl auth login             # paste the token (Copilot: fctl auth login --harness copilot)
fctl auth github            # paste a fine-grained GitHub token
fctl auth check             # the preflight every run starts with
```

## The task

The task comes from the argument, the contents of `--file`, or standard input
when stdin is not a terminal (or when the argument is `-`). Leading and trailing
whitespace is trimmed, and an empty task is a usage error. Pass one source only.

`--issue` takes the task from a GitHub issue instead, and fctl reports back on
the issue ([backlog.md](backlog.md)).

The run's record says where the task came from (`argument`, `file <path>`,
`stdin` or `issue owner/name#42`).

## Which worker runs it

The task goes to the factory's foreman, the worker with `workerRole: foreman`.
`--worker <name>` runs another worker instead.

A factory with a `blueprint` walks it from `start` to `end`: each stage runs
inline in its scope worker's session or as a child run, the foreman's model
picks among conditional edges and decides whether a gate's `when` holds, and
open gates are asked on the terminal. With no terminal, the run stops at the
first open gate, waiting for an answer (`awaiting_gate`), and fctl exits 3.
`--worker <name>` runs that one worker alone and ignores the blueprint.
[blueprints.md](blueprints.md) describes the walk step by step.

Three flags pick blueprint stages: `--stage <name>` runs one stage alone (with
its gates, and for a scope stage its inner walk), `--start-at <name>` starts
the walk at a stage (its prompt names the stages it passed over), and
`--skip <name>` (repeatable or comma-separated) records stages as skipped when
the walk reaches them. `--timeout` covers the whole walk, including time spent
answering a gate on the terminal.

The worker's effective settings (model, harness, runner, secrets, MCP servers,
repositories) come from the cascade that `fctl validate --explain` shows.

## What a run does

Each run gets an ID, such as `0abcdefghjkmnpqr`. fctl prints its first seven
characters, and every `fctl runs` command accepts any unique prefix.

| Phase | What happens |
| --- | --- |
| preflight | validates the factory, then checks the harness token with one tiny model call, the GitHub token's access to each repository (and push access when the mode pushes), a value for each secret the worker lists, and your git identity. Nothing else starts until all of these pass. |
| clone | clones the worker's repositories into `/workspace` with the GitHub token, in a container from fctl's pinned git helper image, then checks out a work branch named `fctl/<id>-<task slug>`, where `<id>` is the first 10 characters of the run ID |
| setup | starts the agent container from the runner's image, checks the image (see [sandbox.md](sandbox.md#what-a-runner-image-must-contain)), and runs the runner's `setupCommands` in order. Their output is stored as `setup.log`. |
| agent | runs the worker's harness (Claude Code or Copilot CLI) headless on the task with the worker's prompt, skills and MCP servers, until it finishes, hits a limit or times out |
| commit | commits anything the agent left uncommitted, as you (your `git config user.name` and `user.email`), and bundles each repository's new commits |
| deliver | delivers the result as the mode says (below) |

When the run ends, fctl removes its containers and volumes. `--keep-sandbox`
keeps the volumes so you can inspect them; containers are always removed.

`--timeout` stops the run after the given time (default `2h`). The run fails
with reason `timeout`.

## The prompt and `result.json`

The agent receives the worker's prompt and the task, marked as task text, plus
a short note about the delivery mode and this instruction:

> When you are done, write a JSON object to `/factory/out/result.json` (create
> the directory if needed) with these keys: `summary` (required), `artifacts`,
> `questions` and `pr` (all optional). Commit your changes on the current branch;
> anything left uncommitted is committed for you. Do not push and do not open
> pull requests: fctl delivers your work after you finish.

The file must match this schema (`pkg/deliver/result.schema.json`) and be at
most 1 MB:

| Key | Type | Meaning |
| --- | --- | --- |
| `summary` | string, required, not empty | what was done or found; the full answer for a question |
| `artifacts` | object of strings | named outputs the task asked for: a short value, or a path under `/workspace`. fctl keeps the string only, not the file it names ([blueprints.md](blueprints.md#inline-stages-and-child-runs)), except at a gate ([below](#what-a-gate-shows)) |
| `questions` | list | decisions a person must make: `question` (required), `context`, `options` (strings) and `recommendation` |
| `pr.title` | string, 1–256 characters | the pull request title |
| `pr.body` | string | the pull request body, in Markdown |

Other top-level keys are allowed and ignored.

If the file is missing or invalid, the run does not fail. fctl uses the agent's
final message as the summary and records why (`fctl runs show` prints it under
Result). The stored file is kept as the `result.json` artifact.

### What a gate shows

A person answering a gate may not see the run's workspace, so a gate shows the
stage's `questions`, numbered, and the files its `artifacts` name. After a
stage that has gates, fctl keeps a masked copy of each of those files with the
run: text files under `/workspace`, up to 256 KB each and 8 per stage. A
relative path starts at the agent's working directory. The terminal prints
where each copy is; an issue comment includes it, collapsed
([backlog.md](backlog.md#gates)).

## Delivery modes

| Mode | Result |
| --- | --- |
| `report` | stores the summary and prints it. Code changes are not delivered; their bundle is kept with the run, and a note says so. |
| `local` | writes `final.bundle` and `changes.patch` to `--out` (default `./fctl-<id>/`, with the same `<id>` as the branch name; it must be empty or absent) and prints the commands to fetch the commits as a branch or apply them with `git am` |
| `draft-pr` | pushes the work branch and opens a draft pull request against the branch the run started from |
| `pr` | the same, as a ready-for-review pull request |
| `update-pr` | clones the branch of the open pull request named with `--pr` and pushes the new commits to it (fast-forward only) |

The mode comes from the first of these that is set:

1. `--deliver`;
2. the worker's `x-fctl.delivery`;
3. the factory's `x-fctl.delivery.default`;
4. `draft-pr`.

`update-pr` is accepted only as a flag, since it needs `--pr`. `--pr` takes
`123`, `#123`, `owner/name#123` or a pull request URL. A bare number needs a
worker with one repository. fctl refuses a pull request that is closed, whose
head branch is in a fork, or whose head branch is the default branch.

The pull request's title is `pr.title` from `result.json`, else the first line of
the summary, else the first line of the task. Its body is `pr.body`, else the
summary, followed by a footer naming the run and the factory's commit (with a
note when the factory tree had uncommitted changes). When the agent changed more
than one repository, fctl opens one pull request per repository and links them
to each other.

When a mode that delivers code finds no changes, the run still succeeds: the
outcome is `skipped: no changes` and the summary is printed as a report.

Pushes never force-push and never target the default branch. They happen in a
fresh container that reads the workspace without running anything the agent
could have configured ([sandbox.md](sandbox.md#the-git-helper-image)). If the
push succeeds but opening the pull request fails, the run fails with the pushed
branch recorded and a link to open the pull request by hand.

## Output

On a terminal, `fctl run` shows one status line: the phase, the tool in use, the
elapsed time and the tokens and cost so far. Phase changes, setup failures and
the outcome are printed above it.

When stdout is not a terminal, it prints one line per event. With
`--output json` it prints one JSON event per line and ends with a summary
object:

```json
{"v":1,"type":"run.summary","ok":true,"run":{"id":"0abcdefghjkmnpqr","status":"succeeded","delivery":{"outcome":"opened","prs":["https://github.com/acme/widget/pull/7"]}, ...}}
```

The final result goes to stdout: the pull request URLs, the export directory and
its commands, or the report. Progress and errors go to stderr.

The first Ctrl-C stops the run, records it as `cancelled` and removes its
containers and workspaces; the volumes holding saved agent sessions stay, so
`fctl runs resume` can continue it. A second Ctrl-C exits at once.

## Exit codes

| Code | Meaning |
| --- | --- |
| 0 | the run succeeded (including `skipped: no changes`) |
| 1 | the run failed, the factory is invalid, or preflight failed |
| 2 | usage error (bad flags, an empty task, `--pr` without `update-pr`) or internal error |
| 3 | the run is waiting at a gate (`awaiting_gate`): answer it with `fctl runs resume <id> --answer` |
| 130 | interrupted with Ctrl-C |

A failed run records a reason: `setup-failed`, `clone-failed`, `sandbox-failed`,
`auth`, `rate-limited`, `timeout`, `agent-failed`, `commit-failed`,
`delivery-failed`, `route-failed` (the router gave no valid answer),
`visit-limit` (a stage would start more often than `x-fctl.maxStageVisits`),
`exit-code-unmatched` (a script's exit code matched none of its stage's edges),
`parallel-job-failed` (a job of a parallel scope failed; the others were
stopped), `secret-in-diff` (the changes to push held a secret's value; see
below), or
`interrupted` for a run whose fctl process died (found and cleaned up by the
next `fctl run`). A run thrown away with `fctl runs cancel` is `cancelled` with
reason `cancelled-by-user`.

A failed run prints three things: what failed (the run and its reason), the
cause in one line, and a hint that ends in a link to the reason's section of
[troubleshooting.md](troubleshooting.md):

```text
fctl: run 0bcdefg failed (rate-limited): the harness hit a rate limit: Claude Code was rate limited
fctl: hint: Your Claude seat hit its usage limit. Wait for it to reset, then continue with `fctl runs resume 0bcdefg`. See docs/troubleshooting.md#rate-limited.
```

When the cause is a problem with the environment, such as Docker running out
of disk or a GitHub token missing a permission, the hint is about that
problem, and the link goes to its section instead. The run record keeps both
as `hint` and `docs`. They appear in `fctl runs show` and in the `--output
json` summary, next to `reason` and `error`.

## Secrets in a diff

Before fctl pushes, it checks the changes for the secret values the run handed
out: both tokens, every worker's and scorer's secrets, and registry
credentials, in every form the masker knows (raw, base64, URL-escaped,
JSON-escaped; see [security.md](security.md)). It checks every line the
commits add and every commit message, across the whole series from the
delivered base, so a secret committed and then removed in a later commit is
still caught. Removed lines do not count. The check reads the patch series
the commit step builds in the git helper container, inside fctl's own
process, so the secrets never enter another container.

A match blocks the push. Nothing reaches GitHub, the run fails with reason
`secret-in-diff`, and a `delivery.blocked` event names each secret and file
(never the value):

```text
deliver: blocked: the changes contain the value of NPM_TOKEN in acme/widget: .npmrc:1
```

`fctl runs resume <id>` restarts the stage from the code it started from and
tells the agent which secret it wrote where, so the new attempt can leave it
out. A `local` export is not blocked: it gets a warning in its note instead,
since the bundle stays on your machine.

Binary files are not checked: a patch series shows only that they changed.

## Looking at runs

```sh
fctl runs list                      # newest first; --status failed, --limit 50
fctl runs list --bench 0b1c2d3      # one bench run's trials (--all: every run)
fctl runs list --status awaiting_gate   # runs waiting at a gate, and which gate
fctl runs show 0abcdef              # record, phases, setup output, usage, delivery, scores
fctl runs show 0abcdef --all-passes # every scoring pass (--pass 1 for one)
fctl runs logs 0abcdef              # messages, tool calls and phases
fctl runs logs -f 0abcdef           # follow a run in progress
fctl runs logs --raw 0abcdef        # the harness's redacted JSON lines
fctl runs logs 0abcdef --stage spec # one stage's latest attempt (--attempt 3 for another)
fctl runs logs 0abcdef --judge quality  # a sandboxed judge's transcript
fctl runs logs 0abcdef --egress     # the egress proxy's decisions (under a networkPolicy)
```

Under a `networkPolicy`, `runs show` adds an Egress section: for each
container under the policy, the policy, the hosts it allows, its allowed and
denied request counts, and each denied host with its count. A setup, script
or agent stage that failed with denials names the denied hosts in its error.
See [network.md](network.md#debugging-denials).

When the factory has scorers, a run that ends `succeeded` or `failed` is
scored before `fctl run` exits (`--no-score` skips it), and `fctl score
0abcdef` scores it again with the factory as it is now. `runs list` shows the
latest pass as targets passed out of judged; `runs show` lists each judged
target with its label, score, pass or fail, judge kind and model, and reason,
then what was left out and why. How scoring works, and how to write a
scorer, is in [scoring.md](scoring.md).

Benchmark trials ([benchmarks.md](benchmarks.md)) are ordinary runs, but
`runs list` leaves them out so a suite's trials do not bury real work: `--bench
<id>` lists one bench run's trials and `--all` lists every run. `runs show` on a
trial names its bench run, suite, configuration, task and trial number, and
every other `runs` command works on trials unchanged.

For a blueprint run, `runs show` prints its path: every stage attempt as a
tree by scope (parallel jobs and nested scopes indented under their scope
stage), with its kind and worker, how it ended, its usage and cost, the
session it resumed or why it got a handoff, script exit codes, deliveries,
each gate's verdict, question and answer, and the edge taken with the
router's reason. `--output json` gives the same as a `path` object. The
progress view names the stage each line belongs to, and the terminal's status
line shows the path so far and each running stage (every job of a parallel
scope) with its phase.

Every command takes `--output json`. Runs, events and artifacts (`setup.log`,
`transcript.jsonl`, `result.json`, bundles and patches) live under the state
directory, `~/.fctl` by default (`--state-dir` or `$FCTL_STATE_DIR`). Secret
values are masked before anything is written there ([secrets.md](secrets.md)).

## Resuming and cancelling a run

```sh
fctl runs resume 0abcdef                       # continue a failed or Ctrl-C'd run
fctl runs resume 0abcdef --answer "yes"        # answer the gate it is waiting at
fctl runs resume 0abcdef --answer-file reply.md  # or - for standard input
fctl runs cancel 0abcdef                       # throw it away
```

`fctl runs resume` continues a run that is `awaiting_gate`, `failed` (including
`interrupted`, a run whose fctl process died) or `cancelled`. It takes the
run's lock, replays its event log to find where the walk stopped, runs
preflight again and walks on under the same run ID, appending to the same
event log. A stage that was in flight starts over from the commits it started
from; inline stages resume their scope's agent session (or fall back to a
handoff prompt when the session is gone). Pull requests are not opened twice:
before opening one, delivery looks for an open pull request from the run's
branch that names the run.

A run waiting at a gate needs its answer. `--answer` and `--answer-file` give
it; without either, a terminal asks the gate again and anything else pauses
the run again (exit 3). A succeeded run cannot be resumed (exit 1), and a run
whose fctl process is still alive is refused (exit 2).

Resume compares a hash of the factory directory with the one recorded when the
run started and refuses (exit 1) when it changed. `--allow-factory-change`
resumes anyway as long as every stage the run already went through still
exists. `--timeout` defaults to what is left of the run's own timeout, counting
only the time it was running; `--keep-sandbox` keeps its volumes afterwards.

`fctl runs cancel` throws a run away: if it is still running in another fctl
process, that process is interrupted as with Ctrl-C and cancel waits for it to
stop. The run is then marked `cancelled` with reason `cancelled-by-user` and all
its volumes are removed, saved sessions included. A cancelled-by-user run can
still be resumed, but its stages start fresh sessions.

## Pruning old runs

```sh
fctl runs prune --dry-run                    # list what would go
fctl runs prune                              # runs that stopped over a week ago
fctl runs prune --older-than 24h --status failed,cancelled
fctl runs prune --volumes-only --yes         # free disk, keep the history
```

Runs that fail, pause at a gate or are interrupted keep their harness-state
volumes so they can be resumed, and every run keeps its record, event log,
scores and artifacts under the state directory. `fctl runs prune` removes them
for runs that stopped long enough ago:

| Flag | Default | What it does |
|------|---------|--------------|
| `--older-than` | `168h` | Picks runs that ended at least this long ago (a run with no end time counts from its start). `0` picks every stopped run. |
| `--status` | every stopped status | Picks only runs with these statuses: `succeeded`, `failed`, `cancelled`, `awaiting_gate`. An interrupted run counts as `failed`. |
| `--volumes-only` | off | Removes the volumes and keeps the records, so `fctl runs show` and `fctl runs logs` still work. |
| `--dry-run` | off | Lists what would be removed and removes nothing. |
| `--yes` | off | Does not ask first. Without a terminal, prune needs `--yes` (or `--dry-run`). |

A pruned run is gone for good: it no longer lists, and it cannot be resumed.
Prune never touches a run whose fctl process is alive; it takes each run's lock
before removing it. Benchmark trials keep a summary of their run (its record,
bench scoring pass and scores) on the trial, so `fctl bench report` reads the
same after its trials are pruned.

Prune also removes orphans: containers, volumes and networks labelled
`fctl.run` with a run this state directory has no record of, created before the
same cutoff, none of whose containers is still running. A crashed process, or a
record deleted by hand, leaves these behind. Docker is shared by every state
directory on the machine, so a run of another state directory (another
`--state-dir` or `FCTL_STATE_DIR`) looks orphaned from this one. Prune from the
state directory that owns the runs, and check with `--dry-run` first when you
use more than one.

With `--output json`, prune prints the plan (`cutoff`, `runs`, `orphans`) and
whether it was carried out (`removed`).

## Debugging a runner

`fctl runner shell [runner]` starts a sandbox the way a run does (pull, clone,
setup) and opens a shell in it, so you can try an image or a setup command
without running an agent. See `fctl runner shell --help`.
