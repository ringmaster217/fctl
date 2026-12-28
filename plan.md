# Open Factory CLI development plan

Dec 15, 2026 · @Someone

## Summary

We will build `fctl` (working name), a Go command line tool that validates and executes factories written to the [Open Factory Spec v0.2.0](https://github.com/warpdotdev/open-factory-spec). It runs on a developer's machine first, with an engine designed to move behind a hosted service later without a rewrite.

The spec defines files, not a runtime. `fctl` supplies the runtime: it loads a factory tree, resolves inheritance, starts sandboxes from runner definitions, drives agent harnesses for each worker, walks blueprints, pauses at human gates, and records everything needed to score and benchmark runs.

**Goals**

- Validate any factory tree against the published JSON schemas and the cross-file rules in SPEC.md §4–§5, with clear error messages.
- Execute a task end to end on one repository: from a task typed at the terminal to an opened pull request.
- Run blueprints faithfully, including inline stages, child runs, natural-language transitions and human gates.
- Make every run inspectable and resumable from its saved state.
- Keep the execution engine a library with swappable sandbox, harness, store and secrets backends, so a Kubernetes-hosted service can reuse it and new agent harnesses arrive as adapters.
- Fail loudly on anything the spec says a runtime MUST reject, rather than silently ignoring it.

## Scope

Version 1 covers tasks typed at the terminal, one repository on GitHub, Linux runners on local Docker, and Claude Code as the only agent harness. Everything else is either deferred or rejected with a clear error.

| Area | In v1 | Deferred | Rejected in v1 with an error |
| --- | --- | --- | --- |
| Spec loading | All resource types parsed and validated | — | `schemaVersion` other than `0.2.0` |
| Task intake | Task typed, piped or read from a file at the terminal; GitHub issues, pulled with `fctl backlog` ([docs/backlog.md](docs/backlog.md)) | Issue triggers, Slack, Linear, Jira | — |
| Workers | Local workers, `workerRole`, model or harness, per-worker overrides | — | `extends` on shared components (spec requires an error when a reference cannot resolve) |
| Harnesses | Claude Code | Other harnesses as adapters behind the same interface | Unknown `harness.type` |
| Runners | Linux via local Docker, `setupCommands`, `instanceShape` as container limits | Kubernetes backend, macOS, Windows, `computerUse` | Non-Linux runners |
| Blueprints | Leaf stages, nested scopes, gates, conditional edges; under `x-fctl`: parallel scopes, script gates and script stages, exit-code routing | Imported scopes (`extends`) | Blueprint `extends` |
| Human gates | Answered at a terminal prompt | Slack, GitHub comments, web UI | — |
| Automations and webhooks | Parsed and validated, not executed | Event, cron and webhook triggers; `fctl serve` | — |
| Hooks | — | Cursor hook format | Any `hooks` declaration (spec requires rejection when unenforceable) |
| Network policy | Full egress when no policy applies; deny-all `{}` and host allowlists through fctl's egress proxy (M4) | Wildcard or suffix host rules; limits on fctl's own clone and push containers | — |
| Hosts | Linux (x86_64, arm64) with Docker Engine 25 or later; macOS on Apple Silicon with Docker Desktop, OrbStack or Colima; the daemon found like the docker CLI finds it (M4, [docs/install.md](docs/install.md)) | Native Windows, Podman, rootless Docker, SSH docker contexts | — |
| Scorers and benchmarks | Both, run from the CLI | Self-improvement loops | — |
| Task delivery | report, local, draft-pr, pr and update-pr modes; fctl-owned push and PR creation | — | Unknown delivery modes |

[docs/v1-support.md](docs/v1-support.md) is the user-facing note for the Deferred and Rejected columns: every `policy.*` diagnostic from `fctl validate` points to its section.

**Non-goals for v1:** a web UI, multi-tenant isolation, compatibility with Warp's runtime schema (the public spec is the only target), and automatic edits to the factory itself.

## Decisions and assumptions

Twelve decisions are confirmed and no questions remain open. The assumption at the bottom of the table should be checked before Milestone 1.

| Topic | Decision | Status |
| --- | --- | --- |
| Agent harness | Claude Code only in v1; other harnesses added later as adapters | Confirmed |
| Sandboxes | Local Docker | Confirmed |
| Task intake | Terminal prompt; integrations later | Confirmed |
| Human gates | Terminal prompt | Confirmed |
| Warp runtime schema | Not a target; public spec only | Confirmed |
| Hosting target | Kubernetes | Confirmed |
| Claude Code authentication | `claude setup-token` login from the user's Enterprise seat; confirmed allowed for our organization | Confirmed |
| Model calls for router and judges | Through Claude Code in v1; Anthropic API backend once keys exist. Judges that need to run code use a sandboxed agent session instead (M3) | Confirmed |
| Factory location | Its own repository, separate from the target repositories | Confirmed |
| Code forge | GitHub only, for checkout and pull requests | Confirmed |
| Task delivery | Configurable delivery modes under `x-fctl.delivery`, default `draft-pr`; `fctl` pushes and opens PRs, not the agent | Confirmed |
| Go version | 1.27 (`go 1.27` in `go.mod`) | Confirmed |
| Team and timeline | One to two engineers, about 12 weeks to v1 | Assumed |

## Architecture

The CLI process is the controller: it loads the factory, walks the workflow and records state, while each worker run happens in its own container. Intake, routing, storage and scoring all sit on the host; only the agent and the code it edits live in the sandbox.

*Diagram: The CLI drives every run; agents only run inside sandboxes (fctl architecture · host components and per-run sandbox)*

The engine is the only component that talks to every other part, which is what lets a hosted service later replace the store, sandbox and secrets backends without touching it.

## Module and package layout

One Go module with a thin `cmd/fctl` and the engine under `pkg/`, so a hosted service can import the same packages. Terminal formatting and other CLI-only code stays in `cmd/fctl`.

```text
fctl/
├── cmd/fctl/              # cobra commands, flag parsing, terminal output
├── pkg/spec/              # Go types for every resource, YAML + frontmatter parsing
├── pkg/spec/schemas/      # vendored JSON schemas, embedded with go:embed
├── pkg/validate/          # schema validation + cross-file invariants (SPEC §5)
├── pkg/resolve/           # inheritance cascade → effective worker/automation/scorer configs
├── pkg/blueprint/         # graph model, static checks, stage state machine
├── pkg/engine/            # run orchestration: tasks, stages, child runs, gates
├── pkg/llm/              # Completer interface; claudecode/ and anthropic/ backends
├── pkg/router/            # LLM-backed transition and gate decisions
├── pkg/sandbox/           # Sandbox interface; docker/ and fake/ implementations
├── pkg/workspace/         # clone, setup, commit and bundle containers; the pinned git helper image
├── pkg/auth/              # setup-token and GitHub token storage, preflight checks
├── pkg/harness/           # Harness interface + registry; claudecode/; fake/; harnesstest/ conformance suite
├── pkg/deliver/          # delivery modes: checks, push, PR creation, patch export
├── pkg/forge/             # GitHub: checkout auth, branches, PRs
├── pkg/secrets/           # Provider interface; env and file providers; log redaction
├── pkg/store/             # run state + event log; sqlite/ implementation
├── pkg/events/            # typed event bus consumed by CLI output and the store
├── pkg/triggers/          # post-v1: automation matching, cron, webhooks
├── pkg/score/             # LLM-as-judge scoring
├── pkg/bench/             # benchmark suites, pinned checkouts, comparison reports
└── testdata/factories/    # valid and invalid factory trees for tests
```

**Proposed dependencies**

| Need | Library |
| --- | --- |
| CLI framework | `github.com/spf13/cobra` |
| YAML with duplicate-key rejection and node access | `gopkg.in/yaml.v3` |
| JSON Schema 2020-12 | `github.com/santhosh-tekuri/jsonschema/v6` |
| Docker | `github.com/moby/moby/client` (pinned, used only in `pkg/sandbox/docker`; see [docs/dependencies.md](docs/dependencies.md)) |
| GitHub API | `github.com/google/go-github/v93` |
| Raw terminal for `runner shell` and the live view | `golang.org/x/term` |
| Anthropic API backend for model calls (once keys exist) | `github.com/anthropics/anthropic-sdk-go` |
| Embedded database | `modernc.org/sqlite` (pure Go, no cgo) |
| Cron (after v1) | `github.com/robfig/cron/v3` |

Verify each library's current version and license during Milestone 0.

## Loading, resolving and validating a factory

Loading is a four-step pipeline that produces one immutable `Factory` value. Every later step works only on that value, never on raw files. The factory lives in its own repository, checked out on the developer's machine; the target repositories it lists are cloned fresh into each sandbox rather than read from local working copies.

1. **Discover.** Walk the tree from the directory holding `factory.yaml`, without following symlinks. Map each path to its resource type and derive names from paths (SPEC §2).
2. **Parse.** Decode YAML files with `yaml.v3`, which rejects duplicate keys. Split `worker.md`, `automation.md` and `scorer.md` at the `---` fences, normalize line endings, and keep the Markdown body as raw text.
3. **Schema-validate.** Convert each document to JSON and check it against the embedded schema for its type. Report errors with file path, line and JSON pointer.
4. **Check invariants.** Run the cross-file rules JSON Schema cannot express. Collect all errors before failing so one run shows everything.

**Cross-file invariants to implement (from SPEC §5)**

- Exactly one effective foreman; at least one worker.
- Every `runner`, `requiredRepos`, `spawnableBy`, scorer `workers` and benchmark worker reference points to something that exists.
- `spawnableBy` is absent when a blueprint exists.
- `codeForge`, when set on a repository, is github, and codeForges lists only github. GitHub is the only supported forge, so any other value is rejected.
- Blueprint: root worker is the foreman, stage names are globally unique and not reserved, `start.to` targets siblings, `end` is reachable in every scope, worker containment is acyclic.
- Automations targeting a `stage` declare no per-run overrides.
- Scorer labels straddle `passingScore`; scorer names are unique.
- Benchmark task files and the suite's `tasks` list match exactly; SHAs are 40 hex characters.

**Resolution.** `pkg/resolve` computes effective settings along the two cascades: `workerDefaults` → worker → automation, and `scorerDefaults` → scorer. The tricky part is that the spec treats an omitted field, an explicit `null` and an empty list differently. Omitted inherits. `null` inherits on `model`, `runner`, `networkPolicy` and `harness.type`, but clears on `harness.reasoningLevel` and `harness.auth`. Lists and maps such as `secrets` and `mcpServers` replace rather than merge. To keep these apart, decode overridable fields into a small `Field[T]` type that records whether a value was absent, null or set. Table-driven tests should cover every row of SPEC §4. The exact rules and fctl's readings of ambiguous cases are in [docs/resolution.md](docs/resolution.md).

The output of `fctl validate --explain` prints each worker's effective configuration and where each value came from, which doubles as a debugging tool.

## Execution model

The CLI is the controller on the host; agents only ever run inside sandboxes. Each worker run gets its own container built from its effective runner, with the target repositories mounted into a workspace.

**Sandbox lifecycle (per worker run)**

1. Pull or reuse the runner's `dockerImage`; apply `instanceShape` as CPU and memory limits (2 vCPUs and 4 GB when it is absent, and always a 1024-process limit). Every container in a run (clone, setup, agent, commit and push) runs as uid:gid 1000:1000 with `HOME=/fctl/home`, whatever user the image names, so all of them agree on file ownership in the shared volumes.
2. Create a workspace volume, then run a short-lived clone container that receives the GitHub token, clones the worker's effective repositories into the volume (from GitHub for a task's first run, or from the previous run's git bundle after that), and exits before the agent container starts. Those are the factory's eager repos plus `requiredRepos` from the worker and automation; deferred repos are cloned only when listed or requested.
3. Run `setupCommands` in order, once per workspace volume rather than on every container start; any non-zero exit fails the run before the agent starts.
4. Inject secrets the worker is allowed as environment variables, never written to disk.
5. Without a `networkPolicy`, leave the container on Docker's default bridge network with full egress. Under a policy (M4), attach it only to a per-run internal network, `fctl-<run>-egress-<policy hash>`, with no route out, and point it at fctl's egress proxy, which sits on that network and the bridge and allows only the platform hosts plus `allowedHosts`, minus `deniedHosts` (see Network policies below).
6. Start the harness, stream its events, collect its result, and stop the container. Containers are disposable; everything a later stage needs lives in volumes, as described under State between stages.

**Claude Code in the sandbox.** Runner images do not need Claude Code installed. fctl downloads a pinned Claude Code native binary, checks its SHA-256, and keeps it in a shared **tools volume**, one per version and architecture, which every agent container mounts read-only at `/opt/fctl/bin`. A runner image therefore needs only glibc, `sh` and `git`. The version is pinned in `pkg/harness/claudecode` and bumped on purpose together with the recorded stream-json contract tests ([docs/sandbox.md](docs/sandbox.md)). On Kubernetes, an init container copies the binary instead.

**Cloning without leaking the token.** The clone container passes the token per command, for example with `git -c http.extraHeader=...`, so it never lands in `.git/config`, a credential store or a remote URL. Before it exits, it sets each `origin` to the plain HTTPS URL and checks that no credential remains anywhere in the volume. The agent container mounts the volume only after the clone container has exited and receives no GitHub credentials, so it cannot fetch from or push to private repositories. Delivery works the same way: a short-lived push container gets the token, pushes the branch, and exits. On Kubernetes, the clone step becomes an init container on the worker's pod.

**State between stages.** Containers are thrown away after every stage, so state moves between stages in exactly two ways, one for code and one for the agent's conversation.

| State | Where it lives | How it moves to the next stage |
| --- | --- | --- |
| Code | A fresh workspace volume per stage attempt | The engine commits all changes to an internal ref and saves a git bundle in the run store. The next stage's clone container starts from that bundle. |
| Agent session | A harness-state volume per scope instance, `fctl-<run>-home-<scope key>`, mounted at the sandbox home `/fctl/home` | Inline stages resume the saved session ID. If resume fails, the stage starts a fresh session with a handoff. |
| Build output | The workspace volume only | Not passed on. Each runner's `setupCommands` rebuild it, so every stage starts from a clean, reproducible tree. |

**Child runs get their own volume.** A child run never mounts its parent's workspace. It clones from the parent's latest bundle, runs its own runner's `setupCommands`, and returns its changes as a new bundle that the parent continues from. This avoids file-ownership clashes between runner images, stale build output from another image, and edits by workers meant to be read-only, whose bundles are simply discarded. There is still no merge step: stages outside a parallel scope run one at a time, and a parallel scope allows at most one job that changes code (see Parallel scopes below). The same bundles back delivery (the final commit is what gets pushed) and crash recovery.

**Inline stages resume the session.** Stages run inline by the same worker share that scope's harness-state volume, and the engine passes the stored session ID to Claude Code on restart. This survives human gates, crashes and Ctrl-C without keeping a container idle. M2 checked Claude Code 2.1.353: `--resume` finds a session by ID in any project directory under the home, so neither a new workspace volume at the same path nor a different working directory stops it; the workspace path still stays identical so the conversation's file references hold ([docs/sandbox.md](docs/sandbox.md#session-resume)). How a run walks a blueprint, from sessions and handoffs to gates, delivery per stage, parallel jobs and resume, is documented in [docs/blueprints.md](docs/blueprints.md). The OAuth token stays in an environment variable, so no credentials are written to this volume.

**The fallback is a fresh session with a handoff.** When resume fails, or a future harness cannot resume, the stage starts a new session given the task, the previous stage's `result.json`, the stage outputs so far and the diff since the task began. This costs more tokens but keeps every stage runnable.

**Harness interface.** Every agent harness sits behind one Go interface, so adding one later does not touch the engine:

```go
type Harness interface {
    // Start runs one agent session inside the sandbox and streams events.
    Start(ctx context.Context, sb sandbox.Sandbox, req SessionRequest) (Session, error)
}

type SessionRequest struct {
    SystemPrompt string            // worker.md body
    Prompt       string            // task, stage prompt, inputs
    Model        string
    Reasoning    string            // harness.reasoningLevel, if set
    MCPServers   map[string]MCPServer
    Skills       []SkillDir        // worker skills shadow factory skills on name collision
    ResumeID     string            // continue an inline stage in the same session
}

type Session interface {
    Events() <-chan Event          // tool calls, messages, token usage
    Wait() (Result, error)         // final message, structured outputs, cost
}
```

**Claude Code adapter.** The first adapter runs Claude Code in headless print mode inside the container with streaming JSON output, passes the worker prompt as an appended system prompt, writes an MCP config file for the effective `mcpServers`, and copies skills into the session's skills directory. It saves the session ID so an inline stage can resume the same conversation. Permission prompts are skipped because the container is the security boundary. Confirm exact flag names against the installed Claude Code version when building the adapter.

**Authentication.** v1 signs Claude Code in with the user's own Enterprise seat, not an API key. The user runs `claude setup-token` once in a browser, which goes through the normal SSO sign-in, and stores the one-year token with `fctl`'s secrets provider. The engine then:

- injects the token into Claude Code containers as `CLAUDE_CODE_OAUTH_TOKEN`, and into no other container;
- removes `ANTHROPIC_API_KEY`, `ANTHROPIC_AUTH_TOKEN` and similar variables from those containers, because they take priority over the token;
- never passes `--bare`, which ignores the token;
- never reads the token itself or uses it for its own API calls;
- runs a preflight check before each run (also available as `fctl auth check`), so an expired or revoked token fails in seconds rather than mid-stage, and warns 30 days before the one-year expiry using the date recorded when the token was stored.

All factory usage counts against that seat, and headless usage on subscription plans may draw from a separate monthly allowance. Run records track turns and tokens per run, so heavy factories show up early.

**Network policies (M4).** A worker's effective `networkPolicy` (factory top level → worker; `null` inherits, `{}` is a value) is an allowlist. fctl reads it as: allowed = the harness's **platform hosts** ∪ `allowedHosts`, minus `deniedHosts`. `{}` allows the platform hosts only. A policy with `deniedHosts` and no `allowedHosts` also allows only the platform hosts, and gets a warning, because reading a bare deny list as "allow everything else" would make one added key flip deny-all into allow-all. Denying a platform host is an error. The platform hosts are what the effective harness needs to reach its model, declared by each adapter in its `harness.Descriptor` (Claude Code: `api.anthropic.com`). Entries are literal hostnames or IP addresses matched exactly, case-insensitively, without a trailing dot, on any port; wildcards, schemes, paths and ports are errors.

- The proxy is a small Go program in this repository (`internal/egress`, `cmd/fctl-egress`), shipped as a multi-arch `FROM scratch` image, `ghcr.io/ringmaster217/fctl-egress`, pinned by digest in `pkg/sandbox/egress` (`FCTL_EGRESS_IMAGE` overrides it with another digest-pinned reference). It serves HTTP `CONNECT` and plain HTTP forwarding, never terminates TLS, resolves names itself, dials only the address it checked, and always refuses loopback and link-local addresses (including cloud metadata at `169.254.169.254`). Listed hosts may resolve to other private ranges, so internal registries work. It writes one JSON line per decision.
- The backend sets `HTTPS_PROXY`, `HTTP_PROXY` and `ALL_PROXY` (and their lowercase forms, which curl and wget read) plus `NODE_USE_ENV_PROXY=1` on every container under a policy, with `NO_PROXY` empty. A tool that ignores them cannot reach anything, because the internal network has no route out: policies fail closed.
- One proxy serves each distinct policy in a run. It starts the first time a container needs it, and `Sweep` removes it with the run's networks. If it cannot start or dies, the stage fails with `sandbox-failed`; fctl never falls back to full egress.
- A worker's effective policy covers its agent containers, its `setupCommands`, its script stages and script gates, and `fctl runner shell --worker <name>`. A sandboxed judge gets the factory's top-level policy, since scorers declare none. The utility container behind the router and classification judges runs at platform-only whenever the factory has any policy. fctl's own clone, commit, push and tools containers keep full egress. Factories without a policy run exactly as before: no proxy, no internal network.
- Denied requests become `egress.denied` events, `fctl runs show` gains an Egress section, and a failed setup, script or agent stage that had denials names the denied host in its error.

**Model calls outside agents.** The router and scorers need short, single-turn model calls. They go through a `Completer` interface in `pkg/llm`, so the same code runs on either backend:

| Backend | When | How |
| --- | --- | --- |
| Claude Code | v1 | Claude Code in headless mode with JSON output, inside a minimal utility container with no workspace, no tools and the same token |
| Anthropic API | Once API keys or a cloud provider exist | Direct calls through the Go SDK |

The Claude Code backend starts a process per call, so it is slower. The utility container stays up for the length of a run, and router prompts are kept small.

**`model` versus `harness`.** A worker with only `model` runs on the default harness, which v1 defines as Claude Code. A worker with `harness.type` selects an adapter by name; an unknown type fails at validation time, not mid-run.

**Adding harnesses.** Claude Code is the only adapter in v1, but nothing outside `pkg/harness/claudecode` may depend on it. Three rules keep the path to more harnesses open:

- Adapters register under their `harness.type` name, and the engine looks them up in the registry rather than importing one directly.
- Each adapter declares its capabilities: session resume, MCP servers, skills, reasoning levels. Validation rejects a worker that needs a capability its harness lacks, and the engine falls back where it safely can, for example starting a fresh session with a summary when resume is unsupported.
- A shared conformance suite in `pkg/harness/harnesstest` runs every adapter through the same scripted tasks. A new adapter is done when it passes the suite. `harnesstest.Run(t, factory)` runs one scenario per contract point, skips scenarios for capabilities the descriptor does not claim while checking that a request needing one fails before anything starts, and runs against the fake adapter in `make test` and against Claude Code nightly (M4, [docs/harnesses.md](docs/harnesses.md)).
- Each adapter also declares its platform hosts, the hosts its sessions must reach under any network policy.

**Stage outputs.** Each stage declares `outputs` in plain language, which agents do not reliably produce in a fixed shape. The engine appends an instruction to every stage prompt to finish by writing a JSON object to `/factory/out/result.json` with a `summary`, any named artifacts, and a PR title and body when the stage changed code. If the file is missing, the engine falls back to the final assistant message. This is the contract child runs use to hand results back.

## Blueprint engine

v1 uses a deterministic state machine that calls a model only at decision points. The foreman's judgment is applied at those points, but the engine, not an agent, owns the graph walk.

**Why not let the foreman agent drive.** The spec allows the foreman to steer work through the blueprint itself. Giving an agent a "dispatch stage" tool is the most faithful option, but it is hard to test, hard to resume after a crash, and hard to explain when it goes wrong. A state machine gives us saved state at every step, replayable tests with a fake router, and a clear audit trail. We can revisit an agent-driven foreman after v1, using the same stage executor underneath.

**Stage step.** For each stage the engine does the following:

1. Build the stage prompt from the stage `prompt` (inline or `{file: ...}`), the declared `inputs`, and outputs collected so far.
2. If the stage's worker equals the scope's worker, run it **inline**: resume that worker's existing harness session. Otherwise start a **child run**: a new sandbox and session for the stage's worker, with its own model, secrets and runner.
3. Collect the stage result using the output contract from the execution model.
4. Check the stage's `gates` in order. A gate opens when its `when` holds, or always when `when` is omitted. An open gate saves the run as `awaiting_gate` and stops until a human answers. A script gate never waits: it runs its script and records the exit code (see Scripts below).
5. Choose the next edge. A single `to` is taken directly. When the stage has a script (a script stage or a script gate), its conditional edges are matched on the exit code without a model call. Otherwise a conditional list is sent to the router, which returns one stage name or `end`.
6. Save state and emit events, then continue. Reaching `end` completes the current scope and hands control back to the parent scope's `to`.

**How M2 builds it** ([plan_m2.md](plan_m2.md) has the full list of decisions):

- The state machine is a pure reducer in `pkg/blueprint/walk`: `Apply(state, event)` folds an event into the state and `Next(state)` returns the actions to take, with no I/O, clock or randomness. Replaying the event log is the resume path.
- A foreman-only factory and a `--worker` run are a one-stage blueprint, `start → <worker> → end`, walked by the same engine, so M1-style runs resume too.
- Every stage attempt gets a fresh workspace volume, cloned from the latest bundle (GitHub for the first stage), and runs its runner's `setupCommands`.
- Sessions live in one harness-state volume per scope instance. Inline stages of a scope resume its session; the root scope's session is the foreman's. Child runs start a fresh session on every visit, and a revisit's prompt carries that stage's previous result and the gate answers since.
- Delivery happens per stage: after a stage that changed code since the last delivery, a non-`report` mode delivers. The first push opens the pull request and later pushes fast-forward the same branch, so a later stage can link it. The stage level joins the mode cascade between the `--deliver` flag and the worker.

**Router.** `pkg/router` makes two kinds of decisions: whether a gate's `when` holds, and which conditional edge to take. Each is a single call through the model client using the foreman's model and system prompt, given the stage outputs, the task, any gate answers, and the candidate edges in order. The model must answer with structured JSON such as `{"next": "implement", "reason": "..."}`. The engine rejects any answer that is not a listed target, retries once, and then fails the run rather than guessing. Every decision and its reason is stored, so `fctl runs show` can explain the path a task took.

**User overrides.** The spec lets a requester ask to skip or reorder steps. v1 supports this explicitly with `fctl run --start-at <stage>` and `--skip <stage>`, rather than letting free text change routing.

**Gates.** An open gate prints the gate's `prompt` and expected `outputs` in the terminal and waits for an answer. If the terminal closes or the user presses Ctrl-C, the run is saved as `awaiting_gate`, and `fctl runs resume <id>` asks the question again. Without a terminal the run pauses as `awaiting_gate` straight away and `fctl run` exits with code 3, so scripts can tell a pause from a failure (1) and Ctrl-C (130); `fctl runs resume <id> --answer "..."` (or `--answer-file`) answers without a prompt. Gate answers are available to later edge conditions by gate name. Other answer channels, such as Slack or GitHub comments, plug in later behind a `GateResponder` interface.

**Parallel scopes.** A nested-scope stage with `x-fctl: {parallel: true}` runs every direct child at once and joins them before the scope's `to`. The children are written as one unconditional chain (start → a → b → … → end) so a runtime that ignores `x-fctl` still runs them, one after another; fctl ignores that order. Each child is one job: a leaf, or a nested scope that runs its own stages in sequence. Rules:

- Every direct child runs as a child run, even when its worker is the scope's worker, because two jobs cannot share one harness session.
- Every job starts from the same bundle. At most one direct child may change code; the others set `x-fctl: {readOnly: true}` (or are script stages) and their bundles are discarded. The writer's bundle becomes the scope's result, so no merge step is needed.
- The scope's output is every job's `result.json`, keyed by stage name, and the scope's edges and gates see all of them.
- If any job fails, the engine cancels the others and the scope stage fails.
- Each child counts as one stage start toward `maxStageVisits`.
- Direct children have no gates, since their edges cannot route. Gates on the parallel scope stage run after the join.

**Scripts.** `x-fctl.script` on a gate or on a leaf stage runs a deterministic check instead of asking a person or an agent. The value is an inline command run with `sh -c`, or `{file: path}` relative to the factory root, run directly. `timeout` defaults to 30 minutes. The script runs in a sandbox built from the effective runner of the stage's worker (for a gate on a scope stage, the scope's worker), on the stage's resulting workspace, after `setupCommands`. It receives that worker's secrets, never the Claude Code or GitHub tokens, and its workspace changes are always discarded. The exit code and the tail of its output are stored as the gate's or stage's result, and later stages receive them as input, so a stage the run loops back to sees why a check failed. A script stage starts no agent: its `worker` picks the runner and secrets, and its spec-required `prompt` is only for runtimes without `x-fctl`. A stage has at most one script, its own or one script gate, and a script gate takes no `when`.

**Exit-code routing.** A conditional edge with `x-fctl: {exitCode: 0}`, a list such as `[1, 2]`, or `any` is matched against the stage's script exit code. The first match in order wins. `when` stays as the human-readable label. A stage with a script either has a single `to` or puts `exitCode` on every conditional edge, and an exit code no edge matches fails the run. `fctl validate` warns when some exit codes match no edge or an edge can never match.

**Loops.** Edges may point back to earlier stages, such as spec → spec on "revise". A per-run limit on stage visits (default 5, configurable under an `x-fctl` extension key) prevents runaway loops.

## Task delivery

Not every task should end in a pull request, so each task ends in one of five delivery modes. The mode is a policy `fctl` enforces, set in the factory and overridable per run.

| Mode | Result | Pushes to GitHub |
| --- | --- | --- |
| `report` | A written answer or document in the run record; code changes are discarded | No |
| `local` | Commits on a branch in the workspace, exported to the host as a patch or git bundle | No |
| `draft-pr` | Branch pushed and a draft PR opened | Yes |
| `pr` | Branch pushed and a PR opened for review | Yes |
| `update-pr` | Commits pushed to an existing PR's branch, named with `--pr` | Yes |

**Typical uses.** Questions, investigations and triage use `report`. Spec stages use `report` so the document is reviewed before code. Prompt tuning and experiments use `local`. Review follow-ups use `update-pr`. Risky changes use `draft-pr`, optionally behind a human gate.

**Configuration.** Modes live under an `x-fctl.delivery` extension key. The spec lets core objects carry keys prefixed with `x-` and recommends namespacing runtime settings this way; a test factory with `x-fctl` on the top level and on a blueprint stage passes schema validation. The mode resolves from most to least specific: the `fctl run --deliver <mode>` flag, the blueprint stage, the worker, then the factory default. The v1 default is `draft-pr`. Benchmarks always run as `report` or `local`, whatever the factory says. The settings, where they may appear and how `fctl validate` checks them are documented in [docs/x-fctl.md](docs/x-fctl.md).

```yaml
# factory.yaml
x-fctl:
  delivery: { default: draft-pr }
blueprint:
  stages:
    triage:
      worker: foreman
      x-fctl: { delivery: report }
```

**Intent stays in standard spec fields.** Prompts, `outputs` and blueprint routing still describe what each stage produces, so the factory reads correctly to tools that ignore `x-fctl`. The delivery mode is the enforcement layer on top.

**`fctl`, not the agent, pushes and opens PRs.** The agent commits in the workspace and writes the PR title and body to `result.json`. After the stage, the engine checks the result against the mode, pushes the branch, and opens the PR through the GitHub API. Agent containers never receive GitHub credentials, so `report` and `local` runs cannot push by accident.

**Edge cases.** If a PR mode is set but the workspace has no changes, the run ends with a report explaining why rather than an empty PR. A task that changes several repositories gets one PR per repository, each linking to the others. `update-pr` needs a target PR, so validation accepts it only as a run flag, not as a factory or worker default.

## Automations and triggers

v1 has no automation runtime: every task starts from the terminal. Automation and webhook files are still parsed and validated, so a factory written now keeps working when triggers arrive, and `fctl validate` notes that they will not fire.

**Terminal intake.** `fctl run` takes the task as an argument, from `--file`, or from standard input, and targets the foreman, a named worker, or a blueprint stage.

**Post-v1 design.** Triggers will live in `pkg/triggers` and produce the same `TaskRequest` the terminal path produces, so the engine never knows where a task came from. The likely order is a manual `fctl automation fire` command for testing, then `fctl serve` with cron, custom webhooks and GitHub events. On Kubernetes, `fctl serve` becomes the intake deployment.

**Matching rules for later.** Filter keys combine with AND, and missing keys match everything (SPEC §5.4). Provider event names and filter keys are left to the runtime, so `fctl` must publish its supported list when triggers ship.

## Scorers and benchmarks

Both reuse the engine and the store: scorers read saved transcripts, and benchmarks are ordinary runs started from pinned commits.

**Scorers.** After a run reaches `succeeded` or `failed` (after delivery, never while it waits at a gate), `pkg/score` picks the scorers that target it and samples deterministically by `samplingRate`: an attempt is scored when `sha256(run ID, scorer name, stage, attempt) mod 10000 < samplingRate × 100`, so a re-score compares like with like. A `workers` scorer judges every finished agent attempt of a listed worker, a `stages` scorer every finished attempt of a listed stage, and a `scopeMode: task` scorer the whole run, once, and only when it succeeded. Script stages, skipped stages, failed attempts and cancelled runs are not scored.

Each judge uses the scorer's effective model (`scorer`, then `scorerDefaults`) and, when neither sets one, the foreman's model, recorded with source `foreman`. A scorer with no effective `runner` is a **classification call**: one `Completer` call, through the same model client as the router, with the rubric and label table as the system prompt and a written dossier of the target (task, stage prompt, result, a condensed transcript, deliveries and the diff, capped at 96 KB and marked as data) as the prompt. A scorer with a `runner` is a **sandboxed judge**: a read-only agent session in that runner on the target's code, with the scorer's secrets and MCP servers and never the GitHub token. Sandboxed judges were planned for later, but M3 needs them for benchmark correctness and the stage executor already does the work. Both kinds answer one of the declared label values with a reason; a bad answer is retried once and then recorded as a scoring error, never as a fail. The label maps to its score, which passes at or above `passingScore`. A scorer that sets `secrets` or `mcpServers` without a runner gets `policy.scorer-tools-without-runner`, since a classification call has no tools.

Scores live in a `scores` table, one row per judged target per scoring pass, with a `score.recorded` or `score.skipped` event in the run's log. Each pass records its trigger (`auto`, `fctl score`, `bench`) and the factory hash it used, so a rubric change never overwrites the scores it is compared against. A scoring failure, or Ctrl-C while scoring, never changes the run's status. `fctl score <run-id>` re-scores any saved run, including runs recorded before M3, as a new pass, which is how rubric changes get tested. The details are in [docs/scoring.md](docs/scoring.md).

**Benchmarks.** `fctl bench run <suite>` runs every task in a suite once per configuration. Each trial is an ordinary run whose record names its bench run, configuration, task and trial number:

1. Clone each repository at the task's pinned SHA from `startingRepoRefs`, checking that HEAD equals the pin. A pin must name a repository the factory declares (`policy.bench-pin-repo-undeclared`); a repository cloned without a pin starts at its default branch and is flagged `unpinned` in the report.
2. Apply the configuration's `model` or `harness` overrides for the named workers as a resolution level, `benchmark configuration <name>`, leaving everything else unchanged. A suite with no configurations has one, `factory`.
3. Run the suite's target: a worker, a blueprint stage, or the whole task. Trials deliver as `report` (or `local` with `--deliver local`) whatever the factory says, and never prompt: a task answers gates in advance under `x-fctl.gateAnswers`, and a gate with no answer ends the trial as incomplete.
4. Judge the result against the task's `successCriteria` with the built-in `correctness` scorer (labels `pass`, `partial`, `fail`), a sandboxed judge on the target worker's runner unless `correctnessScorer` or `scorerDefaults` names another, then apply the factory's scorers that target the same worker or stage.
5. Record quality, duration, token use and estimated cost per task and configuration in `bench_runs` and `bench_trials`, so an interrupted suite resumes with `--resume` without repeating paid trials.

`fctl bench report <suite>` prints a comparison table per configuration. `--trials N` repeats each task to measure variance, since single agent runs are noisy. A helper, `fctl bench add --from-run <run-id>`, turns a finished production run into a task file pinned to its starting SHA, which is the cheapest way to grow a suite from real work. The details are in [docs/benchmarks.md](docs/benchmarks.md).

## CLI commands

Commands follow a `fctl <noun> <verb>` pattern, with the most common actions at the top level. Every command takes `--factory <dir>` (default: the nearest parent directory holding `factory.yaml`) and `--output json` for scripting.

| Command | What it does | Milestone |
| --- | --- | --- |
| `fctl init [dir] --repo owner/name [--force]` | Scaffold a minimal factory: `factory.yaml`, a foreman, one Linux runner ([docs/init.md](docs/init.md)) | M0 |
| `fctl validate [--strict] [--explain]` | Schema and invariant checks; `--strict` fails on warnings; `--explain` prints effective configs and their sources, and each blueprint stage's worker, delivery and script ([docs/validate.md](docs/validate.md)) | M0–M2 |
| `fctl graph [--format mermaid\|dot] [--force]` | Print the blueprint as a diagram; `--force` draws an invalid factory ([docs/graph.md](docs/graph.md)) | M0 |
| `fctl auth login` / `github` / `status` / `check` | Store the Claude Code and GitHub tokens, show which are used, and run the preflight on its own ([docs/auth.md](docs/auth.md)) | M1 |
| `fctl secrets set <name>` / `list` / `rm <name>` | Manage secret values in the local secrets file ([docs/secrets.md](docs/secrets.md)) | M1 |
| `fctl runner shell <runner>` | Start a runner's sandbox with setup done and open a shell, for debugging images ([docs/sandbox.md](docs/sandbox.md)) | M1 |
| `fctl run "..."` / `--file task.md` / stdin | Start a task on the foreman or walk the blueprint; `--worker`, `--stage`, `--start-at`, `--skip`, `--deliver`, `--pr`, `--timeout`. Exit 3 when the run waits at a gate ([docs/run.md](docs/run.md), [docs/blueprints.md](docs/blueprints.md)) | M1–M2 |
| `fctl run --issue <ref>`, `fctl backlog list` / `run` | Run one GitHub issue, or work the labelled issues of the factory's repositories one at a time, reporting back on each ([docs/backlog.md](docs/backlog.md)) | After M4 |
| `fctl runs list` / `show <id>` / `logs <id> [-f]` | Inspect runs, the path taken, routing reasons, transcripts and scores; `list --status awaiting_gate`, `list --bench`/`--all` for benchmark trials, `show --all-passes`, `logs --stage`, `logs --judge` ([docs/run.md](docs/run.md#looking-at-runs)) | M1–M3 |
| `fctl runs resume <id>` / `cancel <id>` | Continue a stopped run from its last saved step, answering (`--answer`) or re-asking any open gate, or throw one away ([docs/run.md](docs/run.md#resuming-and-cancelling-a-run)) | M2 |
| `fctl run ... --no-score` | Skip the automatic scoring pass after a run ([docs/scoring.md](docs/scoring.md)) | M3 |
| `fctl score <run-id>` | Score or re-score a saved run as a new pass; `--scorer`, `--sample`, `--dry-run` ([docs/scoring.md](docs/scoring.md)) | M3 |
| `fctl bench run` / `report` / `list` / `add --from-run` | Run a suite's tasks per configuration from pinned commits (`--trials`, `--jobs`, `--resume`, `--dry-run`), compare configurations (`--by-task`, `--format markdown`), list bench runs, and grow suites from real runs ([docs/benchmarks.md](docs/benchmarks.md)) | M3 |
| `fctl runs prune` | Remove stopped runs' volumes and, unless `--volumes-only`, their records and artifacts, plus orphaned containers, volumes and networks; `--older-than`, `--status`, `--dry-run`, `--yes` ([docs/run.md](docs/run.md)) | M4 |
| `fctl runs logs <id> --egress` | Print the egress proxy's decisions for a run ([docs/network.md](docs/network.md)) | M4 |
| `fctl doctor` | Check the host and the factory in order: Docker, images, disk, git identity, tokens, GitHub access, `validate` ([docs/troubleshooting.md](docs/troubleshooting.md)) | M4 |
| `fctl version` | Print the version, commit, build date, Go version, pinned Claude Code version and pinned image digests | M4 |
| `fctl gen-docs` (hidden) | Write the CLI reference in [docs/cli](docs/cli/fctl.md) from the commands' help; a test fails when it is stale | M4 |
| `fctl automation fire`, `fctl serve` | Trigger-based intake | After v1 |

**Interactive output.** `fctl run` shows a live view of the current stage, the active tool call, elapsed time and cost so far. Ctrl-C stops the run cleanly and saves state, so it can be resumed.

## Run state and observability

Every run is an append-only event log plus a small summary row, stored under `~/.fctl/` (or `--state-dir`). The engine never writes to the terminal directly; it publishes events, and the CLI view and the store both subscribe.

- **Run record.** Run ID, factory name and git commit of the factory tree, task, status (`running`, `awaiting_gate`, `succeeded`, `failed`, `cancelled`), current stage, start and end times, total cost.
- **Event log.** Typed events in order: stage started and finished, child run started, harness messages and tool calls, router decisions with reasons, gate opened and answered, scores. Stored in SQLite so `runs list` and filtering are fast.
- **Artifacts.** Full harness transcripts, `result.json` per stage, and setup command output, saved as files next to the database.
- **Resumability.** State is saved after every step of the stage step. Resuming replays the log to rebuild the state machine, then continues from the last completed step. A stage that was mid-flight is restarted from its starting git bundle, not resumed, because a harness session cannot be trusted after a crash; the restart does not count as another visit. Any run that did not succeed can be resumed (`awaiting_gate`, `failed` including `interrupted`, and `cancelled`). Each run records a content hash of the factory tree, and resume refuses a changed factory unless `--allow-factory-change` is given and every stage on the saved path still exists. `fctl runs cancel <id>` throws a run away: it stops a live run's process or marks a stopped run `cancelled`, and removes every volume, harness state included.
- **Reproducibility.** Each run records the factory tree's commit SHA and whether the tree had uncommitted changes, so scores and benchmarks always tie back to an exact factory version.

OpenTelemetry export is deferred to the hosted service, but event types should map cleanly to spans: a run, a stage and a harness session each become one span.

## Security

The container is the security boundary, because agents run with permission prompts turned off. Everything below protects the host, the credentials and the repositories from an agent that does something unexpected.

- **Containers.** Run as uid:gid 1000:1000 whatever the image says, drop all Linux capabilities, set `no-new-privileges`, never mount the Docker socket or the host home directory, and set CPU, memory and process limits from `instanceShape`.
- **Secrets.** Values come from a provider (environment variables or a local file in v1) and are injected only into the containers of workers that list them. The event log and transcripts pass through a redactor that masks every injected value ([docs/secrets.md](docs/secrets.md)).
- **GitHub access.** Use a fine-grained token or GitHub App limited to the factory's repositories, with contents and pull request write only. `fctl auth github` stores it with the secrets provider; otherwise fctl reads `GH_TOKEN` or `GITHUB_TOKEN`. fctl never falls back to `gh auth token`, whose token is far broader ([docs/auth.md](docs/auth.md)). Only fctl holds this token, and it enters only containers built from the git helper image fctl pins by digest. It pushes branches and opens PRs after a stage, never to the default branch, and agent containers receive no GitHub credentials.
- **Network.** Without a `networkPolicy`, containers have full egress. Under one, they reach the outside only through fctl's egress proxy, which allows the harness's platform hosts plus `allowedHosts`: deny-all means no egress except the model API, and allowlists add to that (see Network policies above, [docs/network.md](docs/network.md)).
- **Redaction audit (M4).** [docs/security.md](docs/security.md) lists every output channel (event log, artifacts, transcripts, judge dossiers, scores, terminal and JSON output, error strings, the proxy log, bench reports, gate answers, task files) with the masker that covers it, and `internal/leaktest` plants a canary for every kind of secret and drives each channel with the fake harness. The state directory is `0700`. Anyone who can run `docker inspect` on a live container sees its secrets, and stored git bundles keep whatever the agent committed; both are documented rather than hidden.
- **Threat model (M4).** [docs/security.md](docs/security.md#threat-model) states what fctl trusts (factory files, the host and its Docker daemon, the GitHub and Anthropic APIs) and what it does not (the agent and everything it reads), what it defends, and its known limits: the agent holds the Claude Code token and its worker's secrets, containers share the host kernel on Linux, and allowed hosts are trusted completely.
- **Secrets in a diff (M4).** Before a push, the engine scans the outgoing diff for every injected secret value and its encoded forms. A match blocks the push with reason `secret-in-diff` and names the secret and the file, never the value. A `local` export warns instead.
- **Untrusted input.** Task text, repository files and, later, issue and webhook payloads reach agents as context. They should be clearly marked as data in prompts, and routing decisions should never be driven by instructions found inside them.
- **Hooks and shared components.** Both are rejected in v1, as the spec requires when a runtime cannot enforce them.
- **Claude Code token.** The token acts as the user's seat for a year. Keep it only in the secrets provider and mask it in every log and transcript. If it leaks, sign out of all devices in Claude's account settings to revoke it, then create a new one.
- **Factory repository.** Worker prompts and `setupCommands` decide what agents do and what runs in sandboxes, so the factory repo gets branch protection, required review, and a CI check that runs `fctl validate --strict` on every pull request.

## Releases and supported hosts

Decided for M4 ([plan_m4.md](plan_m4.md)):

- **Hosts.** Linux (x86_64, arm64) with Docker Engine 25 or later, and macOS on Apple Silicon with Docker Desktop, OrbStack or Colima. Intel Macs are best effort. Windows only through WSL2, documented but not tested. Podman and rootless Docker are not supported in v1, and `fctl doctor` says so when it detects them. fctl finds the daemon like the docker CLI: `DOCKER_HOST`, `DOCKER_CONTEXT`, the current docker context, then the default socket ([docs/install.md](docs/install.md#supported-hosts)).
- **Releases.** GoReleaser (pinned) on `v*` tags builds archives for linux and darwin on amd64 and arm64, `checksums.txt` and GitHub build-provenance attestations, as a draft release a person publishes. Release candidates are `v1.0.0-rc.N`. The egress image has its own workflow and `egress/v*` tags, so its digest is pinned in a normal pull request before a release.
- **Install.** `gh release download` plus the checksum check, or `go install github.com/ringmaster217/fctl/cmd/fctl@v1.x`. macOS binaries are not notarized; [docs/install.md](docs/install.md) shows how to clear the quarantine flag.

## Testing strategy

Most tests run without Docker, the network or a model, by putting fakes behind the sandbox, harness and router interfaces. Real end-to-end runs are a separate, slower suite.

| Layer | Approach | Runs in CI |
| --- | --- | --- |
| Parsing and schema validation | Golden tests over `testdata/factories/`: one valid tree per resource type, one invalid tree per rule, each with its expected error | Every push |
| Invariants and resolution | Table-driven tests covering every SPEC §4 override rule and §5 invariant | Every push |
| Blueprint engine | Scripted fake harness and fake router; assert the stage path, saved state and events for branches, loops, gates and resume after a simulated crash | Every push |
| Docker sandbox | Integration tests with a tiny image: setup commands, limits, secrets injection, clone container leaves no credentials in the volume | Every push, behind a build tag |
| Claude Code adapter | Contract tests against recorded stream output; live smoke tests for a headless run and for resuming a session after a container restart; the `pkg/harness/harnesstest` conformance suite (M4) | Nightly |
| Egress proxy | Unit tests with `httptest` upstreams and a fuzz test of request parsing; Docker tests of the internal network, bypass attempts and cleanup | Every push (Docker tests behind a build tag) |
| Redaction | `internal/leaktest`: canaries for every kind of secret pushed through every output channel, then a scan of the state directory and all output | Every push |
| End to end | A sample repo with a known bug; `fctl run` must open a PR whose tests pass | Every pull request from this repository that changes more than docs, every push to `main`, and on demand |

The README and docs examples from the spec repo should also be loaded as fixtures, so the parser stays in step with the published format. All tests run with `go test -race`.

## Milestones

Five milestones take `fctl` from a validator to a hardened runner in about 14 weeks, with a usable v1 at the end of week 12. Each milestone ends with something the team can use on a real repository.

*Chart: A usable v1 lands at the end of week 12 (fctl milestones · 5 phases over 14 weeks)*

The blueprint engine is the longest and riskiest phase, so it gets four weeks. If routing or resume runs long, scoring work can start alongside it, because scoring depends only on the run store from M1.

| Milestone | Delivers | Done when |
| --- | --- | --- |
| M0 Foundations | Module, spec types, parser, schema and invariant validation, `init`, `validate --explain`, `graph` | `fctl validate` passes every valid fixture and reports the expected error for every invalid one |
| M1 Single-worker runs | Docker sandbox, harness interface and registry, Claude Code adapter with setup-token auth and preflight, Claude Code backend for model calls, delivery modes with fctl-owned push and PR creation, secrets, repo checkout, run store, `run`, `runs`, `runner shell` | A foreman-only factory turns a task typed at the terminal into an opened PR on the target repo |
| M2 Blueprint engine | State machine, inline stages with session resume, child runs with git-bundle handoff, router, terminal gates, loop limits, `resume` | The README's triage → spec → implement → handoff blueprint runs end to end, including a gate and a crash-and-resume |
| M3 Scoring and benchmarks | Scorers, `score`, `bench run`, `bench report`, `bench add --from-run` | A three-task suite compares two model configurations and prints a quality and cost table |
| M4 Hardening | Egress proxy with deny-all and allowlist policies, redaction audit, harness conformance suite, error messages, docs, release builds | Another team can install `fctl` and run their own factory from the docs alone |

**After v1**, in likely order: a Kubernetes sandbox backend, trigger-based intake (`automation fire`, then `fctl serve`), a second harness adapter, and the API backend for model calls, which the hosted service needs. Each builds on interfaces defined in M1, so none of them needs engine changes.

## Path to a hosted service

The hosted version runs on Kubernetes: a control-plane deployment built from the same engine packages, with each worker run in its own pod. If the interfaces in this plan hold, the engine, blueprint, router, scoring and benchmark code move over unchanged.

| Concern | CLI backend (v1) | Kubernetes backend |
| --- | --- | --- |
| Sandbox | Docker container per worker run | Pod per worker run, created as a Job for cleanup; a gVisor or Kata runtime class for stronger isolation |
| Workspace | Docker volume | A PersistentVolumeClaim per worker run, plus a harness-state claim per worker scope; git bundles in object storage hand code between runs |
| `instanceShape` | Container CPU and memory limits | Pod resource requests and limits |
| Network policy | Per-run internal Docker network with fctl's egress proxy as the only way out (M4) | A NetworkPolicy that allows egress only to the egress proxy pod |
| Secrets | Environment variables, local file | Kubernetes Secrets synced from a cloud secret manager or Vault |
| Store | SQLite and local files | Postgres and object storage |
| Run queue | In-process channel | Durable queue, so runs survive control-plane restarts |
| Intake and gates | Terminal prompt | API, web UI, Slack and GitHub integrations |
| Events | CLI view | Streaming API and OpenTelemetry |
| Model authentication | The user's own setup-token, for individual use | API keys or a cloud provider such as Bedrock or Vertex; each end user authenticates with their own credentials |

Three decisions made now keep this path open: the engine never touches the terminal, all state goes through the `store` interface, and the CLI talks to the engine only through the same Go API a server would expose. A later `fctl --remote <url>` mode can then send the same commands to the hosted service.

**Keeping the sandbox interface Kubernetes-ready.** The Docker backend should use only operations a pod also offers: create, run a one-shot container before the main one, exec with streamed output, copy files in and out, and delete. Avoid host bind mounts and Docker-only networking, and run the harness as a process the engine attaches to through exec. The Kubernetes backend, built on `k8s.io/client-go`, then becomes a second implementation rather than a redesign.

**Model authentication changes when hosted.** A seat's login token covers one person running `fctl` on their own work. Anthropic's terms for running Claude Code in hosted sandboxes require each end user to authenticate with their own credentials and rule out paying for or routing usage on their behalf. Before the hosted phase, plan for API keys or a cloud provider, switch `pkg/llm` to its API backend, and re-check [Anthropic's legal and compliance page](https://code.claude.com/docs/en/legal-and-compliance), since these rules changed several times in 2026.
