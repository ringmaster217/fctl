---
triggers:
  - provider: schedule
    event: cron_fired
    schedule:
      cron: "0 3 * * *"
  - provider: schedule
    event: cron_fired
    schedule:
      cron: "@hourly"
---
Run the job.
