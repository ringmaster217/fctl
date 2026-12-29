# Harnesses

A harness is the agent program a worker runs: `harness.type` in the factory.
fctl ships two: `claude-code` (the default) and `copilot` (GitHub Copilot
CLI). Each type has an adapter in `pkg/harness` that runs one agent session
inside a sandbox and reports what the agent did.
The engine talks only to the interface below, so adding a harness means
writing an adapter and passing the conformance suite. The engine does not
change.

## The interface

```go
type Harness interface {
	Type() string
	Prepare(ctx context.Context, b sandbox.Backend, platform string) (Install, error)
	Start(ctx context.Context, sb sandbox.Sandbox, req SessionRequest) (Session, error)
}

type Session interface {
	Events() <-chan Event
	Wait() (Result, error)
}
```

- `Prepare` runs once per run, before any agent container starts. It makes
  the harness available to agent containers and returns an `Install`: the
  mounts, the environment, and the binary path the image preflight checks.
  Each adapter downloads its pinned release into a read-only tools volume
  (docs/sandbox.md, "The tools volume").
- `Start` runs one session in a sandbox the engine has already started.
  `SessionRequest` holds:
  - the system prompt, the prompt and the model
  - the reasoning level
  - the MCP servers and skills
  - a session ID to resume
  - the working directory
  - the worker's environment
  - the harness credential
  - the transcript writer

  `Start` returns once the session is running. Errors that stop a session
  before it runs, such as a bad request or a missing credential, come back
  from `Start`.
- `Events` delivers what the agent does, in order:
  - `init`, first, carrying the session ID
  - messages
  - each tool call when it starts and when it finishes
  - `usage`, carrying the session's running total

  The channel is closed when the session ends, **before** `Wait` returns.
- `Wait` blocks until the session ends and returns the `Result`: the final
  message, the session ID, the number of turns, the usage, and whether the
  harness reported the task as failed.
- Everything the harness prints goes to `req.Transcript` unchanged. The
  engine wraps that writer in the run's redactor. The adapter never writes
  the credential anywhere itself.

## Capabilities

A harness type is declared in `pkg/harness/registry.go` with a `Descriptor`:

| Field | Meaning |
|---|---|
| `Type` | The `harness.type` name. |
| `Capabilities.Resume` | It can continue a session by ID (`SessionRequest.ResumeID`). Without it, a restarted stage starts a fresh session with the restart prompt. |
| `Capabilities.MCPServers` | It can start the worker's MCP servers. |
| `Capabilities.Skills` | It can load the worker's skill directories. |
| `Capabilities.ReasoningLevels` | It accepts `harness.reasoningLevel`. |
| `PlatformHosts` | The hosts its sessions must reach to talk to their model. Every network policy allows them (docs/network.md). |
| `Name`, `APIName` | The harness and its model service, as messages name them. |
| `TokenSecret` | The secret `fctl auth login` stores its token under. |
| `TokenEnv` | The host variable `harness.auth: {source: environment}` reads. |
| `LoginSteps` | The commands that get a token and store it, for error messages. |
| `TokenLifetime` | How long a token lasts, for expiry warnings. Zero when fctl cannot know. |
| `Reserved` | The secret names a worker on this harness may not use, because they would change its sign-in or configuration. |
| `Efforts`, `EffortAliases` | The `harness.reasoningLevel` values it takes. Validation and the adapter both use them. |

Everything outside the adapters and `cmd/fctl` reads the descriptor, so
auth, preflight, validation and the engine work for any declared type. One
run can use several harnesses: each worker's token, secrets, egress and
tools volume follow its own harness. Routing and classification judges call
the model of the harness that asks, with that harness's token.

The adapter returned by `Registry.Lookup` refuses a request that needs a
capability its descriptor does not claim. The error wraps
`harness.ErrUnsupported`, and neither the adapter nor the sandbox has seen
the request. `Registry.Check` answers the same question from the type's name
alone, for validation. No diagnostic needs it yet, because both adapters
support everything.

## Choosing a harness

A worker runs on the harness its `harness.type` names, after
[resolution](resolution.md): `claude-code` (the default) or `copilot`. A
factory can use both, and a blueprint's stages can mix them; it then needs a
token for each ([auth.md](auth.md)).

```yaml
# factory.yaml: everything on Copilot CLI
workerDefaults:
  harness:
    type: copilot
    model: claude-sonnet-5.5
```

```yaml
# a worker.md: this worker on Claude Code instead
harness:
  type: claude-code
  model: claude-sonnet-5-5
```

- Model IDs belong to the harness (`claude-sonnet-5-5` for Claude Code,
  `claude-sonnet-5.5` for Copilot). fctl passes them on without checking.
- `model: X` on its own means **Claude Code** running X, as the spec says. To
  change only a Copilot worker's model, write `harness: {model: X}`.
- Changing only `harness.type` keeps the inherited `model` and `auth`, so set
  them together.
- The foreman's harness also makes routing and gate decisions and runs the
  judges.

## Copilot CLI

`pkg/harness/copilot` differs from the Claude Code adapter where the CLI
does (docs/dependencies.md has what was checked):

- **No subagents.** The `task`, agent and workflow tools and `lsp` are
  excluded, because through them a repository could run its own programs with
  the Copilot token.
- **Configuration is rebuilt for each session.** Everything in `COPILOT_HOME`
  except the saved sessions is removed, then fctl writes the worker's prompt
  as the CLI's instructions, with the MCP servers and skills.
- **Resume forks.** The CLI has no fork flag, so the adapter copies the saved
  session to a new ID and resumes the copy.
- **Usage arrives at the end.** Token counts and cost are read from the
  CLI's usage file when the session ends, less what a resumed session had
  already used. A session that is cancelled or times out reports none, and
  its cost shows as unknown. Cost is AI credits at USD 0.01 each.
- **Model calls** (preflight, routing, gates, judges) run the CLI with no
  tools. It takes no schema, so the schema goes into the prompt and fctl
  checks the answer, asking once more if it does not match. The default model
  is `claude-haiku-5.5`; the account's Copilot policy must allow it.

## Failure classes

Adapters wrap one of these errors so that the engine and the CLI can
explain a failed session without knowing which harness it was:

| Error | Meaning | Run failure reason |
|---|---|---|
| `ErrAuth` | The harness could not sign in. | `auth` |
| `ErrRateLimit` | The harness hit a rate or usage limit. | `rate-limited` |
| `ErrTimeout` | The run's time limit was reached mid-session. | `timeout` |
| `ErrNoResult` | The harness exited without a result. | `agent-failed` |
| `ErrFailed` | The harness reported the task as failed. | `agent-failed` |
| `ErrUnsupported` | The request needs a capability the descriptor lacks. Nothing ran. | `agent-failed` |
| `ErrResumeFailed` | The session to resume no longer exists. Nothing ran. | None: the engine starts a fresh session with the restart prompt. |

A cancelled context ends the session with the context's error.

## The registry

`harness.Builtin` holds every declared type. An adapter can only register a
declared type, so the names validation accepts and the adapters the engine
can run never drift apart. The commands that run sessions (`fctl run` and
`fctl score`) register the adapters in a fresh registry
(`cmd/fctl/harnesses.go`, the one place that imports them, with the model
backends). Tests make their own registry with `harness.NewRegistry`. They
declare extra types with `Declare` and register the fake adapter
(`pkg/harness/fake`) under any type name.

## The conformance suite

`pkg/harness/harnesstest` checks an adapter against the contract above. It
drives a real agent with plain-language prompts. The scenarios are:

| Scenario | Checks |
|---|---|
| `session` | The agent writes `result.json` in the working directory. `init` comes first, with a session ID. A usage event arrives before the channel closes. `Events` closes before `Wait` returns. `FinalMessage`, `Turns` and `SessionID` are set. The raw stream reaches the transcript. |
| `resume` (if claimed) | A second turn, resumed by ID, recalls a word from the first. |
| `resume-unknown` (if claimed) | Resuming an unknown ID gives `ErrResumeFailed`. |
| `mcp-tool` (if claimed) | The agent calls a stdio MCP server's tool and reports what it returns. The server's environment arrives. |
| `skill` (if claimed) | The agent reads a file from a skill's directory. |
| `reasoning` (if claimed) | A reasoning level is accepted. |
| `unsupported` | Under a descriptor that claims nothing, each capability's request fails with `ErrUnsupported` before the adapter or the sandbox sees it. |
| `bad-credential` | A well-formed but invalid credential gives `ErrAuth`, and does not appear in the output. |
| `cancel` | Cancelling the context while the agent runs `sleep` ends the session within 30 seconds, and no harness or tool process is left in the container. |
| `credential-hygiene` | The credential appears in no event, result, error or transcript, in any encoding `internal/leaktest` knows. |
| `api-key-env` | A variable that would override the harness's sign-in (`Config.OverrideEnv`, by default `ANTHROPIC_API_KEY`) in the request's environment never reaches the harness process: either the adapter refuses the request, or the agent sees the variable unset. |
| `platform-only` | A session works under a policy that allows only the platform hosts. |

Three runs use the suite:

| Test | Adapter | Where | When |
|---|---|---|---|
| `TestFakeConformance` | The fake, with scripts that answer the prompts | The fake sandbox backend | `make test` |
| `TestDockerFakeConformance` | The same fake | Docker, behind a real egress proxy | `make test-docker` |
| `TestLiveConformance` | Claude Code and Copilot CLI | Docker | Nightly (`.github/workflows/conformance.yml`, with the e2e tokens) |

`TestBrokenFakes` checks that the suite catches what it is for. It breaks
the fake in three ways, and each one must fail its scenario:

- events delivered after `Wait` returns
- an `init` without a session ID
- the credential in an event

To run the live suite yourself:

```sh
FCTL_EGRESS_IMAGE=$(make -s egress-image) CLAUDE_CODE_OAUTH_TOKEN=... \
  go test -tags live,docker -v ./pkg/harness/claudecode -run TestLiveConformance
```

For Copilot CLI, with its model calls:

```sh
FCTL_EGRESS_IMAGE=$(make -s egress-image) COPILOT_GITHUB_TOKEN=... \
  go test -tags live,docker -v -run TestLive ./pkg/harness/copilot ./pkg/llm/copilot
```

Without `FCTL_EGRESS_IMAGE` the platform-only scenario is skipped.
`FCTL_LIVE_MODEL` picks Claude Code's model (default `haiku`) and
`FCTL_LIVE_COPILOT_MODEL` Copilot's.

### Running the suite against a new adapter

1. Declare the type in `pkg/harness/registry.go`. List only the capabilities
   the adapter really supports, and the hosts its sessions need.
2. Write the adapter. Wrap the failure classes above. Close `Events` before
   `Wait` returns. Keep the credential out of every event, error and
   transcript line. Refuse, or drop, environment variables that would
   override the harness's own sign-in.
3. Add a test that calls `harnesstest.Run` with a `Config`:
   - the adapter and its descriptor
   - a `Sandbox` function: `harnesstest.BackendSandbox(backend, image, install, platformHosts)` starts agent containers the way the engine does
   - the working directory
   - a credential
   - for a container backend, `Leftover: harnesstest.LeftoverMatching(binaryPath)`

   The MCP scenario uses a Node.js server by default (`NodeMCPServer`). An
   image without `node` needs its own `Config.MCPServer`.
4. Register the adapter and its model backend in `cmd/fctl/harnesses.go`. Run the live suite in a nightly
   workflow, like `conformance.yml`.
