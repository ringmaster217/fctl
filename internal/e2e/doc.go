// Package e2e holds fctl's end-to-end acceptance tests: TestEndToEnd, M1's
// exit condition, and TestBlueprintEndToEnd, M2's. They sit behind the e2e
// build tag, so make test never runs them: run them with make e2e, which
// needs Docker, a Claude Code setup-token, a GitHub token and the target
// repository described in testdata/e2e/README.md. The untagged tests here
// check the e2e factories in make test.
package e2e
