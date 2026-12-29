# fctl

fctl runs coding agents on your repositories from a factory: a directory of
YAML and Markdown that says which workers there are, what each one is told,
which model it uses, which sandbox it runs in and how its work is delivered.
Factories follow the [Open Factory Spec](https://github.com/warpdotdev/open-factory-spec)
0.2.0. fctl validates them, runs tasks with Claude Code or GitHub Copilot CLI in Docker sandboxes
on your machine, and delivers the result as a draft pull request, a local
bundle or a report.

- **One command per task.** `fctl run "Fix the flaky date test"` clones the
  repository into a fresh sandbox, runs your setup, lets the agent work,
  commits and opens a draft pull request.
- **Issues as a backlog.** Label GitHub issues and `fctl backlog run` works
  them one at a time, opens pull requests that close them and takes gate
  answers from issue comments.
- **Blueprints.** Split work into stages with their own workers, gates for a
  person's answer, parallel stages and scripts, and resume a run where it
  stopped.
- **Contained.** Hardened containers, network allowlists through an egress
  proxy, secrets masked in everything fctl writes, and a check that stops a
  push carrying a secret.
- **Measured.** Scorers judge every run. Benchmark suites compare models and
  prompts on the same tasks.

## Demo

```console
$ fctl run "Fix the failing test"
run 0abcdef started: worker foreman, delivery draft-pr (default)
clone: done (1 repository)
setup 1 | added 12 packages
setup: done (1 command)
agent: started
tool Bash: npm test
tool Bash: error: 1 failing
assistant: The test compared against a stale fixture. …
result (result.json): Updated the stale fixture.
commit: done (1 of 1 repository changed)
delivery: opened https://github.com/acme/widget/pull/7
run 0abcdef succeeded · 11k tokens · $0.04
```

## Install

On Linux or macOS, download a release and check it
([docs/install.md](docs/install.md) has every option):

```sh
gh release download --repo ringmaster217/fctl --pattern "fctl_*_$(uname -s | tr A-Z a-z)_$(uname -m | sed 's/x86_64/amd64/;s/aarch64/arm64/').tar.gz" --pattern checksums.txt
sha256sum --check --ignore-missing checksums.txt   # shasum -a 256 -c on macOS
tar -xzf fctl_*.tar.gz fctl && sudo mv fctl /usr/local/bin/
```

Or build it with Go: `go install github.com/ringmaster217/fctl/cmd/fctl@latest`.

fctl needs Docker (Docker Engine 25+ on Linux; Docker Desktop, OrbStack or
Colima on macOS), a Claude seat for `claude setup-token` or a GitHub Copilot
seat, and a GitHub token.

## Quickstart

```sh
fctl init widget-factory --repo acme/widget && cd widget-factory
fctl auth login && fctl auth github     # paste a Claude Code token, then a GitHub token
# With a Copilot seat: set `type: copilot` and a Copilot model in factory.yaml,
# and use `fctl auth login --harness copilot` (docs/getting-started.md).
fctl doctor                             # checks Docker, the tokens and the factory
fctl validate
fctl run "Fix the typo in the README's install section"
```

[docs/getting-started.md](docs/getting-started.md) walks through each step,
including how to pick a runner image for your stack and write the foreman's
prompt.

## Documentation

- [docs/README.md](docs/README.md): every guide and reference page
- [docs/cli/fctl.md](docs/cli/fctl.md): the command reference
- [docs/troubleshooting.md](docs/troubleshooting.md): what each error means and what to do
- [CHANGELOG.md](CHANGELOG.md): what changed in each release

Report a bug with the output of `fctl version` and `fctl doctor`.

## License

fctl is released under the [MIT License](LICENSE).
