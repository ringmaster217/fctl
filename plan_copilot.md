# Plan: GitHub Copilot CLI as a second harness

## Goal

A worker with `harness.type: copilot` runs on GitHub Copilot CLI and behaves like
a `claude-code` worker: same sandbox, network policy, secret masking, delivery,
blueprints, scoring and benchmarks. A factory that uses only Copilot needs no
Claude seat.

`claude-code` stays the default harness. A bare `model:` still means Claude Code,
so existing factories do not change. The spec schema does not change either:
`harness.type` is already a free string.

Out of scope: the Copilot cloud agent, bring-your-own-key model providers, and
GitHub Enterprise hosts (`GH_HOST`).

## Where the code assumes Claude today

The `harness.Harness` interface and the registry are ready for a second adapter.
These places are not:

| Place | Assumption |
|---|---|
| `pkg/auth` | `ClaudeToken`, `ClaudeEnv`, one-year token lifetime, preflight text, `claudecode.ReservedEnv` |
| `pkg/engine` (`plan.go`, `judge.go`, `masking.go`, `stage.go`) | Every worker's token is a Claude token |
| `pkg/engine/egress.go` | `UtilityEgress` allows the default harness's hosts |
| `pkg/secrets` | One harness token name, `ClaudeCodeToken` |
| `pkg/llm` | The only backend is Claude Code; preflight, routing and judges use it |
| `pkg/validate/policy_checks.go` | Every `reasoningLevel` is checked against Claude's efforts |
| `cmd/fctl` (`authcmd`, `doctor`, `benchcmd`, `versioncmd`, `runcmd`, `scorecmd`) | Claude adapter, token and messages |

## What is known about Copilot CLI

From the T1 spike on release 1.0.129. Details are in `docs/dependencies.md`, "GitHub Copilot CLI: what the spike found".

| Need | Answer |
|---|---|
| Binary | npm platform tarball with its own Node; needs glibc; SHA-256 published |
| Non-interactive run | prompt on stdin, no `-p` |
| Streaming output | `--output-format json` (JSONL); schema ships in the package |
| Model, reasoning | `--model`; `--reasoning-effort` `none` to `max`, per model |
| Resume | `--resume=ID` appends to the session; fork by copying `session-state/<id>` |
| Unattended tools | `--allow-all --no-ask-user` |
| Sign-in | `COPILOT_GITHUB_TOKEN`, fine-grained PAT; classic PATs are refused |
| Instructions, skills | `$COPILOT_HOME/copilot-instructions.md` (every call), `$COPILOT_HOME/skills/` |
| MCP | `--additional-mcp-config`; repository MCP config is skipped in an untrusted folder |
| Repository leaks | `lsp.json` and custom agents' MCP servers run even untrusted: exclude the `lsp` and agent tools |
| Usage and cost | `--usage-output-file`, session totals; cost in AI credits (USD 0.01 each) |
| Hosts | `api.github.com` and the plan's `api*.githubcopilot.com` |

## Tasks

Do them in order. T1 decides details of T3 to T6, so update this plan when it is
done.

### T1: Spike (done)

All eight questions are answered in `docs/dependencies.md`, with recordings in `pkg/harness/copilot/testdata/1.0.129/`. None of the stop conditions applies. Not run: arm64, Individual and Enterprise seats, and a real rate limit.

What it changes below:

- Copilot workers have no subagents: the `task` tool is excluded to keep repository MCP servers out.
- The adapter forks a session by copying it, and subtracts the earlier usage totals.
- Cost is known in USD when `aiCreditsStatus` is `complete`.
- The Copilot token can be read from `/proc` by the agent's shell, like Claude Code's. `docs/security.md` must say so (T7).

### T2: Make the core harness-neutral (done)

No behavior change; Claude Code is still the only adapter.

- Add to `harness.Descriptor`: display name, token secret name, token
  environment variable, login hint, token lifetime (zero means unknown),
  reserved-variable check and reasoning levels.
- `pkg/auth`: replace `ClaudeToken` with `HarnessToken(descriptor, auth, ...)`
  and drive preflight text from the descriptor. Run one token check per
  distinct harness and token among the run's workers, not just the root's.
- `pkg/engine`: resolve, mask and pass each worker's token by its harness.
  Pick the model backend and utility egress from the harness that makes the
  call: the foreman's, for routing and judges.
- `pkg/validate`: check `reasoningLevel` against the worker's harness. Remove
  the import of the Claude adapter.
- Check that container environment and tools mounts from `Prepare` cannot
  collide when one run uses two harnesses.

**Done when** `make test`, `make lint` and `make test-docker` pass and no package
outside `cmd/fctl` and the adapters themselves imports an adapter.

### T3: Copilot adapter (done)

`pkg/harness/copilot`, laid out like `claudecode`:

- `install.go`: pinned version, SHA-256 per platform of the npm platform
  tarball, tools volume `fctl-tools-copilot-<version>-<arch>`, container
  environment.
- `adapter.go`: command line, files copied into `COPILOT_HOME` (instructions,
  MCP config, skills; never into the repository), resetting the other
  configuration there before each session, session environment, forking on
  resume, usage, failure classes.
- `stream.go`: JSONL to harness events, with contract tests on the T1
  recordings.
- Declare `copilot` in `registry.go` with only the capabilities T1 proved and
  the hosts it found. Register it in `runcmd.go` and `scorecmd.go`.
- Refuse worker secrets named `COPILOT_*`, `GH_TOKEN`, `GITHUB_TOKEN` or
  `GH_HOST`.

**Done when** contract tests pass and `TestLiveConformance` passes against
Copilot in Docker, including `platform-only`, `credential-hygiene` and
`bad-credential`.

### T4: Sign-in and CLI (done)

- `fctl auth login --harness copilot` stores `fctl.copilot-token`. Without the
  flag it behaves as today.
- `harness.auth {source: environment}` reads `COPILOT_GITHUB_TOKEN` only.
- Never use the delivery GitHub token as the Copilot token, or the reverse.
- `auth status`, `auth check`, `doctor`, `version`, `explain` and error hints
  cover whichever harnesses the factory uses.

**Done when** golden tests cover a Copilot-only and a mixed factory for `doctor`
and `auth status`, and a missing token names the command that fixes it.

### T5: Copilot model backend (done)

`pkg/llm/copilot`: one call, no tools, in a utility container.

- No schema flag is known, so put the schema in the prompt and extract the JSON
  from the answer. `llm.CompleteChecked` already validates and retries once.
- No no-tools flag is known, so restrict with `--available-tools` and test that
  a prompt asking for a shell command runs nothing.
- Pick a small default model. A model named by a router or judge is passed
  through unchanged.

**Done when** preflight, a router decision and a judge score work with no Claude
token present.

### T6: Usage and cost (done)

Map whatever T1 found into `events.Usage`. If cost in USD is not reported, show
it as unknown, not as `$0.00`, in run summaries and benchmark reports, and do not
rank configurations by a missing cost.

**Done when** `fctl bench report` golden tests cover a Claude and Copilot
comparison.

### T7: Docs, CI and end to end (done except the live draft-PR runs)

- Update `README.md`, `plan.md`, `CHANGELOG.md` and the `docs/` pages for auth,
  harnesses, network, sandbox, security, dependencies, authoring and
  troubleshooting.
- Add Copilot to the nightly conformance workflow, with its own token secret.
- Add one end-to-end run: a Copilot-only factory turns a task into a draft PR.
- Run one blueprint with a Claude worker and a Copilot worker.

**Done when** someone with only a Copilot seat can follow the docs to a draft PR.

## Risks

| Risk | Effect | Response |
|---|---|---|
| JSONL format is undocumented | An upgrade can break parsing | Pin the version; re-record contract tests on every bump |
| Repository MCP config overrides fctl's | A repository can add or replace MCP servers in an agent holding secrets | Block it in T1 or stop; do not ship with a warning only |
| Organization policy disallows fine-grained PATs or Copilot CLI | Users cannot sign in | Check the target organization during T1 |
| Model calls through an agent CLI are less strict | Invalid router or judge answers | Validate and retry; fail clearly |
| Copilot's hosts are broader than one API host | A weaker network policy than Claude Code's | List the hosts in `docs/network.md`; avoid `github.com` if T1 allows |

## Needed before starting

- A Copilot seat and a fine-grained PAT with "Copilot Requests", for T1.
- A second such token as a CI secret, for T7.
