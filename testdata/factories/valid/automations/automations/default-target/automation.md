---
displayName: Pull request intake
enabled: false
triggers:
  - provider: github
    event: pull_request_opened
    filter:
      repos: [acme/app]
---
Review the new pull request.
