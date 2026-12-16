# Factory fixtures

Test factory trees live here. Layout (filled in by each M0 task; see plan_m0.md T16):

- `valid/<name>/`: trees that must pass `fctl validate`.
- `invalid/<code>/`: one tree per diagnostic code, each with an `expected.txt` holding the `diag.WriteText` output for that tree. Apart from the fault under test, the tree is a valid factory, so only the target code fires once the full pipeline runs (T13). Tests regenerate `expected.txt` with `make update-golden`; review the diff by hand.
- `spec-examples/`: YAML from the spec's README and `docs/`, transcribed into trees.
- Per-kind schema message cases (one document plus a golden each, for every resource kind) live in `pkg/validate/testdata/schema/<kind>/`, because the corpus allows only one `invalid/<code>/` tree per code.
- `valid/kitchen-sink/`: the v1-valid tree that sets nearly every key fctl v1 accepts (T7 decodes it; T16 reuses it).
- `valid/invariants/`: the edge cases of T8's cross-file rules that must not fire (inherited single forge, null runner, empty `spawnableBy`, unnamed schedule next to a named one, a label score equal to `passingScore`, `Idempotency-Key`).
- `pkg/spec/testdata/decode/<name>/`: schema-valid trees that use features fctl v1 rejects (hooks, extends, network policies, non-Linux runners...). They exist only to test decoding and never run through `fctl validate`.
