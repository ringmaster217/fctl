package main

import (
	"encoding/json"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ringmaster217/fctl/pkg/resolve"
	"github.com/ringmaster217/fctl/pkg/validate"
)

type validateFlags struct{ strict, explain bool }

// newValidateCmd builds `fctl validate`: validate.Run, a summary, and with
// --explain the effective configuration of a factory that passes.
func newValidateCmd(gf *globalFlags) *cobra.Command {
	var vf validateFlags
	cmd := &cobra.Command{
		Use:   "validate",
		Short: "Check a factory against the Open Factory Spec",
		Long: `validate reads the factory tree and reports every problem it finds, each with
a file, line and column, then a summary such as "invalid: 3 errors, 2 warnings
in 14 files". Stages run in order: discover, parse, schema, cross-file
invariants, fctl v1 limits (fctl docs v1-support) and fctl's own x-fctl settings
(fctl docs x-fctl). A file that fails parsing or its schema is left out of the
later checks, so one mistake gives one diagnostic.

Errors fail validation. Warnings (automations and webhooks, which v1 does not
run) do not, unless you pass --strict.

--explain prints each worker's, automation's and scorer's effective
configuration and where every value came from (rules: fctl docs resolution),
then how fctl runs each blueprint stage: inline or as a child run, its
worker, delivery mode, script and timeout, and the visit limit
(fctl docs blueprints). It only runs when validation passes.

--output json prints one object with summary, diagnostics and, with --explain,
explain. Exit codes: 0 valid, 1 invalid (or warnings with --strict), 2 usage or
internal error. See fctl docs validate.`,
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
			r, err := validate.Run(dir)
			if err != nil {
				return err
			}
			pass := r.Summary.Passes(vf.strict)
			var res *resolve.Resolution
			var bp *blueprintExplain
			var ex explainExtras
			if vf.explain && pass {
				res, bp = resolve.Resolve(r.Factory), explainBlueprint(r.Factory)
				ex = explainExtras{judges: explainScorers(r.Factory, res), suites: explainSuites(r.Factory, res)}
			}
			out := cmd.OutOrStdout()
			if gf.output == outputJSON {
				err = writeValidateJSON(out, r, vf, pass, res, bp, ex)
			} else {
				err = writeValidateText(out, r, vf, res, bp, ex)
			}
			if err != nil {
				return err
			}
			if !pass {
				return invalidFactoryReported()
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&vf.strict, "strict", false, "fail on warnings too (exit 1), for CI")
	cmd.Flags().BoolVar(&vf.explain, "explain", false, "print each worker's, automation's and scorer's effective configuration and where every value came from (only when validation passes)")
	return cmd
}

// explainExtras is what validate --explain adds to the resolution: how each
// scorer judges, and each benchmark suite.
type explainExtras struct {
	judges map[string]scorerExplain
	suites []suiteExplain
}

// writeValidateText writes the explain block (if any), the report and, when
// explain was asked for but validation failed, the skip line, in one write.
func writeValidateText(out io.Writer, r *validate.Result, vf validateFlags, res *resolve.Resolution, bp *blueprintExplain, ex explainExtras) error {
	var b strings.Builder
	if res != nil {
		if err := writeExplainText(&b, res, bp, ex.judges, ex.suites); err != nil {
			return err
		}
		b.WriteString("\n")
	}
	if err := writeReportText(&b, r, vf.strict); err != nil {
		return err
	}
	if vf.explain && res == nil {
		b.WriteString("explain: skipped because validation failed\n")
	}
	_, err := io.WriteString(out, b.String())
	return err
}

func writeValidateJSON(out io.Writer, r *validate.Result, vf validateFlags, pass bool, res *resolve.Resolution, bp *blueprintExplain, ex explainExtras) error {
	rep := jsonReport{
		Summary: jsonSummary{
			Valid:    pass,
			Strict:   vf.strict,
			Errors:   r.Summary.Errors,
			Warnings: r.Summary.Warnings,
			Files:    r.Summary.Files,
		},
		Diagnostics: r.Diagnostics,
	}
	if vf.explain {
		rep.Explain = json.RawMessage("null")
		if res != nil {
			raw, err := explainJSON(res, bp, ex)
			if err != nil {
				return err
			}
			rep.Explain = raw
		}
	}
	return writeReportJSON(out, rep)
}

// explainJSON is the explain object: the resolution's fields, "egress" (each
// worker's effective egress by name), plus "blueprint" when the factory has one, "judges" (how each scorer judges)
// when it has scorers, and "benchmarks" when it has suites.
func explainJSON(res *resolve.Resolution, bp *blueprintExplain, ex explainExtras) (json.RawMessage, error) {
	var judges []scorerExplain
	for _, s := range res.Scorers {
		if j, ok := ex.judges[s.Slug]; ok {
			judges = append(judges, j)
		}
	}
	egress := map[string]resolve.Egress{}
	for _, w := range res.Workers {
		egress[w.Name] = configEgress(&w.Config)
	}
	return json.Marshal(struct {
		*resolve.Resolution
		Egress     map[string]resolve.Egress `json:"egress"`
		Blueprint  *blueprintExplain         `json:"blueprint,omitempty"`
		Judges     []scorerExplain           `json:"judges,omitempty"`
		Benchmarks []suiteExplain            `json:"benchmarks,omitempty"`
	}{res, egress, bp, judges, ex.suites})
}
