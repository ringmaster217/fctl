---
name: Stage quality
description: Grades the implement and review stages.
stages: [implement, review]
output: classification
labels:
  - value: excellent
    score: 1
    description: Merge as is.
  - value: good
    score: 0.8
  - value: weak
    score: 0.4
  - value: broken
    score: 0
passingScore: 0.75
runner: null
secrets: []
mcpServers: {}
---
# Rubric

Grade the stage run against the acceptance criteria.
