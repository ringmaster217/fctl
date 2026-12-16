# Factory fixtures

Test factory trees live here. Layout (filled in by each M0 task; see plan_m0.md T16):

- `valid/<name>/`: trees that must pass `fctl validate`.
- `invalid/<code>/`: one tree per diagnostic code, each with an `expected.txt` holding the `diag.WriteText` output for that tree. Apart from the fault under test, the tree is a valid factory, so only the target code fires once the full pipeline runs (T13). Tests regenerate `expected.txt` with `make update-golden`; review the diff by hand.
- `spec-examples/`: YAML from the spec's README and `docs/`, transcribed into trees.
- Per-kind schema message cases (one document plus a golden each, for every resource kind) live in `pkg/validate/testdata/schema/<kind>/`, because the corpus allows only one `invalid/<code>/` tree per code.
