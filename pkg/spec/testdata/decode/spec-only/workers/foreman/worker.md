---
workerRole: foreman
spawnableBy: []
harness:
  type: null
  model: claude-opus-4-1
networkPolicy:
  allowedHosts: [api.github.com]
  deniedHosts: [example.com]
  x-acme: strict
hooks:
  - format: cursor
    path: /opt/hooks
---
You coordinate.
