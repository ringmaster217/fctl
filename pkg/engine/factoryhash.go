package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// FactoryHash is a content hash of the factory tree: every regular file's
// path and contents, except hidden files and directories (such as .git)
// and the default local-delivery directories (fctl-<run id>) that a run
// started inside the factory writes there. Resume compares it with the
// hash the run started with.
func FactoryHash(dir string) (string, error) {
	h := sha256.New()
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil || rel == "." {
			return err
		}
		name := d.Name()
		skip := strings.HasPrefix(name, ".") || (d.IsDir() && !strings.Contains(rel, string(filepath.Separator)) && strings.HasPrefix(name, "fctl-"))
		switch {
		case skip && d.IsDir():
			return filepath.SkipDir
		case skip, !d.Type().IsRegular():
			return nil
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		_, _ = fmt.Fprintf(h, "%s\x00", filepath.ToSlash(rel))
		n, err := io.Copy(h, f)
		_, _ = fmt.Fprintf(h, "\x00%d\x00", n)
		return err
	})
	if err != nil {
		return "", fmt.Errorf("hashing the factory: %w", err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
