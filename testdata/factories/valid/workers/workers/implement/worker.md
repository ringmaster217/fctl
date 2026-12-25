---
workerRole: implement
harness:
  type: claude-code
  model: claude-opus-4-1
  auth:
    source: secret
    secretName: CLAUDE_TOKEN
secrets: [NPM_TOKEN, CLAUDE_TOKEN]
mcpServers:
  files:
    command: mcp-files
    args: ["--root", "/workspace"]
requiredRepos:
  - owner: acme
    name: docs
---
You implement scoped changes.
