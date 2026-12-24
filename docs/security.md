# Security

This page covers what fctl does to keep secrets out of what it writes and
prints, and where you still need to be careful. Where secrets come from is in
[secrets.md](secrets.md), the sandbox's isolation is in
[sandbox.md](sandbox.md), and network policies are in [network.md](network.md).

## The secrets fctl knows

A run's **masker** hides every value it knows as `[redacted:<name>]`:

- the GitHub token and each worker's Claude Code token (through its
  `harness.auth`)
- every worker's `secrets`, including the ones a worker's MCP servers use
  through `${NAME}` in `env` or `headers`
- every scorer's `secrets`
- each runner's `registryCredentialSecretName`, both the whole
  `username:token` value and the token alone

It hides each value in these forms:

- the raw value
- standard and URL-safe base64, padded and unpadded
- the base64 pieces that appear when the value is encoded inside a longer
  string, such as an HTTP Basic header
- URL query and path escaping
- the escaped forms inside a JSON string: Go's, with and without HTML
  escaping, and ASCII-only, such as Python's `json.dumps`

Values shorter than 4 bytes are not masked. Streams are masked across write
boundaries, so a value split between two chunks is still caught.

`fctl score` builds the same masker from the factory, so a judge that quotes
a worker's secret is masked too.

## Channels

Every way a secret could leave a run is a channel. The redaction audit
(`TestRedactionAudit` in `cmd/fctl/leak_test.go`, part of `make test`) plants
one canary of each kind of secret listed above, plus a secret that a script
uses. It runs real runs on the fake sandbox backend, sending the canaries
through every channel below, then checks for them in every encoding:

- the state directory
- the factory's `benchmarks/`
- the pull requests opened
- the questions a gate asked
- the stdout and stderr of `fctl run`, `runs show`, `runs logs` (also
  `--raw` and `--egress`), `score`, `bench add` and `bench report`, in text
  and `--output json`

The test fails when a channel in `internal/leaktest.Channels` has no case,
and `TestSecurityDocListsChannels` fails when this table leaves one out.

| Channel | Written to | Masked by |
| --- | --- | --- |
| agent messages | events (store, bus) | the run's masker on each event, before the bus and the store |
| tool input | events | the same |
| tool output | events | the same |
| harness transcript | `transcript.jsonl` artifacts | the store's artifact writer (streaming) |
| result.json | `result.json` artifacts, the run's summary | the store's artifact writer; the record's free-text fields |
| PR title and body | GitHub | `deliver.Request.Mask`, applied before the title is clipped |
| setup output | events, `setup.log` | events: the run's masker; the log: the artifact writer |
| script output | events, `*.script.log` | the same |
| gate prompts | the terminal (the question a person answers) | the run's masker on the question before it is asked |
| gate answers | events, the stage prompts that follow | the run's masker on each event and prompt |
| router reasons | `route` events | the run's masker on each event |
| judge reasons | scores, `score.recorded` events, `fctl score` output | `score.RunPass`, before the score is stored, emitted or printed |
| judge transcripts | `score-*.transcript.jsonl` artifacts | the judge's masker (tokens, scorer secrets, registry credential) |
| phase errors | the run record, `phase.failed` events, the error fctl prints | the record and events: the store and the run's masker; the returned error: the run's masker |
| task text | the run record, `run.started` | the run's masker, built before the first event |
| stage prompts | `*.prompt.md` artifacts | the run's masker |
| bench add task files | `benchmarks/<suite>/tasks/*.yaml` | read from the stored, masked run |
| bench reports | `fctl bench report` output | read from the stored, masked runs |
| egress proxy log | `egress.jsonl` artifacts, `egress.denied` events | the artifact writer; the event's host field |
| fctl stdout and stderr | the terminal | the bus carries masked events; the returned record and error are masked |
| --output json | the terminal | the same |
| state directory | `~/.fctl` | everything above |

## File permissions

The state directory and everything in it are owner-only: directories have
mode 0700 and files have mode 0600. This includes `secrets.yaml`, `fctl.db`
and its WAL files, and every artifact. On every start, fctl checks these
modes. If a copy, an unpacked archive or a umask has loosened one, fctl
changes it back and warns:

```text
fctl: warning: /home/you/.fctl/runs/0abc/transcript.jsonl was readable by others (mode 0644); changed it to 0600
```

fctl refuses to read a secrets file whose mode it cannot fix, such as a file
owned by another user.

## What masking cannot do

- **Unknown values are not masked.** fctl masks only the values it handed out.
  A credential the agent finds in the repository, or one that a tool prints
  after fetching it, is not masked.
- **Transformed values are not masked.** A value the agent hex-encodes,
  reverses, splits across two messages or hashes gets through. The sandbox
  and network policies are the defence against a hostile agent. Masking is
  not.
- **Pushed code is a separate check.** Masking covers what fctl writes, not the
  commits the agent makes. fctl checks the changes before it pushes and blocks
  a push that holds a secret's value (see
  [run.md](run.md#secrets-in-a-diff)).
- **Live containers and kept bundles.** Anyone who can run `docker inspect`
  on a live container sees the secrets in its environment. A run's stored
  git bundles keep whatever the agent committed, including a secret that the
  delivery check then blocked.
- **Your factory files are yours.** A literal token written in `factory.yaml`
  (for example in an MCP server's `headers`) is not a secret fctl knows. Use
  `${NAME}` and list the secret in the worker's `secrets` instead.
