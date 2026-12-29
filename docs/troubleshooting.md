# Troubleshooting

When a run or a command fails, fctl prints three things:

- what failed
- the cause, in one line
- a hint, ending in a link to a section of this page

```text
fctl: run 0bcdefg failed (setup-failed): setup command 1 (npm ci) exited 7; the egress proxy denied registry.npmjs.org
fctl: hint: If the stage needs registry.npmjs.org, add it to networkPolicy.allowedHosts, on the worker or the factory. docs/network.md lists the hosts common toolchains need. See docs/troubleshooting.md#egress-denied.
```

With `--output json`, a failed `fctl run` reports `reason`, `error`, `hint`
and `docs` in its `run.summary` line. Other commands print their error to
stderr as one JSON object with the same keys:

```json
{"error":"no factory.yaml found in /home/me or any parent directory","reason":"factory-not-found","hint":"Run fctl inside a factory directory, pass --factory <dir>, or create a factory with `fctl init`.","docs":"docs/troubleshooting.md#factory-not-found"}
```

`fctl runs show <id>` repeats the hint of a failed run.

## `fctl doctor`

`fctl doctor` checks the most common problems in one go. It runs these
checks, in order:

| Check | What it looks at |
|---|---|
| Docker daemon | The daemon answers. |
| Docker version | Version 25 or later. A warning for Podman or rootless Docker, which v1 does not support. |
| Resource limits | The daemon can enforce CPU and memory limits (the cgroup controllers). |
| Helper image | fctl's git helper image is present, or can be pulled. |
| Volumes and containers | Creates a volume and runs a container on it. |
| Disk space | Free space where Docker keeps volumes. A warning under 10 GiB, a failure under 2 GiB. |
| Claude Code tools, Copilot CLI tools | For each harness the factory's workers use, whether its pinned build is installed yet. The first run downloads it. |
| Egress image | Whether `FCTL_EGRESS_IMAGE` is set and present. A failure only when the factory has a network policy. |
| Git identity | Your git `user.name` and `user.email`, which runs commit as. |
| Tokens | Inside a factory, the same preflight as `fctl auth check`: one small model call per harness the workers use, the GitHub token's access to each of the foreman's repositories, and the worker's secrets. Outside a factory, only whether the tokens are there. |
| Factory | `fctl validate`. |

Each check prints `ok`, `warn`, `fail` or `skip`. A failure or warning has
a hint, linking to a section below where there is one.

- When the daemon is unreachable, doctor skips the Docker checks.
- Outside a factory, it skips the factory and repository checks.
- `--output json` prints the same checks as JSON.
- It exits 1 if any check failed. Warnings do not count.

There is one section per run failure reason (the `reason` of a run) and one
per environment error. A test fails when a reason has no section here.

## Run failures

### `setup-failed`

One of the runner's `setupCommands` exited non-zero.

- `fctl runs show <id>` shows the last lines of its output, and
  `fctl runs logs <id>` shows all of it.
- Setup runs in the worker's runner image. A missing tool means the image
  needs it.
- Under a network policy, a setup step that downloads packages needs its
  registry in `allowedHosts`. When the egress proxy denied a host, the
  error names it ([`egress-denied`](#egress-denied)). When nothing was
  denied but the step still could not connect, the tool probably ignores
  `HTTPS_PROXY`. [network.md](network.md) lists the settings common
  toolchains need.

Fix the factory or the image, then start a new run.

### `clone-failed`

fctl could not clone a repository into the run's workspace.

- `fctl auth check` checks that the GitHub token can read every repository
  the factory names.
- Check that the branch the factory names for the repository exists (or the
  repository's default branch, when it names none).
- A private repository needs a token: `fctl auth github`.

### `sandbox-failed`

Docker could not create, start or run one of the run's containers. That
includes the egress proxy of a network policy.

- The cause names the container. If it is the egress proxy, check that
  `FCTL_EGRESS_IMAGE` is a digest or a local image ID and that the image
  exists ([network.md](network.md)).
- `fctl doctor` checks the daemon, the images and the disk space.
- Once it is fixed, `fctl runs resume <id>` continues the run.

### `auth`

The agent's harness could not sign in. The run's hint names the harness.

- The token may be expired or revoked. For Claude Code, run
  `claude setup-token`, then `fctl auth login`.
- For Copilot CLI, run `fctl auth login --harness copilot` with a
  fine-grained token that has the Copilot Requests permission
  ([auth.md](auth.md#the-copilot-token)). A classic token does not work, and
  an organization can disallow Copilot CLI or fine-grained tokens.
- A missing Claude Code token in a Copilot factory usually means a worker or
  benchmark configuration says `model:`, which means Claude Code. Write
  `harness: {model: ...}` instead
  ([harnesses.md](harnesses.md#choosing-a-harness)).
- A worker with `harness.auth` uses its own token. Check that secret with
  `fctl secrets list`.
- Then `fctl runs resume <id>`.

### `rate-limited`

The seat behind the token hit its usage limit (for Copilot, its usage or
credit limit). Wait for the limit to reset, then `fctl runs resume <id>`. The
run continues where it stopped.

### `timeout`

The run reached its time limit (`fctl run --timeout`, 2 hours by default).
Continue it with more time: `fctl runs resume <id> --timeout 1h`. Without
`--timeout`, a resumed run gets only the time it had left. If the task is too
big for one run, split it.

### `agent-failed`

The agent's session ended without doing the task: the harness reported a
failure, or exited without a result.

- `fctl runs logs <id>` shows what the agent did. `fctl runs logs <id> --raw`
  shows the harness's own transcript.
- If the task was unclear, start a new run with a clearer task.
- If the failure was temporary, `fctl runs resume <id>` tries the stage
  again.

With Copilot CLI, a model the account does not have or its policy does not
allow fails this way. Copilot model IDs differ from Claude Code's
(`claude-sonnet-5.5`, not `claude-sonnet-5-5`), and preflight and model calls
use `claude-haiku-5.5` unless the factory names another model.

### `commit-failed`

fctl could not commit the agent's changes in the workspace. git's output is
in `fctl runs logs <id>`. Once the cause is fixed, `fctl runs resume <id>`.

### `delivery-failed`

The work is done, but delivering it failed: pushing the branch, or opening
or updating the pull request.

- The run's commits are kept.
- The cause names the repository and what GitHub said. The sections below
  cover the common ones: [`github-forbidden`](#github-forbidden),
  [`github-not-found`](#github-not-found) and
  [`branch-protected`](#branch-protected).
- Once it is fixed, `fctl runs resume <id>` delivers again.

### `secret-in-diff`

The changes to push held the value of a secret the run was given, so fctl
pushed nothing. The error names the secret and the file, never the value.
`fctl runs resume <id>` restarts the stage from the code it started from,
and tells the agent to keep the secret out of the files. See
[run.md](run.md#secrets-in-a-diff).

### `cancelled`

The run was stopped before it finished, for example with Ctrl-C.
`fctl runs resume <id>` continues it.

### `cancelled-by-user`

Someone stopped the run with `fctl runs cancel`. `fctl runs resume <id>`
continues it if it is still wanted.

### `interrupted`

fctl stopped without recording how the run ended. It crashed, was killed,
or the machine shut down. `fctl runs resume <id>` continues from the last
stage that finished.

### `bench-gate-unanswered`

A benchmark trial reached a gate that needs a person's answer. Trials run
unattended. Give the gate an answer in the suite's task, or take the gate
out of the blueprint the suite runs.

### `route-failed`

The router could not choose the next stage, or could not decide whether a
gate opens. `fctl runs logs <id>` shows its answers.
`fctl runs resume <id>` asks again.

### `parallel-job-failed`

A stage in a parallel scope failed, so the whole scope failed.
`fctl runs show <id>` names the stage and its own reason. Look that reason
up on this page.

### `visit-limit`

A stage came round more often than `x-fctl.maxStageVisits` allows. This
usually means a review loop never passed. Read the loop's results with
`fctl runs show <id>`. Raise the limit only if the loop was making progress.

### `exit-code-unmatched`

A script stage exited with a code that none of its edges'
`x-fctl.exitCode` lists. Add an edge for that code, or fix the script.

### `unknown-stage`

The blueprint led to a stage that does not exist. `fctl validate` reports
the reference.

### `invalid-route`

The router chose a stage that is not an edge from the current one. Run
`fctl validate`, and check the routing prompt.

## Environment errors

### `docker-unreachable`

fctl could not reach the Docker daemon.

- Start Docker: Docker Desktop, OrbStack, Colima, or
  `sudo systemctl start docker`.
- fctl picks the daemon the way the `docker` CLI does: `DOCKER_HOST`, else
  the context `DOCKER_CONTEXT` names, else the current context
  (`docker context ls`, from `$DOCKER_CONFIG` or `~/.docker`), else
  `/var/run/docker.sock`. `fctl doctor` prints which one it used. If
  `docker ps` works and fctl does not, compare the two.
- Contexts that connect over SSH are not supported. Forward the socket and set
  `DOCKER_HOST` instead.

### `docker-permission`

The daemon is running, but your user cannot use its socket. Add your user to
the `docker` group (`sudo usermod -aG docker $USER`), then log out and in
again. Rootless Docker and Podman are not supported in v1.

### `image-not-found`

The image does not exist under that name, tag or digest. Check the `image`
in the runner's platform settings. A digest must come from the same
registry.

### `image-pull-unauthorized`

The registry refused to serve the image. Docker reports a missing image in a
private registry the same way.

- Check the name.
- For a private registry, either run `docker login <registry>`, or set
  `registryCredentialSecretName` in the runner's platform settings and store
  the credential with `fctl secrets set`.

### `platform-mismatch`

The image has no build for this machine's platform (for example, an
amd64-only image on an Apple Silicon Mac). Use a multi-arch image, or build
one for your platform.

### `disk-full`

Docker ran out of disk space.

- `fctl runs prune` removes the volumes and records of runs that stopped more
  than a week ago (`--older-than` changes that; `--volumes-only` keeps the
  records).
- `docker system prune` removes unused images and containers.
- On Docker Desktop, OrbStack or Colima, the disk belongs to the VM. Its
  size is a setting of the VM.

### `github-token-missing`

The run needs a GitHub token (it pushes, or the repository is private) and
none is stored. Run `fctl auth github`, or set `GH_TOKEN`.

### `github-token-invalid`

GitHub rejected the token: it is invalid, expired or revoked. Store a new
one with `fctl auth github`.

### `github-forbidden`

GitHub refused the request (403): the token lacks a permission on that
repository. The hint names the permission.

| fctl needs to | Fine-grained token permission |
|---|---|
| Clone | Contents: read |
| Push a branch | Contents: write |
| Open or update a pull request | Pull requests: write |

`fctl auth check` checks each repository the factory names.

### `github-not-found`

GitHub answered 404. Either the repository is misspelled in the factory, or
the token cannot see it: GitHub answers 404, not 403, for a private
repository the token has no access to. A fine-grained token must list the
repository.

### `branch-protected`

A branch protection rule (GH006) or a repository ruleset (GH013) refused the
push. fctl pushes only to its own new branches, never to the default branch,
and never force-pushes. A rule that refused the push therefore covers fctl's
branch names too. Exempt them from the rule, or deliver with
`--deliver local` and push the patch yourself.

### `state-locked`

Another fctl process holds what this command needs:

- a run that is still running in another process
- the state database, while another process writes to it

Wait for the other process to finish, or stop the run with
`fctl runs cancel <id>`. If no fctl process is running, check that nothing
else has `fctl.db` in the state directory open.

### `factory-not-found`

No `factory.yaml` was found in the current directory or any parent. Run fctl
inside a factory directory, pass `--factory <dir>`, or create a factory with
`fctl init`.

### `egress-denied`

The egress proxy of a network policy refused one or more hosts while the
stage ran, and the stage failed. If the stage needs those hosts, add them to
`networkPolicy.allowedHosts`, on the worker or at the top of the factory.
`fctl runs logs <id> --egress` shows every request the proxy saw.
[network.md](network.md) lists the hosts common toolchains need.
