package main

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/ringmaster217/fctl/internal/docs"
)

// cliDocsDir is where the CLI reference lives, relative to the repository.
const cliDocsDir = "docs/cli"

// newGenDocsCmd is the hidden command that writes the CLI reference from
// the commands' help. TestCLIDocsCurrent fails when docs/cli is stale.
func newGenDocsCmd() *cobra.Command {
	return &cobra.Command{
		Use:    "gen-docs [dir]",
		Short:  "Write the CLI reference (default docs/cli)",
		Hidden: true,
		Args:   cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			dir := cliDocsDir
			if len(args) == 1 {
				dir = args[0]
			}
			if err := docs.WriteCLI(cmd.Root(), dir); err != nil {
				return err
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "wrote the CLI reference to %s\n", dir)
			return nil
		},
	}
}
