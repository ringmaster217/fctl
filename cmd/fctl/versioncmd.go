package main

import (
	"fmt"
	"os"
	"runtime"
	"runtime/debug"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/ringmaster217/fctl/pkg/harness/claudecode"
	"github.com/ringmaster217/fctl/pkg/harness/copilot"
	"github.com/ringmaster217/fctl/pkg/sandbox/egress"
	"github.com/ringmaster217/fctl/pkg/spec/schemas"
	"github.com/ringmaster217/fctl/pkg/workspace"
)

// commit and date are set at build time with -ldflags, like version.
var (
	commit = ""
	date   = ""
)

// versionInfo is what fctl version prints: the build and every dependency
// fctl pins.
type versionInfo struct {
	Version        string   `json:"version"`
	Commit         string   `json:"commit,omitempty"`
	Dirty          bool     `json:"dirty,omitempty"`
	Date           string   `json:"date,omitempty"`
	Go             string   `json:"go"`
	Platform       string   `json:"platform"`
	ClaudeCode     string   `json:"claudeCode"`
	CopilotCLI     string   `json:"copilotCli"`
	HelperImage    string   `json:"helperImage"`
	EgressImage    string   `json:"egressImage"`              // the pinned image; empty until one is published
	EgressOverride string   `json:"egressOverride,omitempty"` // FCTL_EGRESS_IMAGE, when set
	Spec           []string `json:"spec"`
}

// readBuildInfo is debug.ReadBuildInfo, replaced in tests.
var readBuildInfo = debug.ReadBuildInfo

// buildInfo fills the build fields from -ldflags or, for go build and go
// install, from what the Go toolchain recorded.
func buildInfo() versionInfo {
	v := versionInfo{Version: buildVersion(), Commit: commit, Date: date, Go: runtime.Version(), Platform: runtime.GOOS + "/" + runtime.GOARCH,
		ClaudeCode: claudecode.Version, CopilotCLI: copilot.Version, HelperImage: workspace.HelperImage, EgressImage: egress.DefaultImage,
		EgressOverride: strings.TrimSpace(os.Getenv(egress.EnvImage)), Spec: schemas.Versions()}
	if info, ok := readBuildInfo(); ok {
		v.Go = info.GoVersion
		for _, s := range info.Settings {
			switch s.Key {
			case "vcs.revision":
				if v.Commit == "" {
					v.Commit = s.Value
				}
			case "vcs.time":
				if v.Date == "" {
					v.Date = s.Value
				}
			case "vcs.modified":
				v.Dirty = commit == "" && s.Value == "true"
			}
		}
	}
	return v
}

func newVersionCmd(gf *globalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print fctl's version and the versions it pins",
		Long: `version prints fctl's version, commit, build date and Go version, the
Claude Code and Copilot CLI versions it installs in sandboxes, the helper and egress proxy
images it runs, pinned by digest, and the Open Factory Spec versions it reads.
Put it in bug reports. --version prints only the first line.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			v := buildInfo()
			out := cmd.OutOrStdout()
			if gf.output == outputJSON {
				return writeJSON(out, v)
			}
			c := v.Commit
			if c == "" {
				c = "unknown"
			}
			if v.Dirty {
				c += " (modified)"
			}
			egressLine := v.EgressImage
			if egressLine == "" {
				egressLine = "none pinned in this build (network policies need " + egress.EnvImage + ")"
			}
			tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
			rows := [][2]string{
				{"fctl", v.Version},
				{"commit", c},
				{"built", orUnknown(v.Date)},
				{"go", v.Go + " " + v.Platform},
				{"claude code", v.ClaudeCode},
				{"copilot cli", v.CopilotCLI},
				{"helper image", v.HelperImage},
				{"egress image", egressLine},
			}
			if v.EgressOverride != "" {
				rows = append(rows, [2]string{"egress override", v.EgressOverride + " (" + egress.EnvImage + ")"})
			}
			rows = append(rows, [2]string{"spec", strings.Join(v.Spec, ", ")})
			for _, r := range rows {
				_, _ = fmt.Fprintf(tw, "%s\t%s\n", r[0], r[1])
			}
			return tw.Flush()
		},
	}
}

func orUnknown(s string) string {
	if s == "" {
		return "unknown"
	}
	return s
}
