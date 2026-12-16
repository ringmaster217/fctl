# The `x-fctl` extension

The Open Factory Spec lets core objects carry keys that start with `x-` and
leaves their meaning to each runtime. fctl reads its own settings from the
`x-fctl` key. Other tools ignore it, and fctl ignores every other `x-` key.

`fctl validate` checks these settings today. Delivery runs from M1 and the loop
limit applies from M2.

## Where it goes

| Place | Keys |
| --- | --- |
| Top of `factory.yaml` | `delivery.default`, `maxStageVisits` |
| Top of a worker's frontmatter (`worker.md`) | `delivery` |
| Any blueprint stage, at any depth (leaf or nested scope) | `delivery` |

`x-fctl` anywhere else is an error (`xfctl.misplaced`): on `workerDefaults`, the
`blueprint` object, `start`, gates, `harness`, automations, runners and so on.
fctl would ignore it, and a silently ignored delivery setting could push a pull
request you meant to keep local. To set a default for every worker, use
`delivery.default` on the factory.

Unknown keys under `x-fctl` are errors. `x-fctl: {}` and `delivery: {}` are
valid and mean "not set". `x-fctl:` with no value is `null`, which is a wrong
type; delete the key instead.

## Delivery modes

| Mode | What happens to the result |
| --- | --- |
| `report` | A written answer in the run record; changes are discarded |
| `local` | Commits are exported to the host as a patch or bundle |
| `draft-pr` | The branch is pushed and a draft pull request opened (the default) |
| `pr` | The branch is pushed and a pull request opened for review |
| `update-pr` | Commits are pushed to an existing pull request |

A task's mode resolves from most to least specific: the `fctl run --deliver
<mode>` flag, the blueprint stage, the worker, the factory default, then
`draft-pr`. Benchmarks always run as `report` or `local`.

`update-pr` needs a target pull request, which only a run can name
(`--deliver update-pr --pr <number>`), so it is rejected anywhere in the factory
(`xfctl.delivery-update-pr`). Mode names are lower case and exact.

## `maxStageVisits`

A whole number of at least 1; the default is 5. It is how many times **one
stage** may start within a single run before fctl stops the run, which guards
against runaway loops. There is no upper limit.

## Example

```yaml
# factory.yaml
x-fctl:
  delivery:
    default: draft-pr
  maxStageVisits: 8
blueprint:
  stages:
    triage:
      worker: foreman
      prompt: Triage the issue.
      to: end
      x-fctl: { delivery: report }
```

```markdown
---
workerRole: implement
x-fctl:
  delivery: local
---
You build.
```

On a worker or a stage, `delivery` is the mode itself. Only `factory.yaml`
nests it under `default`.

## Diagnostics

| Code | Meaning |
| --- | --- |
| `xfctl.unknown-key` | A key x-fctl does not define at that place |
| `xfctl.wrong-type` | A value of the wrong type, including `x-fctl: null` |
| `xfctl.invalid-value` | The right type but not allowed (`maxStageVisits` below 1) |
| `xfctl.delivery-unknown` | A delivery mode fctl does not know |
| `xfctl.delivery-update-pr` | `update-pr` set in the factory; it is only a run flag |
| `xfctl.misplaced` | `x-fctl` on an object fctl does not read it from |
