package main

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/ringmaster217/fctl/pkg/diag"
	"github.com/ringmaster217/fctl/pkg/spec"
	"github.com/ringmaster217/fctl/pkg/validate"
)

// newValidateCmd builds `fctl validate`. For now it discovers the tree, parses
// every file, validates each against its schema, and checks cross-file
// invariants, the fctl v1 support policy and fctl's own x-fctl settings.
func newValidateCmd(gf *globalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "validate",
		Short: "Check a factory against the Open Factory Spec",
		Long: `validate reads the factory tree and reports every problem it finds, each with
a file, line and column. It exits 0 when the factory is valid and 1 when it is not.

It also reports features that are valid Open Factory Spec but that fctl v1 does
not support (errors), and automations and webhooks, which v1 does not run
(warnings). Warnings alone do not fail validation.

It checks fctl's own settings under the x-fctl key too (see docs/x-fctl.md).`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cwd, err := os.Getwd()
			if err != nil {
				return err
			}
			dir, err := resolveFactoryDir(gf.factory, cwd)
			if err != nil {
				return err
			}
			var c diag.Collector
			inv, err := spec.Discover(dir, &c)
			if err != nil {
				return err
			}
			docs, err := spec.ParseAll(inv, &c)
			if err != nil {
				return err
			}
			passed, err := validate.Schemas(docs, &c)
			if err != nil {
				return err
			}
			// Decoding cannot fail on schema-valid input; an error here is an
			// fctl bug (exit 2).
			f, err := spec.Assemble(inv, passed)
			if err != nil {
				return err
			}
			validate.Invariants(f, &c)
			validate.Policy(f, &c)
			if err := validate.XFctl(f, &c); err != nil {
				return err
			}

			ds := c.Sorted()
			out := cmd.OutOrStdout()
			if gf.output == outputJSON {
				err = diag.WriteJSON(out, ds)
			} else {
				err = diag.WriteText(out, ds)
			}
			if err != nil {
				return err
			}
			if n, _ := c.Counts(); n > 0 {
				return invalidFactory(fmt.Errorf("%d errors", n))
			}
			return nil
		},
	}
}
