// Package e2e holds fctl's end-to-end acceptance test, M1's exit condition.
// It sits behind the e2e build tag, so make test never runs it: run it with
// make e2e, which needs Docker, a Claude Code setup-token, a GitHub token and
// the target repository described in testdata/e2e/README.md.
package e2e
