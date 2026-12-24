# Miscellaneous gaps: task plan

Dec 24, 2026 · Companion to [plan.md](plan.md) and [plan_m4.md](plan_m4.md)

## Goal

An analysis of the codebase against plan.md found no missing M0–M3 work and these gaps in the rest. This plan covers the ones that can be closed from a single Linux machine, without another team, a Mac or a second engineer. It continues the task numbering from M4 (T88 was the last task).

**Not covered here** because they need people, hardware or time that this machine does not have:

- The another-team acceptance session ([docs/acceptance/README.md](docs/acceptance/README.md)) and the second-engineer review of the T87 docs.
- The macOS and Linux arm64 checks in [docs/install.md](docs/install.md#supported-hosts).
- A week of green nightly conformance runs. The job can only start once it runs on GitHub with real secrets.
- Cutting `v1.0.0-rc.1` for real. It waits on T91 and on the egress digest (T94).

**Deliberately unchanged.** `CHANGELOG.md` has a `[v1.0.0-rc.1]` section before any tag exists. That is by design: [docs/releasing.md](docs/releasing.md) says the section must exist before the tag is pushed, and the release workflow fails without it. Its "Known limits" list stays until T94 is done.

**Working rules.** Each task is one local commit, `Tn: ...`, and nothing is pushed. `make test` passes before every commit. Run `go test ./internal/docs` after any docs change, since it checks links and the commands in getting-started.

## Phase 1: needs nothing but this repository

### T89: Guidance for the factory repository

**Closes:** plan.md Security, "Factory repository". It says the factory repo gets branch protection, required review, and a CI check that runs `fctl validate --strict` on every pull request. No user-facing page says so; [docs/validate.md](docs/validate.md) only notes that `--strict` "suits CI".

**Why it matters:** worker prompts and `setupCommands` decide what agents do and what runs in sandboxes, so a change to the factory is a change to what runs with the user's secrets.

**Work**
1. Add a "Protecting the factory repository" section to `docs/security.md`, after "Container hardening" or "Tokens". Say why (as above), then three recommendations: branch protection on the default branch, required pull request review, and a required status check that runs `fctl validate --strict`. Link `docs/validate.md` for what `--strict` does and `docs/troubleshooting.md` where branch protection errors are covered (GH006, GH013).
2. Add a sample GitHub Actions workflow. Put it in `docs/` as a fenced block, and also save it as a file under `testdata/` so a test can parse it. It installs a pinned fctl release with `gh release download`, checks the checksum, and runs `fctl validate --strict`. Because no release exists yet, use a placeholder version and say so; replace it when T91 and the first tag are done.
3. Link the section from `docs/getting-started.md` under "Next steps", and from `docs/README.md` if the index lists security topics.
4. Confirm `fctl validate` needs no Docker, no tokens and no network, so the sample runs on a bare runner. If it does need any of them, the sample must supply them, or the docs must say so.

**Done when**
- `docs/security.md` has the section, `getting-started.md` links to it, and `go test ./internal/docs` passes.
- A test parses the sample workflow's YAML and checks it runs `fctl validate --strict`, so the docs cannot drift from the command.
- `validate --strict` was run by hand on `fctl init`'s output and exits 0, so the sample's promise holds for a fresh factory.

### T90: Settle the end-to-end schedule

**Closes:** plan.md's testing table says end-to-end runs **nightly**. `.github/workflows/e2e.yml` runs on pushes to `main` and on manual dispatch, with no `schedule:`. Only `conformance.yml` has a cron.

**Decision needed from you** (pick one before starting):

| Option | What changes | Cost |
| --- | --- | --- |
| A. Edit plan.md (recommended) | The table says "On pushes to main and on demand". `plan_m4.md` and `testdata/e2e/README.md` are checked for any line that says nightly. | None. The nightly conformance job already catches Claude Code drift, and e2e runs on every merge to `main`. |
| B. Add a nightly cron to `e2e.yml` | A `schedule:` entry, keeping the existing concurrency group so passes never overlap. | About a dozen agent runs plus router calls per pass, every night, plus pull requests opened and closed on the target repository. |

**Work (A):** change the Testing strategy row, grep the repo for other "nightly" claims about e2e and fix those that are wrong, and leave the conformance row alone.

**Work (B):** add the cron, keep `timeout-minutes`, and add a line to `testdata/e2e/README.md` stating the schedule and what a night costs.

**Done when:** `grep -rn -i nightly plan.md plan_m*.md docs testdata .github` shows no claim that disagrees with the workflows.

### T91: Add the LICENSE

**Closes:** there is no `LICENSE`, yet `.goreleaser.yaml` packages it in every archive and GoReleaser fails when an archive file is missing. The first tag push would fail. `plan_m4.md` records this as a blocker for the owner.

**Decision needed from you:** which license, and the copyright holder's name. Every dependency in [docs/dependencies.md](docs/dependencies.md) is MIT, BSD-3-Clause or Apache-2.0, so any of those is compatible. This is the owner's call, not one to default.

**Work**
1. Write `LICENSE` with the chosen text and holder.
2. Mention the license in `README.md`.
3. Run `make release-snapshot` if GoReleaser is installed (`go install github.com/goreleaser/goreleaser/v2@v2.20.6`, the version pinned in the Makefile). It should now build the four archives without placeholder files, and each archive should contain `LICENSE`.
4. Update `plan_m4.md`: mark the T85 "Blocker for the owner" as resolved.

**Done when:** `LICENSE` exists, `make release-snapshot` succeeds with no temporary files, and `tar -tzf dist/fctl_*_linux_amd64.tar.gz` lists `LICENSE`.

**Built (2026-12-24):** `LICENSE` is the MIT License, copyright "The fctl Authors" (the owner's choice). `README.md` has a License section linking it, and the T85 blocker note in `plan_m4.md` is marked resolved. GoReleaser v2.20.6 was installed with `go install` and `goreleaser check` passes. `make release-snapshot` built the four archives with no temporary files, and each one lists `CHANGELOG.md`, `LICENSE`, `README.md` and `fctl`. The first tag, and the draft release, attestations and `gh attestation verify`, are still unchecked: they need a pushed tag.

## Phase 2: needs your approval or credentials

None of these have run, because they spend real model quota, write to GitHub, or publish. Each one waits for an explicit go-ahead. `FCTL_E2E_CLAUDE_TOKEN` and `FCTL_E2E_GITHUB_TOKEN` are not set in this environment today.

### T92: Rerun `TestNetworkEndToEnd` after the `--keep-sandbox` fix

**Closes:** the 2026-12-24 `make e2e` run failed `leftovers`: a `--keep-sandbox` run left its egress proxy containers and networks. T88 fixed it with `sandbox.SweepOptions.KeepVolumes` and added engine and backend tests, but the end-to-end test was never rerun.

**Needs:** both e2e tokens in the environment, Docker, and your approval. The test opens and closes real pull requests on the target repository and spends agent quota.

**Work:** `go test -tags e2e -count=1 -timeout 270m -v -run TestNetworkEndToEnd ./internal/e2e/`, then a full `make e2e` if it passes. Record the result in the "Built" notes in `plan_m4.md` and in `testdata/e2e/README.md`.

**Done when:** every `TestNetworkEndToEnd` pass succeeds, `leftovers` included, and `docker ps -a` and `docker network ls` show no `fctl-` leftovers afterwards.

### T93: Run the live conformance suite once

**Needs:** `CLAUDE_CODE_OAUTH_TOKEN` and Docker.

**Work:** `FCTL_EGRESS_IMAGE=$(make -s egress-image) go test -tags live,docker -timeout 50m -v -run TestLiveConformance ./pkg/harness/claudecode`.

**Done when:** it passes, and the result is noted in `plan_m4.md`. This shows the suite works before it goes on the nightly schedule, but it does not satisfy "a week of green nightly runs".

### T94: Publish the egress image and pin its digest

**Closes:** `pkg/sandbox/egress.DefaultImage` is empty, so `fctl version` prints "none pinned in this build" and any `networkPolicy` needs `FCTL_EGRESS_IMAGE`. plan.md says the image is pinned by digest.

**Needs:** your approval to push an `egress/v*` tag, which runs a public workflow and publishes an image to `ghcr.io`.

**Work** (the steps in [docs/releasing.md](docs/releasing.md#cutting-a-release)): push `egress/v0.1.0`, wait for `egress-image.yml`, copy the digest it prints, pin it in `DefaultImage` in a normal change, and remove the "Known limits" entry from `CHANGELOG.md`. Check that the image can be pulled without credentials.

**Done when:** `fctl version` prints a pinned digest and a network-policy run works without `FCTL_EGRESS_IMAGE`.

### T95: Open the upstream spec issue

**Closes:** the issue about `networkPolicy` semantics for `warpdotdev/open-factory-spec` is drafted at the end of `plan_m4.md` and not filed.

**Needs:** you to open it, or to tell me to. It posts publicly, so the draft says a person should do it.

**Done when:** the issue exists, and its URL is linked from `docs/resolution.md` next to the `deniedHosts` reading.

## Order

| Step | Tasks |
| --- | --- |
| 1 | T89 (no decisions needed). Settle T90's option and T91's license while it runs. |
| 2 | T90, T91 |
| 3 | T92, T93, T94 and T95, each once approved. T94 should go before the release candidate. |

After all of these, what remains of plan.md is the human and calendar work listed under "Not covered here", then tagging `v1.0.0-rc.1` and running the another-team session.
