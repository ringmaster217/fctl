---
name: Review
workers: [builder]
runner: linux
labels:
  - value: good
    score: 1
  - value: bad
    score: 0
passingScore: 1
---
A sandboxed judge runs under the factory's top-level policy.
