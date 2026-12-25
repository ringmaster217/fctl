YAML examples from the Open Factory Spec's `README.md` and `docs/*.md`, transcribed into trees at warpdotdev/open-factory-spec commit b1eb020dfc8de1c475c6bfdc8d2a9b6274370785 (the commit vendored in `pkg/spec/schemas/0.2.0/UPSTREAM`). Tests treat each tree as a valid factory (no errors, only the warnings in its `extra-codes.txt`). The snippet files were copied from upstream by line range, not retyped; each tree's `README.md` names the upstream file, section and lines, and lists the scaffolding added so the tree is a complete factory. `TestSpecExampleSources` (`internal/corpus`) checks that every tree README and this index cite the commit in `UPSTREAM`, so refreshing the schemas with `scripts/sync-schemas.sh` fails it until the examples are re-checked against the new upstream docs.

| Upstream file | Section | Lines | Tree | Notes |
| --- | --- | --- | --- | --- |
| `README.md` | What is the Open Factory Spec? | 13-31 | none | Excluded: a directory-layout diagram, not YAML. |
| `README.md` | 2. Structuring the flow of work with Blueprints | 88-132 | `readme-blueprint` | |
| `docs/factory.md` | Example | 13-56 | `docs-factory` | Without the `hooks` block (lines 35-41). |
| `docs/workers.md` | Example | 13-29 | `docs-workers` | |
| `docs/workers.md` | Extend a Warp hosted worker | 43-50 | none | Excluded: `extends`. |
| `docs/blueprints.md` | Example | 14-59 | `docs-blueprints` | |
| `docs/blueprints.md` | Use Warp hosted shared factory components | 78-89 | none | Excluded: imported scope. |
| `docs/automations.md` | Example | 13-29 | `docs-automations` | Warns it will not fire. |
| `docs/runners.md` | Example | 13-26 | `docs-runners` | Also scaffolding in `docs-factory` and `docs-workers`. |
| `docs/webhooks.md` | Example | 13-19 | `docs-webhooks` | Warns it will not receive deliveries. |
| `docs/skills.md` | Example | 13-27 | `docs-skills` | fctl does not parse `SKILL.md`. |
| `docs/scorers.md` | Example | 13-39 | `docs-scorers` | |
| `docs/benchmarks.md` | Example, `suite.yaml` | 16-35 | `docs-benchmarks` | |
| `docs/benchmarks.md` | Example, `tasks/fix-webhook-idempotency.yaml` | 39-51 | `docs-benchmarks` | |

Excluded:

- `README.md` lines 13-31 is a directory-layout diagram, not a YAML document; `valid/tree-all-kinds` exercises the layout.
- `docs/workers.md` lines 43-50 is a worker with `extends: warp/core/task-worker@^1`, which fctl v1 rejects (`policy.worker-extends-unsupported`); nothing of it remains without `extends`.
- `docs/blueprints.md` lines 78-89 uses an imported scope (`extends: warp/core@^1`), which fctl v1 rejects (`policy.imported-scope-unsupported`).
- `docs/factory.md`'s example is transcribed without its `hooks` block (lines 35-41), which fctl v1 rejects (`policy.hooks-unsupported`).
- `SPEC.md` lines 49-54 (a placeholder showing the frontmatter shape) is out of scope: only the README and `docs/` are transcribed.
