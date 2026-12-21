# M0 Foundations: task plan

Dec 15, 2026 · Companion to [plan.md](plan.md)

## Goal

M0 turns `fctl` into a working validator. It loads a factory tree, checks it against the Open Factory Spec v0.2.0 and fctl's own v1 limits, prints what each worker will run with, draws the blueprint, and creates a new factory. M0 builds no sandboxes, harnesses, run store or model calls.

**Delivers:** the Go module, spec types, parser, schema validation, invariant validation, `fctl init`, `fctl validate [--explain]` and `fctl graph`.

**Done when:** `fctl validate` passes every valid fixture and reports the expected error for every invalid one (from plan.md). This plan adds three conditions that make that check meaningful:

- Every diagnostic code fctl can emit has at least one invalid fixture, and a test enforces it.
- The YAML examples in the spec's README and `docs/` load as valid fixtures.
- `fctl init` output passes `fctl validate`, and `fctl graph` output matches golden files for every blueprint fixture.

**Status (2026-12-16): M0 is complete.** The coverage gate (`internal/corpus` `TestCoverageGate`) passes with 79 registered codes and 79 invalid fixtures, every `valid/` (15) and `spec-examples/` (10) tree validates, `fctl init` output validates with no diagnostics, and graph goldens cover all 30 blueprint trees in both formats. Two manual checks from T14 are still pending: the GitHub Mermaid render check and the Graphviz syntax check (see T14's decisions for the steps). Record their date and result there when done.

**Addendum (2026-12-20, complete 2026-12-21): parallel scopes and deterministic gates.** M0 was extended with two `x-fctl` features: parallel scopes and script gates or stages with exit-code routing (tasks T17–T23 in the Addendum section below). The coverage gate passes with 94 registered codes (87 errors, 7 warnings) and 94 invalid fixtures; 17 `valid/` trees and 10 `spec-examples/` trees validate; graph goldens cover 47 blueprint trees in both formats. The T14 manual Mermaid and Graphviz checks now also cover the new shapes.

## What the spec repo tells us

These facts come from reading `warpdotdev/open-factory-spec` at commit `b1eb020dfc8de1c475c6bfdc8d2a9b6274370785` (Dec 14, 2026). They shape the tasks below.

- **Nine schemas, no `$id`.** The files are `factory`, `worker`, `automation`, `runner`, `webhook`, `scorer`, `benchmark-suite`, `benchmark-task` and `common`. None declares an `$id`. They reference each other with relative refs such as `common.schema.json#/$defs/...` (115 such refs). The compiler must register every file under one synthetic base URL so these refs resolve.
- **`harness.type` is a free string.** The schema lists examples (`oz`, `claude-code`, `codex`, `gemini`, `pi`) but no enum. Rejecting unknown types is fctl policy, not schema validation.
- **Extension keys are everywhere.** Core objects, including blueprint stages and `harness`, allow `^x-` keys, so `x-fctl` can sit on the factory, workers and stages without schema changes.
- **The spec is small.** SPEC.md is 218 lines, and §4–§5 hold every rule M0 has to implement. The license is MIT, so vendoring the schemas is fine.

## Decisions to confirm before starting

The plan follows each recommendation below unless someone objects at kickoff.

| Topic | Recommendation | Why |
| --- | --- | --- |
| Module path | `github.com/ringmaster217/fctl` (confirmed) | Matches the GitHub remote |
| `go` directive | `go 1.27` (confirmed) | Matches the local toolchain (1.27.5); supersedes plan.md's 1.23 assumption |
| Diagnostics package | Add `pkg/diag`, which plan.md's layout does not include | The parser, schema validator, invariant checks and policy checks all produce the same diagnostic type, and none of them should import the others for it |
| YAML library | `go.yaml.in/yaml/v3` instead of `gopkg.in/yaml.v3` (confirmed) | The original is archived. The fork has the same API; see `docs/dependencies.md` |
| Schema pin | Vendor the commit above and record it in `pkg/spec/schemas/UPSTREAM` | Refreshing the schemas becomes a deliberate diff |
| Name of the Claude Code harness | `claude-code`, matching the schema's example | M1's harness registry registers the adapter under this name |
| Warnings | Warnings exit 0. `--strict` makes them fail, for the factory repo's CI check | Automations and webhooks should warn that they won't fire, without failing validation |
| Symlinks | Never follow them. Report each one as a warning that names the path | The spec says SHOULD NOT follow. A warning is friendlier than an error |
| Files outside the layout | Ignore READMEs and other files at the root. Warn on unexpected files inside `workers/`, `runners/` and the other resource directories | Catches typos such as `runners/linux.yml` |

## Tasks

Sizes are in engineer-days. They are estimates made for this plan; plan.md does not size M0. The total is about 24 engineer-days, roughly 2½ weeks for two engineers working in parallel.

### T1. Bootstrap the repository (1 day)

**Depends on:** nothing

- Create `go.mod` for `github.com/ringmaster217/fctl` with `go 1.27` (the git repository already exists), and add the skeleton directories from plan.md (only those M0 needs: `cmd/fctl`, `pkg/spec`, `pkg/spec/schemas`, `pkg/diag`, `pkg/validate`, `pkg/resolve`, `pkg/blueprint`, `testdata/factories`).
- Add a Cobra root command with the global flags `--factory <dir>` and `--output text|json`. Factory discovery walks up from the working directory to the nearest `factory.yaml`.
- Set exit codes: 0 for valid, 1 for an invalid factory, 2 for usage or internal errors.
- Add a Makefile or task runner with `build`, `test` (`go test -race ./...`), `lint` (`go vet` plus golangci-lint) and `update-golden`, and a CI workflow that runs them.
- Check the current version and license of every library in plan.md's dependency table. Record the results in `docs/dependencies.md`. M0 only adds `cobra`, `go.yaml.in/yaml/v3` and `jsonschema/v6`.

**Done when:** `fctl --help` works, CI is green on an empty test suite, and the dependency check is recorded.

### T2. Vendor and compile the schemas (1 day)

**Depends on:** T1 · **Package:** `pkg/spec/schemas`

- Copy the nine schemas into `pkg/spec/schemas/` along with `UPSTREAM` (repo URL and commit) and the spec's MIT license notice.
- Add `scripts/sync-schemas.sh <commit>` to refresh them.
- Embed the schemas with `go:embed`. Register each file with `santhosh-tekuri/jsonschema/v6` under one base URL, such as `https://fctl.local/schemas/0.2.0/`, so that relative `common.schema.json#...` refs resolve.
- Expose `Load(version).Schema(kind) *jsonschema.Schema`, compiled once per version. `Kind` is defined in this package, not in T4's `ResourceKind`, so `pkg/spec` can import it without a cycle.
- Key the schema set by `schemaVersion`, so a future spec version adds a directory instead of replacing this one.

**Done when:** a test compiles all nine schemas and validates one minimal document against each.

### T3. Diagnostics (½ day)

**Depends on:** T1 · **Package:** `pkg/diag`

- `Diagnostic{Severity, Code, Pos{File, Line, Column, Pointer}, Message, Hint}`, where `Code` is a stable ID such as `blueprint.end-unreachable` or `policy.hooks-unsupported`. `File` is slash-separated and relative to the factory root; line and column are 1-based, 0 meaning unknown.
- A collector that records every problem instead of stopping at the first. It sorts by file, line, column, code, then message, so output is deterministic. It is safe for concurrent use.
- Text rendering (`path:line:col: error[code]: message`, followed by an optional hint) and JSON rendering (`{"diagnostics": [...]}`) for `--output json`.
- A central registry of codes in `pkg/diag/codes.go`, so T16 can check that every code has a fixture. Each code is declared once with a fixed severity, and the collector fills the severity in from the registry. Each task adds its codes there, in the same change as the check that emits them. The collector panics on an unregistered code.

**Done when:** rendering has golden tests in both formats.

### T4. Discover the tree (1 day)

**Depends on:** T3 · **Package:** `pkg/spec`

- Walk the tree from the factory root with `filepath.WalkDir`. Detect symlinks with `Lstat` and skip them with a warning.
- Map each path to a `ResourceKind` and its identity from SPEC §2:
  - path-derived names for workers, automations, runners and webhooks;
  - slugs for scorers, suites and benchmark tasks.
- Record skill directories (`skills/**/SKILL.md` and `workers/<name>/skills/**/SKILL.md`) and stage prompt files.
- Error if `factory.yaml` is missing. Warn on unexpected files inside resource directories, as decided above.
- Output: an inventory of `(kind, identity, path)` entries with no file contents read yet.
- Decisions made while building:
  - The walk uses `os.ReadDir` recursion rather than `filepath.WalkDir`, because the layout rules differ per directory.
  - Dot entries and `README*` files are ignored everywhere, and root entries outside the layout are ignored without a warning.
  - `stages/` is not checked for unexpected files, since a `{file}` prompt may point anywhere under the root (T9 checks references).
  - I/O errors are returned from `Discover` (exit 2) rather than reported as a diagnostic code.
  - Codes: `tree.factory-missing`, `tree.symlink-skipped`, `tree.unexpected-file`, `tree.definition-missing`.

**Done when:** fixtures cover every resource kind, a misnamed file (`runner.yml`), a symlink, and a worker directory without `worker.md`.

### T5. Parse files and keep positions (2 days)

**Depends on:** T4 · **Package:** `pkg/spec`

- Decode YAML files into a `yaml.Node` tree. Reject:
  - documents that are not a single mapping, and multi-document files;
  - duplicate keys. Confirm whether `yaml/v3` reports them when decoding into `yaml.Node`; if it does not, walk the node tree and check mappings directly.
- Split `worker.md`, `automation.md` and `scorer.md` frontmatter:
  - normalize CRLF and CR to LF first;
  - require an opening `---` on line 1 and a closing fence;
  - treat empty frontmatter as `{}`;
  - keep the body as raw text and remember the frontmatter's line offset so positions point into the original file.
- Convert each node tree to a JSON value for schema validation. The conversion has to:
  - keep explicit `null` distinct from a missing key;
  - keep YAML scalar types faithful, so `0.2.0` stays a string, while a bare `0.2` reaches the schema as a number and is reported;
  - build a JSON-pointer → (line, column) index so later diagnostics can point at source lines.

- Decisions made while building:
  - `yaml/v3` does not report duplicate keys when decoding into a `yaml.Node`; its check lives in the map decoder (`decode.go`). The converter walks every mapping itself and reports `parse.duplicate-key` at the second key, comparing key text so `a` and `"a"` collide.
  - A second YAML document is detected with a second `Decode` call, which also catches a trailing `---`.
  - Anchors, aliases, `<<` merge keys, custom tags, `!!binary`, non-scalar keys, `.inf` and `.nan` are rejected (`parse.unsupported-yaml`). This keeps alias expansion out of T7's decoder and every value expressible as JSON.
  - An empty, comment-only or bare `---` file is an empty mapping, so the schema reports the missing keys by name. A root that is a list, a scalar or an explicit `null` is `parse.not-mapping`.
  - Numbers reach the schema as `json.Number` holding the exact literal (hex and underscores normalized, no float64 rounding). Timestamps stay strings.
  - Every file is normalized first (BOM stripped, CRLF and CR to LF). Frontmatter nodes are shifted by one line in place, so `yaml.Node` positions are file lines for T7 as well as for the pointer index.
  - `Document.Pos` and `KeyPos` fall back to the nearest ancestor that exists, so a missing required key points at its parent.
  - `ParseAll` reads only kinds that have a schema, so `SKILL.md` and stage prompts are not parsed. A file with any parse diagnostic is left out of its result.
  - Codes: `parse.yaml-syntax`, `parse.not-mapping`, `parse.multiple-documents`, `parse.duplicate-key`, `parse.frontmatter-missing`, `parse.frontmatter-unclosed`, `parse.unsupported-yaml`.

**Done when:** table tests cover each fence error, CRLF input, duplicate keys at nested levels, null versus absent, and pointer-to-line lookups inside lists and nested maps.

### T6. Schema validation with readable errors (2 days)

**Depends on:** T2, T5 · **Package:** `pkg/validate`

- Read `schemaVersion` from `factory.yaml` before anything else. Any value other than `"0.2.0"` stops with one clear error naming the supported version.
- Validate every parsed document against the schema for its kind.
- Turn jsonschema's nested error tree into diagnostics. This is the hard part: `oneOf`, `allOf` and the `modelXorHarness*` helpers produce a tree of branch failures that is unreadable as-is. Rules:
  - report the deepest relevant error;
  - collapse a `oneOf` into "expected one of: …" when no branch comes close;
  - name the offending key for `additionalProperties`, with a typo suggestion when a known key is within edit distance 2.
- Attach file, line and pointer through the T5 index.

- Decisions made while building:
  - The version gate reads `schemaVersion` from the raw JSON value before any schema runs. A missing key is `schema.version-missing`; any other value that is not a supported version (wrong type, `0.2` parsed as a number, `"0.3.0"`) is `schema.version-unsupported`. Either one stops schema validation for the whole factory with exactly one diagnostic. If `factory.yaml` is missing or failed to parse, `Schemas` returns without a diagnostic because the earlier error already explains why.
  - `Schemas` returns only the documents that passed, in input order; T13 must hand only those to T7's decoder.
  - `schemas.Set` gained `Relative` and `Lookup` (`pkg/spec/schemas/index.go`) so an error's `SchemaURL` maps back to the subschema that holds the failing keyword. The error converter sits behind a small `schemaIndex` interface so T11 can reuse it for the `x-fctl` schema.
  - Error conversion flattens the wrapper kinds (`Schema`, `Group`, `$ref`, `allOf`) and reports leaf keyword failures. For `oneOf`/`anyOf` it ignores branches that fail only on the value's own type or constant, then keeps the branch that got deepest into the data (ties: fewer findings, then lower index). When every branch is a type mismatch the result is one "must be a string or a list, not the number 5" finding.
  - Branches that each `require` keys are read as "exactly one of" / "at least one of" groups and reported by key name (`workerDefaults needs exactly one of "model" or "harness"`, `cannot set both "workers" and "stages"`). This covers `modelXorHarness*`, `mcpServerEntry`, scorer and suite targets, leaf-versus-scope stages and harness overrides. A forbidden key inside a chosen branch says which keys it conflicts with.
  - A typo suggestion uses optimal-string-alignment distance (adjacent swap counts as one edit): at most 2 edits, at most 1 for keys of 4 runes or fewer. Keys already present are never suggested. A single suggested key is removed from any missing-key report on the same object, so `workerDefault:` yields only `unknown key ... did you mean "workerDefaults"?`.
  - Conditional rules (`if`/`then`/`else`, `not`) leave no trace in the error tree except the schema location. `pkg/validate/schemahints.go` maps those locations (longest segment prefix wins, never a bare schema root) to a sentence that says why the rule exists; `TestSchemaHintKeysExist` fails if a schema refresh moves a key.
  - jsonschema/v6 stores its live scratch slice as the `InstanceLocation` of `propertyNames` errors, so the tokens are overwritten by later siblings (only the length is right). The converter rebuilds the location by searching the document below the parent error's location for objects that hold the key and fail the rule (re-validating the key against the `propertyNames` schema). This was not in the plan.
  - Within one location the lowest-ranked value failure wins (type, const, enum, minLength, pattern, bounds), so `name: ""` reports "must not be empty" once instead of also failing the non-blank pattern; when two type failures tie, the one allowing fewer types wins. Output order comes from the collector, and every tie-break is deterministic because the library walks maps in random order (`TestCheckDocumentDeterministic`).
  - No new module dependency: messages are written here instead of calling `LocalizedString`, which would have pulled in `golang.org/x/text/message`.
  - Per-kind message cases live in `pkg/validate/testdata/schema/<kind>/` (one document plus a golden each) because the corpus allows only one `invalid/<code>/` tree per code. `valid/tree-all-kinds` was made schema-valid (scorer labels and target, suite worker, task prompt and successCriteria).
  - A minimal `fctl validate` (discover, parse, schema; text or JSON; exit 1 on errors) landed for Checkpoint A. T13 adds the summary line, `--strict`, `--explain` and the later stages.
  - For T8, the schema already enforces these through conditionals, so T8 must not check them twice: an automation with `stage` cannot set `worker`, `model`, `harness`, `runner`, `secrets`, `mcpServers` or `requiredRepos`; a `schedule`/`cron_fired` trigger needs `schedule.cron` and only that trigger takes a `schedule`; webhook `signatureScheme` goes with `authMode: signature` and only with it; runner `platform.linux`/`mac` blocks match `platform.os` (Linux is the default and needs `dockerImage`); a scorer or suite has exactly one of its three targets; scorer `labels` needs at least 2 entries and `passingScore`/`score` lie in [0, 1]; `uniqueItems` lists (`repositories`, `codeForges`, `spawnableBy`, scorer `workers`/`stages`, suite `tasks`); stage names may not be `start`, `end`, `foreman` or contain `/`; harness auth `secretName` rules; `model` and `harness` exclusive on workers, automations and workerDefaults.
  - Codes: `schema.version-missing`, `schema.version-unsupported`, `schema.unknown-key`, `schema.missing-key`, `schema.conflicting-keys`, `schema.wrong-type`, `schema.invalid-value`.

**Done when:** a golden test exists for at least one invalid fixture per schema, and a reviewer agrees each message says what to fix without needing to read the schema.

**Checkpoint A:** `fctl validate` performs schema validation end to end. This is usable on a real factory repo before any later task lands.

### T7. Spec types and the `Factory` value (2 days)

**Depends on:** T5 (can start alongside T6) · **Package:** `pkg/spec`

- Define Go types for every resource. Decode them from the `yaml.Node` tree only after the document passes schema validation, so decoding never needs its own error handling for shape problems.
- Define `Field[T]` with three states (absent, null, set) for every overridable field: `model`, `runner`, `networkPolicy`, `harness.*`, `secrets`, `mcpServers`, `requiredRepos` and `hooks`.
- Model the union types explicitly:
  - prompt: inline text or `{file}`;
  - edges: a single target or an ordered conditional list;
  - stage: leaf, inline nested scope, or imported scope;
  - harness: default or override.
- Keep `x-*` keys as raw maps on each object for T11.
- Assemble one immutable `Factory` value that holds all resources, the inventory from T4, and source positions. Every later step reads only this value.

- Decisions made while building:
  - Every schema key is a `Field[T]` (absent, null or set, with key and value positions and the JSON pointer), not only the overridable ones, so null is never lost and every value has a position. Scalar list items are Fields too (`runner.setupCommands` items may be null). T12's provenance is `Field.Pos()`.
  - Decoding is hand-written over `yaml.Node`: one decoder per schema object, keys in schema order. Each object decoder ends with `done()`, which fails on any key nothing took, so a decoder typo or a schema refresh fails loudly (`TestDecodeFixturesCoverSchemaProperties` also checks every schema property is written by some fixture). Decoding has no diagnostics: `Assemble` only takes documents that passed `validate.Schemas`, and any mismatch is an internal error (exit 2). T7 adds no codes.
  - The generic map entry is `MapEntry[V]`, not `Entry[V]`, because `Entry` is already the T4 inventory type. There is no `Stages` alias: `type Stages = Map[*Stage]` where `Stage` has a `Field[Stages]` makes Go 1.27 panic with an incomplete-alias internal compiler error (go.dev/issue/78296), so the field type is written `Field[Map[*Stage]]`.
  - Free-form values (trigger `filter`, `x-*` values) are kept as T5's JSON value, built by the same converter, so they are byte-for-byte what the schema saw.
  - `x-*` keys are kept (as `Ext`) only on objects whose schema allows `^x-`. Keys of data maps (`mcpServers`, `stages`, `gates`, import maps, `env`, `headers`, `filter`) are never extensions, so a server named `x-internal` is a server. The `{text: ...}` prompt param and the gate override have no `Ext`.
  - Mappings keep document order (`Map[V]`), because stage and gate order is meaningful.
  - Unions carry explicit kinds: `Prompt` (inline/file), `Edges` (single/conditional), `Stage` (import, leaf, scope, decided in that order), `PromptParam` (string/text), `RepoPin` (shorthand parsed into host/owner/repo/ref, or object), `Harness.Role` (default/override/variant), and `TargetKind` for scorers and suites.
  - Integers go through `big.Rat` because JSON Schema accepts `4.0` as an integer and T5 turns `0x10` into `16`; values beyond int64 saturate. Floats accept underflow (`1e-400` is 0).
  - `Factory` keeps the parsed documents so `Factory.Pos(file, pointer)` works for any pointer (T11 maps `x-fctl` errors with it). `Exists` answers from the inventory so a resource that failed schema validation is not also reported missing; `Complete(kind)` tells counting checks (one foreman) to skip; `Missing()` lists what failed. `Assemble(inv, nil)` gives an empty Factory with everything missing.
  - `fctl validate` now calls `Assemble` after schema validation, so decoder bugs show up before T13.
  - Decode-only fixtures live in `pkg/spec/testdata/decode/` (schema-valid but rejected by fctl v1 policy); `valid/kitchen-sink` is the v1-valid tree that sets nearly every key. All hand-written fixtures were schema-valid as planned. `TestAssembleRoundTrip` re-encodes every decoded resource through the `key` struct tags and compares with the document's JSON value; `TestAssemblePositions` checks every Field, object and map key position against the T5 index.
  - Tests that call `validate.Schemas` are in `package spec_test` (`pkg/validate` imports `pkg/spec`).

**Done when:** each valid fixture round-trips into a `Factory`, and tests show `Field[T]` keeps absent, null and set apart for every overridable field.

### T8. Cross-file invariants for resources (2 days)

**Depends on:** T7 · **Package:** `pkg/validate`

Implement one check function per rule, each emitting its own code. Blueprint rules are in T9.

- **Factory (§5.1).**
  - With more than one entry in `codeForges`, every repository declares `codeForge`.
  - Every `requiredRepos` entry on a worker or automation matches a declared repository, with `codeForge` when `owner/name` is ambiguous.
- **Workers (§5.2).**
  - At least one worker and exactly one foreman.
  - `spawnableBy` names exist, and `spawnableBy` is absent when a blueprint exists.
  - `runner` references point to an existing runner file.
- **Automations (§5.4).**
  - At least one trigger.
  - `worker` and `stage` are mutually exclusive; `stage` requires a blueprint, names an existing stage, and comes with no per-run overrides.
  - Schedule triggers have `schedule.cron`, at most one schedule omits its name, and non-schedule triggers have no `schedule`.
  - Check whatever of these the schema doesn't already enforce, and record which rules the schema covers so none is checked twice.
- **Runners (§5.5).** OS-specific platform blocks match `platform.os`, with `linux` as the default.
- **Webhooks (§5.6).**
  - `signatureScheme` appears only with `authMode: signature`.
  - `deliveryIdHeader` is a valid header name and not a credential header.
- **Scorers (§5.7).**
  - The rubric body is non-empty.
  - Exactly one target type, and its targets exist.
  - Names are unique.
  - Labels have at least 2 entries, unique values, and scores on both sides of `passingScore`.
- **Benchmarks (§5.8).**
  - Exactly one target, and it exists.
  - Suite names are unique.
  - The `tasks` list and the task files match exactly once each.
  - Configuration names are unique and their workers exist.
  - SHAs are 40 hex characters.

- Decisions made while building:
  - The schema already enforces, so T8 does not check: everything in T6's list, plus at least one trigger (`minItems`), 40-hex task SHAs in both forms, `samplingRate` bounds and webhook `secretName`. Spot-checked against the pinned schemas.
  - T8 checks, one function and one code each (`pkg/validate/invariants*.go`, registered in `invariants`): codeForges >1 implies repo codeForge (`repo.forge-missing`); requiredRepos and hook repositories match a declared repository (`repo.not-declared`) and name codeForge when owner/name sits on several forges (`repo.ambiguous`; a repository whose forge is unknown matches any forge); `worker.none`, `worker.foreman-missing`, `worker.foreman-duplicate`; `worker.spawnable-unknown`, `worker.spawnable-with-blueprint`; `runner.not-found`; `automation.worker-not-found`, `automation.no-blueprint`, `automation.stage-not-found`, `automation.schedule-name-missing`, `automation.schedule-name-duplicate` (warning); `webhook.delivery-header-invalid`, `webhook.delivery-header-credential`; `scorer.rubric-empty`, `scorer.name-duplicate`, `scorer.worker-not-found`, `scorer.no-blueprint`, `scorer.stage-not-found`, `scorer.label-duplicate`, `scorer.labels-one-sided`; `benchmark.suite-name-duplicate`, `benchmark.worker-not-found`, `benchmark.no-blueprint`, `benchmark.stage-not-found`, `benchmark.task-file-missing`, `benchmark.task-unlisted`, `benchmark.configuration-name-duplicate`, `benchmark.configuration-worker-not-found` (31 codes).
  - Beyond the literal §5 text: runner references are checked at every level (the schema's runnerRef says it names runners/<name>.yaml); an automation's `worker` must exist; hook `repository` follows §4's matching rule; schedule names must be unique (a warning, since the schema only calls the name the schedule's identity); a blank schedule name counts as omitted.
  - Skipping: checks marked needsManifest do not run when factory.yaml did not decode. Existence uses `Factory.Exists` (inventory). `worker.foreman-missing` needs `Complete(KindWorker)` and no `extends` worker; duplicate foremen are always reported. Task files are matched against the inventory. A blueprint with `extends` or imported scopes skips stage-existence checks. With no blueprint only `*.no-blueprint` fires.
  - Stage lookup lives in a minimal `pkg/blueprint.Graph` (`New`, `StageByName`, `Stages`, `HasImports`); T9 extends this type rather than adding another.
  - Credential headers are a fixed list (Authorization, Proxy-Authorization, Cookie, Set-Cookie, X-Api-Key, X-Auth-Token), compared case-insensitively. No substring heuristics, so `Idempotency-Key` passes.
  - Names are compared exactly, including repository owners.
  - Not spec MUSTs, so not checked: repository forge missing from codeForges, worker secrets not listed in factory secrets, self-listing in spawnableBy.
  - Fixture caveat for T10/T13/T16: `invalid/repo.forge-missing` and `invalid/repo.ambiguous` need a second forge, so T10's codeForge policy will also fire there, and the automation.* and webhook.* fixtures will gain T10's "will not fire in v1" warning. The full-pipeline corpus runner must allow those extra policy codes for these dirs.
  - `valid/invariants` holds the edge cases that must pass. `TestInvariantsInvalidCorpus` also asserts that no tree/parse/schema fixture gains an invariant diagnostic.
  - T16's spec-example transcriptions of `docs/factory.md` and `docs/workers.md` reference `runner: linux-standard`, so they must add `runners/linux-standard.yaml` or `runner.not-found` fires.
  - `fctl validate` now runs `validate.Invariants` after `Assemble`; warnings (the schedule-name duplicate) print but keep exit 0.

**Done when:** each rule has a passing fixture and at least one invalid fixture, and the output lists every violation in a tree at once.

### T9. Blueprint graph model and static checks (2 days)

**Depends on:** T7 · **Package:** `pkg/blueprint`

Build the graph model that `fctl graph` (T14) and M2's state machine will both use, then run §5.3 checks on it.

- Scopes, stages, edges (in order) and gates, with each stage's parent scope and effective worker.
- Root scope worker is the foreman.
- Stage names are globally unique, non-empty, contain no `/`, and are not `start`, `end` or `foreman`.
- `start.to` targets sibling stages and never `end`. Stage `to` targets siblings or `end`.
- `end` is reachable from `start` in every scope. Disconnected stages are allowed.
- Worker containment is acyclic, and the root foreman is not staffed inside a nested scope.
- Leaf `{file}` prompts point to an existing file inside the factory root. Reject absolute paths and paths that use `..` to leave the root.
- Extend T8's `blueprint.Graph` (it already has `New`, `StageByName`, `Stages`, `HasImports`) with scopes, edges, gates, effective workers and `IsInline(stage)`; keep those methods and `*spec.Stage` as the stage handle.
- Imported scopes and blueprint `extends` are parsed but left to T10 to reject. The model must not crash on them.

- Decisions made while building:
  - The model is in `pkg/blueprint` (`graph.go`, `containment.go`, `promptfile.go`, `workerref.go`); the twelve checks are in `pkg/validate/invariants_blueprint.go`, registered in T8's `invariants` table, because `pkg/validate` imports `pkg/blueprint` and owns the suggestion helpers. `fctl validate` needed no change.
  - `Graph` gained `IsExtends`, `Root`, `Scopes`, `Parent`, `NestedScope`, `Edges`, `Worker`, `IsInline`, `Gates` and `ContainmentViolations`; `Scope` has `IsRoot`, `ScopeStage`, `Name`, `Path`, `Parent`, `Depth`, `Worker`, `Start`, `StartEdges`, `Stages`, `Child`, `Reachable` and `ReachesEnd`; `Edge` carries its scope, origin (nil for start), index in evaluation order, `Target`/`When` fields with positions, and the resolved sibling (`To`). Edges resolve only against siblings, after all scopes are built.
  - `blueprint.extends`: `Root()` is nil and `Scopes()` is empty. Imported-scope stages have no nested scope and an unknown worker (`Worker` reports false, `IsInline` is false); their own `to` is an ordinary edge. Neither crashes or produces T9 diagnostics; T10 rejects them.
  - The schema already enforces, so T9 does not check: stage names non-empty, without `/`, not blank, not `start`/`end`/`foreman`; per-scope uniqueness (YAML duplicate key); leaf/scope/import shapes; required `worker`, `to`, `start.to`; edge and gate shapes.
  - Worker containment is an ancestor check, not a cycle search over the whole worker graph: SPEC §5.3 ("a worker cannot directly or indirectly contain a scope staffed by itself") is about nesting chains. A nested scope is invalid when its worker equals the worker of any enclosing nested scope, at any depth; it is reported once per offending scope at its `worker` key, naming the nearest such ancestor by path (`build/review`). The same two workers nested in opposite orders in separate branches is valid. The code keeps the name `blueprint.containment-cycle`. Scopes staffed by the root worker are left to `blueprint.foreman-nested`, which covers any nested scope staffed by the root worker and any stage the root worker runs inside a nested scope, so one mistake never gives both codes.
  - `end` reachability ignores `start` edges to `end` and is skipped for a scope with an invalid edge, so one typo gives one diagnostic.
  - Beyond the literal §5.3 text: blueprint and stage `worker` must name an existing worker (`blueprint.worker-not-found`), skipping shared worker references (`blueprint.IsSharedWorkerRef`). The root-foreman check skips a root worker that extends a shared worker without a local `workerRole`.
  - `{file}` prompts are checked on disk, because they may live anywhere under the root: absolute (leading `/`, `\` or a drive letter), escaping (`path.Clean` result starts with `..`), then existence by `os.Lstat` on each component, so a symlink anywhere on the path counts as missing (never followed). An inner `..` that stays inside the root is fine. Existence is case-sensitive only on case-sensitive filesystems. M1/M2 should read prompt files through `CleanPromptPath` and `StatPromptFile` so run time and validation agree.
  - Codes: `blueprint.root-not-foreman`, `blueprint.worker-not-found`, `blueprint.stage-name-duplicate`, `blueprint.prompt-path-absolute`, `blueprint.prompt-path-escapes`, `blueprint.prompt-file-missing`, `blueprint.foreman-nested`, `blueprint.containment-cycle`, `blueprint.start-to-end`, `blueprint.edge-not-sibling`, `blueprint.edge-target-unknown`, `blueprint.end-unreachable` (12; 43 invariant codes in total).
  - For T10: also reject shared worker references in blueprint `worker` values (`blueprint.IsSharedWorkerRef`); T9 skips them. Imported scopes and blueprint `extends` are visible as `Graph.HasImports()`/`IsExtends()` and `spec.StageImport`.
  - For T14: render from `Scopes()` (label each with `Worker()`), `IsInline` (inline vs child run), `Edges`/`StartEdges` (number conditional edges by `Index`, label with `When`) and `Gates`. Under `--force` stage names may repeat across scopes, so node IDs must include the scope path (`Scope.Path()`). Unresolved edges (`To == nil`, not end) need a placeholder node or must be skipped.
  - For T16: `spec-examples/` now holds `readme-blueprint` (README.md section 2) and `docs-blueprints` (docs/blueprints.md "Example"); each tree's README.md records the source. The valid-corpus tests walk `spec-examples/` too. `valid/blueprint` holds the edge cases that must pass.
  - `TestInvariantsAutomations`' nested-stage case staffed a nested scope with the foreman, which is now invalid; it uses `builder`.

**Done when:** an invalid fixture exists for each rule, and the README's triage → spec → implement → handoff blueprint loads as valid.

### T10. fctl v1 support policy (1 day)

**Depends on:** T7, T9 · **Package:** `pkg/validate` (a separate `Policy` set)

Keep these checks apart from the spec invariants. They describe what this runtime supports, not what the spec allows, and the hosted service may relax them later. Every message says the feature is valid spec but unsupported in fctl v1.

- **Errors:**
  - any `hooks` declaration;
  - worker `extends`, blueprint `extends` and imported scopes;
  - non-Linux runners and `computerUse`;
  - any `networkPolicy`, including `{}`;
  - a `harness.type` outside the known set (`claude-code` in v1). Keep this set in one place so M1's harness registry replaces it;
  - a `codeForge` or `codeForges` entry other than `github`.
- **Warnings:** automations and webhooks are valid but will not fire in v1.

- Decisions made while building:
  - `validate.Policy` (`pkg/validate/policy.go`, checks in `policy_checks.go`) is its own table next to `invariants` and reuses `checkEnv`. `fctl validate` runs it after `Invariants`.
  - Codes (12): errors `policy.hooks-unsupported`, `policy.worker-extends-unsupported`, `policy.shared-worker-ref-unsupported`, `policy.blueprint-extends-unsupported`, `policy.imported-scope-unsupported`, `policy.runner-os-unsupported`, `policy.computer-use-unsupported`, `policy.network-policy-unsupported`, `policy.harness-unsupported`, `policy.code-forge-unsupported`; warnings `policy.automation-will-not-fire`, `policy.webhook-will-not-fire`. One code per feature, at every level it appears.
  - The deferred-feature note is plan.md's Scope table; `docs/v1-support.md` is its user-facing version and plan.md links to it. Every policy hint ends with `see fctl docs/v1-support.md#<section>` (`validate.PolicyNote`), and `TestPolicyNoteSections` checks the sections exist. The page claims only what the table says; where the table names no milestone it says so. Messages say "valid Open Factory Spec but not supported by fctl v1" (warnings: "but will not fire / receive deliveries in fctl v1").
  - The known-harness set lives in `pkg/harness` (`ClaudeCode`, `Default`, `Known`, `KnownTypes`); M1's registry replaces its body. T12 should use `harness.Default` for `model: X`, T15 `harness.ClaudeCode`.
  - Not reported: `hooks: []`, `networkPolicy: null`, `computerUse: false`, disabled automations and webhooks. `networkPolicy: {}` is reported (deny-all). Repository references (`requiredRepos`, hook `repository`) with a non-github forge are not reported: they match a declared repository, which is, or fire `repo.not-declared`. Shared-component sub-keys are covered by their `extends`. Benchmark `startingRepoRefs` count as forges (object `codeForge` must be `github`, shorthand host `github.com`, case-insensitive), following the table's "one repository on GitHub".
  - Shared worker references can only appear in blueprint `worker` values (root and stages); T9 skips them and policy reports them. Shared worker refs and imported scopes are rejected because the table rejects `extends` on shared components and blueprint `extends`.
  - Corpus: `extra-codes.txt` (read by `internal/corpus`) lists codes a tree emits besides its own. The five automation.* and two webhook.* fixtures list the will-not-fire warning; `repo.forge-missing` and `repo.ambiguous` list `policy.code-forge-unsupported`; `valid/kitchen-sink`, `tree-all-kinds` and `invariants` list both warnings. Those 9 `expected.txt` files now hold Invariants + Policy output. `tree.*`/`parse.*`/`schema.*` trees may not have the file.
  - `TestInvariantsInvalidCorpus` and `TestPolicyInvalidCorpus` run `pipelineChecks` (Invariants + Policy; T11 adds its checks there). `TestValidateValidCorpus` now reads JSON output and allows only the warnings listed in `extra-codes.txt`.
  - For T13/T16: the full-pipeline golden runner must use `internal/corpus` (`ExtraCodes`, `Check`) and add T11's checks to the same pipeline. Spec-example transcriptions with automations or webhooks need an `extra-codes.txt` with the warnings; `docs/factory.md`'s `hooks` and `docs/workers.md`'s `extends` snippets are policy errors, so leave those keys out of the transcription and say so in the tree's README.md.

**Done when:** each policy code has a fixture, and every policy message points to the plan's deferred-feature note.

### T11. The `x-fctl` extension (1 day)

**Depends on:** T7 · **Packages:** `pkg/spec`, `pkg/validate`

- Write a small JSON schema for `x-fctl`, embedded next to the vendored schemas but kept separate from them:
  - `delivery.default` on the factory;
  - `delivery` on workers and blueprint stages;
  - `maxStageVisits` (default 5) on the factory.
- Validate it wherever it appears. Unknown keys under `x-fctl` are errors. Other `x-*` keys are left alone.
- Reject unknown delivery modes. Reject `update-pr` anywhere in the factory, because it is only valid as a run flag.
- Expose typed accessors for M1 and M2. M0 doesn't resolve delivery modes.

**Done when:** fixtures cover a valid `x-fctl` at each level, an unknown mode, `update-pr` in the factory, and a typo'd key.

- Decisions made while building:
  - The schema is `pkg/spec/schemas/x-fctl/x-fctl.schema.json`, hand-written and fctl-owned, with its own embed, compiler and `schemas.XFctlSet` (`LoadXFctl`), so `Versions()`, `UPSTREAM` checksums and `sync-schemas.sh` never see it. `Set` and `XFctlSet` share an extracted `locIndex` (`Relative`, `Lookup`). One `$defs` entry per place (`factory`, `worker`, `stage`), each `additionalProperties: false`.
  - Keys: factory `delivery: {default: <mode>}` and `maxStageVisits` (integer >= 1, no upper limit, default 5, meaning starts of one stage per run); worker and stage `delivery: <mode>`. `x-fctl: {}` and `delivery: {}` are valid; `x-fctl: null` is a wrong type.
  - The delivery-mode list lives only in `pkg/spec/xfctl.go` (`DeliveryMode`, `DeliveryModes`, `ConfigurableDeliveryModes`, `ParseDeliveryMode`, `DefaultDeliveryMode`). The schema types a mode as a plain string; Go checks it, so `update-pr` gets its own code and nothing is reported twice. `TestXFctlSchemaConstants` ties the schema's maxStageVisits `default` and `minimum` to `spec.MaxStageVisits*` and checks there is no `maximum`.
  - x-fctl is read at the top of factory.yaml, the top of a worker's frontmatter, and every blueprint stage at any depth (leaf, nested scope, imported scope). Anywhere else (workerDefaults, the blueprint root, start, gates, harness, automations, runners...) is `xfctl.misplaced`, because a silently ignored delivery mode could push a PR. Other x-* keys are left alone, including near-misses such as `x-fclt` (no misspelling warning).
  - `validate.XFctl(f, c) error` runs after Policy, on the Factory: it walks `Factory.ExtensionKeys()` (new: every x-* key the decoder took, so data maps are never mistaken for extensions) and maps places by object pointer. Each block's error tree is rebased onto the document pointer and run through T6's converter, then `schema.*` codes map to `xfctl.*` and several hints are replaced. The schema bans required/oneOf/anyOf/allOf/if/not/propertyNames/enum (`TestXFctlSchemaShape`) so the mapping stays complete and jsonschema's propertyNames location bug cannot occur.
  - Accessors for M1/M2: `Factory.XFctl()`, `WorkerXFctl(w)`, `StageXFctl(s)`, with `Field` values and positions; invalid values read as absent. They do not resolve the run -> stage -> worker -> factory cascade. `Factory.Document(file)` was added for the converter.
  - Codes (6, all errors): `xfctl.unknown-key`, `xfctl.wrong-type`, `xfctl.invalid-value`, `xfctl.delivery-unknown`, `xfctl.delivery-update-pr`, `xfctl.misplaced`. The domain is `xfctl` because the code pattern forbids `-` in a domain.
  - User reference: `docs/x-fctl.md`; plan.md links to it.
  - For T13/T16: the full pipeline is Invariants, Policy, XFctl (`pipelineChecks` already is, and `fctl validate` calls it). `valid/x-fctl` holds every valid placement.
  - For T15: write `x-fctl: {delivery: {default: <spec.DefaultDeliveryMode>}}` from the constant, not a literal.
  - For M1: `pkg/deliver` imports `spec.DeliveryMode`; the `--deliver` flag must reject unknown modes with `spec.ParseDeliveryMode` and require `--pr` for `update-pr`. For M2: the loop guard is `f.XFctl().StageVisitLimit()`, counted per stage per run.

### T12. Resolution with provenance (3 days)

**Depends on:** T7, T8 · **Package:** `pkg/resolve`

- Resolve the worker cascade `workerDefaults` → worker, and the automation cascade on top of that, which only applies to automations that target a worker.
- Resolve the scorer cascade `scorerDefaults` → scorer, which does not inherit `model` from `workerDefaults`.
- Apply the §4 rules:
  - an absent field inherits;
  - `null` inherits on `model`, `runner`, `networkPolicy` and `harness.type`;
  - `null` clears `harness.reasoningLevel` and `harness.auth`;
  - lists and maps replace rather than merge, and `[]` or `{}` clears;
  - automation `requiredRepos` add to the worker's;
  - `model` and `harness` exclude each other, and `model: X` means the default harness (`claude-code`) running X.
- Work out each worker's repository set: eager repositories, plus `requiredRepos` from the worker and automation, with deferred repositories excluded unless listed.
- Resolve skill precedence: worker skills shadow factory skills on a name collision. Record what each shadowed.
- Record provenance for every effective value: the file, line and cascade level it came from.

- Decisions made while building:
  - `resolve.Resolve(f) *Resolution` takes a Factory and returns plain data: no diagnostics, no I/O, no error. It is only meaningful on a factory without error diagnostics (T13 gates `--explain` on that) but never panics on any assembled Factory (`TestResolveInvalidCorpusNoPanic`, `TestResolveBrokenTrees`). T12 adds no codes and no corpus trees.
  - Every effective value is a `Value[T]{State, Value, Source}` with three states (unset, set, cleared). `Source` is the cascade level plus `Field.KeyPos()` (file, line, column of the key; the pointer of the value) and a `Shorthand` flag for values implied by `model: <id>`. Skills carry a file-only Source.
  - Rules beyond the literal §4 list, from `common.schema.json`: `harness.model: null` inherits; `harness.model: ""` is a value (the harness default); `reasoningLevel: ""` clears like null. `networkPolicy: {}` is a deny-all value, never a clear. The schema only accepts `harness.model: null` in an override that also sets another harness key (harnessOverride's `anyOf`), so row W09 pairs it with `reasoningLevel`.
  - fctl's readings of ambiguous cases (also in `docs/resolution.md`): `model: X` replaces the whole inherited harness selection (default harness `harness.Default` running X; an inherited reasoningLevel or auth becomes cleared, sourced at the `model` key), following §5.2's "Setting model replaces the base's harness". A `harness` block merges field by field onto the inherited selection, an inherited `model: X` counting as `{type: harness.Default, model: X}`; a type change keeps the other inherited fields (§5.2's discard rule is for `extends` only, and v1 has one harness type).
  - Cascade parents: workers inherit `networkPolicy` from factory.yaml's top level (workerDefaults has no such key); factory `hooks` are appended after the worker's effective list (`EffectiveHooks`); factory `secrets` (a registry) and `mcpServers` are not inherited by anything. The mcpServers reading is the one to revisit if upstream clarifies (one line in `resolveWorker`). Automations inherit networkPolicy and hooks from their worker. Scorers read only scorerDefaults -> scorer; their model may be unset.
  - Automations with `stage` get no Config, only a Target (with the stage's worker when the inline graph names it). An omitted `worker` resolves to the sole foreman with a `default`-level source at its `workerRole` key; with zero or several foremen the target is unresolved. Disabled automations still resolve.
  - Repository set: non-deferred declarations plus every declaration matched by the worker's and the automation's requiredRepos, in factory.yaml order, each with `Declared` and `RequiredBy` sources. The §5.1 matcher moved to `spec.(*Manifest).MatchRepos`/`EffectiveForge`; T8's `lookupRepo` uses it unchanged (no T8 golden changed).
  - Skills: names are T4's directory names; worker skills win over factory skills, the first path wins within a scope, and every loser is listed in the winner's `Shadows`. Same-scope duplicates get no diagnostic (not a spec rule).
  - Not resolved: worker `extends` bases (local values only, `Worker.Extends` set), benchmark configuration overrides (M3), the x-fctl delivery cascade (M1).
  - For T13: `json.Marshal(resolve.Resolve(f))` is the JSON form (`workers`, `automations`, `scorers`). For text, iterate `Config.Settings()` / `ScorerConfig.Settings()` (fixed keys and order: `harness.type`, `harness.model`, `harness.reasoningLevel`, `harness.auth`, `runner`, `secrets`, `mcpServers`, `networkPolicy`, `hooks`, `factoryHooks`; scorers `model`, `runner`, `secrets`, `mcpServers`), then `Repositories` and `Skills`; `Source.String()` gives `file:line:col (level[, model shorthand])`. `Setting.Value` is one of string, []string, HarnessAuth, []MCPServer, NetworkPolicy, []Hook. Goldens of the JSON live in `pkg/resolve/testdata/` (kitchen-sink, readme-blueprint, spec-only).
  - Tests: `TestResolveCascades` has one row or more per §4 rule for the worker, automation and scorer cascades, each asserting file, line and level of the source; `TestRuleCoverage` fails if a (cascade, rule) pair loses its row. Trees are written to `t.TempDir()` and must pass schema validation and Invariants (not Policy, since rows use hooks, network policies and other harness types).

**Done when:** a table-driven test has at least one row for every §4 rule, for both cascades, and every result carries provenance.

### T13. `fctl validate [--explain]` (1½ days)

**Depends on:** T6, T8–T12 · **Package:** `cmd/fctl`, `pkg/validate` (`Run`)

- Run the full pipeline: discover, parse, schema-validate, decode, invariants, policy, `x-fctl` checks.
- Collect diagnostics from every stage that can still run. A file that fails schema validation is left out of the later checks, so one mistake doesn't cascade into dozens of errors.
- Print a summary line, for example `3 errors, 2 warnings in 14 files`.
- Support `--strict` and `--output json`.
- `--explain` prints each worker's effective configuration (and each automation's and scorer's) with the source of every value, plus resolved repositories and skills. It is only available when validation passes.

- Decisions made while building:
  - The pipeline is `validate.Run(root) (*Result, error)` in `pkg/validate/run.go` (discover, parse, schema, Assemble, Invariants, Policy, XFctl), so T14, T15, T16 and M1 share it. `Result` holds the partial `Factory`, sorted diagnostics and a `Summary{Errors, Warnings, Files}`. `pipelineChecks` in the validate tests now calls it; `pipelineWith` stays for partial pipelines.
  - No cascades, checked rather than built: parse and schema failures were already excluded (`ParseAll`, `Schemas`, inventory-based `Exists`, `Complete`, `needsManifest`). `TestRunNoCascade` locks it in, and `TestRunInvalidCorpus` checks that `Run` reproduces every `expected.txt` (read-only, since the per-domain tests write them). When `Schemas` returns nil the later checks still run; they are no-ops on an empty Factory. Accepted: a resource directory without its definition file (`tree.definition-missing`) is absent from the inventory, so references to it also report not-found.
  - Files in the summary are definition files discovered (schema kinds), including ones that failed; skills, stage prompts and symlinks are not counted.
  - Text: explain (if any), diagnostics, a blank line, then `valid:|invalid: N errors, M warnings in F files`, all on stdout; exit 1 prints nothing to stderr (`errReported`, `invalidFactoryReported()`; `run` now goes through `finish`). `--strict` adds `(--strict: warnings fail validation)` when only warnings failed. JSON: `{summary{valid, strict, errors, warnings, files}, diagnostics, explain?}`, documented in `docs/validate.md`. `diag.WriteJSON` is no longer used by the CLI but is kept and tested.
  - `--strict` changes only pass/fail, never severities. `--explain` runs `resolve.Resolve` only when the factory passes (warnings allowed unless `--strict`); otherwise text prints `explain: skipped because validation failed` and JSON has `"explain": null`. Without `--explain` the key is absent.
  - Explain text: one block per worker, automation and scorer, label/value/source columns aligned over the whole output (values over 40 runes do not widen the column); settings from `Settings()`, then repositories (with `required by` rows) and skills (with `shadows` rows); `requiredRepos` and MCP env and headers only in JSON. `formatValue` panics on an unknown value type, and `TestFormatValueCoversSettings` makes that a test failure.
  - New fixtures: `valid/explain` (shadowing, model shorthand, default automation target, cleared values, deferred repo required by two workers and an automation, scorer defaults); `cmd/fctl/testdata/trees/mixed` (one error from each stage plus a warning, outside the corpus because it has several codes). Goldens are in `cmd/fctl/testdata/validate/`. Deviation from the plan: the foreman in `valid/explain` also has `requiredRepos` for `acme/docs`, so the automation's `acme/docs` shows two `required by` rows (the automation targets the foreman).
  - T13 adds no diagnostic codes. `--strict` is documented for CI in `plan.md` (the factory repo check is now `fctl validate --strict`).
  - For T14: call `validate.Run`, refuse unless `r.Summary.Passes(false)` (or `--force`), print the report with `writeReportText(stderr, r, false)` (stdout carries the diagram) and return `invalidFactoryReported()`; with `--force` build the graph from `r.Factory`. For T15: assert `validate.Run(dir)` gives `Summary{Errors: 0, Warnings: 0}` (or run `validate --strict`). For T16: build the corpus runner on `validate.Run`; `TestRunInvalidCorpus` is its seed.

**Done when:** golden tests cover text and JSON output on valid and invalid fixtures, and `--explain` output has golden files for the README example.

### T14. `fctl graph [--format mermaid|dot]` (1 day)

**Depends on:** T9 · **Package:** `cmd/fctl`, rendering in `pkg/blueprint`

- Render scopes as subgraphs labelled with their worker, and mark inline stages apart from child runs.
- Label conditional edges with their condition, numbered in evaluation order. Show gates as annotations on their stage.
- If the factory has no blueprint, exit 1 with a clear message.
- Refuse to draw a factory that fails validation. With `--force`, draw it anyway when the graph itself can still be built.

- Decisions made while building:
  - Rendering is `blueprint.Render(g, f) (string, error)` with `Format` (`Mermaid`, `DOT`), `ParseFormat`, `Formats` and `ErrNoInlineGraph` (`pkg/blueprint/render*.go`). One format-neutral diagram model feeds both writers, so IDs, order, wording and wrapping match; the renderer reads only the Graph.
  - Drawing rules: a subgraph/cluster per scope titled `<stage>, driven by <worker> (child run)` (root `blueprint, driven by <worker>`) with its own start and end; inline stages rounded, child runs subroutine (Mermaid) / double border (DOT); edges into a nested scope go to its start and its `to` leaves from its end; conditional edges labelled `(n) <when>` (not `n.`, which Mermaid may read as a Markdown list); gates are hexagon (Mermaid) / note (DOT) nodes on a dotted link, `always opens` without `when`; conditions wrapped at 40 runes; display names shown as `Display (name)`.
  - Node IDs are `s<n>_<ascii name>` by `Stages()` position (root `root`, plus `_start`, `_end`, `_gate<j>`, `_missing<m>`), so `end`, keywords and repeated names under `--force` are safe. All links come after all subgraphs (Mermaid assigns a node to the first subgraph that mentions it).
  - Escaping: Mermaid labels are always quoted, and `"`, `#`, `%`, `&`, `<`, `>`, backtick and `|` become decimal entity codes, plus a Markdown list-marker guard (`1. Wrap up` is written `1#46; Wrap up`). Deviation from the plan: `%` and `|` are also escaped, the conservative choice for `%%` comment syntax and `|...|` edge-label delimiters, which I could not check without a renderer. DOT escapes `\` and `"`, and also `&` as `&amp;` (deviation: Graphviz decodes HTML entities in plain labels, so a literal `&lt;` would otherwise turn into `<`).
  - Mermaid details reviewed from memory and kept: `-->|"(1) text"|` labels (parentheses are fine inside a quoted string), `(1)` rather than `1.`, the list-marker guard, `[/"..."/]` for imported scopes (quoted text is allowed in every node shape; only reachable with `--force`) and `a -.- b` for gate links. None could be rendered here, see the pending checks below.
  - Gate links are emitted last in `Stages()` order (a scope stage's gates hang off its `_end`), not in cluster-building order.
  - "Can still be built" = `factory.yaml` decoded and the blueprint is inline (not `extends`). Everything else draws under `--force`; unresolved edges point at a `not in this scope: <name>` placeholder in the edge's scope.
  - Command: the no-blueprint check comes first (exit 1, valid or not, no report); an invalid factory is refused (exit 1, report and reason on stderr) unless `--force`; a forced draw exits 0 with the report and a `fctl: ... drawing the blueprint anyway` line on stderr; valid factories print no warnings. New `failed()` in `cmd/fctl/exit.go` exits 1 without the `invalid factory:` prefix.
  - `--output json` is supported: `{summary, diagnostics, format, force, diagram|null, reason?}`, HTML escaping off, nothing on stderr. Documented in `docs/graph.md`.
  - Goldens: `pkg/blueprint/testdata/graph/<group>/<tree>.{mmd,dot}` for every corpus tree with an inline blueprint, invalid ones included (25 trees, 50 files); the walker finds them, and a stale-golden test keeps the directory in sync. `policy.blueprint-extends-unsupported` has none. CLI goldens are in `cmd/fctl/testdata/graph/`; `TestGraphMatchesRenderGolden` ties the two; `TestGraphDocExamples` ties `docs/graph.md` to the README goldens.
  - New fixture `valid/graph-labels` (escaping and ID edge cases). No new diagnostic codes.
  - **Pending (manual): the GitHub Mermaid render check required by "Done when" has not been done.** Nobody with a browser has checked it yet. To do it: paste `cmd/fctl/testdata/graph/readme-blueprint.mmd`, `pkg/blueprint/testdata/graph/valid/kitchen-sink.mmd`, `valid/blueprint.mmd`, `valid/graph-labels.mmd` and `invalid/policy.imported-scope-unsupported.mmd` each into a fenced `mermaid` block in a GitHub PR or issue comment preview, and confirm that each renders without a syntax error; nested subgraphs, stadium, subroutine, hexagon and parallelogram shapes appear; entity codes show as the literal characters (`"`, `#`, `<`, `>`, backtick, `%`, `|`); `1. Wrap up (End)` shows as text, not "Unsupported markdown: list"; `<br/>` breaks lines. Record the date and result here, and fix any shape or escape that fails.
  - **Pending (manual): the Graphviz syntax check.** Graphviz is not installed, so no `.dot` golden has been parsed. Run `dot -Tsvg` over `pkg/blueprint/testdata/graph/*/*.dot` when someone has Graphviz and confirm every file parses and the clusters nest as intended.
  - **Added by T23 to both checks:** also paste `valid/parallel.mmd` and `valid/scripts.mmd` and confirm the trapezoid script-stage shape `[/"..."\]` renders (the closing `\]` right after a quote is the risky part), the fan-out and fan-in of the parallel scopes, and the `exit 1, 2:` edge labels; in DOT, confirm `style="rounded,dashed"` parses.
  - For M2: `fctl runs show` could reuse the model to highlight the path a run took; the IDs are stable for a given blueprint.

**Done when:** golden files cover every blueprint fixture in both formats, and the Mermaid output renders on GitHub (checked by hand once).

### T15. `fctl init` (½ day)

**Depends on:** T13 · **Package:** `cmd/fctl`

- Scaffold three files:
  - `factory.yaml` with `schemaVersion`, `name`, one repository from `--repo owner/name`, `workerDefaults` set to `harness: {type: claude-code, model: <default>}`, and `x-fctl.delivery.default: draft-pr`;
  - `workers/foreman/worker.md` with `workerRole: foreman` and a starter prompt;
  - `runners/linux.yaml` with a `dockerImage`.
- Refuse to write into a directory that already holds `factory.yaml` unless given `--force`.
- Choose the default model ID and Docker image here, and record why in the generated comments.

- Decisions made while building:
  - Surface: `fctl init [dir] --repo owner/name [--name] [--force]`. The directory is the argument or `--factory` (both is a usage error), default `.`; it never walks up to a parent factory (`resolveFactoryDir` is only called with a non-empty value; `TestInitDoesNotWalkUp`). `--repo` is required and not guessed from `git remote`, because the factory lives in its own repository. `--name` defaults to `<repo> factory`.
  - Defaults live in `cmd/fctl/scaffold.go`. Model `claude-opus-5-5`: the foreman does the coding and, later, the routing decisions, so capability matters most; `claude-sonnet-5-5` is named in the comment as the cheaper choice, and fctl does not check model IDs. Image `node:24-trixie` (the coordinator confirmed the tag exists; I did not run Docker): full Node image with git, curl, a toolchain and a non-root user. The harness comes from `harness.ClaudeCode` and the delivery mode from `spec.DefaultDeliveryMode`.
  - Beyond the plan's list: `codeForges: [github]` (repositories inherit the forge only from a single-entry list) and `workerDefaults.runner: linux` so the runner is used.
  - `--force` covers all three files, not only `factory.yaml`. Symlinks, directories and non-regular files are never written through or replaced, even with `--force`; nothing is ever deleted. Refusal is exit 1 through `failed` with one stderr line (JSON: `files: []`, `conflicts`, `summary: null`, `reason`). Init validates after writing; errors exit 1 and the files stay.
  - Write order is worker, runner, then `factory.yaml` last. New files use `O_EXCL`; overwrites use `O_TRUNC`. Accepted race: a file swapped for a symlink between the check and an overwrite (no portable `O_NOFOLLOW`).
  - Templates are `embed` + `text/template` in `cmd/fctl/templates/init/`; user-supplied values (owner, repo, name) go through yaml.v3 quoting, so `123`, `true` and `a: b # c` round-trip (`TestRenderInitValidates`).
  - Outputs and goldens are in `cmd/fctl/testdata/init/`; `docs/init.md` holds the three files verbatim (`TestInitDocExamples`). No new diagnostic codes, no corpus trees; the package stayed `cmd/fctl`. The root `Long` text mentions init in the exit-code paragraph.

**Done when:** a test runs `init` into a temporary directory and the result passes `validate` with no warnings.

### T16. Fixture corpus and coverage gate (2 days, spread across the milestone)

**Depends on:** T3, then grows with each task · **Location:** `testdata/factories/`

- Layout:
  - `valid/<name>/`: one tree per resource type, plus a kitchen-sink tree;
  - `invalid/<code>/`: one tree per diagnostic code, each with an `expected.txt`;
  - `spec-examples/`: the README and `docs/*.md` YAML snippets, transcribed into trees with a note giving the upstream file and section.
- A golden runner walks the corpus and supports `make update-golden` (sets `FCTL_UPDATE_GOLDEN=1`; an env var because `go test ./... -update` fails in packages that do not define the flag).
- **Coverage gate:** a test lists every code in the T3 registry and fails if any code lacks an `invalid/` fixture. This makes "every invalid fixture reports the expected error" checkable.
- Each task above adds its own fixtures in the same change. T16's own time covers the runner, the gate and the spec-example transcription.

- Decisions made while building:
  - One golden runner: `internal/corpus/gate_test.go` (package `corpus_test`, because `pkg/validate`'s tests import `internal/corpus`) runs `validate.Run` on every tree. `TestCorpusInvalid` is the only writer of `invalid/<code>/expected.txt`; `TestCorpusValid` covers `valid/` and `spec-examples/`. The six per-domain invalid-corpus tests in `pkg/spec` and `pkg/validate` keep their stage-specific checks and count assertions but no longer write; `TestRunInvalidCorpus` and `TestRunValidCorpus` moved into the runner. Regenerating after the move changed no `expected.txt`.
  - Coverage gate `TestCoverageGate`: every code in `diag.Codes()` has `invalid/<code>/expected.txt` reporting it, and every `invalid/` directory names a registered code. No exemption list: a code no tree can produce should not be registered (I/O failures stay Go errors, exit 2). The five warning codes are covered like errors; their fixtures exit 0 under `fctl validate` and 1 under `--strict`. At T16: 79 codes (74 errors, 5 warnings), 79 fixtures, none missing, so T16 added no invalid fixture and no code. Negative checks run and reverted: a renamed fixture directory, an extra `invalid/` directory, a dummy registered code, an `expected.txt` in a valid tree and a stray file at the corpus root each fail the right test.
  - `TestCorpusLayout` allows only `README.md` and the three groups at the corpus root and only tree directories and `README.md` at a group root; valid trees may not have `expected.txt`.
  - `cmd/fctl` `TestValidateInvalidCorpus` runs the CLI on every invalid fixture: stdout starts with `expected.txt`, exit 1 when the target or an extra code is an error (else 0), and 1 under `--strict`. This makes plan.md's "reports the expected error for every invalid one" literal.
  - `valid/` gained one tree per resource type: `minimal` (factory), `workers`, `automations`, `runners`, `webhooks`, `scorers`, `benchmarks`, `skills` (blueprint already had one). Each covers variants kitchen-sink cannot hold at once (every workerRole, spawnableBy forms, model shorthand vs sparse harness, each trigger provider and dispatch target, aarch64 and setupCommands with a null item, every authMode, each scorer and suite target kind, both startingRepoRefs forms, skill shadowing). All validated on the first run; no value had to be adjusted.
  - `spec-examples/` holds every YAML snippet of README.md and docs/*.md that fctl v1 accepts (10 trees), indexed in `spec-examples/README.md` with file, section and lines. Excluded: README.md's directory diagram (not YAML), docs/workers.md's `extends` example (`policy.worker-extends-unsupported`) and docs/blueprints.md's imported-scope example (`policy.imported-scope-unsupported`); docs/factory.md is transcribed without its `hooks` block (`policy.hooks-unsupported`). Files were copied with `sed` line ranges, not retyped. docs/runners.md's runner is the `runners/linux-standard.yaml` scaffolding for docs-factory and docs-workers. `TestSpecExampleSources` ties every tree README and the index to the commit in `pkg/spec/schemas/0.2.0/UPSTREAM`, so a schema refresh forces a re-check of the examples. `pkg/spec`'s decoder tests now also walk `spec-examples/`.
  - The accepted `tree.definition-missing` cascade (T13) is unchanged and pinned by a `TestRunNoCascade` row.
  - Graph goldens grew to 30 trees (60 files); the two pending T14 manual checks are listed under Goal.

**Done when:** the coverage gate passes, which is M0's exit condition.

## Addendum: parallel scopes and deterministic gates

Added 2026-12-20. Two capabilities the Open Factory Spec does not have:

- **Parallel stages:** jobs that can run concurrently run in parallel within one stage.
- **Deterministic gates:** a script decides where the run goes next, by its exit code, with no model call.

The spec schemas are vendored and pinned, so both live under `x-fctl`, which the spec allows on stages, gates and conditional edges. This addendum stays within M0's scope: schema, accessors, validation, fixtures, graph and docs. The runtime semantics M2 must implement are in plan.md under "Blueprint engine" (Parallel scopes, Scripts, Exit-code routing). The user reference is [docs/x-fctl.md](docs/x-fctl.md).

**Decisions (confirmed with the user)**

| Topic | Decision |
| --- | --- |
| Parallel form | A nested-scope stage with `x-fctl: {parallel: true}`. Each direct child is one job; children are written as an unconditional chain that fctl runs concurrently and other runtimes run in order |
| Code changes in parallel jobs | At most one direct child may change code; the others are `readOnly: true` (or script stages) and their changes are discarded |
| Where scripts attach | On a gate (`gates.<name>.x-fctl.script`) or on a leaf stage (a script stage, no agent) |
| Exit-code routing | `x-fctl: {exitCode: 0 \| [1, 2] \| any}` on each conditional edge; first match wins |

**Defaults chosen in planning (not separately confirmed):** a failing parallel job cancels the others and fails the stage; direct children of a parallel scope may not have gates; a script gate takes no `when`; scripts run in a sandbox with the worker's runner and secrets and their changes are discarded; `timeout` defaults to 30m; missing exit-code coverage is a warning, not an error.

**New codes (15, `xfctl` domain):** `parallel-not-scope`, `parallel-not-chain`, `parallel-gate`, `parallel-writers`, `script-not-leaf`, `script-multiple`, `script-gate-when`, `script-path-absolute`, `script-path-escapes`, `script-file-missing`, `script-not-executable`, `exit-code-without-script`, `exit-code-missing` (errors); `exit-code-unreachable`, `exit-codes-incomplete` (warnings). Bad values reuse `xfctl.wrong-type` and `xfctl.invalid-value`. The coverage gate grows from 79 to 94 codes.

### T17. Record the design (½ day)

- This addendum; plan.md's Scope table, execution model ("no merge step") and Blueprint engine; docs/x-fctl.md.

**Done when:** the three documents agree on the design above.

### T18. Extend the x-fctl schema and accessors (1½ days)

**Depends on:** T17 · **Packages:** `pkg/spec/schemas`, `pkg/spec`, `pkg/validate`

- Stage keys `parallel`, `readOnly`, `script`, `timeout`; new levels `gate` (`script`, `timeout`) and `edge` (`exitCode`). The schema stays free of `required`/`oneOf`/`enum`; the remaining value rules are Go checks reported as `xfctl.invalid-value`.
- `xfctlPlaces` adds gates and stage conditional-edge items; `start` edges stay misplaced.
- Typed accessors: a stage struct from `StageXFctl`, plus `GateXFctl`, `EdgeXFctl`, `Script`, `ExitCodes`, and a value-only parse for `pkg/blueprint`.

**Done when:** `valid/x-fctl` sets every new key at every place, and value errors have hints.

- Decisions made while building:
  - The schema does as much as it can without banned keywords: `type` arrays (`script` string or object; `exitCode` integer, array or string), `pattern: "\S"` (non-blank script and file), `minimum`/`maximum` 0–255 on `exitCode` and its items, `minItems: 1` and `uniqueItems`. `pattern`, `minimum` and the array keywords apply only to their own JSON type, so one schema covers every form. Shared `$defs` `script` and `timeout` sit next to `deliveryMode`; `TestXFctlSchemaShape` lists the three shared definitions.
  - Go checks (`checkScriptValues`, `checkExitCodeValue` in `pkg/validate/xfctl.go`), all `xfctl.invalid-value`: a `script` mapping without `file`; `timeout` that `spec.ParseTimeout` rejects (Go duration, > 0); `timeout` with no `script` beside it (not in the plan; a timeout that limits nothing is a mistake); an `exitCode` string other than `any`, with hints for `"0"` (quotes) and `ANY` (case). Delivery-mode checks now run only at the factory, worker and stage levels.
  - Unknown-key hints name the right place for a key written at the wrong level (`placeHint`): `exitCode` on a stage or gate, `script`/`timeout` on an edge, `parallel`/`readOnly` on a gate or edge, `delivery` on a gate or edge. `xfctl.misplaced` now lists gates and conditional edges and has its own hint for `start` edges. Only `invalid/xfctl.misplaced/expected.txt` changed.
  - Accessors: `Factory.StageXFctl` returns the new `spec.StageXFctl` (Delivery, Parallel, ReadOnly, Script, Timeout); workers keep `DeliveryXFctl`. New `GateXFctl`, `EdgeXFctl`, `Script` (`ScriptInline`/`ScriptFile`), `ExitCodes` (`Any`, `Codes`, `Match`, `String`), `ParseExitCodes`, `ParseTimeout`, and the constants `ScriptTimeoutDefault` (30m), `ExitCodeMin`, `ExitCodeMax`, `ExitCodeAny`, tied to the schema by `TestXFctlSchemaConstants`. `StageXFctlOf`/`GateXFctlOf`/`EdgeXFctlOf` read the same values from `Extensions` alone, for `pkg/blueprint`. Invalid values read as absent, as before.
  - `valid/x-fctl` gained a script gate, exit-code edges in all three forms, a `{file}` script stage (`scripts/lint.sh`, mode 755), a parallel scope with one writer, `readOnly` and an empty-x-fctl gate; it is written to stay valid under T20–T22. Its graph goldens were regenerated (the new stages; the new shapes come in T23).
  - No new codes.

### T19. Graph model (1 day)

**Depends on:** T18 · **Package:** `pkg/blueprint`

- `Scope.IsParallel`, `IsInline` false for parallel children, `IsScript`, `ScriptGate`, `Writes`, `Edge.ExitCodes`.

**Done when:** unit tests cover each accessor, including nested parallel scopes and readOnly inheritance.

- Decisions made while building:
  - `Scope` records `parallel` and an inherited `readOnly` when it is built; both come from `spec.StageXFctlOf`, so the graph still needs no `Factory`. `parallel` is honoured only on an inline nested scope: on a leaf it changes nothing in the graph (T20 reports it).
  - New: `Scope.IsParallel`, `Graph.Script`/`IsScript` (leaf stages with a valid script only; a script on a scope is not a script stage, and T21 reports it), `GateScript`, `ScriptGates` (every script gate in order, so T21 can count them), `RoutesOnExitCode`, `IsReadOnly` (the stage or any enclosing stage) and `Writes` (not read-only, not a script stage, and for a nested scope some child writes; imported scopes are assumed to write).
  - `Edge` gained `Item` (the conditional entry as written, so checks can call `Factory.EdgeXFctl(e.Item)` for positions) and `ExitCodes` (value only).
  - `IsInline` is false for every direct child of a parallel scope. Only `valid/x-fctl`'s graph goldens changed (implement is now a child run).

### T20. Parallel checks (1 day)

**Depends on:** T19 · **Package:** `pkg/validate`

- The four `xfctl.parallel-*` codes, each with an invalid fixture; `valid/parallel`.

- Decisions made while building:
  - `pkg/validate/xfctl_blueprint.go` holds the graph-level x-fctl rules (T20–T22). `XFctl` calls `checkXFctlBlueprint` after the per-block checks; it builds its own `blueprint.Graph` and does nothing without an inline blueprint. It reads values through the positioned `Factory` accessors, so a value the block checks rejected reads as absent and is not reported again.
  - `parallel-not-scope` covers leaf and imported stages (an imported one also gets `policy.imported-scope-unsupported`; they are separate mistakes). `parallel: false` is never reported.
  - `parallel-not-chain` reports the first problem only: conditional start edges (at `start.to`), a job with a conditional `to` (at its `to`), a loop that revisits a job, or jobs the chain leaves out (both at the scope's `parallel` key). A scope with an unresolved edge or a start edge to `end` is skipped, since a `blueprint.*` code already reports it.
  - `parallel-gate` is reported at each job's `gates` key. Gates on the parallel scope stage itself are allowed.
  - `parallel-writers` is one diagnostic per scope at its `parallel` key, naming every writer. `Writes` (T19) decides: read-only and script stages do not write; a nested job writes if anything inside it writes.
  - Fixtures staff the parallel scope with `builder`: `blueprint.foreman-nested` forbids the foreman from driving a nested scope, which also corrected the docs/x-fctl.md example. `TestXFctlRegistry` now checks severities against an `xfctlWarnings` list instead of a fixed count of 6.

### T21. Script checks (1 day)

**Depends on:** T19 · **Package:** `pkg/validate`

- The seven `xfctl.script-*` codes, each with an invalid fixture; `valid/scripts`. Path checks reuse `CleanPromptPath`/`StatPromptFile`.

- Decisions made while building:
  - `spec.Script` gained `KeyPos` (the `script` key), where `script-not-leaf` and `script-multiple` are reported. `blueprint.PromptFile` gained `Mode` and `Executable()` (any executable bit), filled for regular files.
  - `script-multiple` counts a leaf stage's own script and every script gate, and reports once at the second one's `script` key, naming all of them. A script on a scope is reported only as `script-not-leaf`, never also as multiple.
  - `script-gate-when` is reported at the `when` key. Human gates keep `when`.
  - `{file}` scripts are checked on every stage and gate where one is written, a scope included, so a wrong path is reported even next to `script-not-leaf`. The path rules and messages follow T9's prompt-file checks: absolute, escaping, then `StatPromptFile` (missing, directory, symlink on the path, special file, unreadable), then the executable bit. A script inside the root but outside `scripts/` is fine; the inventory does not track script files, so the missing-file hint suggests no near names.
  - Unit tests mark executable files with a `+x ` key prefix (`execPrefix`), because the shared `writeTree` writes mode 0644. `TestXFctlCases`' file-script row now expects `script-not-executable` for that reason.

### T22. Exit-code checks (1 day)

**Depends on:** T21 · **Package:** `pkg/validate`

- The four `xfctl.exit-code*` codes over the 0–255 set, each with an invalid fixture.

- Decisions made while building:
  - A stage "has a script" for `exit-code-without-script` when a `script` key is written on it or one of its gates, valid or not and on any kind of stage, so an invalid or misplaced script (already reported) does not also make its edges' `exitCode` an error. The coverage rules run only on stages that `RoutesOnExitCode` (a valid script stage or script gate).
  - Likewise an edge with an `exitCode` key whose value is invalid is not reported as missing, and its stage gets no unreachable or incomplete warning, because coverage cannot be computed.
  - `exit-code-without-script` is reported at each edge's `exitCode` key; `exit-code-missing` at the edge's `stage` key; `exit-code-unreachable` at the `exitCode` key of an edge that adds no new code; `exit-codes-incomplete` once per stage at its `to` key, listing the unmatched codes as ranges (`1, 3-255`).
  - A stage that routes on a script but has a single `to` is fine: the target is always taken.
  - `TestXFctlCases` rows check single values, so they now ignore graph-level codes (`isGraphCode`) unless a row names one. `TestXFctlRegistry` knows the two warnings. The corpus README lists seven warning codes.

### T23. Graph rendering (1 day)

**Depends on:** T19 · **Package:** `pkg/blueprint`, `cmd/fctl`

- Parallel scopes drawn as fan-out/fan-in, script stages as their own shape, script lines on gates, exit codes on edge labels. Goldens and docs/graph.md.

**Done when:** the coverage gate passes with 94 codes and graph goldens cover the new trees in both formats.

- Decisions made while building:
  - A parallel scope whose edges all resolve is drawn as it runs: `start` links to each job's entry (its node, or a nested job's `start`) and each job's exit links to `end`, in document order, with no links between jobs. With an unresolved edge (only under `--force`) it is drawn as written, so placeholders still work.
  - Scope titles gain `, parallel` and `, read-only` (the latter when the scope stage or an enclosing one is read-only). Read-only leaf stages get a `read-only` line; that was not in the plan, but it makes the one-writer rule visible.
  - Script stages are a new node kind: Mermaid trapezoid `[/"..."\]`, DOT `shape=box, style="rounded,dashed"`; lines `<title>`, `script stage: <worker>`, `script: <command or file>` (wrapped at 40). Script gates show `script: ...` in place of `always opens`; an invalid `when` beside a script (only under `--force`) is shown too.
  - Exit-code edges are labelled `(n) exit <codes>: <when>` with `ExitCodes.String()` (`0`, `1, 2`, `any`).
  - Only the goldens of trees with the new keys changed; every pre-existing golden is byte-identical. `TestRenderParallelAndScripts` pins the fan-out links and the new labels. docs/graph.md documents the new elements; its README examples are unchanged.
  - The x-fctl.md YAML examples were checked by hand: transcribed into factories with the missing workers and stages, both pass `fctl validate --strict`.

## Sequencing

```text
T1 ─┬─ T2 ─────────────┐
    └─ T3 ─ T4 ─ T5 ─┬─ T6 ── (Checkpoint A)
                     └─ T7 ─┬─ T8 ─── T12 ─┐
                            ├─ T9 ─┬─ T10   ├─ T13 ─ T15
                            │      └─ T14   │
                            └─ T11 ─────────┘
T16 starts after T3 and grows with every task
```

**Suggested split for two engineers:**

| Week | Engineer A | Engineer B |
| --- | --- | --- |
| 1 | T1, T3, T4, T5 | T2, then T16's runner, the spec-example fixtures, and a draft of T7's types |
| 2 | T6, T8 | T7, T9, T10 |
| 3 | T12, T13 | T11, T14, T15, coverage gate |

One engineer alone should follow the critical path T1 → T3 → T4 → T5 → T7 → T9 → T12 → T13, and fit T6, T8, T10, T11 and T14 in as each one's prerequisites land.

## Risks

| Risk | Mitigation |
| --- | --- |
| jsonschema error trees for `oneOf` and `allOf` stay unreadable | T6 gets 2 days and a review of message quality. If it runs over, ship deepest-error-only messages and improve them in M4, which already includes "error messages" |
| `yaml/v3` node decoding misses duplicate keys or changes scalar types | Tested in T5 before anything builds on it. Fall back to an explicit node-tree check |
| The `Field[T]` absent/null/set distinction gets lost between the YAML and Go layers | T7 decodes from `yaml.Node`, never through `map[string]any`, and T12's table tests catch regressions |
| The spec changes upstream during M0 | The schemas are pinned. Refresh deliberately with `sync-schemas.sh` and re-run the corpus |
| T12 grows because provenance runs through every field | Provenance lives in `Field[T]` itself (it records the node's position), so resolution only copies it |

## Out of scope for M0

Docker, harnesses, `pkg/llm`, the run store, events, delivery execution, GitHub access, secrets values, and every command marked M1 or later in plan.md. M0 defines the `x-fctl` delivery schema and the known-harness set only so that M1 can build on them.
