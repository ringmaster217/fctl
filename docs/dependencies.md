# Dependencies

Checked Dec 15, 2026, and the M1 modules again on Dec 21, 2026, with `go list -m -json <module>@latest`, licenses read from each module's `LICENSE` file, repository status from the GitHub API. Re-run this check when a milestone adds a dependency.

**Toolchain:** Go 1.27 (`go 1.27` in `go.mod`; 1.27.5 tested). Lint: golangci-lint v2.15.0, pinned in the Makefile and `.github/workflows/ci.yml`.

All licenses below are permissive (MIT, BSD-3-Clause or Apache-2.0). None needs legal review.

| Module | Version | Released | License | Added in | Notes |
| --- | --- | --- | --- | --- | --- |
| `github.com/spf13/cobra` | v1.10.2 | 2025-12-03 | Apache-2.0 | T1 (in `go.mod`) | Pulls in `spf13/pflag` and, on Windows, `inconshreveable/mousetrap`. |
| `go.yaml.in/yaml/v3` | v3.0.6 | 2026-10-13 | MIT | T5 | **Replaces `gopkg.in/yaml.v3`** (see below). |
| `github.com/santhosh-tekuri/jsonschema/v6` | v6.0.3 | 2026-06-28 | Apache-2.0 | T2 (in `go.mod`) | JSON Schema 2020-12. Pulls in `golang.org/x/text` v0.14.0 (BSD-3-Clause, transitive). |
| `github.com/moby/moby/client` | v0.6.4 | 2026-12-10 | Apache-2.0 | T28 | **Replaces `github.com/docker/docker/client`** (see below). Pulls in `github.com/moby/moby/api` v1.57.1 (Apache-2.0) and the OpenTelemetry HTTP modules (Apache-2.0), all transitive. Re-checked Dec 21: still the latest. |
| `github.com/google/go-github/v93` | v93.0.0 | 2026-10-15 | BSD-3-Clause | T33 | Import path carries the major version. plan.md's `github.com/google/go-github` has no version suffix, which would resolve to a stale v17. Re-checked Dec 21: no v94 exists yet. |
| `github.com/anthropics/anthropic-sdk-go` | v1.84.0 | 2026-10-20 | MIT | After v1 | Only needed for the API backend of `pkg/llm`. |
| `modernc.org/sqlite` | v1.64.0 | 2026-12-01 | BSD-3-Clause | T26 | Pure Go, no cgo. Re-checked Dec 21: still the latest. |
| `golang.org/x/term` | v0.49.0 | 2026-12-09 | BSD-3-Clause | T27 | Reads secrets and tokens without echo; raw mode for `runner shell` and terminal detection for the live view. |
| `github.com/robfig/cron/v3` | v3.0.1 | 2020-01-04 | MIT | After v1 | Not archived, but the last release is almost seven years old and the last push was July 2024. Re-evaluate when triggers are built. |

## Changes from plan.md

- **YAML:** `gopkg.in/yaml.v3` was archived by its maintainer (`go-yaml/yaml`, archived, last release May 2022). The `yaml/go-yaml` organization maintains `go.yaml.in/yaml/v3` as a compatible fork with the same API, so T5's `yaml.Node` approach is unchanged. Only the import path differs.
- **Docker client:** `github.com/docker/docker` is still published as `v28.5.2+incompatible`. The Moby project now publishes the client as its own module, `github.com/moby/moby/client`, which is the one to use. It is still v0.x, so expect API changes between releases; M1 should pin it and isolate it behind `pkg/sandbox`.
- **go-github:** use the versioned import path `github.com/google/go-github/v93`. Majors are released often, so M1 should re-check the latest major when it adds the dependency.

## What each task adds

`go mod tidy` removes modules that nothing imports, so each task adds its own dependency in the change that first uses it.

- **T1:** `github.com/spf13/cobra`.
- **T2:** `github.com/santhosh-tekuri/jsonschema/v6` (and transitively `golang.org/x/text`).
- **T5:** `go.yaml.in/yaml/v3`.
- **T26:** `modernc.org/sqlite`.
- **T27:** `golang.org/x/term`.
- **T28:** `github.com/moby/moby/client` (and transitively `github.com/moby/moby/api`).
- **T33:** `github.com/google/go-github/v93`.

## Images and binaries M1 pins

These are not Go modules, but they are pinned the same way and re-checked when bumped. [sandbox.md](sandbox.md) says why each was chosen.

| What | Pinned value | Where |
| --- | --- | --- |
| Git helper image | `docker.io/alpine/git@sha256:9715cfe170c5ace9f686bf65e325bca30296b8ad7ba20a910e4db2df17a224d5` (git 2.56.1, Alpine 3.25.1) | `pkg/workspace` |
| Claude Code | 2.1.353, native binary, SHA-256 per platform from the release manifest | `pkg/harness/claudecode` |
| Integration-test image | `docker.io/library/busybox@sha256:5b0da975d434fb4475a57a353c505122dffbe8b066b7414a3a4391e20bc41028` (1.37) | `pkg/sandbox/docker` tests |
