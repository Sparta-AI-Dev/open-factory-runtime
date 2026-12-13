---
triggers:
  - provider: schedule
    event: cron_fired
    schedule: {cron: "* * * * *"}
---
Provide a periodic status report.
