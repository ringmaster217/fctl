---
workerRole: foreman
networkPolicy: {}
mcpServers:
  tracker:
    url: https://mcp.tracker.example/sse
  local:
    command: npx
    args: [tracker-mcp]
---
You coordinate the work.
