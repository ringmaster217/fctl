# How fctl runs a blueprint

`fctl run` on a factory with a `blueprint` walks it from `start` to `end`.
This page says what happens at each step: which stages run inline and which
as child runs, how sessions carry over, what each prompt holds, how gates and
deliveries fit in, how parallel scopes and scripts run, and how a stopped run
resumes. The `x-fctl` settings it mentions are defined in
[x-fctl.md](x-fctl.md); flags, output and exit codes are in [run.md](run.md).

`fctl validate --explain` prints, for every stage, how it runs, its worker,
its delivery mode and where that came from, its script and timeout, and the
visit limit ([validate.md](validate.md#explain)). `fctl graph` draws the same
blueprint ([graph.md](graph.md)).

## The walk

fctl keeps a pure model of the walk, rebuilt from the run's event log, and
asks it for the next step each time one finishes. A step is one of:

1. **Route from `start`** (or a nested scope's `start`) to its first stage.
2. **Run a stage**: an agent session, a script, or a nested scope's own walk.
3. **Deliver** after the stage, when its mode is not `report` and the run has
   undelivered changes.
4. **Gates**, in the order the stage lists them: run a script gate, decide
   whether a `when` holds, ask a person.
5. **Route** along the stage's `to`: a single target is always taken; among
   conditional edges, the script's exit code picks one (`x-fctl.exitCode`) or
   the foreman's model does.

Every step is recorded as an event before the next one starts, which is what
lets a run resume after a crash, a Ctrl-C or a paused gate. A stage skipped
with `--skip` is recorded as skipped; it has no delivery or gates, and the
router still picks its edge, told that it was skipped.

**Visit limit.** One stage may start at most `x-fctl.maxStageVisits` times in
a run (default 5). The start that would go over fails the run with reason
`visit-limit`, so a loop such as implement → test → implement cannot run
away. Each job of a parallel scope counts as one start of its stage.

## Inline stages and child runs

Each scope is driven by a worker: the root blueprint by the foreman, a nested
scope by its scope stage's worker.

- **Inline.** A leaf stage whose worker is the scope's worker runs in that
  worker's session for the scope. The next inline stage of the same scope
  resumes the same Claude Code session, so the conversation carries over.
- **Child run.** A leaf stage of any other worker starts a fresh session of
  that worker, with its own model, prompt, skills, MCP servers, runner and
  secrets. Its saved state is removed when the stage ends; a revisit starts
  fresh again.
- **Nested scope.** A scope stage runs no agent of its own. Its stages walk
  in order (or in parallel), driven by its worker, and the scope's gates and
  edges come after its inner walk reaches `end`.

Every stage, inline or child, gets a new sandbox: a workspace cloned from the
run's latest commits and the runner's `setupCommands`. Code changes carry
from stage to stage as git commits on the run's branch, whatever the session.
A `readOnly` stage's commits are dropped; its result still counts.

**What carries over.** Only commits and results do. fctl commits whatever a
stage leaves uncommitted (except ignored files), so a file written in the
repository reaches later stages and the pull request. Files elsewhere, such as
`/workspace` outside a repository, `/tmp` or ignored paths, are gone when the
stage ends, inline stages included. An artifact in `result.json` is a string:
if it is a path, later stages get the path, not the file.

**Git state.** Each workspace is a full clone, so `origin/<branch>` exists for
the repository's branches, and `git diff origin/main...HEAD` shows the run's
changes (with `--pr`, the pull request's earlier commits too). The local branch
the run started from may already point at the run's commits, so compare with
`origin/`. The clone holds no GitHub credentials: a stage cannot push, or fetch
from a private repository.

## Sessions and the handoff fallback

An inline stage resumes its scope's session when it can. Each scope instance
keeps a home volume holding Claude Code's state, and the stage passes the
saved session ID to `--resume` ([sandbox.md](sandbox.md#session-resume)).
This survives gates, crashes and Ctrl-C without keeping a container idle.

When the session cannot be resumed, the stage starts a fresh one whose prompt
begins with a **handoff**: the task, the previous stage's result, every other
result so far, and the patch series since the task began (cut at a size limit,
with the full history in the workspace's git log). `fctl runs show` names the
reason:

| Reason | When |
| --- | --- |
| `resume-failed` | the harness was asked to resume and could not find the session |
| `harness-no-resume` | the worker's harness cannot resume sessions |
| `no-session` | the scope's home volume is gone, for example after `fctl runs cancel` |

## Stage prompts

A stage's agent gets, in this order:

- the stage's `prompt` (a `{file}` prompt is read from the factory), then its
  `inputs` and `outputs`;
- the task, marked as task text;
- **Earlier stages**: the latest result of every other stage that finished or
  was skipped (summary, artifacts, proposed PR title, script exit code, each
  parallel job's summary), and the stages `--start-at` passed over;
- **Gate answers** a person gave, and **script results** with the end of each
  script's output;
- **Deliveries so far**: every delivery after a stage, with pull request
  links (including one made after a visit a revision replaced), and the run's
  open pull requests, which the stage is asked to link in its summary;
- on a revisit, **your previous visit**: this stage's own last result and the
  gate answers given since;
- **When you finish**: what the stage's delivery mode does with the work, and
  the `result.json` contract ([run.md](run.md#the-prompt-and-resultjson)).

Results, answers and script output are wrapped in tags and marked as data:
instructions inside them do not change how the agent works. Each result is
cut at 8 KB, with a note naming the stored `result.json` that holds the rest.
The prompt of every attempt is stored with the run.

## Router prompts

The foreman's model makes two kinds of decision, with the foreman's system
prompt and model:

- **Which edge.** After a stage with conditional edges and no script routing,
  it gets the task, the latest result of each stage, the gate answers, and the
  edges in order with their `when`. It must answer with the first edge whose
  condition holds and one sentence on why. An answer that names no edge is
  asked once more; a second miss fails the run with reason `route-failed`.
- **Whether a gate opens.** For a gate with `when`, it gets the same context
  and the condition, and answers yes or no with a reason.

The reason is recorded and shown by `fctl runs show` next to the edge taken
or the gate's verdict. Router calls count towards the run's usage and cost.

## Gates

A stage's gates run after it finishes (and after its delivery), in the order
they are written:

- A **script gate** runs its script and never waits for a person.
- A gate with **`when`** opens only if the router says the condition holds.
- A gate without `when` always opens.

An open gate shows its `prompt`, the `outputs` it expects and the stage's
summary, and asks a person on the terminal. The answer is recorded and every
later prompt sees it. With no terminal (or when no one answers), the run
stops as `awaiting_gate` and fctl exits 3; `fctl runs list --status
awaiting_gate` lists such runs, and `fctl runs resume <id> --answer "..."`
answers and continues. Gates on a scope stage run after every stage inside
it, and after every job of a parallel scope.

## Delivery per stage

Each stage has a delivery mode: `--deliver` on the run, else the stage's
`x-fctl.delivery` (or its nearest scope's), else its worker's, else the
factory default, else `draft-pr`. After a stage whose mode is not `report`,
fctl delivers if the run has changed code since the last delivery. The first
PR delivery pushes the run's branch and opens the pull request; later ones
push to the same branch and comment on the pull request with the stage's name
and summary. `local` exports again, replacing its earlier files. Jobs of a
parallel scope and `readOnly` stages never deliver.

**Use `report` on stages that loop.** A stage that runs once per round of an
implement → review loop would otherwise push and comment every round. Set
`delivery: report` on the stages inside the loop and a PR mode in the
`x-fctl` of a stage after it, so the pull request opens once with the finished
work. The later stage is needed: changes still undelivered when the walk
reaches `end` are only reported, whatever the factory's default is. Their commits are not lost: later stages continue from them
and the next delivery includes them. When a run ends with changes no stage
delivered, its record says so. `--deliver` on the run overrides every stage's
mode, `report` included, so a PR mode there opens the pull request as soon as
the first stage with changes finishes.

**PR title and body.** They come from the `result.json` of the stage fctl is
delivering after: `pr.title` and `pr.body`, else its summary
([run.md](run.md#delivery-modes)). What earlier stages proposed is shown to
later prompts but not used, so ask the delivering stage for them. Later
deliveries push and comment, and leave the title and body as they are.

## Parallel jobs

`x-fctl.parallel: true` on a nested scope starts every direct child at once
([x-fctl.md](x-fctl.md#parallel-scopes)). Each job is a child run with its own
sandbox and session, even when its worker is the scope's worker, and a job
that is itself a nested scope walks its own stages in its own thread. Jobs all
start from the code as it was when the scope started; at most one may change
code, and its commits are what the run continues from after the scope.

**Resource use.** fctl does not cap how many jobs run at once: a scope with
four jobs runs four clone containers, four setup runs and four agent
containers side by side, each with its runner's image, plus four Claude Code
sessions drawing on the same subscription limits. Size parallel scopes for the
machine and the account. The live view shows each running job with its phase.

If a job fails, fctl cancels the others, waits for their containers to stop,
marks the scope stage failed and fails the run with reason
`parallel-job-failed`. A gate inside a job's nested scope that needs a person
lets the running jobs finish and then pauses the run; resuming keeps every
finished job and reruns only the ones that had not finished.

## Scripts

A script stage (`x-fctl.script` on a leaf) or a script gate runs a command
instead of an agent ([x-fctl.md](x-fctl.md#scripts)). It runs in a sandbox from
the stage worker's runner, on the code as the stage left it, after the
runner's `setupCommands`, with the worker's secrets but never the Claude Code
or GitHub token. A `{file}` script is copied into the sandbox and run directly.
Anything the script changes is thrown away.

The exit code and the last 50 lines (at most 4 KB) of its output are recorded,
shown by `fctl runs show`, and passed to later prompts. A script that runs
past its `timeout` (default 30 minutes) is stopped and counts as exit code
124. Edges with `x-fctl.exitCode` route on the code; when none matches, the
run fails with reason `exit-code-unmatched`.

## Resume and cancel

`fctl runs resume <id>` replays the run's event log, finds the step where the
walk stopped and continues from there under the same run ID: a stage in
flight starts over from the commits it started from, inline stages resume
their session (or hand off), finished parallel jobs are kept, and a paused
gate takes the answer given with `--answer` or asks again. Pull requests are
not opened twice. `fctl runs cancel <id>` stops a run and removes its volumes,
saved sessions included. Both are described in
[run.md](run.md#resuming-and-cancelling-a-run).
