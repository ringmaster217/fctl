# Dependencies

Checked Dec 15, 2026 with `go list -m -json <module>@latest`, licenses read from each module's `LICENSE` file, repository status from the GitHub API. Re-run this check when a milestone adds a dependency.

**Toolchain:** Go 1.27 (`go 1.27` in `go.mod`; 1.27.5 tested). Lint: golangci-lint v2.15.0, pinned in the Makefile and `.github/workflows/ci.yml`.

All licenses below are permissive (MIT, BSD-3-Clause or Apache-2.0). None needs legal review.

| Module | Version | Released | License | Added in | Notes |
| --- | --- | --- | --- | --- | --- |
| `github.com/spf13/cobra` | v1.10.2 | 2025-12-03 | Apache-2.0 | T1 (in `go.mod`) | Pulls in `spf13/pflag` and, on Windows, `inconshreveable/mousetrap`. |
| `go.yaml.in/yaml/v3` | v3.0.6 | 2026-10-13 | MIT | T5 | **Replaces `gopkg.in/yaml.v3`** (see below). |
| `github.com/santhosh-tekuri/jsonschema/v6` | v6.0.3 | 2026-06-28 | Apache-2.0 | T2 (in `go.mod`) | JSON Schema 2020-12. Pulls in `golang.org/x/text` v0.14.0 (BSD-3-Clause, transitive). |
| `github.com/moby/moby/client` | v0.6.4 | 2026-12-10 | Apache-2.0 | M1 | **Replaces `github.com/docker/docker/client`** (see below). |
| `github.com/google/go-github/v93` | v93.0.0 | 2026-10-15 | BSD-3-Clause | M1 | Import path carries the major version. plan.md's `github.com/google/go-github` has no version suffix, which would resolve to a stale v17. |
| `github.com/anthropics/anthropic-sdk-go` | v1.84.0 | 2026-10-20 | MIT | After v1 | Only needed for the API backend of `pkg/llm`. |
| `modernc.org/sqlite` | v1.64.0 | 2026-12-01 | BSD-3-Clause | M1 | Pure Go, no cgo. |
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
