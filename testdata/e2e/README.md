# End-to-end acceptance

`make e2e` is M1's exit condition. It builds fctl and drives it the way a person
would, against a real GitHub repository, Claude Code and the local Docker
daemon. It never runs as part of `make test`.

| Path | What it is |
| --- | --- |
| `factory/` | the output of `fctl init --repo ringmaster217/fctl-e2e-target`, unedited. `TestE2EFactoryIsInitOutput` (in `make test`) fails when the scaffold changes; regenerate with `make update-golden`. |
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
   instead of using `factory/`. Never merge the pull requests the test opens:
   it expects `main` to keep the failing test.

2. Create a fine-grained GitHub token for the target repository only, with
   **Contents** and **Pull requests** read and write, and **Actions** read.
   fctl itself needs only the first two; the test uses Actions read to see
   the pull request's CI, because fine-grained tokens cannot read the Checks
   API. (A token that can read check runs is used for them directly.)

3. Create a Claude Code token with `claude setup-token`.

4. Make sure `git config user.name` and `user.email` are set: runs commit as
   you.

## Running

```sh
FCTL_E2E_CLAUDE_TOKEN=sk-ant-oat01-... FCTL_E2E_GITHUB_TOKEN=github_pat_... make e2e
```

`CLAUDE_CODE_OAUTH_TOKEN` and `GH_TOKEN` or `GITHUB_TOKEN` work too.
`FCTL_E2E_CI_TIMEOUT` (default `15m`) bounds the wait for the pull request's
checks. `FCTL_E2E_MODEL` (default `claude-sonnet-5-5`) is the model the runs
use: the test sets it in its temporary copy of the factory, in place of the
Opus default `fctl init` writes, and leaves `factory/` as it is.

### In GitHub Actions

`.github/workflows/e2e.yml` runs `make e2e` on every push to `main`, and on
demand from the Actions tab (Run workflow). It reads two repository secrets,
`FCTL_E2E_CLAUDE_TOKEN` and `FCTL_E2E_GITHUB_TOKEN`, with the same contents and
permissions as above, and commits as `github-actions[bot]`. Only one pass runs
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

A full pass costs four agent runs on that model plus a few one-turn preflight
calls on Haiku.
