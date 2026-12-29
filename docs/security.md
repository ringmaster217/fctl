# Security

This page covers what fctl does to keep secrets out of what it writes and
prints, and where you still need to be careful. Where secrets come from is in
[secrets.md](secrets.md), the sandbox's isolation is in
[sandbox.md](sandbox.md), and network policies are in [network.md](network.md).

## Threat model

fctl runs an agent that reads untrusted text (issues, files and tool output
in your repositories) and can be steered by it. So fctl treats the agent and
the code it runs as **untrusted**. It treats these as **trusted**: your
factory files (your team writes and reviews them, see [Protecting the factory
repository](#protecting-the-factory-repository)), the machine and its Docker
daemon, and the GitHub and Anthropic APIs.

What fctl defends:

| Asset | Defence |
| --- | --- |
| Your machine and your files | The agent runs in a hardened container with named volumes only: no bind mounts, no Docker socket, no capabilities ([Container hardening](#container-hardening)) |
| The GitHub token | It never enters the agent's container. Only the short-lived clone and push containers get it ([Tokens](#tokens)) |
| Your default branch | Changes reach GitHub only as a run branch and, by default, a draft pull request a person reviews. Pushes never force-push and never target the default branch, and `update-pr` refuses a pull request whose head is the default branch |
| Secrets in what fctl writes | Every log, event, artifact, score, error and pull request is masked ([The secrets fctl knows](#the-secrets-fctl-knows), [Channels](#channels)) |
| Secrets in pushed code | The delivery check blocks a push that holds a secret's value ([The delivery check](#the-delivery-check)) |
| Where data can go | A `networkPolicy` limits each sandbox to the model API plus the hosts you list ([network.md](network.md)) |

What fctl does not defend against is listed in [Known limits](#known-limits).

## The secrets fctl knows

A run's **masker** hides every value it knows as `[redacted:<name>]`:

- the GitHub token and each worker's Claude Code or Copilot token (through
  its `harness.auth`)
- every worker's `secrets`, including the ones a worker's MCP servers use
  through `${NAME}` in `env` or `headers`
- every scorer's `secrets`
- each runner's `registryCredentialSecretName`, both the whole
  `username:token` value and the token alone

It hides each value in these forms:

- the raw value
- standard and URL-safe base64, padded and unpadded
- the base64 pieces that appear when the value is encoded inside a longer
  string, such as an HTTP Basic header
- URL query and path escaping
- the escaped forms inside a JSON string: Go's, with and without HTML
  escaping, and ASCII-only, such as Python's `json.dumps`

Values shorter than 4 bytes are not masked. Streams are masked across write
boundaries, so a value split between two chunks is still caught.

`fctl score` builds the same masker from the factory, so a judge that quotes
a worker's secret is masked too.

## Channels

Every way a secret could leave a run is a channel. The redaction audit
(`TestRedactionAudit` in `cmd/fctl/leak_test.go`, part of `make test`) plants
one canary of each kind of secret listed above, plus a secret that a script
uses. It runs real runs on the fake sandbox backend, sending the canaries
through every channel below, then checks for them in every encoding:

- the state directory
- the factory's `benchmarks/`
- the pull requests opened
- the questions a gate asked
- the stdout and stderr of `fctl run`, `runs show`, `runs logs` (also
  `--raw` and `--egress`), `score`, `bench add` and `bench report`, in text
  and `--output json`

The test fails when a channel in `internal/leaktest.Channels` has no case,
and `TestSecurityDocListsChannels` fails when this table leaves one out.

| Channel | Written to | Masked by |
| --- | --- | --- |
| agent messages | events (store, bus) | the run's masker on each event, before the bus and the store |
| tool input | events | the same |
| tool output | events | the same |
| harness transcript | `transcript.jsonl` artifacts | the store's artifact writer (streaming) |
| result.json | `result.json` artifacts, the run's summary | the store's artifact writer; the record's free-text fields |
| PR title and body | GitHub | `deliver.Request.Mask`, applied before the title is clipped |
| setup output | events, `setup.log` | events: the run's masker; the log: the artifact writer |
| script output | events, `*.script.log` | the same |
| gate prompts | the terminal (the question a person answers) | the run's masker on the question before it is asked |
| gate answers | events, the stage prompts that follow | the run's masker on each event and prompt |
| router reasons | `route` events | the run's masker on each event |
| judge reasons | scores, `score.recorded` events, `fctl score` output | `score.RunPass`, before the score is stored, emitted or printed |
| judge transcripts | `score-*.transcript.jsonl` artifacts | the judge's masker (tokens, scorer secrets, registry credential) |
| phase errors | the run record, `phase.failed` events, the error fctl prints | the record and events: the store and the run's masker; the returned error: the run's masker |
| task text | the run record, `run.started` | the run's masker, built before the first event |
| stage prompts | `*.prompt.md` artifacts | the run's masker |
| bench add task files | `benchmarks/<suite>/tasks/*.yaml` | read from the stored, masked run |
| bench reports | `fctl bench report` output | read from the stored, masked runs |
| egress proxy log | `egress.jsonl` artifacts, `egress.denied` events | the artifact writer; the event's host field |
| fctl stdout and stderr | the terminal | the bus carries masked events; the returned record and error are masked |
| --output json | the terminal | the same |
| issue comments | GitHub, on the issue a run works | the run's masker on each comment, and on a gate's questions and files before they are cut to size |
| state directory | `~/.fctl` | everything above |

A gate's issue comment also includes the workspace files the stage named in its
artifacts. Only the run's known secrets are masked in them, and on a public
repository the whole comment is public.

## File permissions

The state directory and everything in it are owner-only: directories have
mode 0700 and files have mode 0600. This includes `secrets.yaml`, `fctl.db`
and its WAL files, and every artifact. On every start, fctl checks these
modes. If a copy, an unpacked archive or a umask has loosened one, fctl
changes it back and warns:

```text
fctl: warning: /home/you/.fctl/runs/0abc/transcript.jsonl was readable by others (mode 0644); changed it to 0600
```

fctl refuses to read a secrets file whose mode it cannot fix, such as a file
owned by another user.

## What masking cannot do

- **Unknown values are not masked.** fctl masks only the values it handed out.
  A credential the agent finds in the repository, or one that a tool prints
  after fetching it, is not masked.
- **Transformed values are not masked.** A value the agent hex-encodes,
  reverses, splits across two messages or hashes gets through. The sandbox
  and network policies are the defence against a hostile agent. Masking is
  not.
- **Pushed code is a separate check.** Masking covers what fctl writes, not the
  commits the agent makes. fctl checks the changes before it pushes and blocks
  a push that holds a secret's value (see
  [run.md](run.md#secrets-in-a-diff)).
- **Live containers and kept bundles.** Anyone who can run `docker inspect`
  on a live container sees the secrets in its environment. A run's stored
  git bundles keep whatever the agent committed, including a secret that the
  delivery check then blocked.
- **Your factory files are yours.** A literal token written in `factory.yaml`
  (for example in an MCP server's `headers`) is not a secret fctl knows. Use
  `${NAME}` and list the secret in the worker's `secrets` instead.

## Container hardening

Every container fctl starts runs as uid 1000 with all capabilities dropped,
`no-new-privileges`, a process limit, CPU and memory limits from the runner,
and named volumes only. Containers are removed when their step ends, and a
run's volumes when the run ends. [sandbox.md](sandbox.md#container-hardening)
has the full table, and [sandbox.md](sandbox.md#what-goes-into-each-container)
lists what each container gets.

## Tokens

| Token | Where it goes | Lifetime and revocation |
| --- | --- | --- |
| Claude Code (`sk-ant-oat01-...`) | the agent container and the preflight's one-call container, as `CLAUDE_CODE_OAUTH_TOKEN` | one year; revoke by signing out of all devices in Claude's account settings |
| Copilot (fine-grained, Copilot Requests only) | the agent container and the containers that make model calls, as `COPILOT_GITHUB_TOKEN` | as you set it; revoke in GitHub's settings |
| GitHub (fine-grained) | the clone and push containers only, for their git commands; fctl's own process, for the API | as you set it; revoke in GitHub's settings |
| Worker and scorer secrets | the setup and agent containers of the workers that list them, as environment variables | as the issuer sets them |
| Registry credentials | fctl's process, to pull the image; never a container | as the registry sets them |

Tokens are stored in `secrets.yaml` under the state directory, mode 0600
([File permissions](#file-permissions)), or read from the environment
([auth.md](auth.md), [secrets.md](secrets.md)). Give the GitHub token access
to the factory's repositories only.

**The agent can read its harness's token.** It is removed from the environment
of Copilot CLI's shell and MCP servers, but a shell command can still read it
from the CLI's `/proc/<pid>/environ`, as it can Claude Code's. So give a
Copilot token the Copilot Requests permission and nothing else. fctl refuses
the delivery GitHub token as a harness token, and warns about an OAuth token.

## Protecting the factory repository

Worker prompts, runner images and `setupCommands` decide what agents do and
what runs in sandboxes that hold your secrets, and `networkPolicy` decides
what those sandboxes can reach. The [threat model](#threat-model) treats
factory files as trusted because your team writes and reviews them. Branch
protection and a required check are what make that true, so turn on three
rules for the repository that holds the factory (the factory lives apart from
the repositories it works on):

1. **Protect the default branch.** No direct pushes and no force-pushes, so a
   change reaches the branch only through a pull request.
2. **Require a review** from someone other than the author. Read a change to
   a `worker.md`, a runner's `dockerImage` or `setupCommands`, `secrets`,
   `mcpServers`, `networkPolicy` or an `x-fctl` script the way you would read
   code, because each of them runs with a worker's secrets.
3. **Require a status check that runs `fctl validate --strict`** on every pull
   request, so a factory that does not validate never merges.

`fctl validate` reads files only. It needs no Docker, no tokens and no
network, so it runs on any CI machine. `--strict` fails on warnings as well as
errors ([validate.md](validate.md#--strict)). That includes
`policy.automation-will-not-fire`, so an automation file that is still
`enabled` fails the check; set `enabled: false` on it
([v1-support.md](v1-support.md#automations-and-webhooks)). The check does not
tell you whether a prompt is safe, whether a runner image exists or whether
the tokens work: review covers the first, and `fctl doctor` the others
([troubleshooting.md](troubleshooting.md)).

This workflow runs the check. It installs a release the way
[install.md](install.md#download-a-release) does, verifies it, and validates
the factory at the repository root. Replace `v1.0.0` with the release you
tested, and add the workflow's job name (`validate`) to the branch rule's
required checks.

<!-- docs-test: workflow -->
```yaml
# .github/workflows/validate-factory.yml
name: Validate factory

on:
  pull_request:
  push:
    branches: [main]

permissions:
  contents: read

jobs:
  validate:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - name: Install fctl
        env:
          # A token that can read fctl's releases. If that repository is
          # private, store one in a secret instead of using github.token.
          GH_TOKEN: ${{ github.token }}
          FCTL_VERSION: v1.0.0
        run: |
          gh release download "$FCTL_VERSION" --repo ringmaster217/fctl \
            --pattern 'fctl_*_linux_amd64.tar.gz' --pattern checksums.txt
          sha256sum --check --ignore-missing checksums.txt
          gh attestation verify fctl_*_linux_amd64.tar.gz --repo ringmaster217/fctl
          tar -xzf fctl_*_linux_amd64.tar.gz fctl
          sudo install -m 0755 fctl /usr/local/bin/fctl
      - name: Validate the factory
        run: fctl validate --strict
```

Branch protection on this repository does not stop one person from running
their own checkout: `fctl run` uses the factory directory as it is on disk,
uncommitted changes included, and the run record notes when the tree was
dirty ([run.md](run.md#looking-at-runs)). The rules govern what the team
shares, not what a developer tries locally. Protection rules on the
repositories the factory works on are a separate matter: fctl pushes only to
its own new branches there ([troubleshooting.md](troubleshooting.md#branch-protected)).

## The delivery check

Before every push, fctl checks the added lines and commit messages of the
whole series for every secret value the run handed out, in every encoding the
masker knows. A match blocks the push, and the run fails with reason
`secret-in-diff`. [run.md](run.md#secrets-in-a-diff) has the details.

## Known limits

- **The agent holds its harness token and its worker's secrets.** An
  agent steered by hostile input can send them to any host its sandbox can
  reach. Under `networkPolicy: {}` that is only the harness's platform hosts.
  Give workers only the secrets they need, and use a network policy for
  workers that read untrusted input.
- **A Copilot worker can always reach `api.github.com`.** It is a platform
  host, and a hostile instruction could bring its own token and upload data
  there. For untrusted input where exfiltration matters most, use a Claude
  Code worker.
- **Copilot CLI and the repository.** fctl never trusts the folder, so the
  repository's MCP servers and hooks do not run, and it excludes the tools
  through which language servers and repository agents would start with the
  token ([harnesses.md](harnesses.md#copilot-cli)). This rests on the pinned
  version's behavior and is re-checked on every bump.
- **Containers share the host's kernel on Linux.** Docker isolation is not a
  VM boundary. A kernel exploit in the sandbox reaches the host. On macOS the
  containers run in the runtime's VM.
- **Without a network policy, egress is open.** The default is full egress,
  as in earlier versions.
- **Allowed hosts are trusted completely.** The proxy decides by host name
  and does not inspect traffic. An allowed host that accepts uploads
  (a package registry, GitHub) is a way out.
- **Masking has gaps.** See [What masking cannot do](#what-masking-cannot-do).
- **Pull requests are the review point.** fctl does not judge whether a change
  is safe. With `pr` delivery or automatic merges, nothing stands between the
  agent and your branch but your own branch protection.
