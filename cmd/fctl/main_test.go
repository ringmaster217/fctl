package main

import (
	"os"
	"testing"

	"github.com/ringmaster217/fctl/internal/fsperm"
)

// quietWarn drops fsperm's repairs: t.TempDir's numbered directories are
// 0755, which every store open would otherwise report on stderr.
func quietWarn(string) {}

func TestMain(m *testing.M) {
	fsperm.Warn = quietWarn
	os.Exit(m.Run())
}
