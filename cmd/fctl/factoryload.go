package main

import (
	"fmt"
	"io"
	"os"

	"github.com/ringmaster217/fctl/pkg/resolve"
	"github.com/ringmaster217/fctl/pkg/validate"
)

// loadedFactory is a factory that passed validation (warnings allowed).
type loadedFactory struct {
	dir string
	res *validate.Result
	rsl *resolve.Resolution
}

// loadValidFactory validates the factory and resolves it. On errors it
// writes the report to diag and returns an error that exits 1.
func loadValidFactory(gf *globalFlags, diag io.Writer) (*loadedFactory, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	dir, err := resolveFactoryDir(gf.factory, cwd)
	if err != nil {
		return nil, err
	}
	r, err := validate.Run(dir)
	if err != nil {
		return nil, err
	}
	if r.Summary.Errors > 0 {
		if err := writeReportText(diag, r, false); err != nil {
			return nil, err
		}
		return nil, invalidFactory(fmt.Errorf("fix the errors above first (fctl validate shows them too)"))
	}
	return &loadedFactory{dir: dir, res: r, rsl: resolve.Resolve(r.Factory)}, nil
}
