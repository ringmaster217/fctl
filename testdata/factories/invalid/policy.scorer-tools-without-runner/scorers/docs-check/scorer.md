---
name: Docs check
workers: [foreman]
secrets: [DOCS_TOKEN]
mcpServers:
  docs:
    url: https://docs.example.com/mcp
labels:
  - value: good
    score: 1
  - value: bad
    score: 0
passingScore: 1
---
Did the foreman link the right docs?
