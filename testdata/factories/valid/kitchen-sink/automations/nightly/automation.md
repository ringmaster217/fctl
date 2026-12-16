---
displayName: Nightly
enabled: true
worker: builder
harness:
  type: claude-code
  model: claude-sonnet-4-5
runner: linux
secrets: [SENTRY_TOKEN]
mcpServers: {}
requiredRepos:
  - owner: acme
    name: app
triggers:
  - provider: schedule
    event: cron_fired
    schedule:
      name: nightly
      cron: "0 3 * * *"
  - provider: schedule
    event: cron_fired
    schedule:
      cron: "@hourly"
      x-acme: hourly
---
Run the nightly job.
