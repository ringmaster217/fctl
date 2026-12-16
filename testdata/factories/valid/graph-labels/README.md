# valid/graph-labels

Stage names, display names and conditions that stress `fctl graph`: quotes, `&`, `<>`, `#`, `%%`, `-->`, a backslash, a Markdown list marker (`1. Wrap up`), a backtick, a block-scalar condition, a word longer than the wrap width, the names `End` and `subgraph` (legal, but keywords in Mermaid), Unicode, and two stages whose names give the same ID suffix (`a b`, `a-b`). It has no diagnostics. Its graph goldens live in `pkg/blueprint/testdata/graph/valid/graph-labels.{mmd,dot}`.
