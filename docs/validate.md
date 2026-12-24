# `fctl validate`

## Usage

```text
fctl validate [--factory <dir>] [--strict] [--explain] [--output text|json]
```

`validate` checks a factory tree, prints every problem it finds and a summary line, and exits 0 when the factory is valid. `--factory` defaults to the nearest parent directory that holds `factory.yaml`. `--strict` and `--explain` belong to `validate`; `--factory` and `--output` are global.

## What it checks

Stages run in this order, and every stage reports to one list, so a single run shows all problems:

1. Discovery: the directory layout (`tree.*` codes).
2. Parsing: YAML and front matter (`parse.*`).
3. Schema validation against the Open Factory Spec schema for each file's kind (`schema.*`).
4. Cross-file invariants: references, blueprint graph, repositories, runners, scorers, benchmarks (`worker.*`, `runner.*`, `blueprint.*`, `repo.*`, `automation.*`, `webhook.*`, `scorer.*`, `benchmark.*`).
5. fctl v1 limits (`policy.*`; see [v1-support.md](v1-support.md)).
6. Network policies: host syntax, platform hosts, bare deny lists and MCP server hosts (`network.*`; see [network.md](network.md)).
7. fctl's own `x-fctl` settings (`xfctl.*`; see [x-fctl.md](x-fctl.md)).

A file that fails parsing or schema validation is left out of the later stages, and references to it are not reported as missing, so one mistake gives one diagnostic. If `factory.yaml` is missing, fails to parse or has an unsupported `schemaVersion`, no other file is checked. One exception: a directory such as `workers/x/` without its `worker.md` (`tree.definition-missing`) contributes nothing, so references to `x` are also reported as not found; the worker really does not exist.

## Text output

Diagnostics come first, sorted by file, line and column, in the form

```text
workers/builder/worker.md:2:1: error[schema.unknown-key]: unknown key "workerRoel"
  hint: did you mean "workerRole"?
```

then a blank line (only when there are diagnostics) and the summary line, which is one of:

```text
valid: 0 errors, 2 warnings in 11 files
invalid: 3 errors, 2 warnings in 14 files
invalid: 0 errors, 2 warnings in 11 files (--strict: warnings fail validation)
```

Counts use the singular for 1 (`1 error, 1 warning in 1 file`). "Files" counts the definition files fctl found: `factory.yaml`, every `worker.md`, `automation.md`, `scorer.md`, runner, webhook, suite and task file, including those that failed. Skills, stage prompt files and symlinks are not counted.

Everything, diagnostics and summary, goes to stdout, and nothing goes to stderr when the factory is invalid. Errors that stop fctl from reading the factory (an unreadable directory, a bad flag) print `fctl: <message>` to stderr, print nothing to stdout in either output mode, and exit 2.

## Exit codes

| Situation | Exit |
| --- | --- |
| No errors (warnings allowed unless `--strict`) | 0 |
| Any error | 1 |
| `--strict` and any warning, no errors | 1 |
| Usage error, unreadable factory directory, I/O error, internal error | 2 |

## `--strict`

Warnings do not fail validation by default. `--strict` makes them fail (exit 1), which suits CI. It changes only the pass/fail decision: warnings still print as `warning[...]` and still count as warnings. Under `--strict` with warnings, `--explain` is skipped.

## JSON output

`--output json` prints one object to stdout, indented two spaces:

```json
{
  "summary": {
    "valid": true,
    "strict": false,
    "errors": 0,
    "warnings": 1,
    "files": 11
  },
  "diagnostics": [
    {
      "severity": "warning",
      "code": "policy.webhook-will-not-fire",
      "file": "webhooks/sentry.yaml",
      "line": 1,
      "column": 1,
      "message": "...",
      "hint": "..."
    }
  ],
  "explain": { "workers": [], "automations": [], "scorers": [] }
}
```

- `summary.valid` is true exactly when the exit code is 0. `summary.strict` echoes `--strict`.
- `diagnostics` is sorted by file, line, column, code and message, and is `[]` when empty. `file`, `line`, `column`, `pointer` and `hint` appear when known.
- `explain` is absent without `--explain`, `null` with `--explain` when validation failed, and otherwise the resolution described under [Explain](#explain).

Stability: field names, code strings, severities and the order of `diagnostics` are stable. New fields may be added; ignore fields you do not know.

## Explain

`--explain` shows the effective configuration of every worker, automation and scorer and where each value came from. It runs only when validation passes (with `--strict`, that means no warnings either). Otherwise text output ends with `explain: skipped because validation failed` and JSON has `"explain": null`. The cascade rules are in [resolution.md](resolution.md).

The text has one block per resource (workers, then automations, then scorers) with three aligned columns: setting, value, and source. Source is `file:line:col (level)`, where level is `factory`, `workerDefaults`, `worker`, `automation`, `scorerDefaults`, `scorer` or `default`; a value implied by `model:` shorthand adds `, model shorthand`. This is the README example:

```text
worker foreman (workers/foreman/worker.md)
  role                    foreman
  harness.type            claude-code        factory.yaml:8:5 (workerDefaults)
  harness.model           claude-sonnet-4-5  factory.yaml:9:5 (workerDefaults)
  harness.reasoningLevel  (unset)
  harness.auth            (unset)
  runner                  (unset)
  secrets                 (unset)
  mcpServers              (unset)
  networkPolicy           (unset)
  egress                  full (no networkPolicy applies)
  hooks                   (unset)
  factoryHooks            (unset)
  repositories            acme/app           factory.yaml:4:5 (factory)
  skills                  (none)
...
```

and a worker that shows shadowing, a cleared value, a deferred repository and the harness default model (from `testdata/factories/valid/explain`):

```text
worker builder (workers/builder/worker.md)
  role                    implement
  harness.type            claude-code           factory.yaml:13:5 (workerDefaults)
  harness.model           ""                    workers/builder/worker.md:4:3 (worker)
  harness.reasoningLevel  high                  factory.yaml:15:5 (workerDefaults)
  harness.auth            (unset)
  runner                  linux                 factory.yaml:16:3 (workerDefaults)
  secrets                 (cleared)             workers/builder/worker.md:5:1 (worker)
  mcpServers              (unset)
  networkPolicy           (unset)
  egress                  full (no networkPolicy applies)
  hooks                   (unset)
  factoryHooks            (unset)
  repositories            acme/app              factory.yaml:4:5 (factory)
                          acme/docs (deferred)  factory.yaml:6:5 (factory)
                            required by         workers/builder/worker.md:7:5 (worker)
  skills                  lint                  skills/lint/SKILL.md (factory)
                          review                workers/builder/skills/review/SKILL.md (worker)
                            shadows             skills/review/SKILL.md (factory)
```

Value formats: an empty string is `""` (the harness default); lists are joined with `, `; `harness.auth` is `secret: NAME` or the source; MCP servers are `name (url)` or `name (command args)`; a network policy is `{} (platform hosts only)` or `allow ...; deny ...`, and the `egress` rows below it show what the worker's containers may reach: `full (no networkPolicy applies)`, or `only these hosts` followed by each allowed host (platform hosts first) and each `denied` host with its source (sandboxed judges get a `judge egress` row for the factory's policy; [network.md](network.md)); hooks are `format path`, with ` in owner/name` for a repository. `(unset)` means no level set it and `(cleared)` means a level cleared it explicitly. Repositories list a `required by` row per matching `requiredRepos` entry; skills list a `shadows` row for each skill they hide.

For a factory with a blueprint, the text ends with a `blueprint` block giving the visit limit (`x-fctl.maxStageVisits`), then one `stage` block per stage, named by its scope path, in walk order. `runs` says how the stage runs: `inline` (in its scope worker's session), `child`, `script`, `scope` or `parallel scope`, with `, parallel job` for a job of a parallel scope. Then come its worker, its delivery mode, `readOnly` when set on it or a scope around it, and its script or each script gate with its timeout. Sources name the stage or worker that set the value; an inherited delivery says `scope stage <name>`. From `testdata/factories/valid/scripts`:

```text
blueprint
  maxStageVisits          5                           (default)

stage implement
  runs                    child
  worker                  builder                     factory.yaml:16:15 (stage)
  delivery                draft-pr                    (default)
  gate tests              {file: scripts/test.sh}     (x-fctl.script)
    timeout               20m0s                       (x-fctl.timeout)

stage lint
  runs                    script
  worker                  builder                     factory.yaml:37:15 (stage)
  delivery                draft-pr                    (default)
  script                  make lint                   (x-fctl.script)
    timeout               30m0s                       (default)
...
```

How a run uses these is in [blueprints.md](blueprints.md).

A scorer block starts with how it judges, before its cascade rows: `targets` (`workers ...`, `stages ...` or `the whole run (scopeMode: task)`), `judge` (`classification`, a single model call, or `sandboxed on <runner>`), `judge model` (`(backend default)` when nothing sets one), and `sampling`. The `judge` and `judge model` sources name the level that decided them (for example `scorer`, `scorerDefaults` or `foreman`). From `testdata/factories/valid/kitchen-sink`:

```text
scorer quality (scorers/quality/scorer.md)
  name                    Implementation quality
  targets                 stages code
  judge                   sandboxed on linux                      scorerDefaults
  judge model             claude-haiku-4-5                        scorer
  sampling                50%                                     scorers/quality/scorer.md:16:15 (scorer)
...
```

For a factory with benchmark suites, the text ends with one `benchmark` block per suite: its target, one `configuration` row per configuration listing the worker settings it overrides, the model and runner the built-in `correctness` scorer uses, and one `task` row per task with its pins (`(no pins: default branches)` when it has none):

```text
benchmark build (benchmarks/build/suite.yaml)
  target                  stage build (worker builder)
  configuration opus      builder: claude-code claude-opus-4-1    benchmarks/build/suite.yaml:11:9 (benchmark configuration opus)
  configuration sonnet    builder: claude-code claude-sonnet-4-5  benchmarks/build/suite.yaml:19:9 (benchmark configuration sonnet)
  correctness model       claude-haiku-4-5                        correctnessScorer
  correctness runner      linux                                   correctnessScorer
  task add-flag           (no pins: default branches)
  task fix-retry          acme/app@4b825dc, acme/platform/docs@4B825DC
```

Scoring is covered in [scoring.md](scoring.md) and benchmarks in [benchmarks.md](benchmarks.md).

The text leaves out `requiredRepos`, and MCP `env` and `headers`. JSON has everything: `{workers, automations, scorers, blueprint, judges, benchmarks}`, where each setting is `{state: "set"|"unset"|"cleared", value?, source?}` and a source is `{level, file?, line?, column?, pointer?, shorthand?}`. `blueprint` is absent for a factory without one; otherwise it is `{maxStageVisits, maxStageVisitsSource, stages}`, and each stage has the fields of its text block, with sources as text. `judges` (one entry per scorer) and `benchmarks` (one entry per suite) are absent when the factory has none, and carry the fields of their text rows.
