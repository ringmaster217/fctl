# End-to-end acceptance

`make e2e` covers GitHub issues as a backlog (`TestBacklogEndToEnd`) and is the
exit condition of M1 (`TestEndToEnd`), M2
(`TestBlueprintEndToEnd`), M3 (`TestBenchEndToEnd`) and, with the another-team
session in `docs/acceptance/`, M4 (`TestNetworkEndToEnd`, `TestReleaseEndToEnd`). It also covers
Copilot CLI, alone and beside Claude Code (`TestCopilotEndToEnd`,
`TestMixedHarnessEndToEnd`). It builds fctl and drives it the way a person
would, against a real GitHub repository, the harnesses and the local Docker
daemon. It never runs as part of `make test`; `make test` only checks the
factories below.

| Path | What it is |
| --- | --- |
| `factory/` | the output of `fctl init --repo ringmaster217/fctl-e2e-target`, unedited. `TestE2EFactoryIsInitOutput` (in `make test`) fails when the scaffold changes; regenerate with `make update-golden`. |
| `blueprint/` | the README blueprint (`testdata/factories/spec-examples/readme-blueprint`) with only its repository set to the target, its model set to `fctl init`'s default, and `fctl init`'s runner added, since the README defines none. `TestE2EBlueprintIsReadmeFixture` (in `make test`) fails on any other difference. |
| `xfctl/` | a small factory using `x-fctl`: an inline `assess` stage on the foreman with a script gate that runs `npm test` and routes on its exit code, back through a parallel scope with one writer (`fix`) and one `readOnly` reviewer. `TestE2EFactoriesValidate` (in `make test`) checks that both factories pass `fctl validate --strict`. |
| `bench/` | `fctl init`'s factory, unedited, plus the `stats-bench` suite (`scopeMode: task`; configurations `default`, the foreman on `fctl init`'s model, and `haiku`, the foreman on the current Haiku model; three tasks pinned to the target's first commit: fix `mean`, add `median`, and a question about the failing test) and one scorer, `focus`, that targets the foreman. `TestE2EBenchFactory` (in `make test`) checks that it passes `fctl validate --strict`, that its `fctl init` files are unedited, and the pins and models. |
| `network/` | `fctl init`'s factory with `networkPolicy: {allowedHosts: [registry.npmjs.org]}` on the foreman, a registry request in `setupCommands` (`npm view is-number@7.0.0 version`, since the target has no dependencies or lockfile for `npm ci`), and a blueprint whose `implement` stage has a script gate that runs `curl https://example.com` and routes on its exit code: `0` to a `reached` script stage (a policy failure), anything else to `end`. `TestE2ENetworkFactory` (in `make test`) checks that it passes `fctl validate --strict` and differs from `fctl init`'s files only by those additions. |
| `backlog/` | `fctl init`'s factory plus `x-fctl.backlog.label` and a one-stage blueprint whose gate always opens. The test gives each pass its own label. `TestE2EBacklogFactory` (in `make test`) checks that it passes `fctl validate --strict` and differs from `fctl init`'s files only by those additions. |
| `copilot/` | `fctl init`'s factory with only the harness set to `copilot` and its model to `claude-sonnet-5.5`. `TestE2ECopilotFactory` (in `make test`) fails on any other difference. |
| `mixed/` | `fctl init`'s factory plus a `builder` worker on Copilot CLI and a blueprint: `builder` implements, the Claude Code foreman reviews. `TestE2EMixedFactory` (in `make test`) checks it. |
| `target/` | the target repository's contents: a small Node.js project whose `mean` divides by the wrong count, so one test fails, and a CI workflow that runs `npm test` |
| `create-target.sh` | creates the target repository from `target/` with the `gh` CLI |

## Setting up

1. Create the private target repository once (this needs `gh` signed in to an
   account that can create repositories in the owner):

   ```sh
   testdata/e2e/create-target.sh ringmaster217/fctl-e2e-target
   ```

   To use another repository, create it the same way and set
   `FCTL_E2E_REPO=owner/name`; the test then runs `fctl init --repo` for it
   instead of using `factory/`, and points the copies of `blueprint/`,
   `xfctl/` and `bench/` at it, with the `stats-bench` pins rewritten to that
   repository's first commit. Never merge the pull requests the test opens:
   it expects `main` to keep the failing test.

2. Create a fine-grained GitHub token for the target repository only, with
   **Contents**, **Pull requests** and **Issues** read and write, and
   **Actions** read. fctl itself needs only the first two, plus Issues for the
   backlog; the test uses Actions read to see
   the pull request's CI, because fine-grained tokens cannot read the Checks
   API. (A token that can read check runs is used for them directly.)

3. Create a Claude Code token with `claude setup-token`, and a Copilot token:
   a fine-grained token with only the **Copilot Requests** account permission,
   on an account with a Copilot seat. It must not be the GitHub token above.

4. Make sure `git config user.name` and `user.email` are set: runs commit as
   you.

## Running

```sh
FCTL_E2E_CLAUDE_TOKEN=sk-ant-oat01-... FCTL_E2E_COPILOT_TOKEN=github_pat_... \
  FCTL_E2E_GITHUB_TOKEN=github_pat_... make e2e
```

With only a Copilot seat, run `TestCopilotEndToEnd` alone:

```sh
FCTL_E2E_COPILOT_TOKEN=github_pat_... FCTL_E2E_GITHUB_TOKEN=github_pat_... \
  go test -tags e2e -count=1 -timeout 60m -v -run TestCopilotEndToEnd ./internal/e2e
```

`CLAUDE_CODE_OAUTH_TOKEN`, `COPILOT_GITHUB_TOKEN`, and `GH_TOKEN` or
`GITHUB_TOKEN` work too.
`FCTL_E2E_CI_TIMEOUT` (default `15m`) bounds the wait for the pull request's
checks. The runs use the model `fctl init` writes (`claude-sonnet-5-5`).
`FCTL_E2E_MODEL` overrides it in the test's temporary copy of the factory
(and of the `stats-bench` default configuration), leaving the committed files
as they are.

### In GitHub Actions

`.github/workflows/e2e.yml` runs `make e2e` on every pull request opened from
a branch of this repository, on every push to `main`, and on demand from the
Actions tab (Run workflow). A pull request that changes only `docs/` or
Markdown files skips it, and one from a fork is skipped because GitHub gives
forks no secrets. There is no schedule. Each pass costs what the
estimate at the end of this page says, so a pull request that gets new commits
starts a new pass for each; GitHub keeps one waiting pass per group and replaces an older waiting
one, but never stops a pass that has started. It reads three repository secrets,
`FCTL_E2E_CLAUDE_TOKEN`, `FCTL_E2E_COPILOT_TOKEN` and
`FCTL_E2E_GITHUB_TOKEN`, with the same contents and permissions as above, and commits as `github-actions[bot]`. Only one pass runs
at a time, and a pass is never cancelled partway through, because cleanup on
the target repository happens at the end.

The test uses a fresh state directory and gives fctl the tokens only through
`fctl auth login` and `fctl auth github`. Then it:

1. runs `fctl validate --strict` and `fctl auth check`;
2. runs `fctl run "Fix the failing test"` in the default mode and checks that a
   draft pull request is open against the default branch and that its checks
   pass;
3. runs a question with `--deliver report` and checks the answer;
4. runs the fix again with `--deliver local`, checks the bundle, and applies the
   patch series to a copy of `target/` and runs its tests (when `node` is
   installed);
5. runs a follow-up with `--deliver update-pr --pr <the draft>` and
   `--keep-sandbox`, and checks that the pull request's branch moved forward
   (fast-forward only) and that the pull request shows the new head;
6. scans the state directory (except `secrets.yaml`, which holds the tokens on
   purpose) and every volume of the kept run for either token, in plain, base64
   and HTTP Basic form;
7. checks that no run left a container behind, and that only the kept run
   left volumes;
8. closes the pull request, deletes its branch and removes the kept volumes,
   whether or not the steps passed.

`TestBlueprintEndToEnd` then, in a fresh state directory:

1. runs the README blueprint with a task that asks for a spec and a change to
   the exported API, without a terminal, and checks that it pauses at
   `schema_signoff` of `spec` with exit code 3;
2. resumes with `--answer "revise: ..."` and checks that `spec` runs again and
   pauses at the gate again;
3. resumes with `--answer approved`, watches the JSON stream for `implement`
   starting, SIGKILLs fctl, runs `fctl runs resume` and checks that the run
   succeeds;
4. checks the path (triage → spec → spec → implement → handoff), that the draft
   pull request is open and its checks pass, and that the handoff report links
   it;
5. runs the `xfctl` factory and checks that the `tests` gate failed and then
   passed, that the run went back through the parallel scope on the exit code,
   that `fix` changed code while the reviewer's changes (if any) were
   discarded, that the second `assess` resumed the foreman's session and
   quotes the fixed code, and that its draft pull request's checks pass;
6. scans the state directory for either token, checks that no container or
   volume is left, and closes the pull requests and deletes their branches,
   whether or not the steps passed.

`TestBenchEndToEnd` then, in a fresh state directory:

1. runs `fctl bench run stats-bench --yes --trials 1 --jobs 2` and checks that
   six trials ran and were judged, that every trial's clone started at the
   pin, that no trial delivered anything, and that the target gained no
   branch and no pull request;
2. checks that every trial has a `correctness` score and a `focus` score
   with no judge error, and that at least one correctness judge transcript
   (`fctl runs logs <trial> --judge correctness`) ran `npm test`. A
   configuration that fails every trial has each trial's correctness reason
   printed; the test fails only when no trial passes at all, which points at
   the judge rather than a model;
3. runs `fctl bench report stats-bench` in text and JSON and checks one row
   per configuration with its pass rate, mean correctness score, the Focus
   mean, median duration, tokens and estimated cost (the exit condition);
4. runs `fctl score` on the default configuration's `fix-mean` trial and
   checks that `fctl runs show --all-passes` shows the `bench` pass and the
   new one;
5. runs `fctl bench add stats-bench --from-run` on the same trial and checks
   that the new task pins the same commit and the factory still validates;
6. scans the state directory for either token and checks that no container
   or volume of a trial or a judge is left.

`TestCopilotEndToEnd`, with no Claude Code token, and
`TestMixedHarnessEndToEnd` each sign in, run "Fix the failing test" in the
default mode with `--keep-sandbox`, check that the draft pull request is open
and its checks pass, scan the state directory and the run's volumes for every
token, and remove the pull request, branch and volumes. The mixed pass also
checks that both blueprint stages ran on their workers.

`TestBacklogEndToEnd`, in its own state directory, needs Issues enabled on the
target repository. It:

1. opens an issue with a label of its own and checks that `fctl backlog list`
   shows it as ready;
2. runs `fctl backlog run --limit 1` and checks that the run waits at the gate,
   with a draft pull request that closes the issue, the `:waiting` label and the
   question posted on the issue;
3. comments without `/fctl` and checks that the next backlog run does nothing;
4. comments `/fctl approved` and checks that the next backlog run succeeds, the
   issue is `:done`, the last comment links the pull request and its checks
   pass;
5. scans the comments and the state directory for either token and the worker
   secret, closes the issue and the pull request, and deletes the branch and the
   labels. Closed issues stay on the target repository, since GitHub's REST API
   cannot delete them.

`TestNetworkEndToEnd` then, in a fresh state directory, with the egress image
pinned in `pkg/sandbox/egress`, `FCTL_EGRESS_IMAGE`, or one it builds from
`images/egress`:

1. runs `fctl doctor` in the network factory and checks that it passes;
2. runs `fctl run "Fix the failing test"` with `--keep-sandbox` under the
   allowlist and checks that setup reached the registry, that the path is
   `implement` alone (the gate's script failed and routed to `end`), that
   `runs show` lists `example.com` as denied for the script container and
   names it in text, and that the draft pull request is open and its checks
   pass;
3. sets the foreman to `networkPolicy: {}` in a copy and checks that a
   `report` question is still answered (the model API is a platform host) and,
   with the registry request back in setup, that the run fails with
   `setup-failed` and an error naming `registry.npmjs.org`;
4. scans the state directory (with its `*egress.jsonl` logs), everything fctl
   printed and every volume of the kept run for either token and the worker
   secret, and checks that no other run left anything behind.

`TestReleaseEndToEnd` runs only when `FCTL_E2E_RELEASE` names a release tag
(the workflow's `release` input). It downloads that release's archive for this
machine and `checksums.txt` with `gh` (from `FCTL_E2E_RELEASE_REPO`, default
`ringmaster217/fctl`), checks the checksum and `gh attestation verify`,
unpacks it into an empty directory, checks that `fctl --version` names the
tag, and runs M1's draft-pr pass with that binary.

When the router takes another path in step 1 or 2 of `TestBlueprintEndToEnd`, the failure prints the
run's path with every route and gate decision and its reason (`fctl runs
show`), so a wording problem is easy to tell apart from an engine bug.

A full `make e2e` costs about sixteen agent runs on that model and three on
Haiku, six sandboxed correctness judges and a dozen classification calls, a
few router calls, and a few one-turn preflight calls on Haiku. It takes up to
two hours or more, most of it waiting for agents and CI.
