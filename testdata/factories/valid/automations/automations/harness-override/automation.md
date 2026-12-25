---
enabled: false
worker: builder
harness:
  reasoningLevel: high
runner: null
secrets: []
mcpServers: {}
triggers:
  - provider: webhook
    event: received
    filter:
      webhook: sentry
  - provider: slack
    event: app_mention
---
Handle the event.
