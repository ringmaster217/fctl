# GitHub issues as a backlog

Label an issue in one of the factory's repositories, and fctl works it: it
runs the task, opens a pull request that closes the issue, and reports back on
the issue. Nothing runs on its own. fctl reads the backlog when you ask, or
keeps reading it while [`--watch`](#watch-the-backlog) runs.

```sh
fctl run --issue 42                  # one issue; owner/name#42 or its URL too
fctl backlog list                    # ready, blocked and waiting (--all: every status)
fctl backlog run --limit 3           # work ready issues one at a time, then exit
fctl backlog run --watch             # keep checking for ready issues
```

The GitHub token needs **Issues: read and write** on the repositories, beside
what a run already needs ([auth.md](auth.md)).

## Which issues are worked

`fctl backlog` reads every repository `factory.yaml` declares, deferred ones
too. An issue is ready when it is open, carries the backlog's label (`fctl`, or
[`x-fctl.backlog.label`](x-fctl.md#backloglabel)), has no status label and
no open issue blocks it. Issues are worked oldest first.

Blocking is GitHub's issue dependencies: an issue's **Blocked by**
relationship. Text such as "blocked by #12" in the body does not count. Any
open blocker counts, whether or not it is in the backlog or in one of the
factory's repositories. The issue becomes ready once every blocker is closed.
A run that succeeds does not close its issue: merging the pull request does,
and in `report` mode you close it yourself. `fctl backlog list` shows a held
issue as `blocked`.

fctl records where each issue stands in a status label:

| Label | Meaning |
| --- | --- |
| `fctl:running` | a run has claimed the issue |
| `fctl:waiting` | the run is waiting for a gate's answer |
| `fctl:done` | the run succeeded |
| `fctl:failed` | the run failed or was cancelled |

To queue an issue again, remove its status label.

`fctl run --issue` does not need the backlog's label, since naming the issue is
your approval. It runs a blocked issue for the same reason, and refuses one
that is running or waiting.

## The task

The task is the issue's title, its body, and the comments of people with write
access to the repository. Other people's comments are left out, as are fctl's
own. It is read once, when the run claims the issue: later edits do not change
the run, not even a resumed one.

The run clones the issue's repository even when the factory declares it as
deferred. An issue run cannot use `update-pr`.

## What fctl writes to the issue

Every comment starts by saying where it comes from: the blueprint stage, the
worker (the agent) with its model, and the run, such as
**fctl** · stage `implement` · worker `builder` (`claude-sonnet-5-5`) · run
`0abc…`. The first comment, written before any stage starts, names the run's
worker. A comment about a cancelled or interrupted run has no model.

- A comment when a run starts.
- The pull request's body says `Closes owner/name#42` in the issue's
  repository, so merging it closes the issue. Pull requests in other
  repositories say `Refs`.
- When the run succeeds, a comment with the pull request links, or with the
  report when the delivery mode is `report`.
- When it fails, a comment with the reason and what to do about it.

Secret values are masked in every comment ([security.md](security.md)). In
`report` mode on a public repository, the whole report is public.

If GitHub refuses the first label, the run does not start. A later update that
fails is recorded in the run's log (`fctl runs logs`) and changes nothing else.

## Gates

`fctl backlog run` never asks a gate on the terminal. It posts the question on
the issue and moves on. The comment holds, in order:

- the gate's prompt;
- the stage's questions, numbered, with their context, options and
  recommendation;
- how to answer;
- the stage's summary;
- the files the stage named in its artifacts, collapsed
  ([run.md](run.md#what-a-gate-shows)). A file that does not fit in the comment
  is cut, and the comment says what it is stored as;
- any pull request the run has opened so far.

To answer, someone with write access comments:

```text
/fctl approved, but keep the old flag as an alias
```

The next `fctl backlog run`, or the next check of a `--watch`, finds the reply and resumes the run. Only a comment
that starts with `/fctl` answers, so discussion on the issue is never taken as
an answer. The first such comment after the question counts.

`fctl runs resume <id> --answer "..."` still works.

## What `fctl backlog run` does

1. Marks issues `failed` whose run on this machine died.
2. Resumes waiting runs that have a reply.
3. Runs ready issues.

`--limit` caps how many runs steps 2 and 3 start. A failed run does not stop
the loop. A failed preflight, an invalid factory, a rejected token, a rate
limit on a run or Ctrl-C does.

A waiting run whose factory changed since it started is skipped; resume it with
`fctl runs resume <id> --allow-factory-change`.

## Watch the backlog

```sh
fctl backlog run --watch                 # check every 5 minutes
fctl backlog run --watch --interval 1m   # 10s at least
```

With `--watch`, fctl does the three steps above, waits `--interval` and starts
over. The wait is counted from the end of the last run. It runs in the
foreground until:

- you press Ctrl-C or send SIGTERM (exit code 130);
- it has started `--limit` runs, counted over all checks;
- something above stops the loop.

If GitHub cannot be read for a reason that may pass, such as a network failure,
a server error or the API rate limit, fctl prints a warning and tries again at
the next check. A rejected token, a missing permission or a repository it
cannot find ends the watch. So does a GitHub failure while a run is starting.

A waiting run that cannot be resumed is reported once and then left alone.
fctl reads the factory's repositories and backlog label when it starts, so
restart it after you change them.

## Limits

- Run state is on one machine. Only the machine that started a run picks up
  its gate replies.
- Claiming an issue by label is not atomic. Do not run `fctl backlog run` for
  the same repositories on two machines at once.
- Issue text reaches the agent as its task. Read an issue before you label it:
  its author can still edit it between the labelling and the run.
