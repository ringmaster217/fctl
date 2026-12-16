---
enabled: false
worker: builder
model: claude-opus-4-1
runner: large
secrets: [LINEAR_TOKEN]
requiredRepos:
  - owner: acme
    name: docs
triggers:
  - provider: linear
    event: issue_created
---
Work the new issue.
