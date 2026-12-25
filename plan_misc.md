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
2. Add a sample GitHub Actions workflow as a fenced block, checked by a test that reads it out of the page (no second copy). It installs a pinned fctl release with `gh release download`, checks the checksum, and runs `fctl validate --strict`. Because no release exists yet, use a placeholder version and say so; replace it when T91 and the first tag are done.
3. Link the section from `docs/getting-started.md` under "Next steps", and from `docs/README.md` if the index lists security topics.
4. Confirm `fctl validate` needs no Docker, no tokens and no network, so the sample runs on a bare runner. If it does need any of them, the sample must supply them, or the docs must say so.

**Done when**
- `docs/security.md` has the section, `getting-started.md` links to it, and `go test ./internal/docs` passes.
- A test checks the sample workflow, so the docs cannot drift from the command.
- `validate --strict` was run by hand on `fctl init`'s output and exits 0, so the sample's promise holds for a fresh factory.

**Built (2026-12-24):**
- **Section.** `docs/security.md` has "Protecting the factory repository" between "Tokens" and "The delivery check": why (factory files are trusted only if reviewed), the three rules, what `fctl validate` does and does not check, the `--strict` catch with enabled automations (`policy.automation-will-not-fire`), and the sample workflow. It also says that branch protection governs what the team shares, not what one person runs from their own checkout, because `fctl run` uses the directory as it is on disk. The threat model links to it, `getting-started.md` has a "Protect the factory repository" step under Next steps, and the docs index mentions it.
- **One source for the sample.** The plan proposed a copy under `testdata/`. Instead `internal/docs/factoryci_test.go` reads the workflow out of `security.md` (after a `<!-- docs-test: workflow -->` marker), so there is only one copy. It checks the YAML parses, the workflow runs on `pull_request`, has `contents: read` as its only permission, has one job named `validate` (the docs tell readers to require it), and installs a pinned release with the checksum and attestation checks before running exactly `fctl validate --strict`. Changing the sample to `fctl validate` makes it fail.
- **Checked by hand.** With a bogus `DOCKER_HOST` and proxy, no tokens, an empty `HOME` and `env -i`, `fctl validate --strict` on `fctl init`'s output exits 0 and creates no state directory.
- **Open.** The sample pins `v1.0.0` and `ringmaster217/fctl` as the release source. No release exists yet, so the workflow cannot run end to end. After the first tag, check the sample against the real release and set its version to a real one.

### T90: Run end-to-end on pull requests

**Closes:** plan.md's testing table said end-to-end runs **nightly**. `.github/workflows/e2e.yml` ran only on pushes to `main` and on manual dispatch, with no `schedule:`. The owner chose neither a nightly cron nor the status quo: end-to-end runs **as part of a pull request**, with no cron.

**Work**
1. `e2e.yml` gains a `pull_request` trigger beside `push` to `main` and `workflow_dispatch`. It stays `pull_request`, never `pull_request_target`, so a fork's code never runs with the secrets.
2. The job runs only when the event is not a pull request, or the pull request's head repository is this one. GitHub withholds secrets from fork pull requests, so the pass could not run there; skipping is clearer than failing.
3. The pull request trigger has `paths-ignore` for `docs/**` and `**/*.md`, so a change to only docs or Markdown does not spend a pass.
4. The concurrency group stays `e2e` with `cancel-in-progress: false`, so passes never overlap and one never stops partway through its cleanup on the target repository. GitHub keeps one waiting pass per group and replaces an older waiting one when a newer commit arrives.
5. plan.md's testing table, the header of `e2e.yml` and the "In GitHub Actions" section of `testdata/e2e/README.md` say the same thing. The nightly claims left in `docs/harnesses.md`, `docs/sandbox.md` and plan.md's Claude Code adapter row are about the conformance job, which does run on a cron, and are unchanged.

**Trade-offs to know about**
- A pass costs about fifteen agent runs on the default model and three on Haiku, plus judges and router calls, and takes up to two hours or more. Every pushed commit to a pull request starts one.
- The pass runs the pull request's own code with the e2e Claude and GitHub tokens in the environment. Only people with write access to this repository can trigger that with new code, which is the same trust the workflow already extends to merged code.
- Draft pull requests run too. Skipping them (`github.event.pull_request.draft == false`, with `ready_for_review` added to the trigger types) would cut cost and is a small follow-up if wanted.
- No branch protection rule requires this check yet. If one does later, `paths-ignore` leaves a docs-only pull request waiting on a check that never runs, so either do not require it or drop `paths-ignore`.

**Done when:** `e2e.yml` parses, its `on:` block lists `pull_request`, `push` and `workflow_dispatch` and no `schedule`, the job's condition skips fork pull requests, and no e2e claim in plan.md, `testdata/e2e/` or `.github/` says nightly. The first real pass on a pull request is the proof that the secrets and concurrency behave, and it cannot run from here.

**Built (2026-12-24):** the workflow, README and plan.md changes above. The YAML was parsed to check the triggers and the job condition. Nothing has run on GitHub: that happens with the first pull request that changes code.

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
| 1 | T89 (no decisions needed). |
| 2 | T90 (run on pull requests), T91 (done) |
| 3 | T92, T93, T94 and T95, each once approved. T94 should go before the release candidate. |

After all of these, what remains of plan.md is the human and calendar work listed under "Not covered here", then tagging `v1.0.0-rc.1` and running the another-team session.
