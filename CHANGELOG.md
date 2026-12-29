# Changelog

Notable changes to fctl, newest first. Each release's section is its GitHub
release notes (`scripts/release-notes.sh`), so every tag needs one before it
is pushed. Versions follow [Semantic Versioning](https://semver.org/); release
candidates are `vX.Y.Z-rc.N`.

## [v1.0.0-rc.1]

The first release candidate. It holds everything from milestones M0 to M4.

### Factories

- `fctl validate [--explain]` checks a factory tree against the Open Factory
  Spec 0.2.0 schemas, cross-file invariants and fctl's v1 support policy, and
  reports errors with file positions. `--explain` shows where each resolved
  value came from.
- `fctl graph [--format mermaid|dot]` draws a blueprint, including parallel
  scopes, script stages and exit-code edges.
- `fctl init` writes a starter factory for a repository, with an `AGENTS.md`
  and `CLAUDE.md` for coding agents that change it.
- `fctl docs` and `fctl schema` print the guides and the file schemas built
  into the binary.
- The `x-fctl` extension adds parallel scopes, script stages and gates,
  exit-code routing, delivery modes and benchmark-task settings.

### Harnesses

- Two harnesses: `claude-code` (the default) and `copilot`, GitHub Copilot
  CLI. A factory can use either or both, per worker.
- Preflight, routing, gates and judges run on the worker's harness, so a
  Copilot-only factory needs no Claude token.
- Copilot workers have no subagents, and their network policy must include
  `api.github.com`.
- A cost that was not reported shows as `unknown` (`null` in JSON), never
  `$0.00`.

### Runs

- `fctl run --issue` takes its task from a GitHub issue, and `fctl backlog
  list` and `run` work the labelled issues of the factory's repositories:
  status labels, comments, `Closes` on the pull request, and gates answered
  with a `/fctl` comment ([docs/backlog.md](docs/backlog.md)).
- `fctl backlog run --watch` keeps checking the backlog for ready issues and
  gate replies, every `--interval` (default 5 minutes).
- `fctl backlog run` leaves an issue alone while an open issue blocks it
  (GitHub's **Blocked by** relationship).
- `x-fctl.backlog.label` names the backlog's label (default `fctl`). The
  GitHub token needs **Issues: read and write** for these commands.
- `fctl run` runs a task on the foreman or walks a blueprint stage by stage
  in Docker sandboxes, then delivers a draft pull request, a local bundle or
  a report. It has live, line and JSON views.
- `fctl runs list|show|logs|resume|cancel` inspect past runs, follow their
  logs (`--egress` for proxy decisions), answer gates, and resume or throw
  away stopped runs.
- `fctl runs prune` removes the volumes, records and artifacts of old runs,
  and orphaned Docker resources. Benchmark reports survive pruning.
- `fctl runner shell` opens a sandbox the way a run does, for debugging a
  runner image.

### Scoring and benchmarks

- A factory's scorers judge each finished run, with sandboxed and
  classification judges. `fctl score` judges a saved run again.
- `fctl bench run|report|list|add` runs a benchmark suite against several
  configurations, from pinned starting commits, and compares them.

### Security

- Network policies: a factory's or worker's `networkPolicy` is enforced
  through an egress proxy. Every sandbox can reach only the harness's platform
  hosts plus `allowedHosts`, minus `deniedHosts`.
- Containers run hardened: no new privileges, all capabilities dropped,
  limits on memory, CPU and process count.
- Secrets are masked in events, logs, artifacts, errors and scores, and a
  redaction audit tests every path. Delivery stops when a diff contains a
  stored secret (`secret-in-diff`).
- `fctl secrets` and `fctl auth login|github|status|check` store the Claude
  Code, Copilot and GitHub tokens and check them with a preflight.

### Operations

- `fctl doctor` checks the Docker host, images, disk, git identity, tokens,
  repository access and the factory, with a hint for each problem.
- Errors name their cause and carry a hint and a link to
  `docs/troubleshooting.md`.
- `fctl version` prints the build, the pinned Claude Code and Copilot CLI
  versions and the helper and egress image digests.
- The harness conformance suite (`pkg/harness/harnesstest`) defines what a
  harness adapter must do. A nightly job runs it against Claude Code and
  Copilot CLI.
- Release archives for linux and darwin on amd64 and arm64, with checksums
  and build provenance attestations.

### Known limits

- The egress proxy image has no published digest yet. Until one is pinned,
  network policies need `FCTL_EGRESS_IMAGE` (build one with
  `make egress-image`).
- macOS binaries are not notarized (see docs/install.md).
