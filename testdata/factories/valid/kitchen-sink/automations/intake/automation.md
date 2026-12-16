---
displayName: null
enabled: false
stage: triage
triggers:
  - provider: github
    event: issue_labeled
    filter:
      labels:
        in: [factory-ready]
      x-not-an-extension: kept as filter data
    x-acme: {source: github}
x-acme: intake
---
Pick up the labeled issue.
