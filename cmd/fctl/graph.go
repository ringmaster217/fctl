package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"

	"github.com/ringmaster217/fctl/pkg/blueprint"
	"github.com/ringmaster217/fctl/pkg/diag"
	"github.com/ringmaster217/fctl/pkg/validate"
)

// newGraphCmd builds `fctl graph`: validate.Run, then blueprint.Render unless
// the factory has no blueprint or fails validation (and --force is absent).
func newGraphCmd(gf *globalFlags) *cobra.Command {
	var format string
	var force bool
	cmd := &cobra.Command{
		Use:   "graph",
		Short: "Print the blueprint as a Mermaid or Graphviz diagram",
		Long: `graph prints the blueprint in factory.yaml as a diagram on stdout: Mermaid
(the default; GitHub renders it inside a mermaid code block) or Graphviz DOT
(--format dot; render it with dot -Tsvg).

Each scope is a box titled with the worker that drives it and has its own start
and end. Stages that run inline in that worker's session are rounded boxes;
stages that start a child run have double borders. Conditional edges are
numbered in evaluation order and labelled with their condition. Gates hang off
their stage, numbered in the order they are checked.

graph validates the factory first. It refuses to draw a factory with errors
(exit 1, with the report on stderr) unless you pass --force, which draws it
anyway as long as factory.yaml loads and its blueprint is written inline rather
than extending a shared blueprint. A factory without a blueprint exits 1.

--output json prints one object with summary, diagnostics, format, force,
diagram (null when nothing is drawn) and reason. Exit codes: 0 drawn, 1 nothing
drawn, 2 usage or internal error. See fctl docs graph.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			f, ok := blueprint.ParseFormat(format)
			if !ok {
				return fmt.Errorf("invalid --format %q: must be %q or %q", format, blueprint.Mermaid, blueprint.DOT)
			}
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
			out, err := drawGraph(r, f, force)
			if err != nil {
				return err
			}
			return writeGraph(cmd, gf, r, f, force, out)
		},
	}
	cmd.Flags().StringVar(&format, "format", string(blueprint.Mermaid), "diagram format: mermaid or dot")
	cmd.Flags().BoolVar(&force, "force", false, "draw the blueprint of an invalid factory anyway, when factory.yaml loads and the blueprint is inline")
	_ = cmd.RegisterFlagCompletionFunc("format", func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
		return []string{string(blueprint.Mermaid), string(blueprint.DOT)}, cobra.ShellCompDirectiveNoFileComp
	})
	return cmd
}

// graphOutcome is what fctl graph does with a validated factory.
type graphOutcome struct {
	diagram    string // the rendered diagram; "" when nothing is drawn
	reason     string // why nothing is drawn; "" when drawn
	showReport bool   // the validation report explains the reason
}

// drawGraph decides whether to draw the blueprint of r and draws it. The
// error is internal (exit 2); refusals are outcomes with a reason.
func drawGraph(r *validate.Result, f blueprint.Format, force bool) (graphOutcome, error) {
	bp, hasBlueprint := r.Factory.Blueprint()
	loaded := r.Factory.Manifest() != nil
	switch {
	case loaded && !hasBlueprint:
		// No fix to the factory would make the command useful, so this comes
		// before the validity check and shows no report.
		return graphOutcome{reason: "factory.yaml has no blueprint, so there is nothing to draw"}, nil
	case !r.Summary.Passes(false) && !force:
		return graphOutcome{
			reason:     "the factory has errors; fix them (fctl validate lists them) or pass --force to draw the blueprint anyway",
			showReport: true,
		}, nil
	case !loaded:
		return graphOutcome{
			reason:     "factory.yaml is missing or failed validation, so its blueprint cannot be read, even with --force",
			showReport: true,
		}, nil
	case bp.IsExtends():
		return graphOutcome{
			reason:     fmt.Sprintf("the blueprint extends shared blueprint %q, so there is no inline graph to draw, even with --force", bp.Extends.Value()),
			showReport: true,
		}, nil
	}
	d, err := blueprint.Render(blueprint.New(bp), f)
	if err != nil {
		return graphOutcome{}, err
	}
	return graphOutcome{diagram: d}, nil
}

// forcedNote is the last stderr line of a forced draw of an invalid factory.
const forcedNote = "the factory has errors; drawing the blueprint anyway because of --force"

func writeGraph(cmd *cobra.Command, gf *globalFlags, r *validate.Result, f blueprint.Format, force bool, o graphOutcome) error {
	drawn := o.reason == ""
	if gf.output == outputJSON {
		if err := writeGraphJSON(cmd.OutOrStdout(), r, f, force, o); err != nil {
			return err
		}
		if !drawn {
			return failed(errReported)
		}
		return nil
	}
	stderr := cmd.ErrOrStderr()
	if o.showReport || (drawn && !r.Summary.Passes(false)) {
		if err := writeReportText(stderr, r, false); err != nil {
			return err
		}
	}
	if !drawn {
		return failed(errors.New(o.reason))
	}
	if !r.Summary.Passes(false) {
		printError(stderr, errors.New(forcedNote))
	}
	_, err := io.WriteString(cmd.OutOrStdout(), o.diagram)
	return err
}

// graphSummary is the "summary" object of fctl graph --output json.
type graphSummary struct {
	Valid    bool `json:"valid"`
	Errors   int  `json:"errors"`
	Warnings int  `json:"warnings"`
	Files    int  `json:"files"`
}

// graphReport is the whole --output json document of fctl graph.
type graphReport struct {
	Summary     graphSummary      `json:"summary"`
	Diagnostics []diag.Diagnostic `json:"diagnostics"`
	Format      string            `json:"format"`
	Force       bool              `json:"force"`
	// Diagram is the text fctl graph prints, or null when nothing is drawn.
	Diagram *string `json:"diagram"`
	// Reason says why Diagram is null; absent otherwise.
	Reason string `json:"reason,omitempty"`
}

func writeGraphJSON(w io.Writer, r *validate.Result, f blueprint.Format, force bool, o graphOutcome) error {
	rep := graphReport{
		Summary: graphSummary{
			Valid:    r.Summary.Passes(false),
			Errors:   r.Summary.Errors,
			Warnings: r.Summary.Warnings,
			Files:    r.Summary.Files,
		},
		Diagnostics: r.Diagnostics,
		Format:      string(f),
		Force:       force,
		Reason:      o.reason,
	}
	if rep.Diagnostics == nil {
		rep.Diagnostics = []diag.Diagnostic{}
	}
	if o.reason == "" {
		rep.Diagram = &o.diagram
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false) // keep the Mermaid <br/> readable
	return enc.Encode(rep)
}
