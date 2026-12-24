## Trio

- bench run: 0b03000 (finished, 2026-12-22 10:00)
- factory: 0123456789ab (dirty)
- unpinned: acme/docs started from the default branch in some trials

| configuration | trials | pass rate | correctness | Care | incomplete | errored | median | tokens | cost (mean) | cost (total) | judging |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| sonnet | 6 | 50% (3/6) | 0.58 ± 0.49 | 0.60, 60% pass | 1 | 0 | 1m8s | 13k | $0.21 | $1.26 | $0.25 |
| opus | 6 | 100% (4/4) | 1.00 ± 0.00 | 1.00, 100% pass | 0 | 2 | 1m24s | 14k | $0.87 | $4.42 | $0.25 |

### By task

| task | sonnet | opus |
| --- | --- | --- |
| alpha | 2/3 passed, 0.83 ± 0.29 | 3/3 passed, 1.00 ± 0.00 |
| beta | 1/3 passed, 0.33 ± 0.58 | 1/1 passed, 1.00 (2 errored) |
