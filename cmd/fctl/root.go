package main

import (
	"errors"
	"fmt"
	"io"

	"github.com/spf13/cobra"
)

// version is set at build time with -ldflags "-X main.version=..." (make
// build, .goreleaser.yaml); commit and date are in versioncmd.go.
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
	if info, ok := readBuildInfo(); ok && info.Main.Version != "" {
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
(v0.2.0) and fctl's own v1 limits, and runs tasks on its workers in Docker
sandboxes on this machine.

Start with fctl init and fctl validate. Before the first run, store a Claude
Code token (fctl auth login) or a Copilot token (fctl auth login --harness
copilot) and a GitHub token (fctl auth github), and check them with fctl auth
check. Then fctl run "a task" runs it on the foreman, or
walks the factory's blueprint stage by stage, and delivers the result as a
pull request, a local bundle or a report. fctl runs lists past runs, shows
the path a run took, its logs and scores, resumes or cancels a stopped run, and
prunes old ones. A factory's scorers judge each finished run, and fctl score
judges a saved run again; fctl bench runs a benchmark suite against several
configurations and compares them. fctl doctor checks the machine and the
factory when something does not work, and fctl version prints what to put in
a bug report.

fctl docs prints the guides, starting with fctl docs getting-started. To write
or change a factory's files, read fctl docs authoring and fctl schema.

Exit codes: 0 success; 1 a failed check: an invalid factory, a failed run or
preflight, nothing graph can draw, files in init's way; 2 usage or internal
error; 3 a run waiting at a gate (answer it with fctl runs resume); 130 a run
interrupted with Ctrl-C.`,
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
	cmd.AddCommand(newDocsCmd(gf))
	cmd.AddCommand(newSchemaCmd(gf))
	cmd.AddCommand(newValidateCmd(gf))
	cmd.AddCommand(newGraphCmd(gf))
	cmd.AddCommand(newSecretsCmd(gf))
	cmd.AddCommand(newRunnerCmd(gf))
	cmd.AddCommand(newAuthCmd(gf))
	cmd.AddCommand(newRunCmd(gf))
	cmd.AddCommand(newRunsCmd(gf))
	cmd.AddCommand(newBacklogCmd(gf))
	cmd.AddCommand(newBenchCmd(gf))
	cmd.AddCommand(newScoreCmd(gf))
	cmd.AddCommand(newDoctorCmd(gf))
	cmd.AddCommand(newVersionCmd(gf))
	cmd.AddCommand(newGenDocsCmd())
	return cmd, gf
}

// run executes fctl with args and returns the process exit code.
func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	cmd, gf := newRootCmd(stdin, stdout, stderr)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return finishAs(err, stderr, gf.output == outputJSON)
}

// finish prints err to stderr unless its details were already reported on
// stdout, and returns the exit code.
func finish(err error, stderr io.Writer) int { return finishAs(err, stderr, false) }

// finishAs is finish that prints the error as JSON under --output json.
func finishAs(err error, stderr io.Writer, jsonOut bool) int {
	if err != nil && !errors.Is(err, errReported) {
		if jsonOut {
			printErrorJSON(stderr, err)
		} else {
			printError(stderr, err)
		}
	}
	return exitCode(err)
}
