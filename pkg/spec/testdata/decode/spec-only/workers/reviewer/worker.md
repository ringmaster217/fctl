---
extends: warp/core/task-worker@^1
params:
  mode: thorough
  additional_instructions:
    text: Follow the guide.
workerRole: null
spawnableBy: [foreman]
networkPolicy: null
hooks: []
requiredRepos:
  - owner: acme
    name: app
    codeForge: gitlab
    x-acme: 2
---
