These are Claude Code 2.1.353 `-p --output-format json --json-schema`
results. Each one is `pkg/llm/claudecode/testdata/2.1.353/schema.json`, a
recorded answer, with `structured_output`, `result` and the cost replaced by a
router answer. `edge-outside.json` names a stage outside the enum, which
Claude Code's schema check should prevent: it stands for a misbehaving
backend.
