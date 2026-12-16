---
name: Implementation Code Quality
description: Evaluates whether implementation runs produce merge-ready diffs with test evidence.
stages:
  - implement
labels:
  - value: approve
    score: 1.0
    description: Diff is focused, follows repository conventions, and includes passing test output.
  - value: insufficient_evidence
    score: 0.5
    description: Code change looks plausible, but verification output or edge-case tests are incomplete.
  - value: block
    score: 0.0
    description: Introduces a correctness bug, skips required checks, or modifies out-of-scope files.
passingScore: 0.8
samplingRate: 100
---
# Rubric

Evaluate the completed `implement` stage run as a strict maintainer:

1. Verify that the diff addresses the stated acceptance criteria without unrelated churn.
2. Confirm that unit tests, typechecks, and linters were executed and passed in the transcript.
3. Return `approve` only when the pull request could be merged without follow-up fixes; return `insufficient_evidence` when verification is incomplete; return `block` on correctness or scope issues.
