package main

import (
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/ringmaster217/fctl/docs"
)

// hiddenTopics are pages about working on fctl itself (or the index of the
// pages), which fctl docs leaves out.
var hiddenTopics = []string{"README", "dependencies", "releasing"}

// docTopic is one page fctl docs can print.
type docTopic struct {
	Name  string `json:"name"`
	Title string `json:"title"`
}

// docTopics lists the pages by name, each with its first heading.
func docTopics() ([]docTopic, error) {
	names, err := fs.Glob(docs.Pages, "*.md")
	if err != nil {
		return nil, err
	}
	var out []docTopic
	for _, file := range names {
		name := strings.TrimSuffix(file, ".md")
		if slices.Contains(hiddenTopics, name) {
			continue
		}
		b, err := docs.Pages.ReadFile(file)
		if err != nil {
			return nil, err
		}
		title, _, _ := strings.Cut(string(b), "\n")
		title = strings.ReplaceAll(strings.TrimLeft(title, "# "), "`", "")
		out = append(out, docTopic{name, title})
	}
	return out, nil
}

// newDocsCmd builds `fctl docs`: print a guide from the binary.
func newDocsCmd(gf *globalFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "docs [topic]",
		Short: "Print fctl's guides",
		Long: `docs prints one of fctl's guides as Markdown, from the copy built into this
binary. With no topic it lists the topics. Start with authoring to write or
change a factory's files.

A link between guides, such as run.md, or a path in a message, such as
docs/run.md, is the topic of the same name. For the
exact fields of each file, see fctl schema.`,
		Args: cobra.MaximumNArgs(1),
		ValidArgsFunction: func(_ *cobra.Command, args []string, _ string) ([]string, cobra.ShellCompDirective) {
			var names []string
			if topics, err := docTopics(); err == nil && len(args) == 0 {
				for _, t := range topics {
					names = append(names, t.Name)
				}
			}
			return names, cobra.ShellCompDirectiveNoFileComp
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			topics, err := docTopics()
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if len(args) == 0 {
				if gf.output == outputJSON {
					return writeJSON(out, map[string]any{"topics": topics})
				}
				w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
				for _, t := range topics {
					_, _ = fmt.Fprintf(w, "%s\t%s\n", t.Name, t.Title)
				}
				return w.Flush()
			}
			name := strings.TrimSuffix(args[0], ".md")
			if !slices.ContainsFunc(topics, func(t docTopic) bool { return t.Name == name }) {
				return fmt.Errorf("unknown topic %q; run fctl docs to list the topics", args[0])
			}
			b, err := docs.Pages.ReadFile(name + ".md")
			if err != nil {
				return err
			}
			if gf.output == outputJSON {
				return writeJSON(out, map[string]any{"topic": name, "content": string(b)})
			}
			_, err = out.Write(b)
			return err
		},
	}
	return cmd
}
