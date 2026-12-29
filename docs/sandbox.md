# Sandboxes

`fctl run` and `fctl runner shell` run every piece of untrusted work in Docker
containers on your machine. The container is the security boundary: the harness
(Claude Code or Copilot CLI) runs inside it with permission prompts turned off, so the rules below protect the
host, your credentials and your repositories from an agent that does something
unexpected.

## What a runner image must contain

A runner's `platform.linux.dockerImage` needs only:

- **glibc** (Debian, Ubuntu, Fedora and most language images qualify; Alpine
  and other musl images do not, because the harnesses' native binaries are
  built against glibc);
- **`sh`** at `/bin/sh` or on `PATH`;
- **`git`** on `PATH`.

It does **not** need Claude Code, Copilot CLI, Node.js or a particular user.
fctl brings the harness itself (see "The tools volume" below) and runs every container as
uid:gid 1000:1000 whatever user the image names.

`fctl init` writes `node:24-trixie`, which meets all of this and whose `node`
user already has uid 1000.

Before setup, fctl checks the image from inside the container: that `sh` and
`git` exist, that uid 1000 can write to `/workspace` and to `$HOME`, and that the
harness starts. Each failure names the cause and what to change in the
image.

### System packages

Nothing in a run is root: every container runs as uid 1000 with all
capabilities dropped and `no-new-privileges`. So `apt-get`, `apk`, `dnf`,
`sudo` and global installs into system directories (such as `npm install -g`
in the official Node images) fail, whether they are in `setupCommands` or run
by the agent. Install system packages when you build the image. Use
`setupCommands` for what installs into the checkout or `$HOME`.

```dockerfile
FROM node:24-trixie
RUN apt-get update && apt-get install -y --no-install-recommends ripgrep
```

### Local and custom images

fctl looks for `dockerImage` in your local Docker first. If it is there (and
matches the runner's `platform.arch`, when set), fctl uses it without pulling,
so a locally built image needs no registry:

```sh
docker build -t widgets-runner:1 .   # then dockerImage: widgets-runner:1
```

It otherwise pulls it. A local image is only on the machine that built it, so
everyone who runs the factory has to build it too, or pull it from a registry.
Because a present tag is never pulled again, change the tag (or pin a digest)
when the image changes.

## Container hardening

Every container fctl starts, whatever its role (clone, setup, agent, commit,
push, tools install):

| Rule | Setting |
| --- | --- |
| User | uid:gid 1000:1000, `HOME=/fctl/home` |
| Capabilities | all dropped (`--cap-drop ALL`) |
| Privilege escalation | `no-new-privileges` |
| Processes | at most 1024 (`--pids-limit`) |
| CPU and memory | from the runner's `instanceShape`; 2 vCPUs and 4 GB when it is absent |
| Mounts | named volumes only: no bind mounts, never the Docker socket or your home directory |
| Network | Docker's default bridge with full egress when no `networkPolicy` applies; under a policy, a per-run internal network whose only way out is the egress proxy ([network.md](network.md)) |
| Labels | `fctl.run=<run id>` and `fctl.role=<role>`, which the sweep uses |

Containers are always removed when their step ends. A run's volumes are removed
when the run ends, unless you pass `--keep-sandbox`. Anything needed later (git
bundles, logs, transcripts) is copied into the run store first, so nothing lives
only in a volume.

## Volumes in a run

| Volume | Mounted at | Holds |
| --- | --- | --- |
| `fctl-<run>-workspace` | `/workspace` | the cloned repositories, one directory each |
| `fctl-<run>-home` | `/fctl/home` | `$HOME`, and the harness's config directory (`/fctl/home/.claude` or `/fctl/home/.copilot`) with skills and sessions |
| `fctl-<run>-state` | `/fctl/state` | fctl's markers (`setup-done`) and bundles, outside every git tree |
| `fctl-<run>-out` | `/factory/out` | `result.json` written by the agent |
| `fctl-tools-claude-code-<version>-<arch>` | `/opt/fctl/bin` (read-only) | the pinned Claude Code binary, shared by every run |
| `fctl-tools-copilot-<version>-linux-<arch>` | `/opt/fctl/bin` (read-only) | the pinned Copilot CLI, for Copilot workers |

Each repository is cloned to `/workspace/<name>`, or `/workspace/<owner>-<name>`
when two repositories share a name. The agent's working directory is the
repository when the worker has one, and `/workspace` when it has several.

## Limits

A runner's `instanceShape` sets the container's CPU and memory:

```yaml
# runners/default.yaml
instanceShape:
  vcpus: 4
  memoryGb: 8
```

Without it, a container gets 2 vCPUs and 4 GB. Every container is limited to
1024 processes. Docker enforces the limits; a setup command or agent that runs
out of memory is killed and the step fails.

## What goes into each container

| Container | Image | Gets |
| --- | --- | --- |
| clone | the git helper image | the GitHub token, for its git commands only |
| tools install | the git helper image | nothing secret; writes the tools volume |
| setup and agent | the runner's image | the worker's secrets as environment variables; the agent also gets its harness token (`CLAUDE_CODE_OAUTH_TOKEN` or `COPILOT_GITHUB_TOKEN`) and your git name and email |
| commit and bundle | the git helper image | your git name and email |
| push | the git helper image | the GitHub token, for the push only |
| preflight and model calls | the runner's image | the harness token, for calls with no tools, in a temporary `$HOME` |
| egress proxy (under a network policy only) | fctl's pinned egress image | the policy's hosts; runs as uid 65532 with all capabilities dropped, 0.5 vCPU, 128 MB and 256 processes |

A runner's `registryCredentialSecretName` (a secret holding `username:token`)
is used only by fctl to pull the image and never enters a container. See
[secrets.md](secrets.md) and [auth.md](auth.md) for where these values come
from.

## Cleanup

Every container, volume and network fctl creates carries the label `fctl.run=<run id>`.
When a run ends, whether it succeeded, failed or was cancelled, fctl removes
everything with its label (volumes are kept with `--keep-sandbox`).
`fctl runner shell` does the same when the shell exits, when it is interrupted
and when its terminal closes.

If fctl itself is killed, the run is left marked `running` with no process
behind it. The next `fctl run` marks such runs `failed` with reason
`interrupted` and removes their containers and workspace volumes. From M2 the
harness-state (home) volumes stay, so `fctl runs resume` can continue the
sessions; they are removed when the run succeeds, by `fctl runs cancel`, or by
`fctl runs prune` once the run is old enough ([run.md](run.md#pruning-old-runs)).
`fctl runs prune` also removes orphans: anything labelled with a run the state
directory has no record of. To clean up everything by hand, live runs included:

```sh
docker rm -f $(docker ps -aq --filter label=fctl.run)
docker volume rm $(docker volume ls -q --filter label=fctl.run)
docker network rm $(docker network ls -q --filter label=fctl.run)
```

The tools volume has no run label and is kept on purpose: later runs reuse it.

## Egress under a network policy

A container under a `networkPolicy` joins only a per-run internal network,
`fctl-<run>-egress-<policy hash>`, which has no route out. fctl's egress proxy
(role `egress`) joins that network and the default bridge, and is the only way
out. The container gets these variables, all pointing at the proxy, with
`NO_PROXY` empty:

| Variable | Why |
| --- | --- |
| `HTTPS_PROXY`, `HTTP_PROXY`, `ALL_PROXY` | read by curl, git, npm, pip, Go, Python's `urllib`, Claude Code and Copilot CLI |
| `https_proxy`, `http_proxy`, `all_proxy` | GNU wget reads only the lowercase names |
| `NODE_USE_ENV_PROXY=1` | Node.js 24's built-in `fetch` ignores the proxy variables without it |

The proxy URL's user name is a per-container ID (`http://c-<id>@fctl-egress:3128`),
not a credential: the proxy logs it, so each decision is traced to the
container that made it even after the container exits. A tool that sends no
proxy credentials is traced by its address on the internal network instead.
fctl checks the proxy is healthy (by running `fctl-egress health` inside it)
before it starts the first container under the policy, and fails a container
whose proxy stopped while it ran.

Checked on 2026-12-23 in `node:24-trixie` (curl 8, git 2.47, npm 11, Node.js
24, Python 3.13, GNU Wget 1.25) and `python:3.12-slim` (pip 25), and with Go
1.27 on the host: curl, git over HTTPS, npm, pip, Go module downloads,
Python's `urllib` and GNU wget (lowercase only) all use the proxy. Node's
`fetch` uses it only with `NODE_USE_ENV_PROXY=1`, which fctl sets. BusyBox
`wget` ignores `https_proxy` for HTTPS URLs; under a policy it simply cannot
connect. Any tool that ignores the variables fails closed, because the
internal network has no route out.

### Platform hosts

A network policy always allows the effective harness's platform hosts, the
hosts its sessions need to reach the model.

| Harness | Platform hosts |
| --- | --- |
| `claude-code` 2.1.353 | `api.anthropic.com` |
| `copilot` 1.0.129 | `api.github.com` and the plan's `api.*.githubcopilot.com` ([network.md](network.md#platform-hosts)) |

The Copilot list was checked behind the egress proxy on a Business seat
([dependencies.md](dependencies.md#github-copilot-cli-what-the-spike-found));
the Individual and Enterprise hosts come from GitHub's allowlist reference.

How the Claude Code list was found: the adapter turns off non-essential
traffic, telemetry, error reporting and the auto-updater
(`CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC`, `DISABLE_TELEMETRY`,
`DISABLE_ERROR_REPORTING`, `DISABLE_AUTOUPDATER`). Of the hosts named in the
2.1.353 binary, `api.anthropic.com` is the model API and the setup-token's
API host; the others are documentation, downloads, claude.ai connectors and
the telemetry endpoints the variables switch off. The live check through a
logging proxy (one session with a tool call and a resume, and one
classification call in the utility container) is
`TestLiveConformance` in `pkg/harness/claudecode`, which runs the
`harnesstest` suite, including its platform-only scenario, nightly
([harnesses.md](harnesses.md#the-conformance-suite)). It has not yet run on
a machine with a setup token, so the list above is provisional until it does;
a host it finds is added to the adapter's descriptor and this table.

## Session resume

Blueprint runs (M2) resume a scope worker's Claude Code session across stage
containers, gates and crashes. Each scope instance keeps its own home volume,
`fctl-<run>-home-<scope key>`, mounted at `/fctl/home`, and every stage gets a
new workspace volume cloned from the latest bundle at the same path.

Checked against Claude Code 2.1.353 on 2026-12-22:

- `--resume <id>` finds the session by ID in any project directory under
  `$HOME/.claude/projects`. A session started in one working directory resumes
  from another, and from a directory that was deleted and created again with
  different files. Claude Code does not key sessions by working directory, so
  a new workspace volume at the same path does not stop a resume.
  `TestLiveResumeNewWorkspace` checks this in Docker: it resumes a session in a
  new container on a new workspace volume, with a file changed in between.
- When the session is missing (a new or removed home volume, or a wrong ID),
  Claude Code prints `No conversation found with session ID: <id>` on stderr,
  exits 1 and writes one `result` line with `"subtype":"error_during_execution"`,
  `"is_error":true`, `"num_turns":0`, the message in `errors`, and
  `"startup_failure_reason":"resume_target_not_found"`. The adapter classifies
  that as `harness.ErrResumeFailed`, and the engine falls back to a fresh
  session with a handoff (`testdata/2.1.353/resume-not-found.jsonl` is the
  recorded stream).

fctl resumes with `--resume <id> --fork-session`, so every resumed stage gets
a new session ID and the session it resumed stays as it was. A stage
restarted after a crash therefore resumes the last finished stage's session,
not the half-finished conversation of the attempt that crashed.

An inline stage starts a fresh session with a handoff prompt (the task, the
previous stage's result, the outputs so far and the diff since the task
began, `git format-patch`, cut at 32 KB) instead of resuming when:

- the scope's home volume no longer exists (`session.handoff` reason
  `no-session`), so fctl does not try a resume it knows will fail;
- the worker's harness cannot resume sessions (`harness-no-resume`);
- the harness reports that it cannot find the session (`resume-failed`).

Copilot CLI has no flag to fork a session, so the adapter copies the saved
session to a new ID and resumes the copy, with the same effect. It removes
everything else in `COPILOT_HOME` before each session.

## The tools volume

fctl installs a pinned Claude Code native binary into a shared, read-only tools
volume the first time a version is used, and mounts it at `/opt/fctl/bin` in
every agent container.

- **Pinned version:** Claude Code **2.1.353**, set in `pkg/harness/claudecode`.
- **Why this version:** it was the version installed on the development machine
  when M1 started, it passes the recorded stream-json contract tests, and its
  `linux-x64` checksum matched the locally installed binary. (The release channel
  called `stable` pointed at 2.1.352 that day; 2.1.353 was the newer build the
  team was already running.)
- **How it is checked:** the install container downloads the binary from Claude
  Code's release bucket and compares its SHA-256 with the value compiled into
  fctl. A mismatch fails the run.
- **Bumping it** is a deliberate change: update the version and checksums in
  `pkg/harness/claudecode`, re-record the contract streams under its
  `testdata/`, and update this page.

Copilot CLI installs the same way into its own volume: version **1.0.129**,
set in `pkg/harness/copilot`, from the release's `.tgz` with its own Node
runtime, checked against the release's `SHA256SUMS.txt` values compiled into
fctl.

On Kubernetes this becomes an init container that copies the binary.

## The git helper image

Every container that touches a GitHub token (clone and push), and the commit and
bundle step, runs from one small image that fctl pins by digest, never from an
image the factory picks:

- **Image:** `docker.io/alpine/git@sha256:9715cfe170c5ace9f686bf65e325bca30296b8ad7ba20a910e4db2df17a224d5`
  (git 2.56.1 on Alpine 3.25.1), set in `pkg/workspace`.
- **Why this image:** it is small (about 30 MB), maintained, contains `git`,
  `sh`, `wget` with TLS and `sha256sum` (enough for the tools install too), and
  nothing else fctl does not need. Pinning by digest means the token only ever
  enters an image whose contents fctl knows.
- **How the token is used:** it reaches the container as an environment
  variable and goes into each git command with `git -c http.extraHeader=...`, so
  it never lands in `.git/config`, a credential store or a remote URL. Before the
  clone container exits it resets every `origin` to the plain HTTPS URL and scans
  the volume for the token (plain and base64) and for any `extraheader` or
  credential-helper setting, and fails closed if it finds one.
- **How the push avoids the agent's git settings:** by the time fctl pushes, the
  agent has had write access to every `.git` directory, so the push container
  mounts the workspace read-only and never runs git inside it. It creates a fresh
  bare repository in its own `/tmp`, borrows the workspace repository's objects
  through `objects/info/alternates`, points a ref at the run's final commit, and
  pushes that ref to the URL fctl cloned from. Hooks, remotes, URL rewrites,
  credential helpers and `core.fsmonitor` the agent may have set are never read
  while the token is present. The push is never a force-push and never targets
  the default branch (`pkg/forge.Refspec`).

## Running the integration tests

The Docker tests sit behind a build tag:

```sh
go test -tags docker ./pkg/sandbox/... ./pkg/workspace/... ./pkg/harness/... ./pkg/deliver/...
```

They build the egress proxy image from `images/egress` once per run (or use
`FCTL_EGRESS_IMAGE`), and pull a tiny busybox image pinned by digest
(`docker.io/library/busybox@sha256:5b0da975d434fb4475a57a353c505122dffbe8b066b7414a3a4391e20bc41028`)
and the git helper image.
The workspace and Claude Code tests also pull `node:24-trixie` pinned by digest,
and the Claude Code test downloads the pinned binary into the tools volume the
first time it runs.

The live Claude Code tests call the API, so they need a setup-token as well as
Docker, and they skip without one:

```sh
CLAUDE_CODE_OAUTH_TOKEN=... go test -tags live ./pkg/harness/claudecode
```

They run a short headless session on Haiku (`FCTL_LIVE_MODEL` overrides the
model), resume it in a fresh container on the same volumes and again on a new
workspace volume at the same path (see [Session resume](#session-resume)), and
check that a bad token is reported as a sign-in failure. `TestLiveConformance`
runs the harness conformance suite against Claude Code; see
[harnesses.md](harnesses.md#the-conformance-suite), which also has the Copilot
CLI command.

A cancelled `Exec` kills what it started, children included. Docker has no
call that stops an exec, so every exec carries a marker variable
(`FCTL_EXEC`). On cancel the backend kills each process in the container
whose environment has that marker. A cancelled agent session therefore
leaves nothing running in a container that stays up.

`make e2e` runs the whole of `fctl run` against a real GitHub repository in
every delivery mode, and scans the state directory and a kept sandbox for
leaked tokens. It needs both tokens and a target repository; see
[testdata/e2e/README.md](../testdata/e2e/README.md).
