# How fctl resolves configuration

`fctl validate --explain` shows the effective configuration of every worker, automation and scorer, and for each value the file, line and cascade level it came from (output format: [validate.md](validate.md#explain)). This page lists the rules (SPEC §4 and `common.schema.json`) and the places where fctl had to choose a reading.

## The three cascades

Outermost first:

- **Worker:** factory.yaml top level (`networkPolicy`, `hooks`) -> `workerDefaults` -> `workers/<name>/worker.md`.
- **Automation:** the resolved worker -> `automations/<name>/automation.md`. Only automations that target a worker cascade; a `stage` automation declares no overrides and gets no configuration.
- **Scorer:** `scorerDefaults` -> `scorers/<slug>/scorer.md`. Nothing comes from `workerDefaults` (not `model`, `runner`, `secrets` or `mcpServers`), so a scorer's model can be unset.

An automation without `worker` targets the factory's only foreman. With no foreman or several, the target is left unresolved.

## What each value does

| Field | Omitted | `null` | Empty (`[]`, `{}`, `""`) | Set |
| --- | --- | --- | --- | --- |
| `model` | inherits | inherits | n/a | replaces (see below) |
| `harness.type` | inherits | inherits | n/a | replaces |
| `harness.model` | inherits | inherits | `""` is a value: the harness default | replaces |
| `harness.reasoningLevel` | inherits | clears | `""` clears | replaces |
| `harness.auth` | inherits | clears | n/a | replaces |
| `runner` | inherits | inherits | n/a | replaces |
| `networkPolicy` | inherits | inherits | `{}` is a value: deny all egress | replaces |
| `secrets`, `mcpServers`, `hooks` | inherits | n/a | `[]` or `{}` clears | replaces (no merging) |
| `requiredRepos` (automation) | n/a | n/a | n/a | added to the worker's |

"Inherits with nothing above it" leaves the value unset.

## Repositories

A worker prepares every repository in factory.yaml that is not `deferred`, plus every repository matched by a `requiredRepos` entry of the worker or of the automation. A reference without `codeForge` matches every forge; one with it matches that forge and repositories whose forge is unknown. Each repository records where it was declared and which entries required it.

## Skills

A worker sees `workers/<name>/skills/**` and `skills/**`. A skill's name is its directory name. A worker skill hides a factory skill of the same name, and within one scope the first path wins. Each hidden skill is listed on the one that hides it. An automation sees its worker's skills; scorers have none.

## fctl's reading of the spec

- `model: X` means the default harness running X and replaces the whole inherited harness selection: an inherited `reasoningLevel` or `auth` is cleared, and shown as cleared at the `model` key.
- A `harness` block merges field by field onto the inherited selection. An inherited `model: X` counts as `{type: <default harness>, model: X}`. Changing `harness.type` keeps the other inherited fields (fctl v1 has one harness type, so this cannot matter yet).
- `harness.model: ""` means the harness's own default model; `reasoningLevel: ""` clears.
- Workers inherit `networkPolicy` from factory.yaml's top level, and factory `hooks` are appended after the worker's hooks.
- `networkPolicy` is an allowlist. The spec says only that `{}` "denies all non-platform egress", so fctl reads a policy as: allowed = the harness's platform hosts ∪ `allowedHosts`, minus `deniedHosts`. A policy with only `deniedHosts` therefore allows the platform hosts and nothing else (warning `network.denied-without-allowed`), and denying a platform host is an error (`network.platform-host-denied`). "Platform hosts" are the hosts the effective harness needs to reach its model, declared by its adapter (Claude Code: `api.anthropic.com`). This reading fails closed; if the spec later says otherwise, the change can only widen what a policy allows. Details: [network.md](network.md).
- Scorers, automations and runners have no `networkPolicy` in the schema. A sandboxed judge gets the factory's top-level policy.
- Factory-level `secrets` (the registry of declared names) and `mcpServers` are not inherited by anything; `workerDefaults` is the factory-level cascade.
- Not resolved: `extends` bases, benchmark configuration overrides, and the `x-fctl` delivery settings.
