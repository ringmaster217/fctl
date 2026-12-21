# Factory fixtures

Test factory trees (plan_m0.md T16). The corpus root holds only this file and three groups, `valid/`, `invalid/` and `spec-examples/`; a group root holds only tree directories and an optional `README.md` (`TestCorpusLayout`). Every test that walks the corpus filters on directories.

- `valid/<name>/`: trees that must pass `fctl validate` (exit 0). They may emit only the warnings listed in their `extra-codes.txt`, and have no `expected.txt`.
- `invalid/<code>/`: one tree per registered diagnostic code (`TestCoverageGate`). The tree fires `<code>`; apart from the fault under test it is a valid factory. That means "fires this code", not "exits 1": for the seven warning codes (`tree.symlink-skipped`, `tree.unexpected-file`, `automation.schedule-name-duplicate`, `policy.automation-will-not-fire`, `policy.webhook-will-not-fire`, `xfctl.exit-code-unreachable`, `xfctl.exit-codes-incomplete`) `fctl validate` exits 0 and `fctl validate --strict` exits 1.
- `expected.txt` (in each invalid tree) is the full `validate.Run` output in `diag.WriteText` form. It is written only by `internal/corpus` `TestCorpusInvalid` (`make update-golden`; review the diff by hand). `cmd/fctl` `TestValidateInvalidCorpus` checks that `fctl validate` prints it and exits correctly. The per-domain corpus tests in `pkg/spec` and `pkg/validate` keep their stage-specific checks but do not write.
- Coverage gate: `internal/corpus` `TestCoverageGate` fails if a code in the `pkg/diag` registry has no `invalid/<code>/expected.txt` reporting it, or if an `invalid/` directory names no registered code. There is no exemption list: a code no factory tree can produce must not be registered. To add a code: register it in `pkg/diag/codes.go`, add the check, add `invalid/<code>/`, run `make update-golden`, and add `extra-codes.txt` only for codes the fault cannot avoid.
- `extra-codes.txt` (optional, at a tree's root): codes the tree emits besides its own, one per line; blank lines and `#` comment lines are ignored. In an `invalid/<code>/` tree they are codes the fault cannot avoid; in a `valid/` tree they are the warnings it emits. Tests (via `internal/corpus`) require every listed code to fire and nothing unlisted to fire, and the target code may not be listed. `tree.*`, `parse.*` and `schema.*` trees may not have one.
- `spec-examples/`: YAML from the spec's README and `docs/`, transcribed into trees at the commit in `pkg/spec/schemas/0.2.0/UPSTREAM`. See its `README.md` for the snippet index and what is excluded; `TestSpecExampleSources` ties the trees to that commit. Tests treat these like `valid/`.
- `invalid/tree.definition-missing`: a resource directory without its definition file is absent from the inventory, so references to it also report not-found (accepted in T13). That fixture therefore has no such reference.
- `valid/x-fctl`, `valid/scripts` and `invalid/xfctl.script-not-executable` depend on the executable bit (mode 100755 or 100644 in git): a checkout with `core.fileMode=false` may lose it and their tests fail.
- `invalid/tree.symlink-skipped` holds a real symlink: a checkout with `core.symlinks=false` (some Windows setups) turns it into a regular file and its test fails.

Resource types and their valid trees:

| Type | Dedicated tree | Also covered by |
| --- | --- | --- |
| factory (`factory.yaml`) | `valid/minimal` | `valid/kitchen-sink` sets nearly every key |
| blueprint | `valid/blueprint` | kitchen-sink, graph-labels, x-fctl |
| worker | `valid/workers` | kitchen-sink, explain, invariants |
| automation | `valid/automations` | kitchen-sink, invariants, explain |
| runner | `valid/runners` | kitchen-sink |
| webhook | `valid/webhooks` | kitchen-sink, invariants |
| scorer | `valid/scorers` | kitchen-sink, invariants, explain |
| benchmark suite and task | `valid/benchmarks` | kitchen-sink, invariants, tree-all-kinds |
| skill | `valid/skills` | explain (shadowing), tree-all-kinds |

- `valid/minimal/`: required keys only, the `model:` shorthand, no runner.
- `valid/workers/`: every worker role, shorthand versus sparse harness overrides, secret auth, `spawnableBy` forms, cleared values.
- `valid/automations/`: each dispatch target, per-run override and trigger provider; the enabled schedule automation warns.
- `valid/runners/`: minimal, arm64 with instance shape and registry credential, `setupCommands` with a null item.
- `valid/webhooks/`: each `authMode` and signature scheme; the enabled ones warn.
- `valid/scorers/`: worker, stage and task targets over a blueprint with a review loop.
- `valid/benchmarks/`: worker, stage and task suites, both `startingRepoRefs` forms.
- `valid/skills/`: factory and worker skills, shadowing, a script inside a skill.
- Per-kind schema message cases (one document plus a golden each, for every resource kind) live in `pkg/validate/testdata/schema/<kind>/`, because the corpus allows only one `invalid/<code>/` tree per code.
- `valid/kitchen-sink/`: the v1-valid tree that sets nearly every key fctl v1 accepts (T7 decodes it; T16 reuses it).
- `valid/invariants/`: the edge cases of T8's cross-file rules that must not fire (inherited single forge, null runner, empty `spawnableBy`, unnamed schedule next to a named one, a label score equal to `passingScore`, `Idempotency-Key`).
- `valid/blueprint/`: blueprint edge cases that must pass (prompt files outside `stages/` and with an inner `..`, self-loops, repeated targets, disconnected stages and scopes, two nesting levels, two scopes staffed by one worker).
- `valid/parallel/`: parallel scopes that must pass (T20): one writer beside read-only jobs, read-only nested sequential and parallel scopes as jobs, a gate on the parallel scope stage, a chain in a different order from the stages, an all-read-only parallel scope.
- `valid/scripts/`: scripts and exit-code routing that must pass (T21, T22): script gates and script stages in both forms, a human gate beside a script gate, a script gate on a nested-scope stage, every exitCode form.
- `valid/x-fctl/`: x-fctl at every place fctl reads it (factory, workers, leaf and nested-scope stages at two depths, gates, conditional edges), with every key including the parallel, script and exit-code keys (T18), next to an `x-acme` key that is ignored. `invalid/xfctl.*`: one tree per x-fctl code (T11); their `expected.txt` is the full check pipeline's output (Invariants + Policy + XFctl).
- `valid/explain/`: no diagnostics; shows what `validate --explain` prints that no other tree does (skill shadowing, model shorthand, a default-level automation target, cleared values, a deferred repository required by a worker and an automation, scorer defaults).
- `valid/graph-labels/`: no diagnostics; names, display names and conditions that stress `fctl graph`'s escaping and node IDs (quotes, `&`, `<>`, `#`, `%%`, `-->`, a backslash, a `1.` list marker, a block-scalar condition, a word longer than the wrap width, the names `End` and `subgraph`, Unicode, and two names with the same ID suffix).
- Graph goldens (T14): `pkg/blueprint/testdata/graph/<group>/<tree>.{mmd,dot}` for every tree with an inline blueprint, invalid ones included (they are what `fctl graph --force` prints); `cmd/fctl/testdata/graph/` holds the full-command goldens. A new blueprint tree fails until `make update-golden` creates its goldens.
- Full-command goldens of `fctl validate` live in `cmd/fctl/testdata/validate/`; the multi-stage invalid tree they use is `cmd/fctl/testdata/trees/mixed/` (outside this corpus because it has several codes).
- `pkg/spec/testdata/decode/<name>/`: schema-valid trees that use features fctl v1 rejects (hooks, extends, network policies, non-Linux runners...). They never run through `fctl validate`, but `TestPolicyDecodeTrees` runs `validate.Policy` on `spec-only` and `blueprint-extends`.
- `pkg/resolve/testdata/*.json`: `resolve.Resolve` JSON goldens for `valid/kitchen-sink`, `spec-examples/readme-blueprint` and `pkg/spec/testdata/decode/spec-only` (T12).
- `fctl init` goldens (T15) live in `cmd/fctl/testdata/init/`: `acme-widgets/` is the generated tree (validated with zero diagnostics by `TestInitGoldenTreeValidates`), the rest are command outputs.
