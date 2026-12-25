---
name: crash-investigation
description: Investigate production crash alerts and stack traces to identify the owning code path and root cause before proposing a fix.
---

# Crash Investigation

Establish what is true from evidence before recommending a code change:

1. Inspect the alert payload, stack trace, and recent commits touching the failing frames.
2. Locate the exact repository and module responsible for the crash.
3. Distinguish confirmed root causes from hypotheses.
4. Report the root cause, blast radius, confidence level, and recommended next stage.
