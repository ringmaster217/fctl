// Package fsperm keeps fctl's private files private: the state directory
// and everything under it, and the secrets file, are owner-only (0700 for
// directories, 0600 for files). It repairs looser modes and reports them,
// so a copy, an unpack or a umask that opened them up does not go
// unnoticed (docs/security.md).
package fsperm

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
)

// Owner-only modes.
const (
	DirMode  fs.FileMode = 0o700
	FileMode fs.FileMode = 0o600
)

// Warn reports a repaired mode. Tests replace it.
var Warn = func(msg string) { _, _ = fmt.Fprintln(os.Stderr, "fctl: warning: "+msg) }

// Fix makes path owner-only if it is not and reports the repair. It does
// nothing on Windows, where modes do not mean this, or when path is
// missing.
func Fix(path string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	fi, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if fi.Mode()&fs.ModeSymlink != 0 {
		return nil
	}
	want := FileMode
	if fi.IsDir() {
		want = DirMode
	}
	if fi.Mode().Perm()&^want == 0 {
		return nil
	}
	if err := os.Chmod(path, want); err != nil {
		return err
	}
	Warn(fmt.Sprintf("%s was readable by others (mode %04o); changed it to %04o", path, fi.Mode().Perm(), want))
	return nil
}

// FixTree applies Fix to dir and everything under it.
func FixTree(dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	return filepath.WalkDir(dir, func(p string, _ fs.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		return Fix(p)
	})
}
