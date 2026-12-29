# What fctl v1 does not support

fctl validates factories against Open Factory Spec 0.2.0. Some features the spec allows are beyond what fctl v1 runs. `fctl validate` reports them with `policy.*` codes: errors for features v1 cannot honour (the spec requires a runtime to reject what it cannot enforce or resolve), and warnings for files v1 reads but does not act on.

These are runtime limits, not spec rules, and later fctl versions or the hosted service may lift them. This page is the user-facing version of the Scope table in [plan.md](../plan.md#scope), which lists each area with its In v1, Deferred and Rejected columns. Version 1 covers tasks typed at the terminal or taken from GitHub issues ([backlog.md](backlog.md)), one repository on GitHub, Linux runners on local Docker, and Claude Code as the only agent harness. Every `policy.*` diagnostic points to its section below.

## Hooks

- Codes: `policy.hooks-unsupported` (error)

The spec allows a `hooks` list on the factory, on `workerDefaults` and on each worker. It also requires a runtime to reject hook sources it cannot enforce, and `strict: false` does not excuse that. fctl v1 cannot enforce hook sources, so any `hooks` list that is not empty is an error. An empty list (`hooks: []`) is accepted.

Instead: remove the hooks list. Support for the Cursor hook format is deferred; the plan names no milestone for it.

## Shared workers

- Codes: `policy.worker-extends-unsupported` (error), `policy.shared-worker-ref-unsupported` (error)

The spec lets a worker `extends` a shared worker, and lets a blueprint `worker` value name one as `warp/<roster>/<name>@<selector>`. The spec says a runtime must report an error when it cannot resolve a reference, and fctl v1 resolves no shared components. Both forms are therefore rejected.

Instead: copy the worker into your factory as a directory under `workers/`, write its settings and prompt in that `worker.md`, and staff stages with the local worker. The plan names no milestone for resolving shared workers.

## Shared blueprints

- Codes: `policy.blueprint-extends-unsupported` (error), `policy.imported-scope-unsupported` (error)

The spec allows `blueprint.extends`, and stages that import a shared scope with `extends`. fctl v1 cannot resolve shared blueprints, so both are errors. The `params`, `staffing`, `workers` and `gateOverrides` keys that go with an `extends` are covered by that error and are not reported separately.

Instead: write the root scope inline with `worker`, `start` and `stages`, and replace an imported scope with an inline nested scope. Imported scopes are deferred; the plan names no milestone for blueprint `extends`.

## Runners

- Codes: `policy.runner-os-unsupported` (error), `policy.computer-use-unsupported` (error)

The spec allows runners for macOS and Windows, and `capabilities.computerUse`. fctl v1 runs every sandbox in local Docker on Linux, so a runner whose `platform.os` is not `linux` is an error, and so is `computerUse: true`. A runner with `computerUse: false` is accepted. Every runner file is checked, referenced or not.

Instead: use a Linux runner, with `platform.os` set to `linux` (or omitted) and `platform.linux.dockerImage`. macOS, Windows, `computerUse` and a Kubernetes backend are deferred.

This is about the runner's platform, not your machine: fctl itself runs on macOS hosts with Docker Desktop, OrbStack or Colima, where the sandboxes are Linux containers ([install.md](install.md#supported-hosts)).

## Network policy

Network policies are supported since M4, including deny-all `networkPolicy: {}` and host allowlists, enforced through fctl's egress proxy. The code `policy.network-policy-unsupported` no longer exists; `fctl validate` checks policies with `network.*` codes instead. See [network.md](network.md).

## Harnesses

- Codes: `policy.harness-unsupported` (error), `policy.reasoning-level-unsupported` (error)

The spec allows any `harness.type`. fctl v1 supports `claude-code` and `copilot` (GitHub Copilot CLI), so any other value is an error wherever a harness appears: `workerDefaults`, workers, automations and benchmark configurations. A `type` of `null` inherits and is accepted.

Instead: use one of the two, or set `model` instead of `harness`, which means Claude Code running that model. Other harnesses are deferred and will arrive as adapters behind the same interface.

The spec also allows any `harness.reasoningLevel`. Claude Code takes `low`,
`medium`, `high`, `xhigh` and `max`, and fctl also reads `minimal` as `low` and
`maximum` as `max`. Copilot CLI takes `none`, `minimal`, `low`, `medium`,
`high`, `xhigh` and `max`, with `maximum` read as `max`. Case is ignored. Any
other value is an error. `null` or `""` clears an inherited level.

Copilot CLI workers have no subagents ([harnesses.md](harnesses.md#copilot-cli)).

## Secret names

- Codes: `policy.secret-name-not-env` (error)

The spec allows any string as a secret name. fctl v1 hands each secret to the sandbox as an environment variable of the same name, so every secret name a factory uses must be a valid variable name: letters, digits and underscores, not starting with a digit (`^[A-Za-z_][A-Za-z0-9_]*$`). The check covers the `secrets` lists of `workerDefaults`, `scorerDefaults`, workers, automations and scorers, and `harness.auth.secretName` wherever a harness appears. The factory's own `secrets` declarations are not reported separately; a bad name is reported where it is used.

Names that start with `fctl.`, such as the Claude Code token stored by `fctl auth login`, are fctl's own and can never be declared by a factory.

Instead: rename the secret, for example `sentry-dsn` to `SENTRY_DSN`, and store its value under the new name (`fctl secrets set SENTRY_DSN`). Mounting secrets as files, which would allow other names, is not planned.

## Code forges

- Codes: `policy.code-forge-unsupported` (error)

The spec allows several code forges. fctl v1 works with one repository on GitHub, so any `codeForges` entry or repository `codeForge` other than `github` is an error. The same holds for benchmark `startingRepoRefs`: an object pin must use `codeForge: github`, and a shorthand pin must be on `github.com`. Forge names are matched exactly, so `GitHub` is reported; hosts are matched without regard to case.

A `requiredRepos` entry or hook `repository` that names a non-GitHub forge is not reported on its own: it either matches a declared repository, which is reported where it is declared, or it fails the usual repository checks.

Instead: use `github` everywhere. The plan names no milestone for other forges.

## Benchmark pins

- Codes: `policy.bench-pin-repo-undeclared` (error)

The spec lets a benchmark task's `startingRepoRefs` pin any repository. fctl clones only the repositories a factory declares, into their declared directory layout, so a pin must name a repository in `factory.yaml`'s `repositories`, matched on owner and name without regard to case. A pinned repository declared with `deferred: true` is cloned for that task's trials even though ordinary runs leave it out.

Instead: declare the repository, with `deferred: true` if ordinary runs should not clone it. Cloning undeclared repositories is not planned.

## The correctness scorer

- Codes: `policy.scorer-name-reserved` (error)

fctl judges every benchmark trial against its task's `successCriteria` with a built-in scorer named `correctness` (labels `pass`, `partial` and `fail`; it passes only on `pass`). Scores are kept and reported by scorer name, so in a factory with benchmark suites a scorer of its own named `correctness`, or in `scorers/correctness/`, would mix with the built-in's. The spec reserves no scorer names; fctl does, and only when the factory has suites.

Instead: rename the scorer and its directory, for example to `criteria`. To change how correctness is judged, set the suite's `correctnessScorer` (`model`, `runner`) or `scorerDefaults`; the rubric itself is fctl's, written around each task's `successCriteria`.

## Scorer tools

- Codes: `policy.scorer-tools-without-runner` (warning)

A scorer with no `runner` (its own or from `scorerDefaults`) is judged by a classification call: one model call on a written dossier of the target, with no tools. Secrets and MCP servers on such a scorer are never used, so fctl warns. A scorer with a runner is judged by an agent session in a sandbox on that runner, with its secrets as environment variables and its MCP servers configured ([scoring.md](scoring.md)).

Instead: give the scorer, or `scorerDefaults`, a `runner`, or remove its `secrets` and `mcpServers`.

## Scorers and benchmarks

- Codes: none of its own (see [Benchmark pins](#benchmark-pins), [The correctness scorer](#the-correctness-scorer) and [Scorer tools](#scorer-tools))

fctl v1 runs scorers and benchmark suites from the terminal. A finished run is scored automatically when the factory has scorers, and `fctl score` scores a saved run again ([scoring.md](scoring.md)). `fctl bench run` runs a suite's tasks from their pinned commits once per configuration, `fctl bench report` compares the configurations, and `fctl bench add --from-run` turns a real run into a task ([benchmarks.md](benchmarks.md)). The limits are in the sections above: the built-in `correctness` scorer reserves its name, a scorer's tools need a runner, and pins must name declared repositories.

Not in v1: self-improvement loops. Nothing reads scores or benchmark results to change a factory; comparing configurations and editing the factory is left to a person. Scores also never gate a run: a run's status is the same whether its scores pass or fail.

## Automations and webhooks

- Codes: `policy.automation-will-not-fire` (warning), `policy.webhook-will-not-fire` (warning)

fctl v1 parses and validates automations and webhooks but does not run them. It has no trigger runtime and no `fctl serve`, so an enabled automation never fires and an enabled webhook never receives a delivery. Both are warnings, and warnings alone do not fail validation unless you pass `--strict`. A file with `enabled: false` is not reported.

Instead: start the work from the terminal, or queue it as a GitHub issue and run `fctl backlog run` ([backlog.md](backlog.md)). Set `enabled: false` to silence the warning. Event, cron and webhook triggers, and `fctl serve`, are deferred.

## Blueprint runs

- Codes: none

fctl v1 runs every blueprint that validates, so no `policy.*` code covers blueprints beyond the shared blueprints above. A few limits apply at run time without failing validation. Gates are asked on the terminal running fctl, or answered later with `fctl runs resume <id> --answer`; nothing answers them from a pull request, a webhook or chat. A run for an issue also takes a `/fctl` comment, read by the next `fctl backlog run`. Parallel scopes start every job at once, with no cap on how many sandboxes run side by side. Routing and gate decisions use the foreman's model and system prompt. [blueprints.md](blueprints.md) describes how a run walks a blueprint.
