# fctl end-to-end target

A small Node.js project with one failing test (`mean` divides by the wrong
count) and a CI check that runs `npm test`. fctl's end-to-end run
(`make e2e` in the fctl repository) asks the factory to fix it.

Do not merge the pull requests the end-to-end run opens: it expects `main` to
keep the failing test, and it closes its pull requests when it finishes.
