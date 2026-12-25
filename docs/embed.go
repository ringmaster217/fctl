// Package docs holds fctl's guides, embedded so that the binary can print
// them (fctl docs) where this directory is not at hand.
package docs

import "embed"

// Pages is every Markdown page in this directory, not its subdirectories.
//
//go:embed *.md
var Pages embed.FS
