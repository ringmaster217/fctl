# trees/mixed

An invalid factory with one problem from each stage, plus a warning. It is not under
`testdata/factories/invalid/` because that directory holds one code per tree.
Nothing else may fire; `TestValidateMixedCodes` checks the exact set.

| File | Code |
| --- | --- |
| `factory.yaml` (`x-fctl.delivery.default`) | `xfctl.delivery-update-pr` |
| `workers/builder/worker.md` (`runner: linux-std`) | `runner.not-found` |
| `workers/reviewer/worker.md` (`workerRoel`) | `schema.unknown-key` |
| `workers/tester/worker.md` (unclosed front matter) | `parse.frontmatter-unclosed` |
| `runners/mac.yaml` | `policy.runner-os-unsupported` |
| `automations/review/automation.md` | `policy.automation-will-not-fire` (warning) |

The builder's `spawnableBy` and the automation's `worker` name files that failed, so
they must not add `worker.spawnable-unknown` or `automation.worker-not-found`.
