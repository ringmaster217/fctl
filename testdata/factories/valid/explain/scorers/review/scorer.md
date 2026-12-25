---
name: Implementation quality
description: Grades the code stage.
workers: [builder]
output: classification
labels:
  - value: approve
    score: 1.0
    description: Ready to merge.
  - value: revise
    score: 0.5
    description: null
  - value: block
    score: 0
passingScore: 0.8
samplingRate: 50
secrets: [SENTRY_TOKEN]
mcpServers: {}
---
# Rubric

Approve only merge-ready diffs.
