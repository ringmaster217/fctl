# M1 Single-worker runs: task plan

Dec 21, 2026 · Companion to [plan.md](plan.md) and [plan_m0.md](plan_m0.md)

## Goal

M1 turns `fctl` from a validator into a runner. A person types a task at the terminal, `fctl` starts the foreman in a local Docker sandbox with the target repository cloned in, Claude Code does the work, and `fctl` delivers the result: a pull request, a patch or a written report. Every run is recorded and can be inspected afterwards.

M1 runs one worker per task. It does not walk blueprints, route between stages, ask gate questions or resume runs; those are M2. M1 builds the parts M2 stands on: the sandbox, the harness interface, the run store, the event bus, workspaces moved by git bundle, and delivery.

**Delivers (from plan.md):** Docker sandbox, harness interface and registry, Claude Code adapter with setup-token auth and preflight, Claude Code backend for model calls, delivery modes with fctl-owned push and PR creation, secrets, repo checkout, run store, `run`, `runs`, `runner shell`.

**Done when:** a foreman-only factory turns a task typed at the terminal into an opened PR on the target repo (from plan.md). This plan adds conditions that make that check meaningful:

- The factory `fctl init` writes runs end to end after only `fctl auth login` and `fctl auth github`, with no edits to the generated files.
- Every delivery mode (`report`, `local`, `draft-pr`, `pr`, `update-pr`) and the "PR mode but nothing changed" case pass engine tests that use the fake sandbox and fake harness.
- A canary test injects known secret and token values, runs a task, and finds none of them anywhere in the state directory, the transcripts or the workspace volume.
- The clone container leaves no credential in the workspace volume, checked by a Docker integration test.
- `fctl runs show` explains a finished run: its phases, setup output, usage and cost, and where the result went.

## What we know before starting

Checked on this machine on 2026-12-21. Re-check anything marked "confirm" against the versions installed when the task starts.

- **Local tools.** Docker Engine 29.10.2, Claude Code 2.1.346, `gh` and Go 1.27.5 are installed. (Re-checked at T24: Claude Code had moved to 2.1.353, which M1 pins; see `docs/sandbox.md`.)
- **Claude Code flags exist.** `claude --help` lists `-p/--print`, `--output-format stream-json`, `--input-format`, `--verbose`, `--append-system-prompt` and `--append-system-prompt-file`, `--resume <session-id>`, `--model`, `--mcp-config`, `--dangerously-skip-permissions`, `--effort <level>` and `--bare`. The `--bare` help text says it skips OAuth, which matches plan.md's rule never to pass it. Confirm the stream-json event shapes, `--strict-mcp-config`, `CLAUDE_CONFIG_DIR` and the autoupdater switch against the pinned version in T31.
- **What M0 left for M1.**
  - `pkg/harness` holds only the known-harness list (`ClaudeCode`, `Default`, `Known`, `KnownTypes`), and its comment says M1's registry replaces it.
  - `validate.Run` gives the full pipeline, and `resolve.Resolve` gives each worker's effective harness, runner, secrets, MCP servers, repositories and skills with sources.
  - `spec.ParseDeliveryMode`, `DeliveryMode.Configurable`, `FactoryXFctl.Delivery()` and `WorkerXFctl` exist. M0 did not resolve the delivery cascade, so M1 does.
  - `fctl init` writes `node:24-trixie` as the runner image. It has git, glibc and a non-root `node` user with uid 1000.
- **Dependencies.** `docs/dependencies.md` (checked Dec 15) lists `github.com/moby/moby/client` v0.6.4 (pre-1.0, so expect API changes), `github.com/google/go-github/v93` and `modernc.org/sqlite` v1.64.0 for M1. M1 also needs `golang.org/x/term` for `runner shell` and the live view.
- **Runner schema.** `platform.linux.dockerImage` is required for Linux runners. `registryCredentialSecretName` is optional. `instanceShape` needs both `vcpus` and `memoryGb` when present; when it is absent, the runtime chooses the size.
- **Secret names.** A secret name can be any non-empty string, so `github-token` is valid spec. plan.md injects secrets as environment variables, which needs names a shell accepts.

## Decisions to confirm before starting

The plan follows each recommendation below unless someone objects at kickoff.

| Topic | Recommendation | Why |
| --- | --- | --- |
| Task numbering | Continue from M0: T24–T41, committed as `Tn: ...` | Commit subjects stay unique across milestones |
| How Claude Code gets into the sandbox | fctl installs a pinned Claude Code native binary into a shared, read-only **tools volume** (once per version) and mounts it at `/opt/fctl/bin`. Runner images need only glibc, `sh` and `git` | Works with any runner image, including `fctl init`'s, without an install step per run. The version is pinned in `pkg/harness/claudecode` and bumped on purpose, together with the recorded contract streams. On Kubernetes this becomes an init container that copies the binary |
| Factories with a blueprint | `fctl run` refuses them unless `--worker <name>` is given, in which case it runs that worker alone. The error says blueprint runs arrive in M2 | Running only the foreman of a blueprint factory would quietly skip its stages |
| Sandbox user | Every container in a run (clone, setup, agent, script and push) runs as uid:gid 1000:1000, with `HOME=/fctl/home` | All containers then agree on file ownership in the shared volumes. 1000 is the `node` user in `fctl init`'s image |
| Default limits | With no `instanceShape`: 2 vCPUs, 4 GB of memory, 1024 processes. With one: its values, plus the same process limit | plan.md's security section asks for limits on every container |
| Git helper image | A small git image (such as `alpine/git`) pinned by digest in `pkg/workspace` runs clone, commit, bundle and push | The GitHub token only ever enters an image fctl pins, never one the factory picks |
| Commit identity | The host's `git config user.name` and `user.email`, read at the start of each run and passed to the agent and commit containers. If they are unset, preflight fails with a hint | The PRs are opened as the user anyway, so commits should carry the user's name too |
| GitHub token source | `fctl auth github` stores a fine-grained token with the secrets provider. Otherwise fctl reads `GH_TOKEN` or `GITHUB_TOKEN`. fctl does not fall back to `gh auth token` | `gh`'s token is broad. plan.md asks for a token limited to the factory's repositories |
| Secret storage | A file provider (`~/.fctl/secrets.yaml`, mode 0600 enforced) and an env provider (`FCTL_SECRET_<NAME>`, which wins over the file). Secret names a worker lists must be valid environment variable names, checked by a new policy code | The prefix stops the host environment from leaking into sandboxes by accident. Bad names are caught at validation, not mid-run |
| Reading `harness.auth` | Absent: fctl's stored setup-token. `{source: environment}`: the host's `CLAUDE_CODE_OAUTH_TOKEN`. `{source: secret, secretName: X}`: the value of secret X | This gives the spec field a meaning without making M1 users write it |
| Exit codes for `fctl run` | 0 for success, 1 for a failed run or an invalid factory, 2 for usage or internal errors, 130 for Ctrl-C | This extends M0's scheme. 130 is the shell convention for SIGINT |
| Interrupted runs | Ctrl-C and crashes mark the run `cancelled` or `failed`. The event log is written so that M2 can replay it, but M1 does not resume | Resume belongs to M2 together with the state machine |
| Volume cleanup | Containers are always removed. Volumes are removed when the run ends unless `--keep-sandbox` is given. Bundles, logs and transcripts stay in the store | Nothing needed later lives only in a volume |
| Branch names | `fctl/<short run id>-<task slug>`, never the default branch | Unique, readable, and easy to find and clean up |
| Workspace layout | Each repository at `/workspace/<name>` (`<owner>-<name>` when two repositories share a name). The agent's working directory is the repository when the worker has one, and `/workspace` when it has several | The path stays fixed for a worker, which Claude Code session resume needs in M2 |
| End-to-end target | A small private repository in the org with a known failing test. `make e2e` runs the test locally; a nightly CI job comes later | Running a seat's setup-token in shared CI needs a separate decision (see Risks) |

## Tasks

Sizes are in engineer-days. The total is about 36 engineer-days: roughly 3½ to 4 weeks for two engineers working in parallel. That is longer than plan.md's timeline implies for M1. The Risks section says where to cut if the milestone runs long.

### T24. Record the M1 design and re-check dependencies (½ day)

**Depends on:** nothing

- Record the decisions above in plan.md where they change it: Claude Code arriving from a tools volume, `fctl run` refusing blueprint factories in M1, the sandbox user, and the source of the GitHub token.
- Re-check the latest versions and licenses of `moby/moby/client`, the latest `go-github` major, `modernc.org/sqlite` and `golang.org/x/term`, and update `docs/dependencies.md`. Each module is added in the task that first imports it.
- Pick the git helper image and its digest, and the Claude Code version to pin. Record both, and why, in `docs/sandbox.md` (new).

**Done when:** plan.md, this plan and `docs/dependencies.md` agree.

### T25. Events (`pkg/events`) (1 day)

**Depends on:** T24 · **Package:** `pkg/events`

- Typed events with a stable `type` string, a run ID, a sequence number and a timestamp:
  - run events: started and finished;
  - phase events: preflight, clone, setup, agent, commit and deliver, each started, finished or failed;
  - output events: a setup output line;
  - harness events: message, tool call started and finished, and usage update;
  - result events: result collected and delivery done.
- A bus that delivers events to each subscriber in order. A slow subscriber gets a bounded buffer. The store subscriber must never drop events, so it applies backpressure; the terminal view may drop intermediate usage updates.
- A JSON encoding that is stable and versioned (`"v": 1`), because the store saves it and M2 replays it.
- Run IDs that sort by time (a timestamp followed by random bits), with a 7-character display prefix and lookup by prefix.

**Done when:** tests cover ordering under concurrent publishers, the backpressure rule, and a JSON round trip of every event type.

### T26. Run store (`pkg/store`, `pkg/store/sqlite`) (2 days)

**Depends on:** T25 · **Package:** `pkg/store`, `pkg/store/sqlite`

- A `Store` interface for run records, the event log and artifact files, so the hosted service can swap in Postgres and object storage.
- Run record fields:
  - the run ID, the factory name, and the factory tree's commit SHA with a dirty flag;
  - the task text and where it came from (argument, file or stdin);
  - the target worker, the delivery mode and where that mode came from;
  - the status (`running`, `succeeded`, `failed`, `cancelled`; M2 adds `awaiting_gate`), the current phase, start and end times, tokens, cost, and the delivery outcome (PR URLs, patch path or report).
- A SQLite implementation with `modernc.org/sqlite`, WAL mode and migrations embedded in the binary, kept under `~/.fctl/` or the path given by `--state-dir` (a new global flag).
- Artifact layout under `runs/<id>/`: `transcript.jsonl`, `result.json`, `setup.log`, `final.bundle` and `changes.patch`. Every writer goes through the redactor from T27.
- Orphan handling: each running process holds a lock file per run, holding its PID. On start, a run left `running` without a live lock is marked `failed` with reason `interrupted`.

**Done when:** tests cover migrations from empty, concurrent readers during a write, recovery of an orphaned run, and listing with filters.

### T27. Secrets and redaction (`pkg/secrets`) (1½ days)

**Depends on:** T24 · **Package:** `pkg/secrets`, `cmd/fctl`

- A `Provider` interface (`Get(name) (Secret, bool, error)`) with a file provider and an env provider, chained so the environment wins. The file provider refuses a file readable by group or others.
- Internal names that factories cannot declare: `fctl.claude-code-token` (stored with a `storedAt` date for expiry warnings) and `fctl.github-token`.
- A redactor that wraps an `io.Writer`. It masks every injected value as `[redacted:<name>]`, also when a value is split across two writes (it holds back the longest secret's length minus one byte). It also masks the base64 and URL-encoded forms of each value.
- `fctl secrets set <name>` (reads the value from stdin, with no echo on a terminal), `fctl secrets list` (names and sources, never values) and `fctl secrets rm <name>`.

**Done when:** tests cover the chain order, the file-mode refusal, values split across writes, the encoded forms, and that `list` never prints a value.

### T28. Sandbox interface and Docker backend (`pkg/sandbox`, `pkg/sandbox/docker`, `pkg/sandbox/fake`) (4 days)

**Depends on:** T24 · **Packages:** `pkg/sandbox`, `pkg/sandbox/docker`, `pkg/sandbox/fake`

- The interface uses only operations a Kubernetes pod also offers (plan.md, "Keeping the sandbox interface Kubernetes-ready"):
  - `EnsureImage` (pull, with optional registry credentials and platform);
  - `CreateVolume` and `RemoveVolume`;
  - `RunOnce` (a one-shot container that exits, returning its exit code with streamed output);
  - `Start`, which returns a `Sandbox` with `Exec` (command, environment, working directory, stdin, streamed output, an optional TTY), `CopyIn` and `CopyOut` (tar streams) and `Remove`.
- The Docker backend uses `moby/moby/client`, kept behind this interface because the client is pre-1.0. Every container:
  - runs as 1000:1000, drops all capabilities, sets `no-new-privileges` and a process limit;
  - gets CPU and memory limits from `instanceShape`, or the defaults above;
  - gets named volumes only: no bind mounts, never the Docker socket;
  - sits on the default bridge network;
  - carries `fctl.run=<id>` and `fctl.role=<role>` labels.
- Runner mapping: `platform.arch` becomes the image platform (`linux/amd64` or `linux/arm64`). `registryCredentialSecretName` names a secret holding `username:token`, which is passed as registry auth for the pull.
- Cleanup: a `Sweep(runID)` that removes every container and volume carrying a run's label, called when a run ends and when an orphan is recovered (T26).
- The fake backend runs commands as host processes, with temporary directories standing in for volumes. Engine and workspace tests can then exercise git, setup and delivery without Docker.
- Integration tests behind a `docker` build tag use a tiny image pinned by digest. They cover limits, the user, dropped capabilities, `Exec` streaming, the copy round trip, the absence of host mounts and the sweep. CI gains a job that runs them.

**Done when:** the integration tests pass locally and in CI, and the fake backend passes the same interface tests that do not need real isolation.

### T29. Workspaces: clone, setup, commit and bundle (`pkg/workspace`) (3 days)

**Depends on:** T28 · **Package:** `pkg/workspace`

- **Clone.** A one-shot container from the git helper image clones each of the worker's effective repositories (from `resolve.Config.Repositories`) into the workspace volume:
  - The token goes in per command (`git -c http.extraHeader=...`) and never lands in `.git/config`, a credential store or a remote URL.
  - Each `origin` is reset to the plain HTTPS URL.
  - The container then scans the volume for the token's value and for any `extraheader` or credential-helper setting, and fails closed.
  - The base is the default branch's HEAD, or the PR's head branch for `update-pr`. Base SHAs are recorded in the run.
- **Setup.** `setupCommands` run in order with `sh -c` in the runner image, as the sandbox user, in the working directory. Null items are skipped.
  - Output goes to `setup.log` and to setup output events.
  - A non-zero exit fails the run before the agent starts, naming the command and showing the tail of its output.
  - A marker outside the git tree (`/fctl/state/setup-done`) records success, so setup runs once per volume (plan.md).
- **Preflight inside the image.** Before setup, check that `sh` and `git` exist and that the sandbox user can write to `/workspace` and `$HOME`. Each failure gets a hint about the runner image.
- **Commit and bundle.** After the agent finishes, a git helper container:
  - commits anything left uncommitted on the agent's current branch, with the run's commit identity and a `fctl-run: <id>` trailer;
  - records `refs/fctl/runs/<id>/final`;
  - computes whether HEAD moved from the base;
  - writes `git bundle create` covering base..HEAD, which is copied into the store.
- **Restore from a bundle.** The clone container can also start from a bundle instead of GitHub. M2's child runs need this; M1 tests it but does not otherwise use it.

**Done when:** fake-backend tests cover clone, setup once per volume, a failing setup command, commit of uncommitted work, the no-change case and a bundle round trip. A Docker test checks that no credential remains in the volume.

### T30. Harness interface, registry and fake (`pkg/harness`, `pkg/harness/fake`) (1½ days)

**Depends on:** T25, T28 · **Package:** `pkg/harness`, `pkg/harness/fake`

- The `Harness`, `SessionRequest` and `Session` types from plan.md, plus:
  - `Result`: final message, session ID, turns, usage (input, output, cache read and cache write tokens), cost, and an error flag;
  - `Capabilities`: resume, MCP servers, skills and reasoning levels.
- A registry keyed by `harness.type`. `Known` and `KnownTypes` now read it, so validation, resolution and `fctl init` keep working unchanged. The engine looks adapters up by name and never imports one.
- A capability check that validation can call. No diagnostic code is added in M1, because the only adapter supports everything; the code arrives with the second adapter (M0's rule: never register a code no tree can produce).
- A scripted fake harness. A script lists the events to emit, the files to write in the workspace (through `Exec`), the `result.json` to write, and the result or failure to return.

**Done when:** the registry has unit tests, M0's corpus and goldens are unchanged, and the fake drives the engine tests in T35.

### T31. Claude Code adapter (`pkg/harness/claudecode`) (4 days)

**Depends on:** T28, T30 · **Package:** `pkg/harness/claudecode`

- **Install.** `EnsureTools` downloads the pinned native binary into the tools volume, in a one-shot container, the first time a version is used, and checks its SHA-256 against a value in the source. The agent container mounts the volume read-only.
- **Invocation.** Run `claude -p --output-format stream-json --verbose` with:
  - `--model` from the effective harness;
  - `--append-system-prompt-file` pointing at the worker's prompt, copied in;
  - `--dangerously-skip-permissions`;
  - `--mcp-config` with a file built from the effective `mcpServers` (and `--strict-mcp-config` if it exists, so nothing else loads);
  - `--effort` mapped from `reasoningLevel`;
  - `--resume <id>` when `ResumeID` is set.

  The task prompt goes in on stdin. `--bare` is never passed.
- **Environment.**
  - Set `CLAUDE_CODE_OAUTH_TOKEN`, `HOME` and `CLAUDE_CONFIG_DIR` (pointing at the harness-state volume), and switch off auto-updates and telemetry. Confirm each variable name against the pinned version.
  - Remove `ANTHROPIC_API_KEY`, `ANTHROPIC_AUTH_TOKEN` and the other `ANTHROPIC_*` credential variables. A worker secret with one of these names is a preflight error, not something fctl quietly drops.
- **Skills.** Copy the effective skills into the config directory's `skills/`, not into the repository, so they never show up in the diff.
- **Stream parsing.** Map the init, assistant, tool-use, tool-result and result messages to harness events and the final `Result`. An unknown message type is kept raw in the transcript and does not fail the run. The raw stream is saved, after redaction, as `transcript.jsonl`.
- **Failures.** Classify authentication failures, rate limits, a non-zero exit with no result message, and a context deadline. Each class gets its own error message.
- **Tests.**
  - Contract tests run on streams recorded with the pinned version and scrubbed: a plain run, tool calls, an error result, and an authentication failure.
  - Live smoke tests behind a `live` build tag: a headless run in a container, and resuming the same session after the container restarts. The resume test checks plan.md's working-directory assumption early, so M2 does not discover a problem late.

**Done when:** the contract tests pass in CI, and the live smoke tests pass locally against the pinned version.

### T32. Authentication and preflight (`pkg/auth`, `cmd/fctl`) (1½ days)

**Depends on:** T27, T31 · **Packages:** `pkg/auth`, `cmd/fctl`

- `fctl auth login` explains how to run `claude setup-token`, reads the token without echo, and stores it with the date it was stored.
- `fctl auth github` stores a GitHub token after checking it against the API: it must be able to read each factory repository.
- `fctl auth status` shows which tokens are stored, where each comes from, and when the Claude Code token expires. It warns within 30 days of the one-year expiry.
- `fctl auth check` (also the first step of every run):
  - makes a minimal Claude Code call in a utility container (one turn, a small model, no tools) with the token the run will use, telling an authentication failure apart from a network failure;
  - checks the GitHub token's permissions on each repository: read always, push when the mode pushes;
  - checks that every secret the worker lists has a value.
- The `harness.auth` reading from the decisions table, and one preflight call per distinct token per run.

**Done when:** tests with fakes cover a missing token, an expired token, a token without push permission, a missing secret and the expiry warning, and a live check passes locally.

### T33. GitHub forge (`pkg/forge`) (2 days)

**Depends on:** T24 · **Package:** `pkg/forge`

- A `Forge` interface with a `go-github` implementation:
  - `Repo`: default branch, visibility and the token's permissions;
  - `BranchSHA`;
  - `PullRequest`: state, head branch and head repository;
  - `CreatePullRequest`, with a draft flag;
  - `EditPullRequestBody`.
- Guard rails in one place: never push to the default branch, never force-push, and for `update-pr` require an open PR whose head is in the same repository (not a fork).
- Error messages that name the repository and the missing permission for 401, 403 and 404.
- Tests against an `httptest` server with recorded responses. No live GitHub calls in CI.

**Done when:** every method and guard rail has a test, including a fork PR refused for `update-pr`.

### T34. Delivery (`pkg/deliver`) (3 days)

**Depends on:** T29, T33 · **Package:** `pkg/deliver`

- **Mode resolution.** Most specific first: the `--deliver` flag, the worker's `x-fctl.delivery`, the factory default, then `spec.DefaultDeliveryMode`. Each step records where the mode came from. M2 adds the stage level between the flag and the worker. `--deliver` is parsed with `spec.ParseDeliveryMode`; `update-pr` requires `--pr`, and `--pr` is only allowed with `update-pr`.
- **Result contract.** Define `result.json` (`summary`, `artifacts`, `pr: {title, body}`) as a small embedded JSON schema, and the instruction that tells the agent to write it to `/factory/out/result.json`. A missing or invalid file falls back to the final assistant message and is noted in the run record.
- **Modes.**
  - `report`: store the summary. Changes are not delivered; the bundle stays in the store, and the CLI says when the agent changed code anyway.
  - `local`: export `final.bundle` and a `git format-patch` series to `--out` (default `./fctl-<short id>/`), and print the `git fetch` and `git am` commands.
  - `draft-pr` and `pr`: a git helper container receives the token and pushes the branch, then fctl opens the PR. The title and body come from `result.json`. The body gets a footer with the run ID and the factory commit.
  - `update-pr`: the workspace was cloned from the PR's head (T29), and the push is fast-forward only.
- **Several repositories.** One PR per changed repository. fctl opens them all, then edits each body to link the others.
- **Edge cases.**
  - A PR mode with no changes ends as a report that explains why. The run still succeeds, and the delivery outcome is `skipped: no changes`.
  - A push that succeeds followed by a PR call that fails is a failed run that records the pushed branch, so the user can open the PR by hand.

**Done when:** fake-backend and `httptest` tests cover all five modes, the no-change case, the push-then-PR failure, multi-repository cross-links, and every flag combination.

### T35. Engine: one worker, one task (`pkg/engine`) (3 days)

**Depends on:** T26, T29, T30, T32, T34 · **Package:** `pkg/engine`

- `Engine` is built from interfaces only (sandbox backend, harness registry, store, secrets, forge, event bus) and never writes to the terminal.
- `Run(ctx, TaskRequest)` steps through:
  1. Validate with `validate.Run`, refusing on errors and allowing warnings.
  2. Resolve, then pick the worker: the foreman, or `--worker`. Apply the blueprint rule from the decisions table.
  3. Resolve the delivery mode.
  4. Run preflight (T32).
  5. Create the run record.
  6. Clone the repositories and run setup.
  7. Start the agent sandbox with the workspace, harness-state, tools and out mounts and the worker's secrets.
  8. Start the harness session. The prompt marks the task text as data and adds the result contract.
  9. Stream events, wait for the result, and copy out `result.json`.
  10. Remove the container, then commit and bundle.
  11. Deliver.
  12. Finish the run and sweep its containers and volumes.
- Every step emits phase events, so the store holds a complete log.
- **Cancellation.** The first Ctrl-C cancels the context: the engine stops the container, marks the run `cancelled` and sweeps. A second Ctrl-C exits at once and leaves the sweep to orphan recovery.
- `--timeout` caps the whole run (default 2 hours). The agent phase stops cleanly when it is reached.

**Done when:** engine tests with the fake sandbox and fake harness cover a successful run in each delivery mode, a setup failure, a harness failure, a missing `result.json`, cancellation partway through the agent phase, and the blueprint refusal. Each test checks the run record and the event sequence.

### T36. `fctl run` and the live view (`cmd/fctl`) (2 days)

**Depends on:** T35 · **Package:** `cmd/fctl`

- `fctl run "task"`, `--file task.md`, or stdin when it is not a terminal (or when the argument is `-`). Exactly one source is a usage error otherwise.
- Flags: `--worker`, `--deliver`, `--pr`, `--out`, `--timeout`, `--keep-sandbox`. `--stage`, `--start-at` and `--skip` arrive in M2.
- On a terminal, a live view shows the run ID, the phase, the active tool call, elapsed time, and tokens and cost so far, redrawn in place. Otherwise, one line per event. With `--output json`, events go out as NDJSON, followed by a final summary object.
- At the end, print the outcome: the PR URLs, the patch directory, or the report text.

**Done when:** golden tests cover the line output and the JSON output from a fake-engine run, and a manual run checks the terminal view.

### T37. `fctl runs list | show | logs` (`cmd/fctl`) (1½ days)

**Depends on:** T26, T35 · **Package:** `cmd/fctl`

- `runs list`: ID, status, worker, mode, start time, duration, cost and outcome, with `--status` and `--limit`.
- `runs show <id>`:
  - the run record and the factory commit (with a dirty marker);
  - the phases with their timings and the tail of the setup output;
  - usage and cost;
  - the delivery outcome, and where the mode came from.
- `runs logs <id> [-f]`: the transcript rendered as messages and tool calls. `-f` follows a running run by polling the store. `--raw` prints the redacted stream-json.
- IDs match by unique prefix. JSON output is available for all three commands.

**Done when:** golden tests cover each command in both formats on a store filled by the engine tests.

### T38. `fctl runner shell <runner>` (`cmd/fctl`) (1 day)

**Depends on:** T29 · **Package:** `cmd/fctl`

- Pull the runner's image, clone the factory's eager repositories (`--repo owner/name` to pick, `--no-clone` to skip), run `setupCommands`, and open an interactive shell (`--shell`, default `bash` with a fallback to `sh`). The terminal goes into raw mode through `golang.org/x/term`.
- No secrets and no tokens are injected by default. `--worker <name>` uses that worker's runner and secrets, for debugging a real setup.
- The sandbox is swept when the shell exits, including on a broken connection.

**Done when:** a Docker integration test runs a non-interactive command through the same path, and a manual check opens a shell on `fctl init`'s runner.

### T39. Model calls through Claude Code (`pkg/llm`, `pkg/llm/claudecode`) (1½ days)

**Depends on:** T31 · **Package:** `pkg/llm`, `pkg/llm/claudecode`

- `Completer.Complete(ctx, Request{System, Prompt, Model, Schema})` returns `Response{Text, JSON, Usage, Cost}`.
- The Claude Code backend runs one-turn calls with no tools and JSON output, in a utility container that has the tools volume, no workspace and the run's token. The container stays up for the length of a run.
- A request with a schema is answered with JSON that is checked against the schema. A bad answer is retried once.
- In M1, only `fctl auth check` calls it. The M2 router is its first real user.

**Done when:** contract tests pass on recorded output and a live smoke test passes locally.

### T40. Validation and documentation updates (1½ days)

**Depends on:** T27, T30 · **Packages:** `pkg/validate`, `pkg/diag`, `docs/`

- A new policy code, `policy.secret-name-not-env` (error): a secret name that a worker, `workerDefaults`, an automation, a scorer or `harness.auth` uses must match `^[A-Za-z_][A-Za-z0-9_]*$`, because fctl v1 injects secrets as environment variables. It gets a fixture, a `docs/v1-support.md` section and a policy note. The coverage gate goes from 94 to 95 codes.
- New user docs:
  - `docs/run.md`: `fctl run`, delivery, the `result.json` contract and exit codes;
  - `docs/auth.md`: setup-token, the GitHub token and preflight;
  - `docs/secrets.md`;
  - `docs/sandbox.md`: container hardening, the sandbox user, limits, the tools volume and what a runner image must contain.
- Update `docs/v1-support.md` and the root command's help text. Check that `fctl init`'s generated comments still hold, for example the runner comment about Claude Code's npm package.

**Done when:** the coverage gate passes with 95 codes and every new doc is linked from plan.md.

### T41. End-to-end acceptance (2 days)

**Depends on:** T36, T37 · **Location:** `testdata/e2e/`, `Makefile`

- A private target repository in the org: a small project with one failing test and a CI check.
- `testdata/e2e/factory/`: the output of `fctl init --repo <target>`, unedited.
- `make e2e` (build tag `e2e`, never part of `make test`):
  1. Run `fctl run "Fix the failing test"` and assert a draft PR exists whose CI passes.
  2. Repeat in `report` and `local` mode, and in `update-pr` mode against that PR.
  3. Run the canary-secret check across the state directory and volumes.
  4. Close the PRs and delete their branches.

**Done when:** `make e2e` passes locally. That is M1's exit condition.

## Sequencing

Each task can start once every task in the layers above it that it depends on is done (see each task's **Depends on**).

| Layer | Tasks |
| --- | --- |
| 1 | T24 |
| 2 | T25, T27, T28, T33 |
| 3 | T26, T29, T30 |
| 4 | T31, T34, T38, T40 |
| 5 | T32, T39 |
| 6 | T35 |
| 7 | T36, T37 |
| 8 | T41 |

**Suggested split for two engineers:**

| Week | Engineer A | Engineer B |
| --- | --- | --- |
| 1 | T24, T28 | T25, T26, T27 |
| 2 | T29, T38 | T30, T31 |
| 3 | T33, T34 | Finish T31, then T32, T39, T40 |
| 4 | T35, T36 | T37, then T41's target repository and `make e2e`; the end-to-end run itself once T36 lands |

One engineer alone should follow the critical path T24 → T28 → T29 → T30 → T31 → T32 → T34 → T35 → T36 → T41, fitting T25–T27, T33 and T37 in as their prerequisites land. T38 and T39 can slip to early M2 without blocking M1's exit condition.

## Risks

| Risk | Mitigation |
| --- | --- |
| Claude Code's stream-json format or flags change between versions | The version is pinned, contract tests run on recorded streams, and unknown message types are kept raw rather than failing the run. Bumping the version is a deliberate change that re-records the streams |
| The native binary does not run in some runner images (musl, a missing glibc) | Image preflight (T29) runs `claude --version` before setup and names the cause. `docs/sandbox.md` lists the requirements. If this is common, add the musl build to the tools volume |
| `moby/moby/client` is pre-1.0 and its API changes | It is pinned and used only inside `pkg/sandbox/docker`, so a change touches one package |
| File ownership breaks with images whose user is not 1000 | Every fctl container runs as 1000:1000 whatever the image says, and preflight checks write access to `/workspace` and `$HOME` with a clear hint |
| The setup-token cannot be used in shared CI | `make e2e` runs locally. A nightly job waits for a decision on seat tokens in CI, or for API keys (plan.md, Path to a hosted service) |
| A secret leaks into the store or a transcript | One redactor wraps every writer, and the canary test in the exit condition checks the whole state directory and volume |
| M1 runs past its share of the 12 weeks | T38 and T39 move to early M2. Multi-repository cross-links (T34) can ship as single-repository only, with a validation warning for workers that have several repositories |

## Out of scope for M1

The blueprint state machine, inline stages and child runs, the router, gates, script stages, exit-code routing and parallel scopes (all M2, though M1's workspace bundles and harness resume are built for them). Also out: `fctl runs resume` and `cancel`, `--stage`, `--start-at` and `--skip`, scorers and benchmarks (M3), the egress proxy and network policies (M4), the harness conformance suite (M4), the Kubernetes backend, the Anthropic API backend for `pkg/llm`, and trigger-based intake.
