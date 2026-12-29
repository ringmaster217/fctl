# Dependencies

Checked Dec 15, 2026, and the M1 modules again on Dec 21, 2026, with `go list -m -json <module>@latest`, licenses read from each module's `LICENSE` file, repository status from the GitHub API. Re-run this check when a milestone adds a dependency.

**Toolchain:** Go 1.27 (`go 1.27` in `go.mod`; 1.27.5 tested). Lint: golangci-lint v2.15.0, pinned in the Makefile and `.github/workflows/ci.yml`.

All licenses below are permissive (MIT, BSD-3-Clause or Apache-2.0). None needs legal review.

| Module | Version | Released | License | Added in | Notes |
| --- | --- | --- | --- | --- | --- |
| `github.com/spf13/cobra` | v1.10.2 | 2025-12-03 | Apache-2.0 | T1 (in `go.mod`) | Pulls in `spf13/pflag` and, on Windows, `inconshreveable/mousetrap`. |
| `go.yaml.in/yaml/v3` | v3.0.6 | 2026-10-13 | MIT | T5 | **Replaces `gopkg.in/yaml.v3`** (see below). |
| `github.com/santhosh-tekuri/jsonschema/v6` | v6.0.3 | 2026-06-28 | Apache-2.0 | T2 (in `go.mod`) | JSON Schema 2020-12. Pulls in `golang.org/x/text` v0.14.0 (BSD-3-Clause, transitive). |
| `github.com/moby/moby/client` | v0.6.4 | 2026-12-10 | Apache-2.0 | T28 | **Replaces `github.com/docker/docker/client`** (see below). Pulls in `github.com/moby/moby/api` v1.57.1 (Apache-2.0) and the OpenTelemetry HTTP modules (Apache-2.0), all transitive. Re-checked Dec 21: still the latest. |
| `github.com/google/go-github/v93` | v93.0.0 | 2026-10-15 | BSD-3-Clause | T33 | Import path carries the major version. plan.md's `github.com/google/go-github` has no version suffix, which would resolve to a stale v17. Re-checked Dec 21: no v94 exists yet. |
| `github.com/anthropics/anthropic-sdk-go` | v1.84.0 | 2026-10-20 | MIT | After v1 | Only needed for the API backend of `pkg/llm`. |
| `modernc.org/sqlite` | v1.64.0 | 2026-12-01 | BSD-3-Clause | T26 | Pure Go, no cgo. Re-checked Dec 21: still the latest. |
| `golang.org/x/term` | v0.49.0 | 2026-12-09 | BSD-3-Clause | T27 | Reads secrets and tokens without echo; raw mode for `runner shell` and terminal detection for the live view. |
| `github.com/robfig/cron/v3` | v3.0.1 | 2020-01-04 | MIT | After v1 | Not archived, but the last release is almost seven years old and the last push was July 2024. Re-evaluate when triggers are built. |

## Changes from plan.md

- **YAML:** `gopkg.in/yaml.v3` was archived by its maintainer (`go-yaml/yaml`, archived, last release May 2022). The `yaml/go-yaml` organization maintains `go.yaml.in/yaml/v3` as a compatible fork with the same API, so T5's `yaml.Node` approach is unchanged. Only the import path differs.
- **Docker client:** `github.com/docker/docker` is still published as `v28.5.2+incompatible`. The Moby project now publishes the client as its own module, `github.com/moby/moby/client`, which is the one to use. It is still v0.x, so expect API changes between releases; M1 should pin it and isolate it behind `pkg/sandbox`.
- **go-github:** use the versioned import path `github.com/google/go-github/v93`. Majors are released often, so M1 should re-check the latest major when it adds the dependency.

## What each task adds

`go mod tidy` removes modules that nothing imports, so each task adds its own dependency in the change that first uses it.

- **T1:** `github.com/spf13/cobra`.
- **T2:** `github.com/santhosh-tekuri/jsonschema/v6` (and transitively `golang.org/x/text`).
- **T5:** `go.yaml.in/yaml/v3`.
- **T26:** `modernc.org/sqlite`.
- **T27:** `golang.org/x/term`.
- **T28:** `github.com/moby/moby/client` (and transitively `github.com/moby/moby/api`).
- **T33:** `github.com/google/go-github/v93`.

## Images and binaries M1 pins

These are not Go modules, but they are pinned the same way and re-checked when bumped. [sandbox.md](sandbox.md) says why each was chosen.

| What | Pinned value | Where |
| --- | --- | --- |
| Git helper image | `docker.io/alpine/git@sha256:9715cfe170c5ace9f686bf65e325bca30296b8ad7ba20a910e4db2df17a224d5` (git 2.56.1, Alpine 3.25.1) | `pkg/workspace` |
| Claude Code | 2.1.353, native binary, SHA-256 per platform from the release manifest | `pkg/harness/claudecode` |
| GitHub Copilot CLI | 1.0.129, npm platform tarball, SHA-256 per platform from the release's `SHA256SUMS.txt` | `pkg/harness/copilot` |
| Integration-test image | `docker.io/library/busybox@sha256:5b0da975d434fb4475a57a353c505122dffbe8b066b7414a3a4391e20bc41028` (1.37) | `pkg/sandbox/docker` tests |

## GitHub Copilot CLI: what the spike found

Checked Dec 28, 2026, by running release 1.0.129 (the latest stable) on linux/amd64 in Debian bookworm containers with a fine-grained PAT on a Copilot Business seat. Recordings are in `pkg/harness/copilot/testdata/1.0.129/`. arm64, and Copilot Individual and Enterprise seats, have not been run.

### Binary

- Each release has `copilot-linux-{x64,arm64}.tar.gz` (one self-contained binary that unpacks about 380 MB into a cache on first run) and `github-copilot-<version>-linux-{x64,arm64}.tgz` (the same package already unpacked, with its own Node runtime). `SHA256SUMS.txt` covers both.
- fctl uses the `.tgz`: unpacking needs only `tar`, so the Alpine helper image can install it, and it runs from a read-only mount with nothing written to the home directory. The command is `prebuilds/linux-<x64|arm64>/copilot-node index.js`.
- It needs glibc and no system Node. fctl runner images already need glibc.

### Output

- `--output-format json` writes one JSON event per line. The schema ships in the package (`schemas/session-events.schema.json`).
- `session.start` has the session ID; `tool.execution_start` and `tool.execution_complete` (`success`, `result.content`) are tool calls; `assistant.message` is text; `result` ends the run with `exitCode`. Events marked `ephemeral` are progress only. A subagent's events have a top-level `agentId`.
- Token counts are not in the stream. `--usage-output-file` writes them, with the cost as `totalNanoAiu`. `inputTokens` includes cache reads and writes. The figures are totals for the whole session, so a resumed call reports earlier calls again.
- Each call that ends writes a `session.shutdown` event to `session-state/<id>/events.jsonl` whose `accountingSnapshot` holds the same session totals; the adapter subtracts the last one from a resumed call. Cost is in AI credits (`totalNanoAiu` / 10^9). GitHub prices one credit at USD 0.01 ([billing](https://docs.github.com/copilot/concepts/billing)). `aiCreditsStatus` is `complete` when every call reported a cost.

### Prompt, sessions and instructions

- The prompt works on stdin without `-p`; 210 KB was accepted. An argument to `-p` would be limited to 128 KiB by Linux.
- `$COPILOT_HOME/copilot-instructions.md` is read on every call, including a resumed one.
- `--resume=<id>` works after a container restart with a kept home volume. It appends to the same session; there is no fork flag. Copying `session-state/<id>` to a new UUID, with the ID replaced in its files, gives a fork that leaves the original unchanged. The fork resumes when everything else in `COPILOT_HOME` has been removed, `session-store.db` included.

### Failures

| Case | Exit | What it looks like |
| --- | --- | --- |
| Token refused | 1 | stderr: `Authentication token found but could not be validated` … `Bad credentials` |
| No token | 1 | stderr: `No authentication information found` |
| Classic PAT | 1 | stderr: `Classic Personal Access Tokens (ghp_) are not supported` |
| Unknown session ID | 1 | stderr: `No session, task, or name matched '<id>'` |
| Unknown model | 1 | event `session.error`, `errorType: "query"` |
| Reasoning level the model lacks | 1 | stderr: `Reasoning effort "minimal" is not supported for model …` |
| Rate, quota or credit limit | not reproduced | the schema gives `session.error` with `errorType` `rate_limit`, `quota` or `session_limits` |

### Keeping the repository out

The adapter never trusts the folder (no `--trust-folder`, no `COPILOT_ALLOW_ALL=true`), which skips the repository's `.mcp.json`, `.github/mcp.json`, hooks and `.github/copilot/settings.json`. `--allow-all` does not trust it. An untrusted folder does not block or prompt. Two things still ran in an untrusted folder:

- **Language servers** in `.github/lsp.json`, started when the model calls the `lsp` tool, with the Copilot token in their environment. `--excluded-tools=lsp` stops them, including in subagents.
- **MCP servers declared by a repository custom agent** (`.github/agents/`, `.claude/agents/`), started when the model starts that agent. No flag or setting disables repository agents, so the adapter excludes the `task` tool and the other agent and workflow tools. Copilot workers therefore have no subagents. With those excluded, asking for the agent, a skill with `context: fork` and `/agent` all failed to start it.

Repository skills, custom instructions and `.claude/commands` are read, as Claude Code reads them. Re-check all of this on every version bump.

`--disable-builtin-mcps` turns off the built-in GitHub MCP server, which would otherwise act with the Copilot token. `--secret-env-vars=COPILOT_GITHUB_TOKEN` keeps the token out of shell and MCP server environments. A shell command can still read it from the CLI's `/proc/<pid>/environ`.

fctl's MCP servers go in with `--additional-mcp-config @<file>` and its skills in `$COPILOT_HOME/skills/`; both were run.

### Network

Run behind `fctl-egress` on an internal network, with `HTTPS_PROXY` set:

| Host | Needed |
| --- | --- |
| `api.github.com` | yes: signs in and looks up the plan |
| `api.business.githubcopilot.com` | yes: models. The host follows the plan; GitHub's [allowlist reference](https://docs.github.com/en/enterprise-cloud@latest/copilot/reference/copilot-allowlist-reference) lists `individual`, `business` and `enterprise` |
| `exp.business.githubcopilot.com` | no: experiments; denying it changes nothing |

Auto-update, client telemetry and session sync are turned off with `--no-auto-update`, `--disable-client-telemetry` and `--sync-session=off`.
