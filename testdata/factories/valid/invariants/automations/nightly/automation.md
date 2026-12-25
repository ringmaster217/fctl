---
worker: builder
runner: gpu
requiredRepos:
  - owner: acme
    name: docs
triggers:
  - provider: schedule
    event: cron_fired
    schedule:
      cron: "0 3 * * *"
  - provider: schedule
    event: cron_fired
    schedule:
      name: weekly
      cron: "@weekly"
  - provider: github
    event: issue_labeled
---
Run the job.
