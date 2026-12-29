# Writing a factory's files

This page shows where each file of a factory goes and what a minimal one looks
like. `fctl schema <kind>` lists every field of a file, with descriptions.
After a change, run `fctl validate --strict`, then `fctl validate --explain`
to see that each worker and stage got the settings you meant.

## Layout

| Path | What it is | `fctl schema` |
| --- | --- | --- |
| `factory.yaml` | The factory: repositories, defaults, blueprint. Required | `factory` |
| `workers/<name>/worker.md` | A worker: settings, then its prompt | `worker` |
| `runners/<name>.yaml` | A sandbox | `runner` |
| `stages/**` | Prompt files for blueprint stages | none |
| `skills/<skill>/SKILL.md` | A skill every worker sees | none |
| `workers/<name>/skills/<skill>/SKILL.md` | A skill one worker sees | none |
| `scorers/<name>/scorer.md` | A scorer: settings, then its rubric | `scorer` |
| `benchmarks/<suite>/suite.yaml` | A benchmark suite | `benchmark-suite` |
| `benchmarks/<suite>/tasks/<task>.yaml` | One of its tasks | `benchmark-task` |
| `automations/<name>/automation.md` | A trigger and its prompt (not run by v1) | `automation` |
| `webhooks/<name>.yaml` | A webhook source (not run by v1) | `webhook` |

A name comes from the directory or file name. Use `.yaml`, not `.yml`, and do
not use symlinks. fctl **ignores, without a warning, root files and directories
that are not in this table**, so a misspelled directory such as `worker/` or
`scorer/` does nothing. `fctl validate --explain` shows what was read.

## An example

The files below make one valid factory. Copy the parts you need; only
`factory.yaml` and a foreman are required.

### factory.yaml

<!-- file: factory.yaml -->
```yaml
schemaVersion: "0.2.0"
name: widgets factory
codeForges: [github]
repositories:
  - owner: acme
    name: widgets
workerDefaults:
  harness:
    type: claude-code
    model: claude-sonnet-5-5
  runner: linux
blueprint:
  worker: foreman
  start:
    to: implement
  stages:
    implement:
      worker: builder
      prompt: Make the change the task asks for, with tests.
      x-fctl: { delivery: report }
      to: review
    review:
      worker: reviewer
      prompt: {file: stages/review.md}
      x-fctl: { readOnly: true }
      to:
        - stage: implement
          when: the review asks for changes
        - stage: publish
          when: the review passes
    publish:
      worker: builder
      prompt: >-
        Change nothing. Write the pull request title and body for the commits
        on this branch, and return them as pr.title and pr.body.
      x-fctl: { delivery: draft-pr }
      to: end
```

The blueprint is optional. Without one, `fctl run` gives the task to the
foreman. With one:

- `worker` is the foreman, and `start.to` names the first stage.
- Each stage has a `worker`, a `to`, and either a `prompt` or its own nested
  `start` and `stages`.
- `to` is a stage name, `end`, or a list of `{stage, when}` edges.
- Stage names are unique in the whole blueprint, and cannot be `start`, `end`
  or `foreman`.

### What to know before designing stages

- **Delivery.** A stage with no delivery setting uses the worker's, then the
  factory's, then `draft-pr`, and fctl delivers right after that stage. So set
  `delivery: report` on every stage that runs before the work is reviewed, and
  a PR mode on one stage after the review, as `publish` does above. A PR mode
  on the factory alone is not enough: changes still undelivered when the walk
  ends are only reported.
- **PR title and body** come from `pr.title` and `pr.body` in the
  `result.json` of the stage that delivers (`publish` above), not of an earlier
  stage.
- **Files do not carry over.** Each stage gets a fresh clone plus the run's
  commits. A later stage sees an earlier stage's committed files, its summary
  and its artifact strings, and nothing else. An artifact that is a path gives
  the next stage the path, not the file. To hand over a long plan or report,
  have the stage write it in the repository and commit it.
- **Results are cut at 8 KB** per earlier stage in later prompts (summary,
  artifacts and proposed PR title together). Ask for short summaries.
- **Git.** `origin/<default branch>` is available in every stage, so a
  reviewer can run `git diff origin/main...HEAD`. Do not compare with the local
  `main`, which may already contain the run's commits. Agents have no GitHub
  credentials, so they cannot fetch from a private repository or push.

[blueprints.md](blueprints.md) has the details of each. Gates, parallel stages and scripts are in [blueprints.md](blueprints.md) and
[x-fctl.md](x-fctl.md). Draw the result with `fctl graph`.

### Workers

Exactly one worker has `workerRole: foreman`. The other roles are `triage`,
`spec`, `implement`, `review`, `verify` and `custom` (the default). The
Markdown after the frontmatter is the worker's prompt. A worker inherits
`model` or `harness`, `runner` and more from `workerDefaults`
([resolution.md](resolution.md)).

`harness.type` is `claude-code` (the default) or `copilot`, and
`harness.model` is a model ID of that harness. `model: X` on its own means
Claude Code running X, so in a Copilot factory write `harness: {model: X}`
([harnesses.md](harnesses.md#choosing-a-harness)).

`harness.reasoningLevel` sets the harness's effort. Claude Code takes `low`,
`medium`, `high`, `xhigh` or `max` (`minimal` and `maximum` are accepted for
`low` and `max`). Copilot CLI takes `none`, `minimal`, `low`, `medium`,
`high`, `xhigh` or `max`, and not every model has every level. Leave it out to
use the harness's default.

<!-- file: workers/foreman/worker.md -->
```markdown
---
workerRole: foreman
---
You are the foreman. Do the task, or lead the stages that do it.
```

<!-- file: workers/builder/worker.md -->
```markdown
---
workerRole: implement
---
You write the code.
```

<!-- file: workers/reviewer/worker.md -->
```markdown
---
workerRole: review
model: claude-opus-5-5
---
You review changes. Say clearly whether the change passes.
```

### Runners

<!-- file: runners/linux.yaml -->
```yaml
setupCommands:
  - npm ci
platform:
  os: linux
  linux:
    dockerImage: node:24-trixie
```

fctl v1 runs Linux containers only. `setupCommands` and agents run as an
unprivileged user (uid 1000), so they cannot install system packages:
`apt-get`, `apk` and the like fail. Build those into the image. A locally built
image works by its tag. What an image needs is in
[sandbox.md](sandbox.md#what-a-runner-image-must-contain).

### Stage prompts and skills

<!-- file: stages/review.md -->
```markdown
Review `git diff origin/main...HEAD` against the task. Change nothing. List
anything that must change.
```

<!-- file: skills/lint/SKILL.md -->
```markdown
---
name: lint
description: Run the linters before committing.
---
Run `npm run lint` and fix what it reports.
```

### Scorers

A scorer names exactly one of `workers`, `stages` or `scopeMode: task`. At
least one label must score at or above `passingScore` and one below it. See
[scoring.md](scoring.md).

<!-- file: scorers/quality/scorer.md -->
```markdown
---
name: Change quality
stages: [implement]
labels:
  - value: pass
    score: 1
  - value: fail
    score: 0
passingScore: 1
---
Pass when the change does what the task asked and its tests pass.
```

### Benchmarks

A suite names exactly one of `worker`, `stage` or `scopeMode: task`. Pin each
task to commits with `startingRepoRefs` so that runs compare like with like.
See [benchmarks.md](benchmarks.md).

<!-- file: benchmarks/small/suite.yaml -->
```yaml
name: Small fixes
worker: builder
configurations:
  - name: baseline
  - name: opus
    workers:
      - worker: builder
        model: claude-opus-5-5
tasks:
  - typo
```

<!-- file: benchmarks/small/tasks/typo.yaml -->
```yaml
title: Fix a typo
prompt: Fix the typo in the README's install section.
successCriteria: The typo is fixed and nothing else changes.
startingRepoRefs:
  - github.com:acme/widgets@0123456789abcdef0123456789abcdef01234567
```

### Automations and webhooks

fctl v1 checks these files but never fires them. `enabled: false` keeps
`validate --strict` from warning about that.

<!-- file: automations/nightly/automation.md -->
```markdown
---
enabled: false
triggers:
  - provider: schedule
    event: cron_fired
    schedule:
      cron: "@daily"
---
Check for outdated dependencies.
```

<!-- file: webhooks/deploys.yaml -->
```yaml
enabled: false
secretName: DEPLOY_WEBHOOK_TOKEN
```

## Secrets and network

A worker lists the secrets it needs by name (`secrets: [NPM_TOKEN]`); values
never go in a factory file ([secrets.md](secrets.md)). `networkPolicy` limits
what a sandbox reaches ([network.md](network.md)).

## Extensions

Keys that start with `x-` are allowed on most objects. fctl reads only
`x-fctl` ([x-fctl.md](x-fctl.md)). The spec also allows shared workers and
blueprints (`extends`), hooks, other harnesses and other code forges, which
fctl v1 rejects ([v1-support.md](v1-support.md)).
