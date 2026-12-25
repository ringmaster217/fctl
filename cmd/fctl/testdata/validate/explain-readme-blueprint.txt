worker foreman (workers/foreman/worker.md)
  role                    foreman
  harness.type            claude-code        factory.yaml:8:5 (workerDefaults)
  harness.model           claude-sonnet-4-5  factory.yaml:9:5 (workerDefaults)
  harness.reasoningLevel  (unset)
  harness.auth            (unset)
  runner                  (unset)
  secrets                 (unset)
  mcpServers              (unset)
  networkPolicy           (unset)
  egress                  full (no networkPolicy applies)
  hooks                   (unset)
  factoryHooks            (unset)
  repositories            acme/app           factory.yaml:4:5 (factory)
  skills                  (none)

worker task-worker (workers/task-worker/worker.md)
  role                    implement
  harness.type            claude-code        factory.yaml:8:5 (workerDefaults)
  harness.model           claude-sonnet-4-5  factory.yaml:9:5 (workerDefaults)
  harness.reasoningLevel  (unset)
  harness.auth            (unset)
  runner                  (unset)
  secrets                 (unset)
  mcpServers              (unset)
  networkPolicy           (unset)
  egress                  full (no networkPolicy applies)
  hooks                   (unset)
  factoryHooks            (unset)
  repositories            acme/app           factory.yaml:4:5 (factory)
  skills                  (none)

blueprint
  maxStageVisits          5                  (default)

stage triage
  runs                    child
  worker                  task-worker        factory.yaml:16:15 (stage)
  delivery                draft-pr           (default)

stage spec
  runs                    child
  worker                  task-worker        factory.yaml:28:15 (stage)
  delivery                draft-pr           (default)

stage implement
  runs                    child
  worker                  task-worker        factory.yaml:43:15 (stage)
  delivery                draft-pr           (default)

stage handoff
  runs                    inline
  worker                  foreman            factory.yaml:50:15 (stage)
  delivery                draft-pr           (default)

valid: 0 errors, 0 warnings in 3 files
