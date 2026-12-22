//go:build !unix

package sqlite

import "os"

// tryLock always succeeds where flock is unavailable, so orphan recovery
// cannot tell live runs from dead ones there. fctl v1 targets Linux and macOS.
func tryLock(*os.File) (bool, error) { return true, nil }
