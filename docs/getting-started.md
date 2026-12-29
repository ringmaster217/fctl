# Getting started

This guide goes from nothing to a draft pull request on your own repository.
It takes about half an hour, most of it spent on the runner image and the
foreman's prompt.

You need:

- fctl installed ([install.md](install.md)) and Docker running;
- a seat for the agent: either a Claude seat that can create a Claude Code
  token with `claude setup-token` (on a Claude Enterprise or Team plan, ask
  your admin if you are not sure), or a GitHub Copilot seat;
- a GitHub repository you can push to, and a fine-grained token for it
  ([auth.md](auth.md#the-github-token)).

The commands below use `acme/widget` as the repository. Use your own.

## 1. Check your machine

```sh
fctl doctor
```

`fctl doctor` checks Docker, disk space, the images fctl needs and your git
identity. Outside a factory it skips the factory checks. Fix anything marked
`FAIL`: each line has a hint, and [troubleshooting.md](troubleshooting.md)
explains each one.

## 2. Create the factory

A factory is a directory of YAML and Markdown files that says who works on
your repository and how. It belongs in its own git repository, not inside the
one it works on, so that changing the factory never changes the code.

<!-- docs-test -->
```sh
fctl init widget-factory --repo acme/widget
cd widget-factory
git init --quiet
fctl validate
```

`fctl init` writes three files ([init.md](init.md) explains each setting):

- `factory.yaml`: the repository, the default model (Claude Sonnet 5.5) and
  delivery mode (`draft-pr`);
- `workers/foreman/worker.md`: the foreman, the worker that takes every task,
  and its prompt;
- `runners/linux.yaml`: the sandbox the foreman runs in.

### With a Copilot seat

`fctl init` writes a Claude Code factory. To run it on GitHub Copilot CLI
instead, change two lines in `factory.yaml`:

```yaml
workerDefaults:
  harness:
    type: copilot
    model: claude-sonnet-5.5   # a Copilot model ID
```

To give one worker another model, write `harness: {model: <id>}`, not
`model: <id>`: in the spec, a bare `model` means Claude Code
([harnesses.md](harnesses.md#choosing-a-harness)).

## 3. Pick a runner image

The runner's Docker image is where the agent builds and tests your code, so it
needs your project's toolchain. fctl brings the harness itself. The image only
has to have glibc (so not Alpine), `sh` and `git`
([sandbox.md](sandbox.md#what-a-runner-image-must-contain)).

`fctl init` picks `node:24-trixie`, which suits a Node.js project. For other
stacks, the best choice is usually the image your CI already builds with.
Otherwise, the full (not `-slim`) Debian variants of the official language
images, such as `python:3.13-trixie` or `golang:1.27-trixie`, come with
`git`. For anything else, write a `Dockerfile` `FROM debian:trixie` that
installs your toolchain and `git`, build it, and use its tag (no registry
needed, [sandbox.md](sandbox.md#local-and-custom-images)). System packages have
to be in the image: `setupCommands` do not run as root, so `apt-get` fails
there.

Put the image and the commands that prepare a checkout in
`runners/linux.yaml`:

```yaml
description: Python 3.13 with the project's dependencies.
setupCommands:
  - pip install -e '.[test]'
platform:
  os: linux
  linux:
    dockerImage: python:3.13-trixie
```

`setupCommands` run in the repository's checkout before the agent starts.
`fctl runner shell` opens a shell in the sandbox the way a run builds it, so
you can see whether the tests pass in it before an agent tries:

```sh
fctl runner shell -- sh -c 'cd /workspace/widget && pytest -q'
```

Pin a digest (`python:3.13-trixie@sha256:...`) once it works, so every run
uses the same image.

## 4. Write the foreman's prompt

The text after the front matter in `workers/foreman/worker.md` is the
foreman's prompt. The generated one describes a careful way of working. Add
what a new engineer on your team would need to know:

- what the repository is and how it is laid out;
- how to run the tests, linters and build, and which must pass;
- conventions: commit messages, where tests go, what not to touch.

Keep it short and specific. The foreman reads the repository itself, so it
does not need a tour of every file.

## 5. Store the tokens

With a Claude seat:

```sh
claude setup-token     # in a terminal where Claude Code is signed in
fctl auth login        # paste the token it printed
fctl auth github       # paste the fine-grained GitHub token
fctl auth check        # the preflight every run starts with
```

With a Copilot seat, first create a second fine-grained token with only the
**Copilot Requests** account permission ([auth.md](auth.md#the-copilot-token)):

```sh
fctl auth login --harness copilot   # paste the Copilot token
fctl auth github                    # paste the repository's GitHub token
fctl auth check
```

The tokens are stored in `~/.fctl/secrets.yaml`, readable only by you, and
masked in everything fctl writes ([auth.md](auth.md), [security.md](security.md)).
`fctl auth check` makes a small model call from your runner image and checks
the GitHub token's access to `acme/widget`.

## 6. Validate

<!-- docs-test -->
```sh
fctl validate
fctl validate --explain
```

`fctl validate` checks the factory against the Open Factory Spec and fctl's
limits, and prints each error with its file and line. `--explain` shows what
each worker ends up with (model, runner, secrets, network access) and which
file each value came from ([validate.md](validate.md)).

## 7. Run a task

Commit the factory first. fctl records the factory's commit with every run.

```sh
git add -A && git commit -m "Add the widget factory"
fctl run "Fix the typo in the README's install section"
```

fctl clones `acme/widget` into a fresh sandbox, runs the setup commands,
gives the foreman the task, commits what it changed and opens a **draft**
pull request. The terminal shows each phase and what the agent is doing. When
it finishes, it prints the pull request's URL. Start with a small, clear
task.

To ask a question without changing anything, deliver a report instead:

```sh
fctl run --deliver report "Where is the retry logic, and what does it retry?"
```

## 8. Read the run

```sh
fctl runs list
fctl runs show 0abcdef     # the ID fctl printed; any unique prefix works
fctl runs logs 0abcdef     # the agent's messages and tool calls
```

`fctl runs show` prints the task, the outcome and the pull request, how long
each phase took, the setup output, the token usage and cost, and the agent's
summary. If the run failed, it says why and what to do next, and
[troubleshooting.md](troubleshooting.md#run-failures) has a section for each
reason ([run.md](run.md#looking-at-runs)).

## Next steps

### Add a blueprint

A blueprint splits work into stages with different workers: here the foreman
implements and a reviewer, in its own session, reads the change before it is
delivered. The stages before the review use `delivery: report`, so the pull
request opens only in `publish`, after approval.

<!-- docs-test -->
```sh
mkdir -p workers/reviewer
cat > workers/reviewer/worker.md <<'EOF'
---
workerRole: review
---
You review the change on this branch. Read the task, the commits since the
task began and the tests. Change nothing. Finish with "approved" or with the
changes you want, each with a file and line.
EOF
cat >> factory.yaml <<'EOF'
blueprint:
  worker: foreman
  start:
    to: implement
  stages:
    implement:
      worker: foreman
      prompt: Do the task, run the tests and commit the change.
      x-fctl: { delivery: report }
      to: review
    review:
      worker: reviewer
      prompt: Review the commits since the task began.
      x-fctl: { readOnly: true }
      to:
        - stage: implement
          when: The reviewer asked for changes.
        - stage: publish
          when: The reviewer approved the change.
    publish:
      worker: foreman
      prompt: Change nothing. Return a pull request title and body as pr.title and pr.body.
      x-fctl: { delivery: draft-pr }
      to: end
EOF
fctl validate
fctl graph
```

`fctl graph` prints the blueprint as a Mermaid diagram (`--format dot` for
Graphviz). [blueprints.md](blueprints.md) explains how a run walks it, and
[x-fctl.md](x-fctl.md) covers gates, parallel stages and scripts.

### Limit the network

Add a `networkPolicy` so the sandboxes reach only the hosts they need: the
model API plus, say, your package registry.

```yaml
# factory.yaml
networkPolicy:
  allowedHosts: [pypi.org, files.pythonhosted.org]
```

[network.md](network.md) lists the hosts common toolchains need and shows how
to find what a run was denied.

### Score runs and compare configurations

Scorers judge each finished run: whether it did the task, and how carefully
([scoring.md](scoring.md)). A benchmark suite runs a set of tasks against
several models or prompts and compares the results
([benchmarks.md](benchmarks.md)).

### Protect the factory repository

Once the factory is in a repository your team shares, protect its default
branch, require a review, and require a check that runs
`fctl validate --strict`. [security.md](security.md#protecting-the-factory-repository)
explains why and has a GitHub Actions workflow for the check.

### When something goes wrong

`fctl doctor` inside the factory checks everything a run needs, including
the tokens and the repository access. [troubleshooting.md](troubleshooting.md)
covers every error code. Include `fctl version` in bug reports.
