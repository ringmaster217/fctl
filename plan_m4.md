# M4 Hardening: task plan

Dec 23, 2026 · Companion to [plan.md](plan.md), [plan_m0.md](plan_m0.md), [plan_m1.md](plan_m1.md), [plan_m2.md](plan_m2.md) and [plan_m3.md](plan_m3.md)

## Goal

M4 makes `fctl` safe and easy for a team that did not build it. Sandboxes can be held to a factory's `networkPolicy` through an egress proxy, so deny-all and allowlists stop being rejected. A redaction audit checks every place a secret could leak. A harness conformance suite defines what an adapter must do, which opens the door to more harnesses. Error messages tell people what to do next. Docs take a new user from install to their first pull request, and release builds give them something to install.

M0–M3 built the whole runtime: validation, single-worker runs, blueprints, scoring and benchmarks. They also left a short list of work for M4: network policies (rejected since M0 as `policy.network-policy-unsupported`), the conformance suite plan.md promised in `pkg/harness/harnesstest`, a prune command for harness-state volumes (plan_m2.md), the redaction audit and release builds (plan_m3.md, Out of scope). M4 does that work and adds what another team needs to adopt `fctl`.

**Delivers (from plan.md):** an egress proxy with deny-all and allowlist policies, a redaction audit, the harness conformance suite, error messages, docs and release builds. This plan also counts `fctl runs prune`, `fctl doctor`, `fctl version`, a secret check before delivery, and support for macOS hosts. Each one either clears an earlier deferral or removes something a new team would otherwise get stuck on.

**Done when:** another team can install `fctl` and run their own factory from the docs alone (from plan.md). This plan adds conditions that make that check meaningful:

- An engineer from another team installs `fctl` from a GitHub release on their own machine, writes a factory for one of their repositories by following `docs/getting-started.md`, and gets a draft PR from `fctl run`. Nobody from the fctl team helps during the session. Their friction log is kept in `docs/acceptance/`, and every blocker it lists is fixed and checked again.
- `make e2e` runs a factory whose foreman has `networkPolicy: {allowedHosts: [registry.npmjs.org]}`. `npm ci` in `setupCommands` and the agent's run of `npm test` both succeed. A script stage that calls a host not on the list fails, and `fctl runs show` names the host the proxy denied. A `networkPolicy: {}` worker still reaches the model API.
- A leak test plants a canary value in every kind of secret: the Claude Code token, the GitHub token, worker and scorer secrets, MCP server env and headers, and registry credentials. It drives every output channel with the fake harness, then scans the state directory, terminal output, `--output json` and the egress log, and finds no canary. The e2e canary scan covers every kind of secret, not just the two tokens it checks today.
- `pkg/harness/harnesstest` passes against the fake adapter in `make test` and against the Claude Code adapter in a nightly live job.
- A tagged release publishes archives for linux and darwin on amd64 and arm64, with checksums and build provenance. `fctl version` prints the version, the commit and every pinned dependency.
- Factories without a `networkPolicy` behave as they did in M3, and the M1–M3 `make e2e` passes still pass.

## What we know before starting

Checked in the repository on 2026-12-23. Re-check anything marked "confirm" when the task starts.

- **Local tools.** Docker Engine 29.10.2, Claude Code 2.1.353 (pinned in `pkg/harness/claudecode`) and Go 1.27.5, as in M3.
- **Network policy is parsed but rejected.** `spec.NetworkPolicy` has `AllowedHosts` and `DeniedHosts`. `resolve` cascades it (factory top level → worker; `null` inherits; `{}` is a value meaning deny-all) and `validate --explain` prints it with sources. `policy.network-policy-unsupported` rejects every policy that is set, `{}` included. Scorers, automations and runners have no `networkPolicy` in the schema.
- **What the spec says.** The schema calls both lists "literal hostnames or IP addresses". SPEC §5.1 (at the commit in `UPSTREAM`) says only that `{}` "denies all non-platform egress" and that omitting it or setting `null` inherits, or allows egress when no policy applies. Nothing defines "platform", how `deniedHosts` combines with `allowedHosts`, or what a policy with only `deniedHosts` means. Those readings are fctl's (see the decisions).
- **Sandboxes.** `pkg/sandbox` keeps to operations a pod also offers, with "no Docker-only networking". The Docker backend starts every container on the default `bridge` network. `Spec` has no network field. Containers and volumes carry `fctl.run` and `fctl.role` labels; `Sweep` removes them by run, and `fctl.keep` protects harness-state volumes.
- **Claude Code's own traffic.** The adapter already sets `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC`, `DISABLE_TELEMETRY`, `DISABLE_ERROR_REPORTING` and turns off the auto-updater. Nobody has recorded which hosts it still contacts on a setup-token seat (T74).
- **Pinned images.** The git helper image is `alpine/git` pinned by digest in `pkg/workspace`. No image of fctl's own exists.
- **Redaction.** `secrets.Masker` masks each injected value along with its base64, URL-escaped and base64-fragment forms, and the store passes run fields, events, artifacts, scores and judge reasons through it. Masking tests exist for single paths. The e2e canary scan looks for the Claude Code and GitHub tokens only, in the state directory and the kept run's volumes. Nothing checks git bundles or pushed diffs for secret values.
- **Harnesses.** `harness.Registry` declares each type with `Capabilities` (`Resume`, `MCPServers`, `Skills`, `ReasoningLevels`), and adapters can register only declared types. The failure classes `ErrAuth`, `ErrRateLimit`, `ErrNoResult`, `ErrTimeout`, `ErrFailed` and `ErrResumeFailed` are shared. There is no `pkg/harness/harnesstest`. Claude Code's contract tests replay recorded stream-json, and live tests sit behind the `live` tag.
- **Errors.** Validation diagnostics are mature: codes, positions, hints, a `docs/v1-support.md` section for every `policy.*` code, and M0's handling of `oneOf`/`anyOf` errors in `pkg/validate/schemaerr.go`. Runtime failures are not. A run records a `Reason` (`setup-failed`, `clone-failed`, `sandbox-failed`, `auth`, `rate-limited`, `timeout`, `agent-failed`, `commit-failed`, `delivery-failed`, `route-failed`, `parallel-job-failed`, `bench-gate-unanswered`, `cancelled`, `cancelled-by-user`, `interrupted`) and an error string, with no hint and no docs link. Errors from the Docker daemon, image pulls and GitHub reach the user mostly as Go error chains.
- **Docs.** There are fourteen pages under `docs/`, one per area. There is no root `README.md`, no getting-started guide, no install page, no security or troubleshooting page, and no index.
- **Builds.** `make build` sets `main.version` from `git describe`, and cobra's `--version` prints it. There is no `version` command, no release workflow and no tags. `.gitignore` already lists `/dist/`. The module is `github.com/ringmaster217/fctl`. CI runs `make tidy-check build test`, golangci-lint and `make test-docker` on ubuntu. `make e2e` runs on pushes to main and on demand.
- **Hosts.** Every test and e2e run so far has been on Linux. `cmd/fctl` has a `!unix` fallback for terminal resizing, but nobody has run on macOS with Docker Desktop, OrbStack or Colima.
- **Leftovers.** Harness-state volumes of stopped runs stay until the run succeeds or `fctl runs cancel` removes them (plan_m2.md). Nothing removes old run records, artifacts or orphaned volumes.

## Decisions to confirm before starting

The plan follows each recommendation below unless someone objects at kickoff.

| Topic | Recommendation | Why |
| --- | --- | --- |
| Task numbering | Continue from M3: T74–T88, committed as `Tn: ...` | Commit subjects stay unique across milestones |
| How a policy is enforced | A container under a policy joins a per-run **internal** network, `fctl-<run>-egress-<policy hash>`, with no route out. An egress proxy container joins that network and the default bridge. The backend points the container at the proxy with `HTTPS_PROXY`, `HTTP_PROXY` and `ALL_PROXY` in both cases (T74 found wget needs the lowercase names and Node's `fetch` needs `NODE_USE_ENV_PROXY=1`, so those are set too), and `NO_PROXY` empty. One proxy serves each distinct policy in a run. It starts the first time a container needs it, and `Sweep` removes it | Only the proxy can reach the outside, so a tool that ignores the proxy variables fails closed rather than slipping out. Kubernetes maps the same thing to a NetworkPolicy that allows egress only to a proxy pod (plan.md, Path to a hosted service) |
| Where the network logic lives | `sandbox.Spec` gains `Egress *Egress` (allowed and denied hosts, plus a tag naming the stage attempt). Backends own the network work, and the engine never creates networks. The fake backend records the policy and replays scripted proxy decisions | Keeps the engine free of Docker networking, as the sandbox package's rule demands, and keeps policy tests runnable without Docker |
| The proxy | A small Go program in this repository, `internal/egress` with `cmd/fctl-egress`, serving HTTP `CONNECT` and plain HTTP forwarding. It writes one JSON line per decision (time, client, host, port, allowed or denied, rule). It ships as a multi-arch image, `ghcr.io/ringmaster217/fctl-egress`, built `FROM scratch`, running as a non-root user, and pinned by digest in `pkg/sandbox/egress` like the helper image. `FCTL_EGRESS_IMAGE` overrides it with another digest-pinned reference, for mirrors | Owning the proxy gives exact matching rules, private-address checks and a decision log we can turn into error messages. An off-the-shelf proxy (squid, tinyproxy) gives none of that cleanly. Embedding linux binaries in `fctl` would break `go install` |
| What a policy allows | Allowed = platform hosts ∪ `allowedHosts`, minus `deniedHosts`. `{}` allows platform hosts only. A policy with `deniedHosts` and no `allowedHosts` also allows platform hosts only, and gets the warning `network.denied-without-allowed` because the list does nothing. A `deniedHosts` entry that names a platform host is an error (`network.platform-host-denied`) | Fails closed, and fits the spec's reading of `{}` as deny-all: the model is an allowlist. Reading a bare deny list as "allow everything else" would make adding one key flip deny-all into allow-all |
| Platform hosts | The hosts the effective harness needs to reach its model, declared by each harness adapter (Claude Code: the list T74 measures, starting from `api.anthropic.com`). fctl's own clone, commit, push and tools containers are not under the policy | The spec's "non-platform" has to mean at least the model API, or a deny-all worker could not run at all. plan.md: "deny-all will mean no egress except the model API" |
| Host matching | Exact, case-insensitive, trailing dot removed, any port. No wildcards, schemes, paths or ports in entries: `*.npmjs.org`, `https://x` and `x:443` are errors (`network.host-invalid`). IP literals (v4, and v6 with or without brackets) match only `CONNECT`s to that address | The schema says "literal hostnames or IP addresses". `docs/network.md` lists the host sets common toolchains need (npm, PyPI, Go modules, GitHub release downloads) |
| Private addresses | The proxy resolves names itself. It always refuses loopback and link-local addresses, which include cloud metadata at `169.254.169.254`. A host on the list may resolve to other private ranges (RFC 1918, ULA, CGNAT), so internal registries work | Blocks the classic pivot to the host and the metadata service. Teams with an internal package mirror still need to reach it |
| Which containers a policy covers | A worker's effective policy covers its agent containers, its `setupCommands`, its script stages and script gates, and `fctl runner shell --worker <name>`. A sandboxed judge gets the factory's top-level policy, since scorers declare none. The utility container behind the router and classification judges always runs at platform-only. Clone, commit, push and tools containers keep full egress | Setup and scripts run factory code on the worker's runner, so they get the worker's rules (a `setupCommands` that needs a package registry must list it). The utility container runs no tools, so locking it down costs nothing |
| Without a policy | No proxy and no internal network: exactly the M3 behaviour | Factories that do not ask for a policy should not pay for one |
| Proxy failures | If the proxy cannot start or dies, the stage fails with `sandbox-failed` and a message that names the proxy. fctl never falls back to full egress | A silent fallback would turn a policy into a suggestion |
| Denied requests | The backend reads the proxy's decision log and emits `egress.denied` events (host, port, container role, stage attempt). A failed setup, script or agent stage that had denials says so in its error ("the egress proxy denied registry.npmjs.org, which is not in networkPolicy.allowedHosts"). `runs show` gains an Egress section. Allowed requests are counted, not logged per request | The most common failure under a policy is a missing host, and the log names it exactly |
| MCP servers under a policy | `network.mcp-host-not-allowed` (warning) when a worker's `url` MCP server's host is not allowed by the worker's effective policy. A `command` server runs inside the sandbox and is held to the same policy, so nothing extra is checked | Catches the second most common missing host at validate time |
| Redaction audit | A written inventory of every output channel in the new `docs/security.md` (event log, artifacts, transcripts, judge dossiers, scores, terminal and JSON output, error strings, proxy log, bench reports, gate answers, task files written by `bench add`). Each channel gets a leak test in `internal/leaktest` that plants canaries for every kind of secret and drives that channel with the fake harness. Every gap the audit finds is fixed in T79 | A test per channel stops regressions, which a one-off review cannot do |
| Secrets in a diff | Before a push, the engine scans the outgoing commits' diff for every injected secret value and its encoded forms, using the same `Masker` patterns. A match blocks the push with reason `secret-in-diff`, and the message names the secret and the file, never the value. For a `local` patch the same check warns, because the patch never leaves the machine | Masking cannot reach a git bundle. A secret an agent writes into a committed file would otherwise reach GitHub |
| What the audit does not hide | Secrets are visible to anyone who can run `docker inspect` on a live container, and stored git bundles keep whatever the agent committed. `docs/security.md` says so, and the state directory is created `0700` (T79 checks this) | Both are part of the design. The honest fix is documentation and permissions, not hiding them |
| Conformance suite | `harnesstest.Run(t, Factory)` takes a function that returns the harness under test and a sandbox backend. It runs one scenario per contract point and skips scenarios for capabilities the descriptor does not claim, while checking that a request needing such a capability fails cleanly. It runs against the fake adapter in `make test`, and against Claude Code under `live,docker` in a new nightly workflow | plan.md: "A new adapter is done when it passes the suite." Capability-driven skips let a minimal adapter pass honestly |
| Runtime error shape | Every run failure and environment error prints three parts: what failed, the cause in one line, and a hint ending in a docs link (`docs/troubleshooting.md#<reason>`). `--output json` carries `reason`, `error`, `hint` and `docs`. A coverage test fails when a `Reason` constant has no section in `docs/troubleshooting.md` | Matches the shape validation diagnostics already have. The coverage test is the same trick as M0's `docs/v1-support.md` gate |
| `fctl doctor` | A new command that checks the host and the factory in order: the Docker daemon, its version and cgroup limit support; volume and container creation; the helper, tools and egress images; disk space; the git identity; the stored tokens with the preflight; GitHub access to each declared repository; and `fctl validate`. Each check is ok, warn or fail, with a hint. Exit 1 on any fail | The first hour of a new team is spent on exactly these problems. `fctl auth check` covers two of them; `doctor` covers the rest and calls it |
| Prune | `fctl runs prune [--older-than 168h] [--status ...] [--volumes-only] [--dry-run] [--yes]` removes the volumes of stopped runs and, unless `--volumes-only` is given, their records and artifacts. It also removes orphaned containers, volumes and networks labelled `fctl.run` whose run is not live. It never touches a live run, and it asks on a terminal unless `--yes` is given | Clears the M2 deferral. Without it, harness-state volumes of paused or failed runs pile up |
| Supported hosts | Linux (x86_64, arm64) with Docker Engine 25 or later, and macOS on Apple Silicon with Docker Desktop, OrbStack or Colima. Intel Macs are best effort. Windows only through WSL2, documented but not tested. Podman and rootless Docker are not supported in v1, and `doctor` says so when it detects them | Covers the machines engineers actually use. Each claim gets a manual check in T86, and CI runs `make test` on macOS |
| Releases | GoReleaser (pinned version) on `v*` tags: archives for linux/darwin × amd64/arm64, `checksums.txt`, and GitHub build-provenance attestations. Version, commit and date go in through `-ldflags`. Release candidates are `v1.0.0-rc.N` during M4, and `v1.0.0` is tagged when the exit condition passes. The egress image has its own workflow and tags (`egress/v*`), so its digest can be pinned in a normal pull request before a release | One standard tool replaces hand-written cross-builds. A separate image release avoids pinning a digest that the same workflow has yet to build |
| Install paths | `gh release download` plus the checksum check (works whether the repository is public or private), or `go install github.com/ringmaster217/fctl/cmd/fctl@v1.x`. macOS binaries are not notarized, so `docs/install.md` shows how to clear the quarantine flag. A Homebrew tap is left for later | The smallest set that works for a team today. Notarization needs an Apple Developer account nobody has asked for |
| `fctl version` | Prints the fctl version, commit, build date and Go version, the pinned Claude Code version, and the helper and egress image digests. `--output json` is supported | Bug reports need the whole set, and `--version` prints only the first item |
| Docs as the product | A root `README.md`, `docs/README.md` as the index, and new pages: `install.md`, `getting-started.md`, `network.md`, `security.md`, `troubleshooting.md`, `harnesses.md`, plus a CLI reference generated from cobra into `docs/cli/`. A test fails when the generated reference is stale or when a relative link or anchor in `docs/` does not resolve. The commands in `getting-started.md` that need no tokens run in `make test` | The exit condition is about docs alone, so the docs get the same regression protection as the code |
| Events | New types under `"v": 1`: `egress.started`, `egress.denied` and `delivery.blocked`. No existing type changes shape | Additive types keep M1–M3 logs replayable |
| Another-team acceptance | One volunteer engineer from outside the fctl team, on their own machine and one of their own repositories, in a single sitting, with an fctl engineer watching silently. Friction is logged as found; blockers are fixed and the step is tried again | The exit condition. A silent observer turns "it worked for us" into evidence |

## Tasks

Sizes are in engineer-days. The total is about 36 engineer-days: roughly 4 weeks for two engineers working in parallel. plan.md gives M4 two weeks, after M1 and M2 each ran to about four. The Risks section says where to cut.

### T74. Record the M4 design and measure what a sandbox reaches (1 day)

**Depends on:** nothing

- Record the decisions above in plan.md where they change it: the proxy design and image, fctl's reading of `allowedHosts`, `deniedHosts` and "platform", which containers a policy covers, the secret check before delivery, supported hosts, releases, and the new commands (`doctor`, `version`, `runs prune`).
- A live check with a logging proxy: run one Claude Code 2.1.353 session (a setup-token seat, the adapter's environment, one tool call, one resume) with all traffic forced through a proxy that logs every `CONNECT`. Do the same for a classification call in the utility container. Record each host contacted and whether the session works when only those hosts are allowed. This list becomes the Claude Code platform hosts.
- Confirm that `npm`, `pip`, `go`, `curl` and `git` over HTTPS in the e2e runner image honour `HTTPS_PROXY`, and record any that need more (such as `npm config set proxy`).
- Confirm that the spec text at `UPSTREAM` still says nothing more about `networkPolicy`, and open an upstream issue that asks how `deniedHosts` is meant to combine with `allowedHosts`.

**Done when:** plan.md and this plan agree, and the platform host list and proxy behaviour are recorded in `docs/sandbox.md` or have changed the decisions above.

**Recorded (2026-12-23):** plan.md now carries the decisions (Network policies, Security, CLI commands, Releases and supported hosts). The proxy check found that GNU wget reads only lowercase proxy variables and that Node.js 24's `fetch` needs `NODE_USE_ENV_PROXY=1`, so the backend sets the lowercase forms and that variable as well (docs/sandbox.md, "Egress under a network policy"). Static inspection of the 2.1.353 binary gives `api.anthropic.com` as Claude Code's only platform host with the adapter's environment; the live logging-proxy check needs a setup token, which this machine lacks, so it lives in the nightly conformance job (T81) and the list stays provisional until it runs. The spec at `UPSTREAM` (b1eb020) and at upstream `main` (131a6e0, 2026-12-18) still says only that `{}` denies non-platform egress. The upstream issue is drafted under "Upstream issue draft" at the end of this plan; opening it is left to a person, since it posts publicly.

### T75. Network policy semantics and validation (`pkg/resolve`, `pkg/validate`, `pkg/diag`) (2 days)

**Depends on:** T74 · **Packages:** `pkg/resolve`, `pkg/validate`, `pkg/diag`, `pkg/harness`

- `resolve.Egress(cfg, platformHosts)` gives a worker's effective egress: `full` when no policy applies, otherwise the allowed and denied sets with the source of each entry. `harness.Descriptor` gains `PlatformHosts`.
- Retire `policy.network-policy-unsupported`. Its `docs/v1-support.md` section becomes a pointer to `docs/network.md`, and its `invalid/` fixtures move to the new codes or to `valid/`.
- New codes, each with an `invalid/` fixture: `network.host-invalid` (error), `network.platform-host-denied` (error), `network.denied-without-allowed` (warning) and `network.mcp-host-not-allowed` (warning).
- `validate --explain` prints each worker's effective egress (full, or platform plus listed hosts, with sources) and the policy a sandboxed judge gets.

**Done when:** the corpus and coverage gate pass with the new codes. Table tests cover `{}`, allow-only, deny-only, allow and deny together, inheritance from the factory, `null` inheriting, and a worker that sets `{}` under a factory allowlist.

### T76. The egress proxy (`internal/egress`, `cmd/fctl-egress`, `images/egress`) (3 days)

**Depends on:** T74 · **Location:** `internal/egress`, `cmd/fctl-egress`, `images/egress`

- A forward proxy serving `CONNECT` and absolute-URI HTTP requests, configured by a JSON file (allowed hosts, denied hosts, listen address) copied in before start. It never terminates TLS: it reads the host from `CONNECT` and checks it against the policy, not the SNI.
- Matching as in the decisions table. The proxy resolves names itself and dials only the address it checked, which closes the DNS-rebinding gap between check and connect. Loopback and link-local addresses are refused.
- One JSON decision line per request on stdout, plus counters. A `/healthz` endpoint on a separate port, reachable only from the internal network, which the backend polls before it starts the client container.
- `images/egress/Dockerfile` (`FROM scratch`, static binary, uid 65532). `make egress-image` builds it locally for tests. A workflow builds and pushes it multi-arch on `egress/v*` tags.

**Done when:** unit tests with `httptest` upstreams cover allowed and denied `CONNECT`, plain HTTP, an IP literal, a name that resolves to loopback or link-local (refused), one that resolves to RFC 1918 (allowed when listed), case and trailing dots, a malformed request, and the decision log format. A fuzz test covers request parsing.

### T77. Egress in the sandbox backends (`pkg/sandbox`, `pkg/sandbox/docker`, `pkg/sandbox/fake`) (3 days)

**Depends on:** T76 · **Packages:** `pkg/sandbox`, `pkg/sandbox/docker`, `pkg/sandbox/fake`, `pkg/sandbox/egress`

- `Spec.Egress`, the pinned image reference with its `FCTL_EGRESS_IMAGE` override (digest required), and a `Decisions(runID) <-chan Decision` stream on the backend, with each decision mapped to the tag of the container that made it.
- Docker: create the internal network and start the proxy (role `egress`, labelled with the run) the first time a policy hash is needed, wait for health, attach the client container only to the internal network, and set the proxy variables. `Sweep` removes networks as well. A proxy that exits while clients run fails those clients.
- Fake: record each `Egress` and replay scripted decisions for engine tests.
- Docker integration tests (tag `docker`) with a local upstream container on the bridge: an allowed host is reachable through the proxy, a denied host is refused, a raw TCP connection that bypasses the proxy fails, external DNS does not resolve, `169.254.169.254` is refused, and nothing is left after `Sweep`.

**Done when:** the Docker tests pass locally and in CI's `docker` job, and the sandboxtest conformance helpers cover `Egress` on both backends.

**Built (2026-12-23):** two deviations from the bullets above. The backend method is pull-based, `Decisions(ctx, runID) ([]Decision, error)`, returning what the run's containers did since the last call: the engine reads it after each container, which makes "the error names the denied host" deterministic and lets it save every decision. Decisions are traced to containers by a per-container ID in the proxy URL's user name (with the client's internal-network address as a fallback), because a short-lived container's address can be gone before the proxy log is read. The proxy's health endpoint listens on loopback inside its container and the backend checks it by exec, which also works on Docker Desktop, where the host cannot reach container addresses. `pkg/sandbox/egress.DefaultImage` stays empty until a person pushes the first `egress/v*` tag and pins its digest; until then a policy needs `FCTL_EGRESS_IMAGE` (a digest reference or the local image ID `make egress-image` prints).

### T78. Egress in the engine and run views (`pkg/engine`, `pkg/events`, `cmd/fctl`) (2½ days)

**Depends on:** T75, T77 · **Packages:** `pkg/engine`, `pkg/score`, `pkg/llm/claudecode`, `pkg/events`, `cmd/fctl`

- Set `Spec.Egress` on agent, setup and script containers from the worker's effective egress, on sandboxed judges from the factory's, and to platform-only on the utility container. `fctl runner shell --worker <name>` applies that worker's policy.
- Emit `egress.started` and `egress.denied` events. Add the denied hosts to the error of a failed setup, script or agent stage, with the hint from the decisions table.
- `runs show` gains an Egress section per stage attempt: the policy, allowed and denied counts, and each denied host with its count. `runs logs --egress` prints the decisions. `--output json` carries both.
- Preflight pulls the egress image when any worker in the run has a policy.

**Done when:** engine tests with the fake backend cover a deny-all worker, an allowlisted worker, a setup failure with a denial (the message names the host), a script gate under a policy, a judge under the factory policy, the utility container at platform-only, a proxy that fails to start (`sandbox-failed`, no fallback), and a factory without a policy (no `Egress` on any spec). Golden tests cover `runs show` with denials.

**Built (2026-12-23):** the utility container runs at platform-only whenever the factory has any policy (a worker's or the top-level one), not literally always, so that factories without a policy keep M3's behaviour with no proxy at all; plan.md and docs/network.md say so. Because the utility container starts during preflight, a proxy that cannot start fails a run under a policy at preflight, before any stage; the `sandbox-failed` path covers a proxy that fails later, when a stage's container needs it. A sandboxed judge's decisions are saved as `<judge prefix>.egress.jsonl` on the scored run and its denials are added to its error. The denial note is part of the error text for now; T82 moves the "add the host to allowedHosts" advice into the run's hint. Not run here: a real Docker run of the engine under a policy, which needs a Claude Code token (T88 covers it).

### T79. Redaction audit (`internal/leaktest`, `pkg/secrets`, `pkg/store`, `cmd/fctl`) (3 days)

**Depends on:** T74 · **Packages:** `internal/leaktest`, `pkg/secrets`, `pkg/store`, `pkg/engine`, `cmd/fctl`

- Write the channel inventory into `docs/security.md`: for each channel, where it is written, which masker covers it, and which test proves it.
- `internal/leaktest`: one canary per kind of secret (Claude Code token, GitHub token, worker secret, scorer secret, MCP server env value and header, registry credential, a secret used in a script). Each canary has to survive encodings: raw, base64, URL-escaped, split across two stream chunks, and inside JSON strings with escapes. A scripted fake run then pushes canaries through every channel: agent messages, tool input and output, `result.json`, PR title and body, setup and script output, gate prompts and answers, router and judge reasons, error strings from each failing phase, `bench add` task files, bench reports, and the proxy log. Afterwards it scans the state directory, captured stdout and stderr, and `--output json` of `runs show`, `runs logs`, `score` and `bench report`.
- Fix every leak the test finds. Check that the state directory, the secrets file and the artifact directories are created `0700`/`0600`, and repair looser modes with a warning.
- Extend the e2e canary scan to every kind of secret the e2e factories use, and to the bench and blueprint passes.

**Done when:** the leak test passes in `make test`, covers every channel in the inventory (a test fails when a channel has no case), and each fix has a regression case.

**Built (2026-12-23):** the audit (`TestRedactionAudit`, cmd/fctl) runs real runs on the fake backend through the CLI and found these leaks, now fixed. Events went onto the bus unmasked, so `fctl run`'s live and JSON output printed secrets: the engine now masks each event before the bus and builds the masker before `run.started`. The record and error `Run` returned were unmasked. The masker did not know JSON-escaped forms, which transcripts and tool output hold. A PR title was clipped before it was masked, which left part of a token. Gate questions went to the terminal unmasked. The run's masker lacked scorer secrets and registry credentials, and a registry error that quoted only the token got through. `fctl score` masked only the tokens and scorer secrets, so a judge quoting a worker secret printed it; it now uses `engine.FactorySecrets`. Judge reasons were printed before the store masked them. An egress decision's host was treated as structural. `Run.Mask` skipped a blueprint run's deliveries. Each fix has a unit regression (pkg/secrets, pkg/store, pkg/deliver, pkg/engine `TestRunOutputsMasked`) besides the audit. The secrets file used to be refused when its mode was loose; it is now repaired with a warning, like the rest of the state directory (`internal/fsperm`), and refused only when the repair fails. The e2e scan gains a worker-secret canary (added to the copied factories' `workerDefaults` and printed by every setup), the audit's encodings, and fctl's own output. It runs in `make e2e`, which needs tokens, so it was not run here.

### T80. Secret check before delivery (`pkg/deliver`, `pkg/engine`) (1½ days)

**Depends on:** T79 · **Packages:** `pkg/deliver`, `pkg/engine`, `pkg/secrets`

- Before a push, scan the diff between the delivered base and the commits to push for every value the run injected (worker secrets and both tokens) and its encoded forms. The scan uses the patterns the `Masker` already builds and runs in the git helper container with no network and no token.
- A match blocks the push: reason `secret-in-diff`, a `delivery.blocked` event, and a message that names the secret and the file. The run stays resumable after the agent fixes the file. A `local` export warns instead.
- Mention the check in `docs/run.md` and `docs/security.md`.

**Done when:** engine tests cover a secret in an added file, in a base64 blob, in a deleted line (not blocked), a clean diff, `local` warning, and a resume after the file is fixed. A Docker test checks the scan in the helper container.

**Built (2026-12-23):** one deviation. The scan reads the `git format-patch` series that the commit step already builds in the git helper container (`workspace.Change.Patch`), and it runs in fctl's own process with the masker's patterns (`Masker.Find`). It does not run in a second container, so the secret values never enter one. The Docker test commits in the real helper image and checks that the series it produced is blocked. The scan covers every added line and every commit message across base..head, so a secret committed and then removed is still caught. For a resume to be able to fix the problem, a blocked delivery fails its attempt with `stage.failed` (reason `secret-in-diff`), which the walk treats as a rewind. On resume the stage restarts from the code it started from, and its prompt names each secret and file. Restarting from the blocked attempt's code would keep the secret in the history being pushed.

### T81. Harness conformance suite (`pkg/harness/harnesstest`) (3 days)

**Depends on:** T74 · **Packages:** `pkg/harness/harnesstest`, `pkg/harness/fake`, `pkg/harness/claudecode`, `.github/workflows`

- Scenarios: a session starts and emits `init` with a session ID first and usage before the channel closes; `Events` closes before `Wait` returns; the agent writes `result.json` in the workdir; `FinalMessage` and `Turns` are set; the raw stream reaches `Transcript`. Then, when claimed: resume by ID keeps context (the second turn recalls a word from the first); an unknown resume ID gives `ErrResumeFailed`; a stdio MCP server's tool is callable; a skill's file is readable; a reasoning level is accepted. Then failure and hygiene: a bad credential gives `ErrAuth`; a cancelled context stops the session within 30 seconds and leaves no process in the container; the credential appears in no event and nowhere in the transcript; `ANTHROPIC_API_KEY` set in the request environment does not reach the harness process; the session works under a platform-only egress policy.
- A request that needs a capability the descriptor lacks returns an error before anything starts.
- Run the suite against the fake adapter in `make test`, and against Claude Code with tags `live,docker` in a nightly workflow that uses the e2e secrets.
- New `docs/harnesses.md`: the interface, capabilities, failure classes, platform hosts, the registry, and how to run the suite against a new adapter.

**Done when:** the suite passes against both adapters, and a deliberately broken fake adapter (events after close, missing session ID, leaked credential) fails the matching scenarios.

**Built (2026-12-23):**

- The suite passes against the fake adapter in two places: on the fake backend in `make test`, and on Docker in `make test-docker`. On Docker it runs behind a real egress proxy and checks for leftover processes.
- `TestBrokenFakes` shows that each of the three faults fails its scenario.
- The capability check is a guard on the adapter `Registry.Lookup` returns. It fails with the new `harness.ErrUnsupported` before the adapter or the sandbox sees the request.
- The cancel scenario found a real gap. A cancelled Docker exec returned at once but left its process running, because Docker has no call that stops an exec. The backend now marks each exec's environment (`FCTL_EXEC`) and kills the marked processes on cancel (`TestExecCancelKills`).
- Not run here: `TestLiveConformance` against Claude Code, which needs a setup token. It compiles and skips without one. `.github/workflows/conformance.yml` runs it nightly with the e2e token. Until it has passed once, the Claude Code half of "passes against both adapters", and the platform host list in docs/sandbox.md, are unchecked.

### T82. Runtime error messages (`pkg/engine`, `pkg/sandbox/docker`, `pkg/forge`, `cmd/fctl`) (2½ days)

**Depends on:** T74 · **Packages:** `pkg/engine`, `pkg/sandbox/docker`, `pkg/forge`, `pkg/auth`, `cmd/fctl`

- Add the three-part shape from the decisions table to run failures (`store.Run` gains `Hint`; the CLI renders it) and to every command's top-level errors.
- Classify the common environment errors at their source into typed errors with hints: Docker daemon unreachable, socket permission denied, image not found or pull unauthorised, a platform mismatch, out of disk space, the GitHub token missing or without access to a repository (403 and 404 told apart), branch protection refusing a push, the state directory locked by another process, and the factory not found.
- New `docs/troubleshooting.md` with one section per `Reason` and per environment error. A coverage test fails when a reason has no section.
- Review every `fmt.Errorf` that reaches the user in `cmd/fctl` for the shape, and remove Go-isms ("context canceled", wrapped package prefixes) from the final message.

**Done when:** golden tests, using fakes, cover each classified error in text and JSON, and the coverage test passes.

**Built (2026-12-23):**

- `pkg/fault` holds the typed error (code, hint, cause) and the environment codes.
- Errors are classified where they happen:
  - Docker backend: daemon unreachable, socket permission, disk full, image not found, pull unauthorised, platform mismatch
  - GitHub client: 401, 403 and 404, told apart; a missing token
  - push: GH006 and GH013 branch protection
  - run lock and state database: `state-locked`
  - factory discovery: `factory-not-found`
- Run records gain `hint` and `docs`. The engine fills them from a classified error in the chain, or else from a per-reason hint.
- The egress denial advice moved from the error into the hint. The new `egress-denied` section is its link.
- A setup failure under a policy with no denial gets the "tool may ignore HTTPS_PROXY" hint from the risk table.
- Under `--output json`, top-level errors print to stderr as one JSON object: `error`, `reason`, `hint`, `docs`.
- `fault.Clean` drops "context canceled" and Go package prefixes from final messages.
- `TestTroubleshootingCoverage` parses every `Reason*` constant in the engine, walk and store packages. It fails when a reason has no hint or no section, or when an environment code has no section.
- The goldens are in `cmd/fctl/testdata/errors`. Each one is built from a fake raw failure run through the real classifier.
- Some hints already name `fctl doctor` and `fctl runs prune`, which T83 and T84 add.

### T83. `fctl doctor` (`cmd/fctl`) (1½ days)

**Depends on:** T77, T82 · **Package:** `cmd/fctl`

- The checks from the decisions table. They run in order and keep going after a failure, except that the Docker checks are skipped when the daemon is unreachable. Each prints ok, warn or fail with a hint and a troubleshooting link. `--output json` is supported.
- Detect and warn on Podman, rootless Docker and a missing cgroup CPU or memory controller.
- `--factory`-free mode: outside a factory, skip the factory and repository checks.

**Done when:** golden tests with a fake backend and fake GitHub cover a healthy host, an unreachable daemon, a missing image, an expired token, a repository without access, and running outside a factory.

**Built (2026-12-23):**

- The checks run in this order:
  1. the daemon, its version, and the cgroup limits
  2. the helper image
  3. a volume and a container on it
  4. disk space
  5. the tools volume and the egress image
  6. the git identity
  7. tokens
  8. `fctl validate`

  The helper image comes before container creation because the test container runs in it. That container also measures the free space (`df` on a fresh volume), which works the same with Docker Desktop's VM.
- Inside a valid factory, the token checks are the `fctl auth check` preflight. With Docker down, the Claude Code call is skipped (`auth.Preflight.SkipCall`).
- Outside a factory, or in an invalid one, doctor only checks whether the tokens are there.
- The egress image is a warning unless the factory has a policy, when it is a failure.
- `docker.Backend.Info` reports the version, product, Podman, rootless and the cgroup controllers.
- Checked by hand against this machine's Docker 29.10.2. Every Docker check passed, and nothing was left behind.

### T84. `fctl runs prune` (`pkg/store`, `pkg/sandbox`, `cmd/fctl`) (1½ days)

**Depends on:** T74 · **Packages:** `pkg/store`, `pkg/store/sqlite`, `pkg/sandbox/docker`, `cmd/fctl`

- The command from the decisions table. Store methods to delete a run's records, events, scores and artifacts. Bench trials whose runs are pruned keep their summary rows, so reports still work, and are marked `pruned`.
- A backend method that lists `fctl.run` labels on containers, volumes and networks, so orphans can be found.
- Docs in `docs/run.md`.

**Done when:** tests cover `--dry-run`, `--older-than`, `--status`, `--volumes-only`, a live run left alone, an orphaned volume removed, and a bench report after its trials are pruned. A Docker test removes real orphans.

**Built (2026-12-24):** `cmd/fctl/prune.go` adds `fctl runs prune`. `store.Store.DeleteRun` (sqlite) copies each trial's run record, bench pass and scores into `BenchTrial.Pruned` and then deletes the run's scores, passes, events, row and run directory in one transaction. `bench.Load` reads `Pruned` when it is set. `sandbox.Lister` (`Resources`) is implemented by the Docker backend (containers, volumes and networks labelled `fctl.run`) and by the fake. Prune treats an unlocked `running` record as interrupted (`failed`), and it takes each run's lock before removing it. An orphan is removed only if it was created before the cutoff and none of its containers is running. Docs: `docs/run.md#pruning-old-runs`, which explains that state directories sharing one daemon see each other's runs as orphans. `cmd/fctl/prune_test.go` covers `--dry-run` (text and JSON goldens), `--older-than`, `--status`, `--volumes-only`, a live (locked) run, old and fresh orphans, and bench reports that still match their goldens after every trial is pruned. `TestDeleteRun` is the sqlite test. `TestDockerPruneOrphans` (tag docker) removes a real container, volume and network, plus a stopped run's volume, and leaves an orphan whose container is running. It limits the listing to its own run IDs so that it never touches other fctl resources on the daemon.

### T85. Release builds and `fctl version` (`.goreleaser.yaml`, `.github/workflows`, `cmd/fctl`) (2 days)

**Depends on:** T74 · **Location:** repository root, `.github/workflows`, `cmd/fctl`

- `.goreleaser.yaml` for the four targets, with `-trimpath`, ldflags for version, commit and date, `checksums.txt`, and archives holding the binary, `LICENSE` and `README.md`. `make release-snapshot` builds them locally.
- A `release.yml` workflow on `v*` tags: run `make test` and lint, run GoReleaser, attest provenance, and publish a draft GitHub release for a person to review and publish.
- `fctl version` as in the decisions table. `CHANGELOG.md` starts at `v1.0.0-rc.1`.
- CI gains a `macos-latest` job running `make build test`, since Docker-free tests cover most of the code.

**Done when:** a pushed `v1.0.0-rc.1` tag produces a draft release with four archives, checksums and attestations. `gh attestation verify` passes on a downloaded archive, and the unpacked binary's `fctl version` names the tag.

**Built (2026-12-24):**
- **Release config.** `.goreleaser.yaml` (GoReleaser v2.20.6, pinned in the Makefile and `release.yml`) builds static binaries with `-trimpath`, commit-time `mod_timestamp`, and `-X main.version=v{{.Version}}`, `main.commit` and `main.date`. It ignores `egress/*` tags, disables generated changelogs and publishes a draft.
- **Release workflow.** `.github/workflows/release.yml` runs `make tidy-check test` and golangci-lint, then extracts the notes with `scripts/release-notes.sh <tag>` (which fails when CHANGELOG.md has no section for the tag). It runs GoReleaser, attests the archives and `checksums.txt` with `actions/attest-build-provenance`, and checks that the linux/amd64 binary's `--version` names the tag.
- **`fctl version`.** `cmd/fctl/versioncmd.go` prints the version, commit (with "(modified)" for a dirty `go build`), date, Go version and platform, Claude Code version, helper image, egress image (or "none pinned"), an `FCTL_EGRESS_IMAGE` override, and the spec versions. It supports `--output json`. When ldflags are not set, it falls back to the toolchain's build info. `make build` now sets commit and date too. `make release-snapshot` runs `goreleaser release --snapshot --clean`.
- **Other files.** CI gains a `macos-latest` job (`make build test`). `CHANGELOG.md` starts at `v1.0.0-rc.1`. `docs/releasing.md` covers the release steps and verification.
- **Tests.** `internal/release` tests that the pins agree, that the ldflags variables exist and that every CHANGELOG section extracts. `versioncmd_test.go` has goldens for text and JSON, plus the toolchain fallback.
- **Checked here.** `goreleaser check` passes. `make release-snapshot` built the four archives and checksums. Because the repository has no `LICENSE` yet, and no `README.md` until T87, the snapshot ran with temporary placeholder files, deleted afterwards. The unpacked linux/amd64 binary printed its snapshot version. The darwin/arm64 binary is Mach-O arm64.
- **Not done here.** No tag was pushed, so the draft release, the attestations and `gh attestation verify` are unchecked. The macOS CI job has not run.
- **Blocker for the owner (resolved 2026-12-24, T91).** The repository needed a `LICENSE` file before the first tag, because GoReleaser fails when an archive file is missing. The owner chose the MIT License, held by "The fctl Authors"; `LICENSE` is in the repository and `README.md` links it.

### T86. macOS hosts (2 days)

**Depends on:** T77, T85 · **Location:** wherever the checks lead

- On an Apple Silicon Mac, run `make test-docker` and the M1 and M2 e2e passes against Docker Desktop, OrbStack and Colima. Check the arm64 tools volume, ownership in named volumes, internal networks and the proxy, terminal resize in `runner shell`, the live view, and `DOCKER_HOST` and context discovery for each.
- Fix what breaks, or record it as a known limit in `docs/install.md`.
- Record the results in `docs/install.md`'s supported-hosts table.

**Done when:** each of the three runtimes passes or has a documented limit, and the M1 e2e pass succeeds on at least Docker Desktop.

**Built (2026-12-24), partly:**
- **Not checked.** There is no Mac here, so none of the macOS checks ran, and the done-when condition is not met. `docs/install.md` records each macOS runtime as "Not checked yet" and lists what remains to check.
- **Fixed: daemon discovery.** Code review found two problems that would hit macOS, and both are fixed and tested on Linux. The first was that fctl read only `DOCKER_HOST`. Colima, and Docker Desktop with its default socket turned off, are reachable only through the current `docker context`. `docker.ResolveEndpoint` now follows the docker CLI: `DOCKER_HOST`, then `DOCKER_CONTEXT`, then `currentContext` in `$DOCKER_CONFIG/config.json`, then the default socket. It supports TLS material and gives clear errors for SSH contexts and missing contexts. `fctl doctor` prints the endpoint and its source, and an unreachable daemon's error names both. `TestResolveEndpoint` covers this. A manual check ran `fctl doctor` against the real daemon through a context created with the docker CLI in a temporary `DOCKER_CONFIG`.
- **Fixed: Claude Code architecture.** With no runner arch, Claude Code was installed for fctl's own architecture. An amd64 fctl under Rosetta, or one driving a remote daemon, would have put an x64 binary into arm64 containers. The new `sandbox.DefaultPlatformer` interface is implemented by the Docker backend from the daemon's architecture, and `claudecode.EnsureTools` uses it. `TestEnsureToolsDaemonPlatform` covers this, and the docker test `TestInfo` checks `DefaultPlatform`.
- **Checked by reading the code.** No bind mounts, so macOS file sharing does not matter. Internal networks are created as `Internal: true`. A darwin/arm64 `go vet` and build pass.

### T87. Documentation for a new team (`README.md`, `docs/`) (4 days)

**Depends on:** T78, T80, T82, T83, T84, T85 · **Location:** `README.md`, `docs/`, `cmd/fctl`, `internal/docs`

- Root `README.md`: what fctl is, a short demo, install, a five-command quickstart, and links. `docs/README.md` as the index, grouped as start here, guides and reference.
- `docs/install.md`: supported hosts, requirements (Docker version, disk, a Claude Enterprise seat for `setup-token`, a fine-grained GitHub token with the exact permissions), the release download with checksum verification, `go install`, the macOS quarantine step, upgrading, and uninstalling (state directory, images, volumes).
- `docs/getting-started.md`: from nothing to a draft PR on your own repository. `fctl doctor`; `fctl init --repo`; what a runner image needs and how to pick or build one for your stack; writing the foreman's prompt; storing tokens; `fctl validate`; the first run; reading `runs show`; then next steps: a blueprint, a network policy, a scorer and a suite, each linking to its guide.
- `docs/network.md` (policies, platform hosts, matching, what is and is not covered, common host sets, how to debug denials). `docs/security.md` (threat model, container hardening, tokens, the redaction inventory, the delivery check, known limits). `docs/troubleshooting.md` from T82. `docs/harnesses.md` from T81.
- A hidden `fctl gen-docs` command writes the CLI reference to `docs/cli/`. `internal/docs` tests that the reference is current, that every relative link and anchor under `docs/` and in `README.md` resolves, and that the token-free commands in `getting-started.md` (`init`, `validate`, `graph`, `validate --explain`) run as written against a temporary directory.
- Update `docs/v1-support.md` (network policy is supported; the Scope table's Network row), `docs/sandbox.md`, `docs/run.md`, the root command's help, and plan.md's Scope, Security and CLI tables.

**Done when:** the docs tests pass. A second engineer who did not write a page reviews it, and the review comments are resolved.

**Built (2026-12-24):**
- **New pages.**
  - `README.md`: what fctl is, a demo taken from the run golden, install, a five-command quickstart and links.
  - `docs/README.md`: the index, grouped as start here, guides and reference.
  - `docs/getting-started.md`: from doctor to a draft PR, with runner images, the foreman's prompt, tokens, validate, the first run, reading `runs show`, and next steps (a blueprint, a network policy, scorers and suites).
  - `docs/install.md`: requirements, download with checksum and attestation, `go install`, the macOS quarantine flag, upgrading and uninstalling, ahead of T86's supported-hosts table.
- **security.md.** Gains a threat model, container hardening, tokens, the delivery check and known limits.
- **CLI reference.** The hidden `fctl gen-docs` writes `docs/cli/` through `internal/docs.CLI` (one page per command, from the help). `TestCLIDocsCurrent` lives in `cmd/fctl`, because the root command is in package main.
- **Tests in `internal/docs`.**
  - `TestLinks`: every relative link and anchor in `docs/` and `README.md` resolves (GitHub slugs, repeats, `<a id>`).
  - `TestCodeDocRefs`: every `docs/*.md#anchor` named in Go code resolves.
  - `TestGettingStarted`: builds fctl and runs the blocks of getting-started.md marked `<!-- docs-test -->` with `sh`, exactly as written (init, validate, `validate --explain`, adding a blueprint, graph).
- **Other updates.**
  - The root help names prune, doctor, version and the docs index.
  - The `runs` short help names prune.
  - `docs/v1-support.md` says macOS hosts are supported even though macOS runners are not.
  - plan.md's Scope table gains a Hosts row, the CLI table gains gen-docs, Security gains the threat model, and Hosts gains daemon discovery.
- **Not done.** No second engineer has reviewed the pages, so that part of the done-when condition is open.

### T88. End-to-end acceptance (3 days)

**Depends on:** T78, T79, T80, T81, T85, T86, T87 · **Location:** `testdata/e2e/`, `internal/e2e/`, `docs/acceptance/`

- `testdata/e2e/network/`: `fctl init`'s factory for the target with `networkPolicy: {allowedHosts: [registry.npmjs.org]}` on the foreman, `npm ci` in `setupCommands`, and a blueprint with a script gate that runs `curl https://example.com`, routed on its exit code. A test in `make test` checks the tree passes `fctl validate --strict`.
- New passes in `make e2e`:
  1. `fctl run` on the network factory: setup and `npm test` succeed under the allowlist. The script gate's request is denied and routed. `runs show` lists `example.com` as denied, and the run opens a draft PR.
  2. The same factory with the foreman at `networkPolicy: {}`: the agent still answers, and setup fails with a message that names `registry.npmjs.org`.
  3. The extended canary scan over the state directory, volumes and egress logs of every pass.
  4. Install from the `v1.0.0-rc` release archive into a clean directory, check its checksum and attestation, and run the M1 pass with that binary.
  5. `fctl doctor` passes on the e2e host.
- The nightly live conformance job from T81 is green for a week.
- **Another-team session.** Schedule the volunteer. Before the session, freeze the docs and tag a release candidate. During it, the volunteer works from the release and the docs alone while an fctl engineer watches without helping, and every stumble goes into `docs/acceptance/<date>.md`. Fix each blocker, tag a new candidate, and have the volunteer redo the blocked step. Tag `v1.0.0` once the session ends in a draft PR.

**Done when:** `make e2e` passes locally and in GitHub Actions, and the another-team session ends with a draft PR from the volunteer's own factory with no help given. That is M4's exit condition.

**Built (2026-12-24), partly; the exit condition is not met:**
- **Network factory.** `testdata/e2e/network/` is `fctl init`'s factory plus three things: the foreman's allowlist for `registry.npmjs.org`; a registry request in setup; and a blueprint whose `implement` gate runs `curl https://example.com` and routes on its exit code (`0` to a `reached` script stage, anything else to `end`). The registry request is `npm view is-number@7.0.0 version`, not `npm ci`, because the target has no dependencies or lockfile, so `npm ci` would fail and never reach the registry. `TestE2ENetworkFactory` (in `make test`) checks `validate --strict` and that the only changes to `fctl init`'s files are those additions.
- **`TestNetworkEndToEnd` (tag e2e).** It uses the pinned egress image or `FCTL_EGRESS_IMAGE`, or builds one. It covers pass 5 (`fctl doctor`), pass 1 (allowlist: the path, the gate's failed script and route, `example.com` denied in `runs show`, a draft PR with green checks), pass 2 (deny-all: a `report` answer, and `setup-failed` naming `registry.npmjs.org`) and pass 3 (the canary scan over the state directory with its egress logs, the output, and the kept run's volumes, listed by label).
- **`TestReleaseEndToEnd` (pass 4).** It runs when `FCTL_E2E_RELEASE` names a tag (the e2e workflow's new `release` input). It downloads the archive with `gh`, checks the checksum and `gh attestation verify`, checks `--version`, and runs M1's draft-pr pass.
- **Docs.** `testdata/e2e/README.md` documents both tests. `docs/acceptance/README.md` holds the session protocol and log template.
- **First `make e2e` (2026-12-24, run by hand with a token).** `TestEndToEnd`, `TestBlueprintEndToEnd`, `TestBenchEndToEnd` and every `TestNetworkEndToEnd` pass but one succeeded (doctor, allowlist, deny-all, canary). `leftovers` failed: the `--keep-sandbox` run left its two egress proxy containers and its networks. The engine skipped the end-of-run sweep entirely under `--keep-sandbox`. That was harmless without a policy, but under one, the run-scoped proxies and networks leaked, and the proxies' last decisions were never drained into the egress log. Fixed with `sandbox.SweepOptions.KeepVolumes`: `--keep-sandbox` now removes containers and networks and keeps only the volumes. The fix has engine and backend-conformance tests, including the real egress proxy on Docker, and the e2e cleanup now removes networks too. `TestNetworkEndToEnd` needs a rerun. `TestReleaseEndToEnd` was skipped because no release exists.
- **Not done.** No release tag exists for the release pass. The week of green nightly conformance has not happened, and no volunteer session has been held.

## Sequencing

Each task can start once every task it depends on is done (see each task's **Depends on**).

| Layer | Tasks |
| --- | --- |
| 1 | T74 |
| 2 | T75, T76, T79, T81, T82, T84, T85 |
| 3 | T77, T80 |
| 4 | T78, T83, T86 |
| 5 | T87 |
| 6 | T88 |

**Suggested split for two engineers:**

| Week | Engineer A | Engineer B |
| --- | --- | --- |
| 1 | T74, T76 | T75, T85, start T82 |
| 2 | T77, start T78 | Finish T82, T79 |
| 3 | Finish T78, T86, T83 | T80, T81, T84 |
| 4 | T87 (install, getting started, network, README) | T87 (security, troubleshooting, harnesses, CLI reference, docs tests); both on T88 |

The another-team session belongs at the end of week 4. Book the volunteer during week 1, and leave room for a second session in week 5 if the first one finds blockers.

One engineer alone should follow the critical path T74 → T76 → T77 → T78 → T87 → T88, fitting T75 before T78, T82 before T83, T79 before T80, T85 before T86, and T81 and T84 where they fit. That is about seven weeks.

## Risks

| Risk | Mitigation |
| --- | --- |
| Claude Code needs hosts beyond the model API, or new ones in a later version, so deny-all breaks agents | T74 measures the list through a logging proxy, the adapter declares it, and the conformance suite runs a session at platform-only every night, so a Claude Code bump that adds a host fails there first |
| Tools in runner images ignore `HTTPS_PROXY` | They fail closed, which is correct, and the denial log will not name them because they never reach the proxy. `docs/network.md` lists the toolchains T74 checked and the settings they need. The setup failure hint mentions proxy support when no denial was logged |
| Exact host matching is painful (GitHub downloads, CDNs spread over many hosts) | `docs/network.md` ships tested host sets. If users push back, a suffix rule under `x-fctl` can follow without breaking the spec's literal reading |
| Our reading of `deniedHosts` differs from what the spec's authors meant | It fails closed and is recorded in `docs/resolution.md`, and T74 asks upstream. If upstream rules differently, the change only widens what a policy allows |
| Internal networks or the two-network proxy behave differently on Docker Desktop, OrbStack or Colima | T86 tests each runtime. A runtime that cannot enforce policies is detected by `doctor`, and the engine refuses policies on it with a clear error rather than running unenforced |
| The egress image cannot be pulled (private package, blocked registry) | The image is published publicly and holds only the proxy. `FCTL_EGRESS_IMAGE` points at a mirror. Preflight pulls it before any stage starts |
| The leak test finds deep leaks that take long to fix | T79 gets 3 days and the fixes come first. A leak that is too costly to fix gets a documented limit in `docs/security.md` and a test that pins the current behaviour |
| No volunteer from another team is free, or the session is cut short | Book during week 1. A partial session still produces a friction log; schedule the rest in week 5 instead of declaring victory early |
| The volunteer's repository needs a toolchain our docs do not cover | `getting-started.md` explains how to build a runner image for any stack, using the e2e image as the worked example. The friction log captures the gap either way |
| M4 runs past its time | Cut in this order: the Colima and OrbStack checks (keep Docker Desktop), `runs prune` record deletion (keep volume pruning), `doctor`'s repository-access check, `runs logs --egress`, the tested getting-started commands (keep the link checker), and the nightly conformance job (run it by hand before the release). Network policies, the leak test, the delivery check, release builds and the another-team session are the exit condition and are not cut |

## Out of scope for M4

The Kubernetes sandbox backend, trigger-based intake (`automation fire`, `fctl serve`), a second harness adapter and the Anthropic API backend for `pkg/llm` (plan.md, After v1). Wildcard or suffix host rules, egress limits on fctl's own clone and push containers, and TLS interception. Native Windows hosts, Podman and rootless Docker. A Homebrew tap, macOS notarization, auto-update and telemetry. OpenTelemetry export. Self-improvement loops and every other plan.md non-goal.

## Upstream issue draft

For `warpdotdev/open-factory-spec` (T74). Not opened yet: it posts publicly, so a person opens it.

> **Title:** networkPolicy: how do `deniedHosts` and `allowedHosts` combine, and what are "platform" hosts?
>
> SPEC §5.1 says an empty `networkPolicy` object "denies all non-platform egress", and `common.schema.json` describes `allowedHosts` and `deniedHosts` as literal hostnames or IP addresses. It does not say:
>
> 1. How the two lists combine when both are set (is `deniedHosts` subtracted from `allowedHosts`, or from everything?).
> 2. What a policy with only `deniedHosts` allows: everything except the listed hosts, or only platform hosts?
> 3. Which hosts count as "platform". We read it as the hosts the effective harness needs to reach its model.
> 4. Whether entries match subdomains or ports.
>
> One runtime's reading (fctl): allowed = platform hosts ∪ `allowedHosts`, minus `deniedHosts`; a bare `deniedHosts` allows only platform hosts; matching is exact and case-insensitive on any port. It fails closed, but a factory written for a runtime that reads a bare deny list as "allow everything else" would break on it. Could the spec pin one reading?

