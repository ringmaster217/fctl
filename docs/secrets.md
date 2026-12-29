# Secrets

A worker lists the secrets it needs by name, and fctl injects each one into
that worker's sandbox as an environment variable of the same name:

```yaml
# workers/builder/worker.md frontmatter
secrets:
  - NPM_TOKEN
  - SENTRY_DSN
```

`workerDefaults`, automations, scorers and `scorerDefaults` take the same list.
As with every list in the cascade, a worker's `secrets` replaces the list from
`workerDefaults`; it is not merged. `fctl validate --explain` shows the list each
worker ends up with.

## Names

Because secrets become environment variables, names must be valid variable
names: letters, digits and underscores, not starting with a digit. `fctl
validate` reports any other name as `policy.secret-name-not-env`
([v1-support.md](v1-support.md#secret-names)).

Two groups of names are reserved:

- names that start with `fctl.`, which fctl uses for its own tokens and which a
  factory cannot declare;
- `ANTHROPIC_*`, `CLAUDE_CODE_*` and `CLAUDE_CONFIG_DIR`, which would change how
  Claude Code signs in or where it keeps its settings. For a Copilot CLI
  worker, `COPILOT_*`, `GH_TOKEN`, `GITHUB_TOKEN` and `GH_HOST` instead. A run
  that lists one fails at preflight. To pick the agent's token, use
  `harness.auth` instead
  ([auth.md](auth.md#choosing-the-token-per-worker)).

## Where values come from

fctl looks a name up in two places, in order:

1. **The environment variable `FCTL_SECRET_<NAME>`**, with the name in upper
   case and any other character turned into an underscore: `NPM_TOKEN` is read
   from `FCTL_SECRET_NPM_TOKEN`. An empty variable counts as unset. The prefix
   keeps the rest of your environment out of sandboxes. This suits CI.
2. **The file `secrets.yaml` in the state directory** (`~/.fctl` by default,
   `--state-dir` or `$FCTL_STATE_DIR`). fctl creates it with mode 0600. If
   group or others can read or write it, fctl changes it back to 0600 and
   warns, and refuses to read it when it cannot.

```sh
fctl secrets set NPM_TOKEN          # typed without echo, or piped
fctl secrets list                   # names and where each comes from, never values
fctl secrets rm NPM_TOKEN
```

`fctl auth login` and `fctl auth github` store their tokens in the same file,
under the reserved names `fctl.claude-code-token`, `fctl.copilot-token` and
`fctl.github-token`.

A run checks that every listed secret has a value before it starts, and names
the missing ones.

## Where values go

- Only into the containers of the worker that lists them: the setup and agent
  steps of its sandbox. The clone, commit and push containers, and
  `fctl runner shell` without `--worker`, get none.
- A runner's `registryCredentialSecretName` names a secret holding
  `username:token` for a private image. fctl looks it up the same way, uses it
  only to pull the image, and never puts it into a container.
- Never into the factory, the workspace or a git commit, unless the agent writes
  one there.

## Masking

Everything fctl writes passes through a masker built from the run's secret
values and tokens: events, the run record, `setup.log`, the transcript,
`result.json` and pull request text. Each value becomes `[redacted:<NAME>]`,
including its base64 and URL-escaped forms and the base64 fragments that appear
when it is encoded inside a longer string, such as an HTTP Basic header. Values
shorter than 4 characters are not masked.

Masking protects what fctl stores and shows. It cannot stop an agent that has a
secret from sending it somewhere else, so give workers only the secrets their
work needs.
