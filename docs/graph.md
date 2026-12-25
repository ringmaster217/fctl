# `fctl graph`

## Usage

```text
fctl graph [--factory <dir>] [--format mermaid|dot] [--force] [--output text|json]
```

`graph` prints the blueprint in `factory.yaml` as a diagram on stdout. `--format` is `mermaid` (the default) or `dot` (Graphviz). `--force` draws a factory that fails validation. `--factory` and `--output` are global; `--format` and `--force` belong to `graph`.

## Reading the diagram

| Element | Meaning | Mermaid | DOT |
| --- | --- | --- | --- |
| Scope box | One scope, titled `blueprint, driven by <worker>` (root) or `<stage>, driven by <worker> (child run)`; `, parallel` and `, read-only` follow the stage when its `x-fctl` sets them | subgraph | cluster |
| `start`, `end` | The entry and exit of a scope; every scope has its own | stadium | oval |
| Inline stage | A stage the scope's worker runs in its own session | rounded box | box with rounded corners |
| Child-run stage | A stage that starts a child run of another worker | subroutine box (double side bars) | box with a double border |
| Script stage | A leaf stage with `x-fctl.script`: runs the script, no agent (`script stage: <worker>`, then `script: <command or file>`) | trapezoid | dashed box with rounded corners |
| Imported scope | A stage that imports a scope (only with `--force`; fctl v1 rejects it) | parallelogram | component |
| Gate | A gate of the stage it hangs off, on a dotted line | hexagon | note |
| `not in this scope: <name>` | An edge target that is no stage of the scope (only with `--force`) | rectangle | dashed box |

Rules:

- Edges into a nested scope enter at its `start`, and the scope's own `to` leaves from its `end`. A scope stage has no box of its own, its scope box is the stage; its gates hang off its `end`.
- Conditional edges are labelled `(1) <condition>`, `(2) ...` in evaluation order: the first condition that holds wins. Even a single conditional edge is numbered.
- Gates are numbered in the order they are checked (`gate 1: <name>`) and say `always opens` when they have no `when`. A script gate says `script: <command or file>` instead.
- A parallel scope (`x-fctl: {parallel: true}`) is drawn as it runs: its `start` links to every job and every job links to its `end`, with no links between jobs. The chain it is written as is not drawn. (With `--force`, a parallel scope with an edge to an unknown stage is drawn as written.)
- An edge with `x-fctl.exitCode` is labelled `(1) exit 0: <condition>`, `(2) exit 1, 2: ...` or `(3) exit any: ...`.
- A leaf stage that is read-only (`x-fctl.readOnly` on it or on a scope around it) has a `read-only` line. Jobs of a parallel scope are always child runs.
- Condition text is joined onto one line and wrapped at 40 characters. A stage with a display name shows as `Display name (stage-name)`.
- Names and conditions are escaped for each format (Mermaid entity codes such as `#34;` for a quote), so any legal stage name draws. Node IDs are generated (`s<n>_<name>`), never the stage name itself.

## Example

The README blueprint, as Mermaid:

```text
flowchart TD
    subgraph root["blueprint, driven by foreman"]
        root_start(["start"])
        s1_triage[["triage<br/>child run: task-worker"]]
        s2_spec[["spec<br/>child run: task-worker"]]
        s2_spec_gate1{{"gate 1: schema_signoff<br/>when: The proposed change modifies a<br/>database schema or public API contract."}}
        s3_implement[["implement<br/>child run: task-worker"]]
        s4_handoff("handoff<br/>inline: foreman")
        root_end(["end"])
    end
    root_start --> s1_triage
    s1_triage -->|"(1) A spec is needed, or the requester<br/>asked for one."| s2_spec
    s1_triage -->|"(2) Well-defined single-service change,<br/>no spec needed."| s3_implement
    s1_triage -->|"(3) Simple question or unclear ask;<br/>respond directly."| s4_handoff
    s2_spec -->|"(1) The spec is approved and ready to<br/>build."| s3_implement
    s2_spec -->|"(2) The gate or requester returned<br/>'revise' with feedback. Keep revising."| s2_spec
    s3_implement --> s4_handoff
    s4_handoff --> root_end
    s2_spec -.- s2_spec_gate1
```

and as DOT:

```text
digraph blueprint {
    rankdir=TB;
    subgraph cluster_root {
        label="blueprint, driven by foreman";
        root_start [label="start", shape=oval];
        s1_triage [label="triage\nchild run: task-worker", shape=box, peripheries=2];
        s2_spec [label="spec\nchild run: task-worker", shape=box, peripheries=2];
        s2_spec_gate1 [label="gate 1: schema_signoff\nwhen: The proposed change modifies a\ndatabase schema or public API contract.", shape=note];
        s3_implement [label="implement\nchild run: task-worker", shape=box, peripheries=2];
        s4_handoff [label="handoff\ninline: foreman", shape=box, style=rounded];
        root_end [label="end", shape=oval];
    }
    root_start -> s1_triage;
    s1_triage -> s2_spec [label="(1) A spec is needed, or the requester\nasked for one."];
    s1_triage -> s3_implement [label="(2) Well-defined single-service change,\nno spec needed."];
    s1_triage -> s4_handoff [label="(3) Simple question or unclear ask;\nrespond directly."];
    s2_spec -> s3_implement [label="(1) The spec is approved and ready to\nbuild."];
    s2_spec -> s2_spec [label="(2) The gate or requester returned\n'revise' with feedback. Keep revising."];
    s3_implement -> s4_handoff;
    s4_handoff -> root_end;
    s2_spec -> s2_spec_gate1 [style=dotted, arrowhead=none];
}
```

## Using it

- Mermaid: paste the output into a fenced code block with language `mermaid` in any GitHub Markdown file, issue or pull request, and GitHub draws it.
- Graphviz: `fctl graph --format dot | dot -Tsvg > blueprint.svg`.

## Invalid factories

`graph` runs the same checks as `fctl validate` first. A factory with errors is refused: the validation report goes to stderr, followed by the reason, and the exit code is 1. Warnings do not block drawing and are not printed (`fctl validate` shows them).

`--force` draws the blueprint anyway, with the report and the line `fctl: the factory has errors; drawing the blueprint anyway because of --force` on stderr. A forced draw exits 0: you asked for a drawing and got one, so `fctl graph --force > flow.mmd` works in scripts. Use `fctl validate` for validity.

The graph can still be built when `factory.yaml` loaded (it exists, parses, passes its schema and has a supported `schemaVersion`) and its blueprint is written inline instead of extending a shared blueprint. A schema error anywhere in `factory.yaml`, even outside `blueprint`, therefore makes the blueprint unreadable. Everything else still draws: unknown workers, edges to unknown stages or to stages of another scope (a `not in this scope` placeholder), duplicate stage names, worker nesting faults, a start edge to `end`, an unreachable `end`, missing prompt files, imported-scope stages, and errors in any other file.

A factory with no blueprint exits 1 with `factory.yaml has no blueprint, so there is nothing to draw`, valid or not.

## Exit codes

| Code | Meaning |
| --- | --- |
| 0 | A diagram was printed |
| 1 | Nothing was drawn: no blueprint, a factory with errors without `--force`, or a factory whose blueprint cannot be read even with `--force` |
| 2 | Usage or internal error: a bad `--format` or `--output`, an unreadable directory |

## JSON output

`--output json` prints one object on stdout in every case that does not exit 2, and nothing on stderr:

```json
{
  "summary": {"valid": true, "errors": 0, "warnings": 0, "files": 3},
  "diagnostics": [],
  "format": "mermaid",
  "force": false,
  "diagram": "flowchart TD\n    subgraph root[...]\n",
  "reason": "..."
}
```

`diagram` is exactly the text of text mode, or `null` when nothing is drawn; `reason` is present only when `diagram` is `null`. `force` repeats the flag. `summary.valid` is true when there are no errors. `diagnostics` is `[]` when empty. HTML escaping is off, so `<br/>` stays readable.
