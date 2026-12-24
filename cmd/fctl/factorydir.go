package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/ringmaster217/fctl/pkg/fault"
)

const factoryFile = "factory.yaml"

// resolveFactoryDir returns the absolute factory directory.
//
// An explicit flag value is returned cleaned and absolute without checking its
// contents; a missing factory.yaml there is reported later by tree discovery.
// Otherwise it walks up from cwd to the nearest directory whose factory.yaml is
// a regular file. Symlinks are never followed.
func resolveFactoryDir(flag, cwd string) (string, error) {
	if flag != "" {
		if filepath.IsAbs(flag) {
			return filepath.Clean(flag), nil
		}
		return filepath.Abs(filepath.Join(cwd, flag))
	}
	dir := filepath.Clean(cwd)
	for {
		fi, err := os.Lstat(filepath.Join(dir, factoryFile))
		if err == nil && fi.Mode().IsRegular() {
			return dir, nil
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("looking for %s in %s: %w", factoryFile, dir, err)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fault.New(fault.FactoryNotFound,
				"Run fctl inside a factory directory, pass --factory <dir>, or create a factory with `fctl init`.",
				fmt.Errorf("no %s found in %s or any parent directory", factoryFile, cwd))
		}
		dir = parent
	}
}
