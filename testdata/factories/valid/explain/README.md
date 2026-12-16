# valid/explain

A valid factory with no diagnostics, built to exercise what `fctl validate --explain`
shows and no other tree does:

- the builder's `review` skill shadows the factory's `review` skill;
- the foreman's `model:` shorthand sets harness type and model and clears the inherited `reasoningLevel`;
- the builder's `harness.model: ""` (harness default) and `secrets: []` (cleared);
- an automation with no `worker`, so it targets the sole foreman at the `default` level;
- a deferred repository pulled in by `requiredRepos` from the builder, the foreman and the automation (the latter two give an automation two `required by` rows);
- a scorer that inherits `model` and `runner` from `scorerDefaults` and clears `mcpServers`.

The automation is disabled so that no will-not-fire warning is emitted.
