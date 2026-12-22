# M2 Blueprint engine: task plan

Dec 22, 2026 · Companion to [plan.md](plan.md), [plan_m0.md](plan_m0.md) and [plan_m1.md](plan_m1.md)

## Goal

M2 makes `fctl run` walk a factory's blueprint. The engine, not an agent, steps from stage to stage. It runs stages inline in their scope worker's session or as child runs in their own sandboxes, hands code between stages by git bundle, asks a model which edge to take, stops at human gates, runs `x-fctl` scripts and parallel scopes, and enforces the loop limit. Every step is saved, so a run stopped by a gate, Ctrl-C or a crash continues with `fctl runs resume`.

M1 built the parts this stands on: the sandbox, the harness interface with `ResumeID`, the run store and event log, workspaces that can start from a bundle, the `Completer` for model calls, and delivery. M0 built the graph model and every static check for blueprints and `x-fctl`. M2 adds the state machine and the engine work around it.

**Delivers (from plan.md):** state machine, inline stages with session resume, child runs with git-bundle handoff, router, terminal gates, loop limits, `resume`. This plan also counts the `x-fctl` runtime work that plan.md assigns to the blueprint engine: parallel scopes, script stages and script gates, and exit-code routing, together with `fctl run --stage`, `--start-at` and `--skip`, and `fctl runs cancel`.

**Done when:** the README's triage → spec → implement → handoff blueprint runs end to end, including a gate and a crash-and-resume (from plan.md). This plan adds conditions that make that check meaningful:

- The README blueprint, changed only in its repository and model, opens a draft PR on the e2e target repository after the gate is answered once with "revise" and once with "approved", and after `fctl` is killed with SIGKILL during `implement` and resumed. The handoff stage's report links the PR.
- An engine test kills the run after every event of a scripted README-blueprint run in turn, resumes it, and gets the same stage path, router decisions and final state as the uninterrupted run.
- Engine tests with the fake sandbox, fake harness and fake router cover every branch of the README blueprint, a loop that hits `maxStageVisits`, a router answer that names no edge, a gate answered after a pause, a parallel scope with one failing job, and a script gate routed by exit code.
- Inline stages resume their scope worker's Claude Code session across stage containers and across a resume, checked by a live test. When resume fails, the stage falls back to a fresh session with a handoff, checked by an engine test.
- `fctl runs show` explains a blueprint run: the path it took, each routing decision and its reason, gate questions and answers, script exit codes, usage and cost per stage, and where each delivery went.
- Foreman-only factories and `--worker` runs behave as they did in M1, and the M1 `make e2e` passes unchanged.

## What we know before starting

Checked on this machine and in the repository on 2026-12-22. Re-check anything marked "confirm" when the task starts.

- **Local tools.** Docker Engine 29.10.2, Claude Code 2.1.353 (the version `pkg/harness/claudecode` pins) and Go 1.27.5.
- **The graph model is ready.** `blueprint.New` builds scopes and edges once. `Graph` already answers what the engine asks at each step: `Edges` in evaluation order, `IsInline` (worker equals the scope's worker and the scope is not parallel), `Script`, `GateScript`, `RoutesOnExitCode`, `IsReadOnly`, `Writes`, `Gates`, `Scope.StartEdges` and `Scope.IsParallel`. Edges carry their parsed `ExitCodes`. `promptfile.go` resolves a stage's `{file: ...}` prompt.
- **Validation is done.** M0 (T17–T23) checks parallel scopes, scripts, exit-code routing and `maxStageVisits` (`spec.MaxStageVisitsDefault` is 5). Imported scopes and blueprint `extends` are rejected by policy codes, so the engine never sees them. Worker containment is acyclic, and the root worker may not staff a nested scope.
- **The M1 engine is one linear pipeline.** `pkg/engine/engine.go` (757 lines) runs plan → preflight → clone → setup → agent → commit → deliver → finish for one worker. `ErrBlueprint` refuses a blueprint factory without `--worker`.
- **Pieces built for M2 but unused.**
  - `pkg/workspace` can clone from a git bundle instead of GitHub (tested in T29).
  - `harness.SessionRequest.ResumeID` is passed to Claude Code as `--resume`. T31's live test resumed a session in a fresh container on the same volumes. It did not test resuming when the workspace volume is new but at the same path, which is what M2 does. T42 confirmed that this works: Claude Code 2.1.353 finds a session by ID in any project directory under the home, and reports a missing one as `resume_target_not_found` ([docs/sandbox.md](docs/sandbox.md#session-resume)).
  - `llm.Completer` takes a JSON schema, checks the answer and retries once. Only `fctl auth check` calls it.
  - `deliver/mode.go` notes that M2 adds the stage level to the mode cascade.
- **Store and events.** The statuses are `running`, `succeeded`, `failed` and `cancelled`; `awaiting_gate` is not there yet. Artifact names must be flat (`^[A-Za-z0-9][A-Za-z0-9._-]*$`), so per-stage artifacts need prefixed names, not directories. Events are versioned `"v": 1` and cover run, phase, setup output, harness, result and delivery. Each run has one home volume, `fctl-<run>-home`.
- **The README blueprint fixture** is at `testdata/factories/spec-examples/readme-blueprint/`. It targets `acme/app` with `claude-sonnet-4-5`. Its `triage`, `spec` and `implement` stages are child runs (`task-worker` under a `foreman` scope); `handoff` runs inline on the foreman. The `schema_signoff` gate has a `when`, so the router decides whether it opens.
- **The e2e target** (`ringmaster217/fctl-e2e-target`) and `make e2e` exist from T41, with a foreman-only factory and a GitHub Actions workflow.

## Decisions to confirm before starting

The plan follows each recommendation below unless someone objects at kickoff.

| Topic | Recommendation | Why |
| --- | --- | --- |
| Task numbering | Continue from M1: T42–T57, committed as `Tn: ...` | Commit subjects stay unique across milestones |
| Where the state machine lives | A pure reducer in `pkg/blueprint/walk`: `Apply(state, event) state` and `Next(state) []Action`, with no I/O, clock or randomness | Replaying the event log is then the resume path, and every routing rule can be tested without a sandbox (plan.md, "Why not let the foreman agent drive") |
| Runs without a blueprint | A foreman-only factory and a `--worker` run become a one-stage blueprint, `start → <worker> → end`, walked by the same engine | One code path for M1 and M2 runs, and M1-style runs become resumable for free |
| Workspace per stage | Every stage attempt gets a fresh workspace volume, cloned from the latest bundle (GitHub for the first stage), and runs its runner's `setupCommands` | Matches plan.md's "every stage starts from a clean, reproducible tree", and needs no merge step. Reusing a volume between inline stages is an optimisation left for later (see Risks) |
| Session per scope | One harness-state volume per scope instance, `fctl-<run>-home-<scope key>`, mounted at `/fctl/home`. Inline stages of that scope resume its session ID. The root scope is the foreman's session | plan.md's "harness-state volume per worker scope". Keying by scope rather than worker keeps two sibling scopes of the same worker apart |
| Child runs and sessions | A child run starts a fresh session on every visit. When it revisits a stage, its prompt carries that stage's previous result and the gate answers since | plan.md keeps child sessions disposable. The previous result gives a revise loop what it needs without keeping more volumes |
| Resume fallback | When `--resume` fails (no conversation, a missing volume, a harness without resume), the stage starts a fresh session with a handoff: the task, the previous stage's `result.json`, the outputs so far and the diff since the task began, capped in size. The event log records the fallback | plan.md, "The fallback is a fresh session with a handoff" |
| Delivery in a blueprint | Each stage's mode resolves: `--deliver` flag, the stage's `x-fctl.delivery`, its worker's, the factory default, then `draft-pr`. After a stage that changed code since the last delivery, a non-`report` mode delivers. The first push opens the PR; later pushes fast-forward the same branch. The outcome (PR URLs, patch directory) joins that stage's result, so later stages see it | Lets the README's `implement` "open a pull request" and `handoff` link it. Delivering only at the end would leave `handoff` nothing to link. A `report` stage's changes still flow to later stages unless the stage is `readOnly`; if a run ends with undelivered changes, `runs show` says so |
| Router | `pkg/router` asks through `llm.Completer`, with the foreman's model and system prompt. The answer schema enumerates the candidate targets. An answer naming no edge is retried once, then the run fails with reason `route-failed` | plan.md, "Router". The enum makes most bad answers schema failures, which `Completer` already retries |
| Gate answers | Free text. A gate prompt on a terminal reads until an empty line. Without a terminal, the run pauses as `awaiting_gate` and `fctl run` exits with code **3**. `fctl runs resume <id> --answer "<text>"` (or `--answer-file`) answers without a prompt | Exit code 3 lets scripts tell "paused" apart from failure (1) and Ctrl-C (130). `--answer` makes gates testable and scriptable |
| Which runs resume | `fctl runs resume` continues any run that did not succeed: `awaiting_gate`, `failed` (including `interrupted`) and `cancelled`. A stage that was mid-flight restarts from its starting bundle, and the restart does not count as another visit | plan.md, "Resumability". A crash should not eat into the loop limit |
| Factory changes before resume | Each run records a content hash of the factory tree. Resume refuses when it differs, unless `--allow-factory-change` is given and every stage on the saved path still exists | Replaying a log against a different graph gives wrong answers silently |
| Ctrl-C and `runs cancel` | The first Ctrl-C stops the current stage, saves state and marks the run `cancelled` (resumable); at a gate prompt it leaves the run `awaiting_gate`. `fctl runs cancel <id>` signals a live run's process (from its lock file) or, for a stopped run, marks it `cancelled` with reason `cancelled-by-user` and removes every volume, harness state included | Ctrl-C is "stop for now"; `runs cancel` is "throw it away" |
| Volumes of stopped runs | Containers and workspace volumes are always removed when a run stops. Harness-state volumes stay until the run succeeds or `runs cancel` removes them | Resume needs the sessions. A prune command can follow in M4 |
| Prompt sizes | Each earlier stage's result enters a stage or router prompt capped at 8 KB (with a note naming the stored artifact). The handoff diff is capped at 32 KB. The task is always marked as data | Keeps router calls small (plan.md, Model calls) and stage prompts bounded on long loops |
| Events | New event types are added under `"v": 1`; no existing type changes shape. Every stage event carries the stage name, the scope path and an attempt number | Additive types keep M1 logs replayable |
| Per-stage artifacts | Flat names prefixed by the attempt number: `003-implement.result.json`, `003-implement.transcript.jsonl`, `003-implement.bundle`, `004-tests.script.log` | Fits the store's flat artifact names without widening its path rules |
| Parallel jobs | No limit on concurrent jobs in M2. `docs/blueprints.md` warns that each job gets its runner's full CPU and memory | A cap needs a scheduling policy nobody has asked for yet |
| End-to-end target | The same target repository. A new factory, `testdata/e2e/blueprint/`, is the README blueprint with only its repository and model changed. A second, smaller factory exercises a script gate and a parallel scope | The exit condition names the README blueprint; x-fctl features also need one real Docker run |

## Tasks

Sizes are in engineer-days. The total is about 38 engineer-days: roughly 4 weeks for two engineers working in parallel, which matches plan.md's four weeks for M2 with no slack. The Risks section says where to cut.

### T42. Record the M2 design and check session resume (½ day)

**Depends on:** nothing

- Record the decisions above in plan.md where they change it: the walk package, one-stage blueprints for foreman-only runs, a fresh workspace per stage, sessions per scope, per-stage delivery, exit code 3 and resume rules.
- Extend T31's live test: run a session, then resume it in a new container whose workspace volume is new but mounted at the same path, with a file changed. Record in `docs/sandbox.md` whether resume works, and whether Claude Code keys sessions by working directory (plan.md asked M2 to confirm this).
- Check that Claude Code 2.1.353 still reports a failed `--resume` as an error result the adapter can classify, and record the message.

**Done when:** plan.md, this plan and `docs/sandbox.md` agree, and the live test passes or its failure has changed the session decision above.

### T43. Events and store for blueprint runs (`pkg/events`, `pkg/store`) (2 days)

**Depends on:** T42 · **Packages:** `pkg/events`, `pkg/store`, `pkg/store/sqlite`

- New event types, each with the stage name, scope path and attempt number where they apply:
  - stage: started (inline or child, worker, starting bundle), finished (result source, changed, bundle), failed, skipped;
  - scope: entered and exited, with parallel jobs listed;
  - session: resumed, or fell back to a handoff and why;
  - routing: a decision with the candidates, the target, the reason, the model and its usage, or an exit-code match;
  - gate: evaluated (opens or not, and why), opened (prompt and outputs), answered (text and source: terminal, flag or file);
  - script: finished (exit code, output tail, duration);
  - run: paused and resumed.
- Phase events from M1 keep their meaning inside a stage and gain the attempt number.
- The `awaiting_gate` status. The run record gains the current stage and scope path, the open gate, the factory content hash, and per-stage usage totals.
- Per-stage artifact names with the attempt prefix, and a helper that lists a run's attempts from its artifacts.
- Orphan recovery keeps harness-state volumes and marks the run `failed` with reason `interrupted`, so it can be resumed.

**Done when:** tests cover a JSON round trip of every new event, a migration from an M1 database with runs in it, and orphan recovery leaving the harness-state volume in place (fake backend).

### T44. Stage executor (`pkg/engine`) (3 days)

**Depends on:** T43 · **Package:** `pkg/engine`

- Split M1's pipeline into a run level (validate, resolve, preflight, run record, finish, sweep) and a reusable `stageRun` that executes one attempt:
  - inputs: the worker, the workspace source (GitHub bases or a bundle), the session mode (inline with the scope's harness-state volume and resume ID, or a fresh child session), the prompt, `readOnly`, and the attempt number;
  - outputs: the result (`result.json` or final message), the session ID, usage, whether code changed, and the new bundle (discarded when `readOnly`).
- Each attempt clones into a fresh workspace volume, runs setup, runs the agent, commits and bundles, then removes its container and workspace volume. Bundles are stored under the attempt's artifact names.
- Foreman-only and `--worker` runs become the one-stage blueprint and run through `stageRun`. Delivery stays at the run level in this task; T52 moves it per stage.
- Remove `ErrBlueprint` only in T53, when blueprint runs work.

**Done when:** every M1 engine test passes unchanged against the new structure, the `fctl run` goldens are unchanged, and new tests cover a stage started from a bundle and a `readOnly` stage whose bundle is discarded.

### T45. Blueprint state machine (`pkg/blueprint/walk`) (4 days)

**Depends on:** T43 · **Package:** `pkg/blueprint/walk`

- `State` holds: the scope stack, the current stage and attempt, visits per stage, the latest result per stage, gate answers by gate name, script results, the open gate, the latest bundle per scope, deliveries so far, and the run's outcome once finished.
- `Next(state)` returns what the engine must do next: start a stage (inline or child), evaluate a gate's `when`, ask a gate, choose among conditional edges, deliver, or finish. A single `to` is taken without an action. `Apply(state, event)` folds each event from T43 into the state.
- Scope rules: entering a nested scope follows its `start`; reaching `end` exits to the parent scope's `to` for the scope stage; reaching `end` at the root finishes the run.
- Gates run in order after a stage. A gate without `when` opens; one with `when` needs a router answer. An open gate pauses the walk until an answer event arrives.
- `maxStageVisits` from `x-fctl` (default 5). Starting a stage beyond it finishes the run as failed with reason `visit-limit`, naming the stage.
- Overrides from the request:
  - `--start-at <stage>`: begin at that stage, entering its enclosing scopes without running their starts. Prompts list skipped stages as "not run".
  - `--skip <stage>` (repeatable): when the walk reaches the stage, record it as skipped with an empty result. A single `to` is taken. Conditional edges go to the router with a note that the stage was skipped. A stage that routes on exit codes cannot be skipped (a usage error).
  - `--stage <stage>`: run that stage alone (a leaf, or a scope with its inner walk) with its gates, then finish instead of following its `to`.
- Parallel scopes and scripts are not modelled here; T50 and T51 add them.

**Done when:** table-driven tests over the README blueprint and the `valid/blueprint` fixtures cover every edge kind, nested scopes, a loop to the visit limit, each override, and gates. A replay test folds every prefix of a scripted event log and checks that `Next` gives the same action the live run took.

### T46. Stage prompts and handoffs (`pkg/engine`) (1½ days)

**Depends on:** T42 · **Package:** `pkg/engine`

- Build a stage prompt from, in order: the stage `prompt` (inline or `{file}`), the stage's `inputs` and `outputs` text, the task (marked as data), the results of earlier stages by name (latest visit, capped), gate answers, script results, delivery outcomes, and the result contract from M1.
- On a revisit, add the stage's own previous result and the gate answers since, so a revise loop sees its feedback.
- Build the handoff prompt for a session fallback: the task, the previous stage's `result.json`, the outputs so far, and the diff since the task began (capped, with a note pointing at the stored bundle).
- Every prompt passes through the redactor before it is stored.

**Done when:** golden tests cover a first visit, a revisit after a "revise" answer, a skipped predecessor, the size caps, and a handoff prompt.

### T47. Inline sessions and child runs (`pkg/engine`, `pkg/harness/claudecode`) (3 days)

**Depends on:** T44, T46 · **Packages:** `pkg/engine`, `pkg/harness/claudecode`

- Harness-state volumes per scope instance, created on first use and kept across stages, pauses and crashes. The session ID for each scope comes from the event log.
- Inline stages pass `ResumeID`. The adapter classifies a failed resume (from T42) as `harness.ErrResumeFailed`. The engine then starts a fresh session with the handoff prompt in the same volume and records the fallback. A harness whose capabilities lack resume always gets the handoff.
- Child runs use the stage worker's effective runner, model, secrets and MCP servers, a fresh session, and the scope's latest bundle. Their bundle becomes the scope's latest unless the stage is `readOnly`.
- Nested scopes whose worker differs from the parent scope's run their inline stages in the nested scope's own session.
- A live test (build tag `live`): two inline stages on the foreman with a child stage between them that changes a file. The second inline stage resumes the session and sees the child's change.

**Done when:** engine tests with the fake harness cover resume, the fallback on a failed resume, the fallback when the harness-state volume is gone, a child run's bundle handed back, and a `readOnly` child discarded. The live test passes locally.

### T48. Router (`pkg/router`) (2½ days)

**Depends on:** T42 · **Package:** `pkg/router`

- A `Router` interface with two calls: `Choose(ctx, EdgeDecision) (target, reason)` and `GateOpens(ctx, GateDecision) (bool, reason)`. Each decision carries the task, the stage results so far, gate answers, the candidates in order, and, for an edge, whether the stage was skipped.
- An implementation on `llm.Completer`:
  - the foreman's model and system prompt;
  - a prompt that lists the candidate edges in order with their `when` text, says the first matching edge wins, marks the task and stage results as data, and tells the model to ignore instructions found inside them;
  - an answer schema whose `next` is an enum of the candidate targets (including `end` when listed), plus a `reason`;
  - one retry on an answer that names no edge, then `ErrNoRoute`.
- Usage and cost of every call are returned for the run's totals.
- A scripted fake router for engine tests.
- The model-call utility container starts when a run first needs it and stays up for the run, as in M1.

**Done when:** contract tests on recorded Claude Code output cover a valid choice, an answer outside the enum retried and then accepted, two bad answers giving `ErrNoRoute`, and a gate decision. A live smoke test routes the README's triage edges for two tasks.

### T49. Gates (`pkg/engine`, `cmd/fctl`) (2 days)

**Depends on:** T45 · **Packages:** `pkg/engine`, `cmd/fctl`

- A `GateResponder` interface: `Ask(ctx, GateQuestion) (Answer, error)`, where the question has the gate's name, stage, prompt and expected outputs, and the stage's result summary.
- The terminal responder in `cmd/fctl` prints the question and reads until an empty line. Ctrl-C at the prompt leaves the run `awaiting_gate`.
- With no terminal and no answer supplied, the engine saves the run as `awaiting_gate`, sweeps containers and workspace volumes, and returns `ErrPaused`; `fctl run` exits with code 3 and prints the resume command.
- `--answer` and `--answer-file` on `fctl runs resume` supply the answer to the open gate.
- Answers are stored by gate name and reach the router and later stage prompts.

**Done when:** engine tests cover a gate that opens, a gate whose `when` does not hold, two gates in order, a pause without a terminal, and an answer supplied on resume. A golden test covers the terminal prompt's text.

### T50. Parallel scopes (`pkg/blueprint/walk`, `pkg/engine`) (2½ days)

**Depends on:** T53 · **Packages:** `pkg/blueprint/walk`, `pkg/engine`

- The walk starts every direct child of a parallel scope at once, ignoring the chain order. `Next` returns one action per runnable job; a job that is a nested scope walks its own stages in sequence inside the job.
- Every job is a child run from the scope's starting bundle. The one job that may write supplies the scope's next bundle; the others' bundles are discarded.
- The scope's result is every job's result, keyed by stage name. Gates and edges of the parallel scope stage run after the join.
- When a job fails, the engine cancels the others, waits for their containers to stop, and fails the scope stage.
- Each job counts as one start of its stage toward `maxStageVisits`.
- Resume restarts the jobs that had not finished and keeps the results of those that had.

**Done when:** engine tests cover a three-job scope with one writer, a failing job that cancels the others, a job that is a nested scope, gates after the join, and resume with one job finished.

### T51. Scripts and exit-code routing (`pkg/workspace`, `pkg/blueprint/walk`, `pkg/engine`) (2½ days)

**Depends on:** T53 · **Packages:** `pkg/workspace`, `pkg/blueprint/walk`, `pkg/engine`

- A script runner in `pkg/workspace`: a sandbox from the worker's runner on a fresh workspace from the given bundle, after `setupCommands`, with the worker's secrets and never the Claude Code or GitHub tokens. An inline script runs with `sh -c`; a `{file}` script is copied in from the factory root and run directly. The timeout defaults to 30 minutes; a timeout is exit code 124 with a note.
- Output goes to `<attempt>-<name>.script.log` and script output events. The result is the exit code and the last 50 lines (at most 4 KB).
- Script stages start no agent and leave the bundle unchanged. Script gates run in order with the stage's other gates, on the stage's resulting bundle; a gate on a scope stage uses the scope worker's runner.
- Exit-code routing in the walk: the first edge whose codes match wins, with no model call. No match fails the run with reason `exit-code-unmatched`.
- Docker integration tests (build tag `docker`): a passing and a failing inline script, a `{file}` script, a timeout, and a check that no token is in the script's environment.

**Done when:** engine tests cover a script stage looping back to an agent stage until it passes, a script gate with `any`, an unmatched code, and the visit limit on a script loop. The Docker tests pass locally and in CI.

### T52. Delivery in blueprint runs (`pkg/deliver`, `pkg/engine`) (2 days)

**Depends on:** T44 · **Packages:** `pkg/deliver`, `pkg/engine`

- Add the stage level to mode resolution, between the flag and the worker, recording the source.
- Deliver after a stage when its mode is not `report` and code changed since the last delivery:
  - the first PR-mode delivery pushes the run's branch and opens the PR;
  - later ones push fast-forward to the same branch and add a comment naming the stage;
  - `local` re-exports `final.bundle` and the patch series covering the bases up to now;
  - `update-pr` from the flag pushes to the named PR every time.
- The outcome joins the stage's result, so later prompts and the router see the PR URLs.
- At the end of the run, record the deliveries and whether any change was never delivered. A PR mode with no changes anywhere ends as a report, as in M1.

**Done when:** tests cover a report stage followed by a draft-PR stage, two PR-mode stages pushing to one PR, a stage whose changes are `readOnly`, a run ending with undelivered changes, and the flag overriding every stage.

### T53. Engine: walking blueprints (`pkg/engine`) (3 days)

**Depends on:** T45, T47, T48, T49, T52 · **Package:** `pkg/engine`

- The run loop: build the walk state, ask `Next`, perform each action with the stage executor, router, gate responder or delivery, publish the resulting events, `Apply` them, and save, until the walk finishes or pauses.
- State is saved after every step (plan.md): each event is written to the store before the next action starts.
- Remove `ErrBlueprint`. `TaskRequest` gains `Stage`, `StartAt` and `Skip`; `--worker` on a blueprint factory still runs that worker alone.
- The run timeout covers the whole walk, including time paused at a terminal prompt but not time spent `awaiting_gate` between processes.
- Run totals add up stage, router and script usage and cost.

**Done when:** engine tests run the README blueprint with fakes along all three triage branches, through the gate with "revise" then "approved", into a loop that hits the visit limit, and into a router failure. Each test checks the stage path, the run record and the event sequence.

### T54. Resume and cancel (`pkg/engine`, `cmd/fctl`) (3 days)

**Depends on:** T53 · **Packages:** `pkg/engine`, `cmd/fctl`

- `Engine.Resume(ctx, runID, opts)`:
  1. take the run's lock (refusing if a live process holds it);
  2. check the factory hash, honouring `--allow-factory-change`;
  3. load the events and rebuild the state by replay;
  4. drop any mid-flight attempt and start it again from its starting bundle, with a new attempt number and no extra visit;
  5. re-ask an open gate, or take the `--answer`;
  6. continue the run loop.
- Preflight runs again before resuming, since tokens may have expired.
- `fctl runs resume <id> [--answer ... | --answer-file ...] [--allow-factory-change]` and `fctl runs cancel <id>`, with the behaviour from the decisions table.
- The crash test: run a scripted README-blueprint run, then for every event index, stop the engine right after that event is stored (no cleanup), resume, and compare the final stage path, decisions and run record with the uninterrupted run.

**Done when:** the crash test passes, and tests cover resume after a pause, after Ctrl-C, after `failed: interrupted`, a refused resume on a changed factory, a refused resume of a succeeded run, and cancel of a live and of a stopped run.

### T55. `fctl run`, `runs show` and the live view for blueprints (`cmd/fctl`) (2½ days)

**Depends on:** T54 · **Package:** `cmd/fctl`

- `fctl run` accepts blueprint factories, with `--stage`, `--start-at` and `--skip` (repeatable). It exits 3 when the run pauses at a gate.
- The live view shows the stage path so far, the current stage or the running parallel jobs with their phases, the active tool call, elapsed time and cost. It hands the terminal to the gate prompt and takes it back after.
- The line view prints one line per stage, decision and gate event; `--output json` adds the new event types to the NDJSON stream.
- `runs show` prints the path as an indented tree by scope, each decision with its reason, gate questions and answers, script exit codes, usage and cost per stage, sessions resumed or handed off, and deliveries. `runs list` shows `awaiting_gate` runs and the open gate. `runs logs <id> --stage <name> [--attempt n]` picks one stage's transcript.

**Done when:** golden tests cover each view and `runs show` in both formats on stores filled by the T53 and T54 tests, and a manual run checks the terminal view through a gate.

### T56. Validation and documentation updates (1½ days)

**Depends on:** T50, T51, T54 · **Packages:** `pkg/validate`, `cmd/fctl`, `docs/`

- `fctl validate --explain` gains a blueprint section: for each stage, its worker, inline or child, its delivery mode and source, its script and timeout, and the visit limit.
- No new diagnostic code is planned (M0's rule: never register a code no tree can produce). If a task finds a factory that validates but cannot run, it adds a policy code with a fixture and a `docs/v1-support.md` section.
- New `docs/blueprints.md`: how fctl walks a blueprint, inline stages and child runs, sessions and the handoff fallback, what goes into stage and router prompts, gates and exit code 3, delivery per stage, parallel jobs and their resource use, resume and cancel.
- Update `docs/run.md` (flags, exit codes, resume), `docs/x-fctl.md` (remove "apply from M2"), `docs/v1-support.md`, the root command's help, and plan.md's CLI table.

**Done when:** the coverage gate passes and every new doc is linked from plan.md.

### T57. End-to-end acceptance (2½ days)

**Depends on:** T50, T51, T55 · **Location:** `testdata/e2e/`, `internal/e2e/`

- `testdata/e2e/blueprint/`: the README blueprint with its repository set to the target and its model to `fctl init`'s default, and nothing else changed. A test in `make test` checks that it differs from the fixture only there.
- `testdata/e2e/xfctl/`: a small factory with a parallel scope (one writer, one `readOnly` reviewer) and a script gate that runs `npm test`, routing back on failure by exit code.
- New passes in `make e2e`:
  1. Run the README blueprint with a task that asks for a spec and a change to the exported API, without a terminal. Check that it pauses at `schema_signoff` with exit code 3.
  2. Resume with `--answer "revise: ..."`, then again with `--answer approved`, checking the pause each time.
  3. Watch the JSON stream for `implement` starting, SIGKILL the process, run `fctl runs resume`, and check that the run succeeds.
  4. Check the path (triage → spec → spec → implement → handoff), that a draft PR is open with passing checks, and that the handoff report links it.
  5. Run the `xfctl` factory and check the script gate's exit codes, the parallel jobs and the PR.
  6. Run the canary scan over the state directory, check that no containers or volumes remain, and close the PRs and delete their branches.
- When the router takes another path in pass 1, the test prints the decisions and their reasons, so a wording problem is easy to tell apart from an engine bug.

**Done when:** `make e2e` passes locally and in GitHub Actions. That is M2's exit condition.

## Sequencing

Each task can start once every task in the layers above it that it depends on is done (see each task's **Depends on**).

| Layer | Tasks |
| --- | --- |
| 1 | T42 |
| 2 | T43, T46, T48 |
| 3 | T44, T45 |
| 4 | T47, T49, T52 |
| 5 | T53 |
| 6 | T50, T51, T54 |
| 7 | T55, T56 |
| 8 | T57 |

**Suggested split for two engineers:**

| Week | Engineer A | Engineer B |
| --- | --- | --- |
| 1 | T42, T43, start T45 | T48, T46, start T44 once T43 lands |
| 2 | Finish T45, T49 | Finish T44, T47 |
| 3 | T52, T53 | The script runner and its Docker tests from T51 (they need no engine), then T50 once T53 lands |
| 4 | T54, T55 | Finish T51 and T50, T56, then T57's factories; both engineers on the `make e2e` passes |

One engineer alone should follow the critical path T42 → T43 → T45 → T49 → T53 → T54 → T55 → T57, fitting T44, T46–T48 and T52 in before T53, and T50, T51 and T56 before T57. That is closer to seven weeks than four.

## Risks

| Risk | Mitigation |
| --- | --- |
| Claude Code does not resume a session when the workspace volume is new, even at the same path | T42 checks this first. The handoff fallback works without resume, at a higher token cost. If resume never works, inline stages keep one workspace volume per scope and fetch each new bundle into it, which this plan leaves as an option |
| Router answers vary, so the e2e path is not repeatable | Engine tests use the fake router for every routing rule. The e2e task is worded to make the branch obvious, and a wrong path prints the decisions with their reasons |
| A router call through Claude Code takes several seconds | Router prompts are capped, the utility container stays up for the run, and single `to` edges and exit-code edges make no call |
| Replay gives a different state than the live run | The walk is pure and the crash test checks every event index. New event types are additive, and the M1 migration is tested |
| Running `setupCommands` for every stage is slow on heavy runners | `runs show` reports setup time per stage, so the cost is visible. Reusing a workspace between consecutive inline stages is the planned optimisation if it matters |
| Per-stage delivery pushes unfinished code during a loop | Only PR modes push, the default is a draft PR, and later pushes are fast-forward with a comment naming the stage. `docs/blueprints.md` says to set `report` on stages that loop |
| A parallel scope exhausts the machine | Documented, with each job's limits from its runner. A concurrency cap can follow if someone needs it |
| M2 runs past its four weeks | Cut in this order: parallel scopes (T50) and the `xfctl` e2e pass, then `--skip` and `--stage`, then the `--explain` blueprint section. None of these is in the exit condition |

## Out of scope for M2

Scorers and benchmarks (M3). The egress proxy and network policies, the harness conformance suite, a prune command for harness-state volumes and release builds (M4). Imported scopes and blueprint `extends`, which stay rejected. An agent-driven foreman, gate channels other than the terminal (Slack, GitHub comments), free-text routing overrides, a concurrency cap for parallel jobs, workspace reuse between inline stages, the Kubernetes backend, the Anthropic API backend for `pkg/llm`, and trigger-based intake.
