---
displayName: Scheduled sweeps
worker: foreman
triggers:
  - provider: schedule
    event: cron_fired
    schedule:
      name: nightly
      cron: "0 3 * * *"
  - provider: schedule
    event: cron_fired
    schedule:
      name: weekly
      cron: "0 6 * * 1"
  - provider: schedule
    event: cron_fired
    schedule:
      cron: "@hourly"
---
Sweep the repositories.
