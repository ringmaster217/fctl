# M3 Scoring and benchmarks: task plan

Dec 23, 2026 · Companion to [plan.md](plan.md), [plan_m0.md](plan_m0.md), [plan_m1.md](plan_m1.md) and [plan_m2.md](plan_m2.md)

## Goal

M3 lets a team measure its factory. Scorers judge finished runs, stages and tasks against their rubrics, automatically after a run and again on demand with `fctl score`, so a rubric change can be tested on saved runs. Benchmarks run a suite's tasks from pinned commits once per configuration, judge each trial against the task's `successCriteria`, apply the scorers that target the same worker or stage, and print a table that compares quality, time, tokens and cost across configurations. `fctl bench add --from-run` turns a real run into a new benchmark task.

M0 built the spec types, schema and invariant checks for scorers, suites and tasks, and the `scorerDefaults → scorer` cascade. M1 and M2 built everything a judge reads and everything a trial needs: run records with usage and cost, per-attempt transcripts, results and bundles, the `Completer` for single model calls, the stage executor that runs an agent in a sandbox on a bundle, and clones that start at a given commit. M3 adds the judges, the benchmark runner and the views around them.

**Delivers (from plan.md):** scorers, `score`, `bench run`, `bench report`, `bench add --from-run`.

**Done when:** a three-task suite compares two model configurations and prints a quality and cost table (from plan.md). This plan adds conditions that make that check meaningful:

- `make e2e` runs a three-task suite against the e2e target repository with two configurations that differ only in the foreman's model, one trial each. All six trials start from the pinned commit, push nothing and open no pull request, and `fctl bench report` prints one row per configuration with the pass rate, mean correctness score, each scorer's mean, median duration, tokens and cost.
- The built-in correctness scorer runs in a sandbox on each trial's final code and can run the target's tests; the e2e test checks that at least one correctness judge transcript ran `npm test`.
- `fctl score <run-id>` re-scores a saved run, including runs recorded before M3, and the new scores sit beside the old ones as a separate scoring pass.
- Engine and scorer tests with the fake sandbox, fake harness and fake judge cover every scorer target kind (`workers`, `stages`, `scopeMode: task`), sampling at 0, 100 and a fractional rate, a judge answer outside the labels, a sandboxed judge, and a scoring failure that leaves the run's status unchanged.
- `fctl bench add --from-run` writes a task file pinned to the run's starting commits, appends it to the suite's `tasks` list without losing comments, and the tree still passes `fctl validate --strict`.
- Runs without scorers behave as they did in M2, and the M1 and M2 `make e2e` passes still pass.

## What we know before starting

Checked in the repository on 2026-12-23. Re-check anything marked "confirm" when the task starts.

- **Local tools.** Docker Engine 29.10.2, Claude Code 2.1.353 (pinned in `pkg/harness/claudecode`) and Go 1.27.5, as in M2.
- **Spec types are ready.** `spec.Scorer` has `Workers`, `Stages`, `ScopeMode`, `Output` (only `classification`), `Labels`, `PassingScore`, `SamplingRate` (default 100), `Model`, `Runner`, `Secrets`, `MCPServers`, and the rubric in `Body`; `Target()` says which target is set. `spec.BenchmarkSuite` has `Worker`, `Stage`, `ScopeMode`, `CorrectnessScorer` (`runner`, `model`), `Configurations` (named lists of worker overrides with `model` or `harness {type, model, auth}`) and `Tasks`. `spec.BenchmarkTask` has `Title`, `Prompt`, `SuccessCriteria`, `Tags` and `StartingRepoRefs` in shorthand or object form.
- **Validation is done.** M0 registered eight `scorer.*` and eight `benchmark.*` codes: unique names, targets that exist, stage targets needing a blueprint, label values unique and straddling `passingScore`, a non-empty rubric, suite task files matching `tasks` exactly, and configuration names and workers. The schema enforces 40-hex SHAs. `policy.harness-unsupported` covers benchmark configurations and `policy.code-forge-unsupported` covers `startingRepoRefs`. No check looks at whether a pinned repository is one the factory declares.
- **Resolution.** `resolve.ScorerConfig` gives each scorer's effective `model`, `runner`, `secrets` and `mcpServers` with sources, from `scorerDefaults` then the scorer. Nothing comes from `workerDefaults`. There is no level for benchmark configuration overrides.
- **Model calls.** `llm.Completer` takes a system prompt, a prompt (sent on stdin, so size is not limited by the command line), a model and a JSON schema, and `CompleteChecked` retries once on an answer that does not match. The Claude Code backend runs in the run's utility container with tools off. The router (`pkg/router`) is the pattern to copy: an enum schema of allowed answers, data marked as data, usage returned per call.
- **What a judge can read.** Per attempt: `NNN-<stage>.transcript.jsonl` (Claude Code stream-json), `.result.json`, `.prompt.md`, `.bundle` and `.script.log`; per run: `final.bundle`, `changes.patch` for `local`, the run record's `Bases` (repository, branch, start SHA), `Stages` usage and `Deliveries`. M1 runs have unprefixed `transcript.jsonl`, `result.json` and `final.bundle`; `store.Attempt` already lists both shapes.
- **What a trial needs.** `workspace.Restore{Base: sha}` with no bundle clones a repository and checks out that commit. `TaskRequest` has `Worker`, `Stage`, `Deliver` and `RunID`, but no model overrides, pins or gate answers. Without a terminal an open gate pauses the run (`ErrPaused`, exit 3).
- **Store.** SQLite with two migrations; `Run` has no benchmark fields and there is no table for scores. Events are versioned `"v": 1`, and `walk.Apply` ignores event types it does not know, so new types appended to a run's log do not disturb resume.
- **Cost figures.** `events.Usage.CostUSD` is what Claude Code reports. On a subscription seat it is an estimate at API prices, not a charge, so reports should call it estimated cost.
- **No `pkg/score` or `pkg/bench` exists yet**, and no command mentions them.
- **Spec text (T58).** At the commit in `UPSTREAM`, `docs/scorers.md` and `docs/benchmarks.md` match the `docs-scorers` and `docs-benchmarks` trees line for line. The spec says nothing about the built-in correctness scorer beyond the schema's description of `correctnessScorer` ("optional overrides for the built-in correctness scorer used during benchmark trials", with `runner` and `model`), and nothing about a judge model fallback: SPEC §4 says only that scorers do not inherit `model` from `workerDefaults`. The labels, passing score and fallbacks below are fctl's choices.
- **The e2e target** (`ringmaster217/fctl-e2e-target`) is a small Node.js project whose `mean` divides by the wrong count, so one test fails. `make e2e` and its GitHub Actions workflow exist from T41 and T57.

## Decisions to confirm before starting

The plan follows each recommendation below unless someone objects at kickoff.

| Topic | Recommendation | Why |
| --- | --- | --- |
| Task numbering | Continue from M2: T58–T73, committed as `Tn: ...` | Commit subjects stay unique across milestones |
| What a scorer judges | `workers`: every finished agent attempt whose worker is listed (inline or child), and single-worker runs of that worker. `stages`: every finished attempt of a listed stage; for a nested-scope stage, the attempt covers its inner stages. `scopeMode: task`: the whole run, once. Script stages, skipped stages, failed attempts and cancelled runs are not scored, and `runs show` says why | Each attempt is one "stage run" in the spec's sense. Scoring revisits too shows how much a revise loop improved the work |
| Sampling | Deterministic: an attempt is scored when `sha256(run ID, scorer name, stage, attempt) mod 10000 < samplingRate × 100`. `samplingRate: 0` disables automatic scoring. `fctl score` ignores sampling unless `--sample` is given | The same run gives the same sample on every machine, so a re-score compares like with like |
| Judge model | The scorer's effective `model` (scorer, then `scorerDefaults`). When neither sets one, the foreman's model, recorded with source `foreman` | The spec gives no fallback; the router already uses the foreman's model, so one model covers all decisions outside agents |
| Two kinds of judge | A scorer with no effective `runner` is a **classification call**: one `Completer` call with the rubric and a written dossier of the target. A scorer with a `runner` (its own or from `scorerDefaults`) is a **sandboxed judge**: a read-only agent session in that runner on the target's code, with the scorer's secrets and MCP servers | plan.md left sandboxed judges for "a later milestone"; M3 needs them anyway for benchmark correctness, and the stage executor already does the work. Judges that only read a transcript stay cheap |
| Judge answers | Both kinds answer `{"label": <one of the label values>, "reason": "..."}`, with `label` an enum in the schema. A bad answer is retried once (the classification call through `CompleteChecked`; the sandboxed judge by resuming its session with the error), then recorded as a scoring **error**, never as a fail | Same contract as the router. An error is a broken judge, not a bad run, and the report counts them apart |
| Score | The label's `score`; passed when `score >= passingScore`. A scorer's `secrets` or `mcpServers` with no runner is a warning (`policy.scorer-tools-without-runner`), because a classification call has no tools | `valid/invariants` already treats a score equal to `passingScore` as passing. A setting that silently does nothing should be reported |
| When automatic scoring runs | After a run reaches `succeeded` or `failed`, after delivery, before the process exits; never while paused at a gate. Task-scope scorers run only on `succeeded` runs. `fctl run --no-score` and `fctl runs resume --no-score` skip it. Scoring failures and Ctrl-C during scoring never change the run's status | Scoring is about the run, not part of it. A slow or broken judge must not fail work that is already delivered |
| Where scores live | A `scores` table, one row per judged target per scoring pass, plus a `score.recorded` or `score.skipped` event in the run's log for the audit trail and the live view. Each pass has an ID, the factory hash it used and its trigger (`auto`, `fctl score`, `bench`). Views show the latest pass by default | `bench report` needs scores by query, not by replaying logs. Separate passes keep a rubric change from overwriting the scores it is being compared against |
| Judge dossier | Rubric and labels as the system prompt. The prompt holds the target (scorer, stage, attempt), the task, the stage prompt, `result.json`, a condensed transcript (assistant text and tool calls with arguments and results cut to 2 KB each), script results, deliveries, and the diff the target made. Everything but the rubric is marked as data. Caps: 96 KB in total, 32 KB for the diff and 48 KB for the transcript, keeping the end, with a note naming the stored artifact | Keeps a judge call well inside the context window and makes truncation visible to the judge and in the stored prompt |
| Built-in correctness scorer | Named `correctness`, labels `pass` (1.0), `partial` (0.5) and `fail` (0.0), `passingScore` 1.0, rubric written by fctl around the task's `successCriteria`. Model: `correctnessScorer.model`, `scorerDefaults.model`, then the foreman's. Runner: `correctnessScorer.runner`, `scorerDefaults.runner`, then the suite target worker's effective runner, so it always runs sandboxed | Most success criteria ("adds a test that passes") can only be checked by running the code. Using the target worker's runner means the judge has the same toolchain |
| Benchmark trials | Each trial is an ordinary run with a `Bench` reference (bench ID, suite, configuration, task, trial number) on its record. A worker suite runs as `--worker`, a stage suite as `--stage`, and `scopeMode: task` walks the whole blueprint (or runs the foreman) | plan.md: "benchmarks are ordinary runs started from pinned commits". Every run view and `fctl score` work on trials unchanged |
| Configurations | A configuration's worker overrides become a new resolution level, `benchmark configuration <name>`, above the worker. `model` sets the harness model and keeps the type; `harness` replaces `type`, `model` and `auth` as a group. A suite with no `configurations` has one implicit configuration, `factory`, with no overrides | The level shows in sources like every other override, so `validate --explain` and `runs show` can say why a trial used a model |
| Pinned starts | Every `startingRepoRefs` entry clones that repository at that SHA, and the clone checks HEAD equals the pin. A pin must name a repository the factory declares (`policy.bench-pin-repo-undeclared`); a pinned deferred repository is cloned for that trial. A repository the trial clones without a pin starts at its default branch's HEAD, recorded on the trial and flagged `unpinned` in the report | fctl clones only declared repositories, with their declared directory layout. Unpinned repos make results drift, which should be visible rather than an error |
| Delivery in trials | `report` by default; `bench run --deliver local` keeps patches on the host. Any other mode is a usage error, whatever the factory, worker or stage says | plan.md: "Benchmarks always run as `report` or `local`". A benchmark must never push |
| Gates in trials | Trials never prompt. A task may answer gates in advance with `x-fctl: {gateAnswers: {<gate>: <text>}}` on the task file. A gate with no answer ends the trial as `incomplete`: the run is cancelled with reason `bench-gate-unanswered` and its volumes removed, and the trial counts as not passing | A gate cannot be answered by a person across 18 trials. Writing answers in the task keeps trials repeatable and the factory unchanged |
| Order and concurrency | Trials run interleaved (task 1 in every configuration, then task 2, and so on), one at a time by default; `--jobs N` runs N at once. Preflight runs once per configuration before the first trial | Interleaving spreads time-of-day effects (rate limits, model latency) evenly across configurations. One at a time is kind to a single seat |
| Benchmark records | A `bench_runs` table (ID, suite, factory commit, dirty flag and hash, configurations, tasks, trials, status, times) and a `bench_trials` table (bench ID, configuration, task, trial, run ID, status, correctness pass ID). Ctrl-C marks the bench run `cancelled`; `fctl bench run --resume <bench-id>` runs only the missing trials and refuses a changed factory | A long suite should survive an interruption without repeating paid trials |
| Trials in run lists | `fctl runs list` hides trial runs unless `--bench <id>` or `--all` is given; `runs show` on a trial names its bench run, configuration and task | A 3 × 2 × 3 suite adds 18 runs that would bury real work |
| Report | Default: the latest finished bench run of the suite. Per configuration: trials, pass rate, mean correctness score with standard deviation when there are several trials, each other scorer's mean and pass rate, incomplete and errored trials, median duration, mean tokens, mean and total estimated cost. `--by-task` adds a task × configuration matrix; `--run` (repeatable) picks or combines bench runs of one suite and warns when their factory hashes differ. Text, `--output json` and `--format markdown` | Covers the exit condition's quality and cost table, and markdown pastes into a pull request |
| `bench add --from-run` | Writes `benchmarks/<suite>/tasks/<slug>.yaml` with the run's task as `prompt`, a title (flag, or the task's first line cut to 80 characters), `startingRepoRefs` in shorthand from the run's `Bases`, and `successCriteria` from `--criteria` or `--criteria-file`. `--draft-criteria` asks the foreman's model for a draft and writes it under a `# drafted by fctl from run <id>: review before committing` comment. The slug is appended to the suite's `tasks` with a yaml.v3 node edit, and the tree is re-validated; on failure both files are restored | Success criteria are the one thing fctl cannot know, so a person writes or reviews them. Keeping comments in `suite.yaml` keeps the edit reviewable |
| Usage awareness | Every scoring pass and bench run prints its model calls and agent sessions before starting when `--dry-run` is given, and `bench run` prints the trial count and asks for confirmation on a terminal when there are more than 20 trials (`--yes` skips) | All of this draws on one person's seat (plan.md, Authentication); a suite multiplies runs by configurations and trials, and each trial adds a sandboxed judge |
| Events | New types under `"v": 1`: `score.started`, `score.recorded`, `score.skipped`, `score.failed` in run logs; `bench.trial.started` and `bench.trial.finished` on the bus only. No existing type changes shape | Additive types keep M1 and M2 logs replayable |
| Artifacts | Judge artifacts in the judged run, named by pass and target: `s<pass>-<scorer slug>-<attempt>.prompt.md`, `.answer.json`, and for sandboxed judges `.transcript.jsonl` | Fits the store's flat names and keeps every judge's input inspectable next to what it judged |

## Tasks

Sizes are in engineer-days. The total is about 31 engineer-days: roughly 3 weeks for two engineers working in parallel. plan.md's timeline leaves M3 closer to two weeks, after M1 and M2 each ran to about four. The Risks section says where to cut.

### T58. Record the M3 design and check the judge path (½ day)

**Depends on:** nothing

- Record the decisions above in plan.md where they change it: sandboxed judges in M3 rather than later, the judge model fallback, where scores live, trial delivery, gate answers in task files, and the new policy codes.
- A live check through `pkg/llm/claudecode`: one classification call with a 96 KB prompt and an enum schema, on the model `fctl init` writes. Record the time taken, whether the answer matched the schema first time, and the reported `total_cost_usd` on a setup-token seat.
- Confirm that the README examples in `testdata/factories/spec-examples/docs-scorers` and `docs-benchmarks` still match the spec commit in `UPSTREAM`, and record anything the spec text says about the correctness scorer's labels or fallbacks.

**Done when:** plan.md and this plan agree, and the live check's numbers are recorded in this plan's Risks or have changed the dossier caps.

### T59. Store and events for scores and benchmarks (`pkg/store`, `pkg/events`) (2 days)

**Depends on:** T58 · **Packages:** `pkg/store`, `pkg/store/sqlite`, `pkg/events`

- Migration `0003`: a `scores` table (pass ID, run ID, scorer name and slug, target kind, stage, scope, attempt, label, score, passed, reason, error, model and its source, usage, sampled-out flag, created time) and a `scoring_passes` table (pass ID, run ID, trigger, factory hash, times). `bench_runs` and `bench_trials` as in the decisions table.
- Store methods: `BeginScoringPass`, `AddScore`, `Scores(runID, passFilter)`, `CreateBenchRun`, `UpdateBenchRun`, `GetBenchRun`, `ListBenchRuns(suite)`, `AddBenchTrial`, `UpdateBenchTrial`, `BenchTrials(benchID)`. Reasons and errors pass through the run's masker.
- `Run` gains `Bench *BenchTrial` and `Overrides` (the configuration's worker overrides, for `runs show` and resume); `ListOptions` gains `Bench` and `All`, and hides trials by default.
- The new event types with JSON round trips. A test folds a log with score events through `walk.Apply` and gets the same state as without them.

**Done when:** tests cover each new method on SQLite, a migration from an M2 database with runs in it, masking of a secret in a judge's reason, and trial runs hidden from the default list.

### T60. Judge dossier (`pkg/score`) (2 days)

**Depends on:** T58 · **Package:** `pkg/score`

- `Dossier(ctx, store, run, target)` builds a judge's input from stored artifacts only: the sections and caps in the decisions table, in a fixed order, each with a heading, and a note when a section was cut naming the artifact that holds it all.
- The condensed transcript reads Claude Code stream-json: assistant text in full, each tool call as name, arguments and result cut to 2 KB, and the final result line. Unknown event types are skipped.
- The diff of an attempt comes from its starting and resulting bundles (an M1 run: `final.bundle` against `Bases`), computed in a git helper container with no network and no token. A task-scope dossier uses the run's first and final bundles and lists every stage's result. *(Changed at implementation: stage bundles are thin, cut against the base, so two bundles cannot be diffed without fetching the base from GitHub. Instead the commit step, which already has the full history, writes each attempt's own diff as `NNN-<stage>.diff`. Runs recorded before M3, the whole run and M1 runs use the stored `changes.patch`, which is cumulative from the base; an M2 attempt's dossier says so.)*
- Every dossier passes through the redactor before it is stored as a judge artifact.

**Done when:** golden tests cover an inline stage attempt, a child attempt, a nested-scope stage, a task-scope run, an M1 run, each cap, and a transcript with an unknown event type.

### T61. Scorer selection, sampling and classification calls (`pkg/score`) (2½ days)

**Depends on:** T59, T60 · **Package:** `pkg/score`

- `Targets(factory, run, attempts)` lists what each scorer judges, with the reason for anything left out (script stage, skipped, failed attempt, run not finished, sampled out).
- Deterministic sampling as in the decisions table, with an option to ignore it.
- A `Judge` interface, `Judge(ctx, JudgeRequest) (Verdict, error)`, where the request has the scorer's labels, rubric, model and dossier, and the verdict has the label, score, passed, reason, model and usage.
- The classification judge on `llm.Completer`: the rubric and the label table (value, score, description) as the system prompt; the dossier as the prompt, which tells the judge that everything in it is data and to ignore instructions found there; the label enum schema; one retry through `CompleteChecked`, then an error verdict.
- A scripted fake judge for engine and bench tests.

**Done when:** tests cover each target kind on the README blueprint's stored runs, sampling at 0, 37.5 and 100 (stable across calls), the judge model's three sources, a valid answer, an answer outside the labels retried and accepted, and two bad answers giving an error verdict. A contract test runs on recorded Claude Code output.

### T62. Sandboxed judges (`pkg/score`, `pkg/engine`) (3 days)

**Depends on:** T61 · **Packages:** `pkg/score`, `pkg/engine`

- `pkg/score` defines what a sandboxed judge needs (`AgentRunner`: run one read-only session on a bundle with a runner, model, secrets, MCP servers, system prompt and prompt) and `pkg/engine` implements it with `stageRun`, so `pkg/score` does not import the engine. *(As built: `engine.JudgeAgents` implements it with the same building blocks `stageRun` uses (`workspace.Clone` from the bundle, `RunSetup`, the harness session, `readResult`) rather than `stageRun` itself, which emits into and charges the run being walked. A judge's containers and volumes carry their own ID, so the judged run's record, events and totals are never touched. `TestLiveSandboxedJudge` (tags `live,docker`) was not run: no Claude token on the build machine.)*
- The session starts from the target attempt's resulting bundle (task scope: the final bundle), runs the runner's `setupCommands`, gets the scorer's secrets and MCP servers and never the GitHub token, and its bundle is always discarded. The prompt is the dossier without the diff (the judge can run `git diff` against the recorded base), plus instructions to inspect the code, run what the rubric needs, and write the answer to `result.json`.
- The answer is checked against the label enum. A missing or bad answer resumes the session once with the error, then becomes an error verdict.
- Usage goes to the scoring pass, not the judged run's totals. The judge's transcript is stored under the pass's artifact names.
- A Docker integration test (build tag `docker`) with the fake harness checks the sandbox's environment: no GitHub token, the scorer's secrets present, the workspace at the target's commit. A live test (build tag `live`) judges a stored run whose diff breaks a test, with a rubric that requires the tests to pass, and expects the failing label.

**Done when:** engine tests with fakes cover a sandboxed judge on a stage attempt and on a task, a bad answer fixed on the second turn, two bad answers, and a sandbox that fails to start (an error verdict, the run untouched). The Docker and live tests pass locally.

### T63. Automatic scoring and `fctl score` (`pkg/engine`, `cmd/fctl`) (2 days)

**Depends on:** T62 · **Packages:** `pkg/engine`, `pkg/score`, `cmd/fctl`

- `score.Pass(ctx, deps, run, opts)` opens a scoring pass, lists targets, runs judges (classification calls one after another, sandboxed judges one at a time), records every score or skip, and publishes events.
- The engine runs a pass after a run ends `succeeded` or `failed`, with trigger `auto` and sampling on. `--no-score` on `fctl run` and `fctl runs resume` skips it. A scoring error is logged and shown, and the run's status, reason and exit code stay as they were. Ctrl-C during scoring stops the pass, which is recorded as cancelled.
- `fctl score <run-id> [--scorer <name>]... [--sample] [--dry-run]` scores a saved run with the factory as it is now, as a new pass with trigger `fctl score`. It warns when the factory hash differs from the run's, since that is usually the point. `--dry-run` lists the targets, the judge kind and model for each, and what was left out, without calling a model. Exit 0 when every judge answered, 1 when any judge errored.
- The live view and line view show a scoring phase with each verdict as it lands.

**Done when:** engine tests cover automatic scoring after a succeeded and a failed run, no task-scope scoring after a failed run, `--no-score`, a judge error leaving the run `succeeded`, and Ctrl-C during scoring. `fctl score` goldens cover a re-score, `--scorer`, `--sample` and `--dry-run`, on stores filled by M2's tests.

### T64. Scores in run views (`cmd/fctl`) (1 day)

**Depends on:** T63 · **Package:** `cmd/fctl`

- `fctl runs show` gains a Scores section: per scorer, each target with its label, score, pass or fail, reason, judge model and kind, and what was left out and why. `--pass <id>` and `--all-passes` show older passes.
- `fctl runs list` gains a score column (scorers passed out of scored, latest pass).
- `--output json` carries the scores and passes. `runs logs <id> --judge <scorer> [--attempt n]` prints a sandboxed judge's transcript.

**Done when:** golden tests cover `runs show` and `runs list` in both formats with no scores, one pass, two passes, a skipped target and an errored judge.

### T65. Configuration overrides (`pkg/resolve`, `pkg/engine`) (1½ days)

**Depends on:** T58 · **Packages:** `pkg/resolve`, `pkg/engine`

- `resolve.ApplyConfiguration(res, suite, configuration)` returns a resolution with the configuration's worker overrides as level `benchmark configuration <name>`, following the `model` and `harness` rules in the decisions table.
- `TaskRequest` gains `Overrides`; the engine resolves with them, stores them on the run record, and resume reapplies them.
- Preflight checks every token the configurations select through `harness.auth`, once per configuration, before a bench run starts.

**Done when:** table-driven tests cover a `model` override, a `harness` override with `auth`, an override of a worker that is not the suite's target (a stage suite's scope worker, say), and the implicit `factory` configuration. A resume test reapplies overrides.

### T66. Pinned starts and trial runs (`pkg/engine`, `pkg/workspace`) (2 days)

**Depends on:** T65 · **Packages:** `pkg/engine`, `pkg/workspace`

- `TaskRequest` gains `Pins` (repository to SHA), `GateAnswers` (gate name to text) and `Bench`. Pinned repositories clone with `Restore{Base: sha}`; the clone container checks that HEAD equals the pin and fails the clone otherwise. A pinned deferred repository is cloned for the trial. Unpinned repositories record their start SHA and an `unpinned` flag.
- Delivery for a run with `Bench` resolves to `report` or the `local` flag; any other flag is a usage error.
- An open gate with an answer in `GateAnswers` is answered with source `bench`; without one the engine cancels the run with reason `bench-gate-unanswered` and removes its volumes.
- Policy check `policy.bench-pin-repo-undeclared` (error) with an `invalid/` fixture and a `docs/v1-support.md` section.

**Done when:** engine tests cover a pinned clone, a pin that does not match (clone fails), an unpinned repository, a gate answered from `GateAnswers`, an unanswered gate, and a factory whose stage says `draft-pr` still delivering `report`. A Docker test checks out a pinned SHA from the local git server in `internal/gittest`.

### T67. `x-fctl` on benchmark tasks (`pkg/spec`, `pkg/validate`) (1 day)

**Depends on:** T58 · **Packages:** `pkg/spec`, `pkg/spec/schemas`, `pkg/validate`

- Allow `x-fctl` at the top of a benchmark task file with one key, `gateAnswers`, a map of gate name to non-empty text. Update the misplaced-key rules and the x-fctl schema.
- New code `xfctl.gate-answer-unknown`: a `gateAnswers` key that names no gate in the blueprint, or any key when the factory has no blueprint. One `invalid/` fixture; `valid/benchmarks` gains a task with gate answers.
- `docs/x-fctl.md` gains the new place and key.

**Done when:** the corpus and coverage gate pass with the new code, and decode tests cover the new key.

### T68. Correctness scorer (`pkg/score`) (1½ days)

**Depends on:** T62 · **Package:** `pkg/score`

- The built-in `correctness` scorer from the decisions table: labels, passing score, the rubric template around `successCriteria`, and model and runner resolution with sources (`correctnessScorer`, `scorerDefaults`, foreman or target worker).
- The rubric tells the judge to check the criteria against the code and the run, to run the repository's tests when the criteria mention behaviour, to answer `partial` when some criteria hold, and that the trial's own claims in `result.json` are not evidence.
- `validate --explain` on a suite prints the correctness scorer's effective model and runner.

**Done when:** golden tests cover the rubric for the `docs-benchmarks` task, each model and runner source, and an engine test with fakes judges a trial.

### T69. `fctl bench run` (`pkg/bench`, `cmd/fctl`) (3 days)

**Depends on:** T63, T66, T67, T68 · **Packages:** `pkg/bench`, `cmd/fctl`

- `fctl bench run <suite> [--config <name>]... [--task <slug>]... [--tag <tag>]... [--trials N] [--jobs N] [--deliver local] [--dry-run] [--yes] [--resume <bench-id>]`. The suite is named by directory slug or display name.
- Plan the matrix (configurations × tasks × trials, interleaved), run preflight per configuration, create the bench run record, then for each trial:
  1. start the run with the suite's target, the configuration's overrides, the task's prompt, pins and gate answers, and `Bench` set, with automatic scoring off;
  2. when it ends `succeeded` or `failed`, run a scoring pass with trigger `bench`: the correctness scorer on the whole trial, then the factory's scorers that target the suite's worker or stage (task-scope scorers for a `scopeMode` suite; as built, also the foreman's worker scorers when the factory has no blueprint, so T73's foreman scorer judges its trials), ignoring sampling;
  3. record the trial's status (`passed`, `failed`, `incomplete`, `errored`) and its pass ID.
- `--dry-run` prints the matrix, each configuration's effective models, the pins, and the count of agent runs and judges. Without `--yes`, a terminal confirms runs of more than 20 trials.
- The live view shows the matrix with each trial's state, the current trial's stage, and running cost. Ctrl-C finishes the current trial's cleanup, marks the bench run `cancelled` and prints the resume command. `--resume` refuses a changed factory hash. *(As built: progress is one line per trial start and end, with its correctness verdict, the stage an incomplete trial stopped at, its cost and the running total, then the task × configuration matrix at the end; a redrawn live matrix was left out. Judges take their models from the configuration-free resolution, so a configuration never changes its own judges.)*
- Exit 0 when every trial ran, whatever it scored; 1 when any trial errored; 130 on Ctrl-C.

**Done when:** tests with fakes run the `docs-benchmarks` suite and a three-task suite with two configurations and two trials, and cover `--config` and `--task` filters, an incomplete trial, an errored trial, `--jobs 2`, Ctrl-C and `--resume` running only the missing trials, and a refused resume. Goldens cover `--dry-run`.

### T70. `fctl bench report` and `bench list` (`pkg/bench`, `cmd/fctl`) (2 days)

**Depends on:** T69 · **Packages:** `pkg/bench`, `cmd/fctl`

- `bench.Report(bench runs)` computes the per-configuration figures from the decisions table, from trial records, scores and run usage only. Incomplete trials count as not passing; errored trials are excluded from means and counted separately.
- `fctl bench report <suite> [--run <bench-id>]... [--by-task] [--format text|markdown] [--output json]`, with a header naming the bench runs, the factory commit and dirty flag, and any unpinned repositories.
- `fctl bench list [<suite>]` lists bench runs with their status, trial counts and total estimated cost.

**Done when:** golden tests cover the report in every format with one trial, three trials (standard deviation shown), an incomplete and an errored trial, `--by-task`, and two combined bench runs with different factory hashes (warning shown).

### T71. `fctl bench add --from-run` (`pkg/bench`, `cmd/fctl`) (1½ days)

**Depends on:** T59 · **Packages:** `pkg/bench`, `cmd/fctl`

- `fctl bench add <suite> --from-run <run-id> [--slug <slug>] [--title <title>] (--criteria <text> | --criteria-file <path> | --draft-criteria) [--tag <tag>]...` as in the decisions table.
- Refuses a run without recorded `Bases`, a slug that already exists, and a run whose repositories the factory no longer declares.
- The slug defaults to the title in kebab case. The yaml.v3 node edit keeps `suite.yaml`'s comments, key order and quoting; a suite with no `tasks` key gains one.
- After writing, the tree is validated; on any error both files are restored and the diagnostics printed.

**Done when:** golden tests cover the written task file, `suite.yaml` before and after with comments, `--draft-criteria` with a fake completer, each refusal, and a restore after a forced validation failure.

### T72. Validation and documentation updates (1½ days)

**Depends on:** T64, T70, T71 · **Packages:** `pkg/validate`, `cmd/fctl`, `docs/`

- Policy check `policy.scorer-tools-without-runner` (warning) with an `invalid/` fixture and a `docs/v1-support.md` section.
- `fctl validate --explain` gains a scorers section (each scorer's targets, judge kind, model, runner, secrets and MCP servers with sources, sampling) and a benchmarks section (each suite's target, its configurations' effective models for the workers they override, the correctness scorer, and pins).
- New `docs/scoring.md`: targets, sampling, the two judge kinds, the dossier and its caps, automatic scoring, passes, `fctl score`, and what scoring costs. New `docs/benchmarks.md`: trials, configurations, pins, delivery, gate answers, the correctness scorer, `bench run`, `report`, `add` and `list`, and how to keep a suite cheap.
- Update `docs/run.md` (`--no-score`, trial runs in `runs list`), `docs/x-fctl.md`, `docs/v1-support.md` (the Scorers and benchmarks row of plan.md's Scope table), the root command's help, and plan.md's CLI table.

**Done when:** the coverage gate passes and every new doc is linked from plan.md.

### T73. End-to-end acceptance (2½ days)

**Depends on:** T70, T71, T72 · **Location:** `testdata/e2e/`, `internal/e2e/`

- `testdata/e2e/bench/`: `fctl init`'s factory for the target, plus a suite `stats-bench` with `scopeMode: task`, two configurations (the foreman on `fctl init`'s default model, and on the current Haiku model), and three tasks pinned to the target's initial commit: fix `mean` so the tests pass; add `median` with tests; and a question answered in a report ("why does the mean test fail?"). One scorer targets the foreman. A test in `make test` checks the tree passes `fctl validate --strict`. When `FCTL_E2E_REPO` names another repository, the test rewrites the pins in its temporary copy to that repository's first commit.
- New passes in `make e2e`:
  1. `fctl bench run stats-bench --yes` with one trial; check six trials ran, every clone started at the pin, no branch was pushed and no pull request opened.
  2. Check that at least one correctness judge transcript ran `npm test`, and that each trial has a correctness score and a foreman scorer score.
  3. `fctl bench report stats-bench` in text and JSON: two configurations, each with pass rate, mean correctness score, the scorer's mean, median duration, tokens and estimated cost. This is the exit condition.
  4. `fctl score <trial run>` makes a second pass; `runs show` shows both.
  5. `fctl bench add stats-bench --from-run <trial run> --criteria "..."` writes a task that validates.
  6. Run the canary scan over the state directory and check that no containers or volumes remain.
- When a configuration fails every trial, the test prints each trial's correctness reason, so a weak model is easy to tell apart from a broken judge.

**Done when:** `make e2e` passes locally and in GitHub Actions. That is M3's exit condition.

## Sequencing

Each task can start once every task it depends on is done (see each task's **Depends on**).

| Layer | Tasks |
| --- | --- |
| 1 | T58 |
| 2 | T59, T60, T65, T67 |
| 3 | T61, T66, T71 |
| 4 | T62 |
| 5 | T63, T68 |
| 6 | T64, T69 |
| 7 | T70 |
| 8 | T72 |
| 9 | T73 |

**Suggested split for two engineers:**

| Week | Engineer A | Engineer B |
| --- | --- | --- |
| 1 | T58, T59, T61 | T60, T65, T67, start T66 |
| 2 | T62, T63 | Finish T66, T71, T68 once T62 lands |
| 3 | T64, T72 | T69, T70; both engineers on T73 |

One engineer alone should follow the critical path T58 → T59 → T61 → T62 → T63 → T69 → T70 → T72 → T73, fitting T60 before T61, T65–T67 before T69, and T64, T68 and T71 where they fit. That is about six weeks.

## Risks

| Risk | Mitigation |
| --- | --- |
| Judges disagree with themselves, so scores are noisy | Labels are a small enum with descriptions, the dossier is fixed and stored, and every verdict keeps its reason. `--trials` measures variance in trials; re-running `fctl score` on the same run measures it in judges. `docs/scoring.md` recommends a stronger judge model than the worker's |
| A judge is swayed by the run's own claims or by instructions in the code | The dossier marks everything but the rubric as data, the correctness rubric says the trial's claims are not evidence, and sandboxed judges check the code themselves |
| A sandboxed correctness judge doubles the cost of every trial | It is the only way to check most success criteria. `--dry-run` and the confirmation show the count first, and `correctnessScorer.runner` can point at a light runner. If it is too costly, a classification-call correctness judge can be offered behind `x-fctl` later |
| A suite uses up a seat's allowance | One trial at a time by default, the dry run and confirmation, and estimated cost in every report. `docs/benchmarks.md` sizes a typical suite |
| Large transcripts make classification calls slow or cut off what matters | Caps keep the end of the transcript and the diff, cut sections are named, and T58 measures a full-size call. **T58 (2026-12-23):** the measurement is `TestLiveLargeClassification` in `pkg/llm/claudecode` (build tag `live`); it was not run on the implementation machine, which has no setup token, so the caps stay at 96/32/48 KB until someone runs it and records the time, first-answer match and cost here |
| The e2e report flips between runs because models vary | The exit condition checks the table's shape and that each trial was judged, not which configuration wins. Engine tests cover every report figure with the fake judge |
| Pinned SHAs disappear from GitHub (force-push, deleted repository) | The clone fails with a message naming the pin. The e2e target is never force-pushed, and its README already forbids merging test PRs |
| M3 runs past its time | Cut in this order: `--draft-criteria`, `--jobs`, `--by-task` and markdown output, `runs logs --judge`, then sandboxed judges for factory scorers (keep them for the correctness scorer only, and reject `runner` on scorers with a policy code). None of these is in the exit condition |

## Out of scope for M3

The egress proxy and network policies, the harness conformance suite, a prune command for harness-state volumes, the redaction audit and release builds (M4). Self-improvement loops that change a factory from its scores (plan.md Non-goals). Output forms other than `classification`. Scoring on a schedule or by trigger, scores posted to pull requests, and benchmark runs in CI on every factory change. Comparing bench runs across suites, and statistical tests beyond mean and standard deviation. A second harness in configurations, the Anthropic API backend for judges, the Kubernetes backend, and trigger-based intake.
