---
workerRole: implement
secrets:
  - NPM_TOKEN
  - sentry-dsn
harness:
  auth:
    source: secret
    secretName: claude.token
---
You build.
