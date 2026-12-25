package main

import (
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ringmaster217/fctl/pkg/spec/schemas"
)

// Schemas fctl schema prints besides the resource kinds: the definitions the
// spec's schemas share, and fctl's own extension.
const (
	schemaCommon = "common"
	schemaXFctl  = "x-fctl"
)

// schemaNames lists the arguments of fctl schema.
func schemaNames() []string {
	var out []string
	for _, k := range schemas.Kinds() {
		out = append(out, string(k))
	}
	return append(out, schemaCommon, schemaXFctl)
}

// newSchemaCmd builds `fctl schema`: print an embedded JSON Schema.
func newSchemaCmd(gf *globalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "schema [kind]",
		Short: "Print the JSON Schema of a factory file",
		Long: `schema prints the JSON Schema that fctl validate checks a kind of factory
file against, with a description of each field. With no kind it lists them.

For a Markdown file (worker, automation, scorer) the schema covers the YAML
frontmatter. common holds the definitions the other schemas refer to as
common.schema.json, and x-fctl is fctl's own settings (fctl docs x-fctl).
fctl v1 does not run everything the spec allows: see fctl docs v1-support.`,
		Args:      cobra.MaximumNArgs(1),
		ValidArgs: schemaNames(),
		RunE: func(cmd *cobra.Command, args []string) error {
			out := cmd.OutOrStdout()
			if len(args) == 0 {
				if gf.output == outputJSON {
					return writeJSON(out, map[string]any{"kinds": schemaNames()})
				}
				_, err := fmt.Fprintln(out, strings.Join(schemaNames(), "\n"))
				return err
			}
			if !slices.Contains(schemaNames(), args[0]) {
				return fmt.Errorf("unknown kind %q; want one of %s", args[0], strings.Join(schemaNames(), ", "))
			}
			b := schemas.XFctlSource()
			if args[0] != schemaXFctl {
				var err error
				// The spec version fctl init writes, the only one fctl reads.
				if b, err = schemas.Source(initSchemaVersion, args[0]); err != nil {
					return err
				}
			}
			_, err := out.Write(b)
			return err
		},
	}
}
