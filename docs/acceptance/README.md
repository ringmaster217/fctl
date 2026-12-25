# Another-team acceptance

M4 ends when an engineer from outside the fctl team installs fctl from a
release on their own machine, writes a factory for one of their own
repositories by following [getting-started.md](../getting-started.md), and
gets a draft pull request from `fctl run`, with nobody helping
([plan_m4.md](../../plan_m4.md), T88). Each session's friction log is kept
here as `<date>.md`.

No session has been held yet.

## Before the session

1. Freeze the docs and tag a release candidate (`vX.Y.Z-rc.N`, see
   [releasing.md](../releasing.md)). Check that `make e2e` passes, including
   `TestReleaseEndToEnd` against that tag.
2. The volunteer brings their own machine (Linux, or a Mac with Docker
   Desktop, OrbStack or Colima), a repository they can push to, and a Claude
   seat that can run `claude setup-token`.
3. Send them only the release page and [docs/README.md](../README.md).

## During the session

- The volunteer works from the release and the docs alone. The fctl engineer
  watches and does not help, hint or point. If the volunteer is stuck for 15
  minutes, the engineer may unblock them; that step counts as a blocker.
- The engineer writes down every stumble as it happens, in the log below:
  what the volunteer tried, what they expected, what happened, and which page
  they were on.

## After the session

- Fix each blocker, tag a new candidate, and have the volunteer redo the
  blocked step from that candidate. Record the retry in the same log.
- Turn the remaining friction into issues or doc fixes.
- Tag `v1.0.0` once a session ends in a draft pull request with no help
  given.

## Log template

```markdown
# Acceptance session <YYYY-MM-DD>

- Volunteer: <team> (no name needed)
- Host: <OS, architecture, Docker runtime and version>
- Release: <tag>
- Repository: <language and build tool; no private names needed>
- Result: <draft PR opened with no help | blocked at step N>

| Time | Page | What happened | Severity (blocker, friction, note) | Fixed in |
| --- | --- | --- | --- | --- |
| 0:05 | install.md | ... | friction | #123 |
```
