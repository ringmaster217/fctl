package main

import (
	"errors"
	"fmt"
	"io"
	"runtime/debug"

	"github.com/spf13/cobra"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = ""

const (
	outputText = "text"
	outputJSON = "json"
)

// globalFlags holds the persistent flags shared by every command.
type globalFlags struct {
	factory  string
	output   string
	stateDir string
}

func buildVersion() string {
	if version != "" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return info.Main.Version
	}
	return "dev"
}

// newRootCmd builds the root command. Subcommands receive the parsed global flags.
func newRootCmd(stdin io.Reader, stdout, stderr io.Writer) (*cobra.Command, *globalFlags) {
	gf := &globalFlags{}
	cmd := &cobra.Command{
		Use:   "fctl",
		Short: "Validate and run Open Factory Spec factories",
		Long: `fctl loads a factory tree, validates it against the Open Factory Spec
(v0.2.0) and fctl's own v1 limits, shows what each worker will run with, and
draws the blueprint as a diagram.

Exit codes: 0 success, 1 invalid factory (or, for graph, nothing it can draw;
for init, files in the way), 2 usage or internal error.`,
		Version:       buildVersion(),
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		// A Run makes the root "runnable", so help lists the global flags and
		// PersistentPreRunE validates them even before subcommands exist.
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
		PersistentPreRunE: func(*cobra.Command, []string) error {
			switch gf.output {
			case outputText, outputJSON:
				return nil
			}
			return fmt.Errorf("invalid --output %q: must be %q or %q", gf.output, outputText, outputJSON)
		},
	}
	cmd.SetIn(stdin)
	cmd.SetOut(stdout)
	cmd.SetErr(stderr)
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return err })

	pf := cmd.PersistentFlags()
	pf.StringVar(&gf.factory, "factory", "", "factory directory (default: nearest parent directory holding factory.yaml)")
	pf.StringVar(&gf.output, "output", outputText, "output format: text or json")
	pf.StringVar(&gf.stateDir, "state-dir", "", "where fctl keeps runs, secrets and tokens (default: $FCTL_STATE_DIR or ~/.fctl)")
	_ = cmd.RegisterFlagCompletionFunc("output", func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
		return []string{outputText, outputJSON}, cobra.ShellCompDirectiveNoFileComp
	})
	cmd.AddCommand(newInitCmd(gf))
	cmd.AddCommand(newValidateCmd(gf))
	cmd.AddCommand(newGraphCmd(gf))
	cmd.AddCommand(newSecretsCmd(gf))
	cmd.AddCommand(newRunnerCmd(gf))
	cmd.AddCommand(newAuthCmd(gf))
	cmd.AddCommand(newRunCmd(gf))
	cmd.AddCommand(newRunsCmd(gf))
	return cmd, gf
}

// run executes fctl with args and returns the process exit code.
func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	cmd, _ := newRootCmd(stdin, stdout, stderr)
	cmd.SetArgs(args)
	return finish(cmd.Execute(), stderr)
}

// finish prints err to stderr unless its details were already reported on
// stdout, and returns the exit code.
func finish(err error, stderr io.Writer) int {
	if err != nil && !errors.Is(err, errReported) {
		printError(stderr, err)
	}
	return exitCode(err)
}
