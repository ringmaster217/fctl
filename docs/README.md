# fctl documentation

## Start here

- [Installing fctl](install.md): supported hosts, requirements, download and
  checksum, upgrading and uninstalling
- [Getting started](getting-started.md): from nothing to a draft pull request
  on your own repository
- [Troubleshooting](troubleshooting.md): every run failure and environment
  error, with what to do, and `fctl doctor`

Every guide is also built into fctl: `fctl docs` lists them.

## Guides

- [Creating a factory](init.md): what `fctl init` writes and why
- [Writing a factory's files](authoring.md): the layout and an example of
  each file, for you or a coding agent
- [Validating a factory](validate.md): errors, warnings and `--explain`
- [Running a task](run.md): delivery modes, output, exit codes, looking at,
  resuming, cancelling and pruning runs
- [GitHub issues as a backlog](backlog.md): `fctl backlog`, status labels
  and answering gates from an issue
- [Blueprints](blueprints.md): how a run walks stages, sessions, gates and
  deliveries
- [Drawing a blueprint](graph.md): `fctl graph`
- [Authentication](auth.md): the Claude Code, Copilot and GitHub tokens
- [Secrets](secrets.md): the secrets workers use, and where they come from
- [Network policies](network.md): allowlists, platform hosts, common host
  sets and debugging denials
- [Scoring](scoring.md): scorers, judges and `fctl score`
- [Benchmarks](benchmarks.md): suites, configurations and reports

## Reference

- [Command reference](cli/fctl.md): every command and flag, generated from
  `fctl --help`
- [The x-fctl extension](x-fctl.md): delivery modes, parallel stages,
  scripts, exit-code routing and benchmark settings
- [Resolution](resolution.md): how worker settings are inherited
- [What v1 does not support](v1-support.md)
- [The sandbox](sandbox.md): containers, volumes, runner images and the tools
  volume
- [Security](security.md): threat model, hardening, tokens, masking, the
  delivery check and protecting the factory repository
- [Harnesses](harnesses.md): the harness interface and the conformance suite
- [Dependencies](dependencies.md): the libraries fctl uses, and their licenses
- [Releasing](releasing.md): how releases are built and verified
- [Another-team acceptance](acceptance/README.md): how M4's acceptance session runs, and its logs
