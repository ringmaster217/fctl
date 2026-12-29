# Authentication

A run uses a **harness token**, which the agent signs in with, and a **GitHub
token**, which fctl clones, pushes and opens pull requests with. The harness
token is a Claude Code token or a GitHub Copilot token, one for each harness
the factory's workers run on ([harnesses.md](harnesses.md#choosing-a-harness)).
Every run checks them before it starts anything (the preflight), and
`fctl auth check` runs the same checks on their own.

```sh
claude setup-token     # Claude Code: prints a token that starts with sk-ant-oat01-
fctl auth login        # paste it
fctl auth login --harness copilot   # Copilot CLI: paste a fine-grained token
fctl auth github       # paste a fine-grained GitHub token
fctl auth status       # which tokens fctl would use, and when they expire
fctl auth check        # the preflight, for the foreman and the default delivery mode
```

You need only the harness tokens your factory uses.

## The Claude Code token

fctl runs Claude Code inside containers, where your interactive login on the
host is not available, so it needs a token it can pass in. `claude setup-token`
creates one: run it in a terminal where Claude Code is signed in to your seat.
The token starts with `sk-ant-oat01-` and lasts a year.

`fctl auth login` reads it without echo (or from a pipe) and stores it in
`secrets.yaml` under the state directory (`~/.fctl` by default), with the date
it was stored. `fctl auth status` uses that date to show when the token expires,
and warns in its last 30 days. fctl never reads your own Claude Code login
(`~/.claude`) and never copies it into a container.

The token reaches only the agent container and the short-lived container the
preflight uses, as `CLAUDE_CODE_OAUTH_TOKEN`. It is masked in every log,
transcript and event fctl stores.

The token acts as your seat for a year. If it leaks, sign out of all devices in
Claude's account settings to revoke it, then create a new one and run
`fctl auth login` again.

### Choosing the token per worker

A worker's `harness.auth` (or `workerDefaults.harness.auth`) says where its token
comes from:

| `harness.auth` | Token |
| --- | --- |
| absent | the token stored by `fctl auth login` |
| `{source: environment}` | the host's `CLAUDE_CODE_OAUTH_TOKEN` when fctl starts |
| `{source: secret, secretName: NAME}` | the secret `NAME` ([secrets.md](secrets.md)) |

Most factories leave it out. The environment form suits CI, where the token
arrives as a variable.

## The Copilot token

For a worker whose `harness.type` is `copilot`. On github.com, create a
[fine-grained personal access token](https://github.com/settings/personal-access-tokens/new)
on an account with a Copilot seat, with:

- **Resource owner:** your own account;
- **Repository access:** none beyond the default;
- **Account permissions:** **Copilot Requests**, and nothing else.

Classic tokens (`ghp_`) do not work. If the seat comes from an organization,
it must allow Copilot CLI and fine-grained tokens.

`fctl auth login --harness copilot` stores it in `secrets.yaml`. fctl cannot
tell when it expires, so note the date you chose. It never reads your own
Copilot or `gh` sign-in.

**An agent can read this token**, and Copilot's hosts include `api.github.com`
([security.md](security.md#tokens)). Give it no other permission, and never use
the GitHub token fctl delivers with: fctl refuses the same value.

The token reaches only the agent container and the short-lived containers that
make model calls, as `COPILOT_GITHUB_TOKEN`, and is masked like the Claude
Code token.

`harness.auth` works as for Claude Code, except that
`{source: environment}` reads the host's `COPILOT_GITHUB_TOKEN`. fctl never
takes `GH_TOKEN` or `GITHUB_TOKEN` as a Copilot token. A worker that changes
`harness.type` still inherits `harness.auth`, so set both.

## The GitHub token

Use a **fine-grained personal access token** limited to the factory's
repositories, with:

- **Contents:** read and write;
- **Pull requests:** read and write;
- **Issues:** read and write, only for [the issue backlog](backlog.md)
  (`fctl run --issue` and `fctl backlog`).

Read-only access is enough for `report` and `local` runs, which never push.

`fctl auth github` reads the token without echo, checks with the GitHub API that
it can read every repository in `factory.yaml`, and stores it in `secrets.yaml`.
Without a stored token fctl uses `GH_TOKEN`, then `GITHUB_TOKEN`. fctl never
falls back to `gh auth token`, whose token can usually reach every repository you
can.

Only fctl holds this token. It enters only containers built from the git helper
image fctl pins by digest (clone and push), never the agent's container, and it
is passed per command so it never lands in a git config file
([sandbox.md](sandbox.md#the-git-helper-image)).

## Preflight

Every `fctl run` starts with these checks, and fails before cloning anything if
one does not pass. `fctl auth check` runs them for the foreman, or for
`--worker`, with the delivery mode the run would use, or `--deliver`:

| Check | Passes when |
| --- | --- |
| harness token | a one-turn call with no tools on a small model (Claude Haiku; `claude-haiku-5.5` for Copilot) succeeds, in a utility container from the worker's runner image, with the token `harness.auth` selects. A rejected token is reported as a sign-in failure, apart from network failures and rate limits. Each harness the factory's workers run on is checked. |
| expiry | a stored Claude Code token is not past its year (a warning in its last 30 days) |
| GitHub | the token can read each of the worker's repositories, and push to them when the mode pushes (`draft-pr`, `pr`, `update-pr`) |
| pull request | for `update-pr`, the pull request is open, its branch is in the same repository and is not the default branch |
| secrets | every secret the worker lists has a value, and none would override the harness's own variables ([secrets.md](secrets.md)) |
| git identity | `git config user.name` and `user.email` are set on the host (runs only; fctl commits as you) |

When several workers share a token, it is checked once. `fctl auth check` exits
0 when every check passed, 1 when one failed and 2 on a usage error. With
`--output json` it prints the checks as a list.

## Hosted use

A seat's token covers one person running fctl on their own work. Running agents
for other people, or in a hosted service, needs API keys or a cloud provider
instead; see the note in [plan.md](../plan.md).
