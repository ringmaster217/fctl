---
name: Quality
workers: [builder, reviewer]
labels:
  - value: approve
    score: 1
  - value: borderline
    score: 0.5
  - value: block
    score: 0
passingScore: 0.5
runner: gpu
---
Rate the quality.
