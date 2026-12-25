package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ringmaster217/fctl/pkg/diag"
	"github.com/ringmaster217/fctl/pkg/validate"
)

// Problem ids of an init conflict (also the "problem" values of the JSON report).
const (
	problemExists         = "exists"
	problemSymlink        = "symlink"
	problemNotRegularFile = "not-regular-file"
	problemNotDirectory   = "not-directory"
)

// newInitCmd builds `fctl init`: render the scaffold, check for conflicts,
// write the files, then validate the result.
func newInitCmd(gf *globalFlags) *cobra.Command {
	var repo, name string
	var force bool
	cmd := &cobra.Command{
		Use:   "init [dir]",
		Short: "Create a starter factory",
		Long: `init writes a small, valid factory into a directory: factory.yaml (one
repository, Claude Code with a default model, draft pull request delivery),
workers/foreman/worker.md (a starter prompt) and runners/linux.yaml (a Docker
image). For coding agents that edit the factory, it also writes AGENTS.md and
a CLAUDE.md that imports it. It then validates what it wrote.

The directory is the argument, or --factory, or the current directory; it is
created if missing. init never looks in parent directories. --repo is required:
the factory lives in its own repository, so fctl does not guess it from the git
remote.

init refuses to write when factory.yaml, the worker or the runner exists, and
never writes through a symlink or replaces a directory. --force overwrites
those three when they are regular files. An existing AGENTS.md or CLAUDE.md is
always kept as it is. init deletes nothing and touches no other file.

--output json prints one object with dir, repository, name, force, files,
conflicts, summary, diagnostics and reason. Exit codes: 0 written and valid,
1 refused or the result has errors, 2 usage or internal error. See fctl docs init.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			owner, repoName, err := parseRepo(repo)
			if err != nil {
				return err
			}
			factoryName, err := initName(name, repoName, cmd.Flags().Changed("name"))
			if err != nil {
				return err
			}
			target, err := initTarget(gf, args)
			if err != nil {
				return err
			}
			cwd, err := os.Getwd()
			if err != nil {
				return err
			}
			// target is never empty, so this cannot walk up to a parent factory.
			dir, err := resolveFactoryDir(target, cwd)
			if err != nil {
				return err
			}
			if fi, err := os.Stat(dir); err == nil && !fi.IsDir() {
				return fmt.Errorf("%s is not a directory", dir)
			} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			files, err := renderInit(owner, repoName, factoryName)
			if err != nil {
				return err
			}
			rep := &initReport{
				Dir:         dir,
				Repository:  initRepo{Owner: owner, Name: repoName},
				Name:        factoryName,
				Force:       force,
				Files:       []initFile{},
				Conflicts:   []initConflict{},
				Diagnostics: []diag.Diagnostic{},
			}
			conflicts, err := checkInit(dir, files)
			if err != nil {
				return err
			}
			if reason, shown := refusal(dir, conflicts, force); reason != "" {
				rep.Conflicts = shown
				rep.Reason = reason
				return writeInit(cmd, gf, rep, nil, failed(errors.New(reason)))
			}
			overwrite := map[string]bool{}
			for _, c := range conflicts {
				overwrite[c.Path] = true // only "exists" ones remain, and --force is set
			}
			kept, err := keptFiles(dir, files)
			if err != nil {
				return err
			}
			write := slices.DeleteFunc(slices.Clone(files), func(f initOutFile) bool { return kept[f.Path] })
			if err := writeInitFiles(dir, write, overwrite); err != nil {
				return err
			}
			for _, f := range files {
				action := "created"
				if kept[f.Path] {
					action = "kept"
				} else if overwrite[f.Path] {
					action = "overwritten"
				}
				rep.Files = append(rep.Files, initFile{Path: f.Path, Action: action})
			}
			r, err := validate.Run(dir)
			if err != nil {
				return err
			}
			if r.Diagnostics != nil {
				rep.Diagnostics = r.Diagnostics
			}
			rep.Summary = &graphSummary{
				Valid: r.Summary.Passes(false), Errors: r.Summary.Errors,
				Warnings: r.Summary.Warnings, Files: r.Summary.Files,
			}
			var exit error
			if r.Summary.Errors > 0 {
				exit = invalidFactoryReported()
			}
			return writeInit(cmd, gf, rep, r, exit)
		},
	}
	cmd.Flags().StringVar(&repo, "repo", "", "GitHub repository the factory works on, as owner/name (required)")
	cmd.Flags().StringVar(&name, "name", "", `factory name (default: "<repo> factory")`)
	cmd.Flags().BoolVar(&force, "force", false, "overwrite existing factory.yaml, workers/foreman/worker.md and runners/linux.yaml")
	_ = cmd.MarkFlagRequired("repo")
	return cmd
}

// initTarget picks the directory to initialise: the argument, --factory, or ".".
func initTarget(gf *globalFlags, args []string) (string, error) {
	if len(args) == 1 {
		if gf.factory != "" {
			return "", errors.New("pass the directory either as an argument or with --factory, not both")
		}
		if args[0] == "" {
			return "", errors.New("the directory argument must not be empty")
		}
		return args[0], nil
	}
	if gf.factory != "" {
		return gf.factory, nil
	}
	return ".", nil
}

// initConflict is something in the way of one generated file.
type initConflict struct {
	Path    string `json:"path"`
	Problem string `json:"problem"` // "exists", "symlink", "not-regular-file", "not-directory"
}

// checkInit Lstats every generated file and the directories above it inside
// dir, and returns every conflict in display order, parents before files. A
// child of a conflicting parent is not reported.
func checkInit(dir string, files []initOutFile) ([]initConflict, error) {
	var out []initConflict
	seen := map[string]bool{} // directories already checked
	for _, f := range files {
		if f.Keep {
			continue // whatever is there stays
		}
		blocked := false
		parts := strings.Split(f.Path, "/")
		for i := 1; i < len(parts) && !blocked; i++ {
			p := strings.Join(parts[:i], "/")
			if seen[p] {
				continue
			}
			seen[p] = true
			fi, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(p)))
			switch {
			case errors.Is(err, fs.ErrNotExist):
				blocked = true // nothing below it exists either
			case err != nil:
				return nil, err
			case fi.Mode()&fs.ModeSymlink != 0:
				out = append(out, initConflict{p, problemSymlink})
				blocked = true
			case !fi.IsDir():
				out = append(out, initConflict{p, problemNotDirectory})
				blocked = true
			}
		}
		if blocked {
			continue
		}
		fi, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(f.Path)))
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			return nil, err
		case fi.Mode()&fs.ModeSymlink != 0:
			out = append(out, initConflict{f.Path, problemSymlink})
		case !fi.Mode().IsRegular():
			out = append(out, initConflict{f.Path, problemNotRegularFile})
		default:
			out = append(out, initConflict{f.Path, problemExists})
		}
	}
	return out, nil
}

// keptFiles returns the Keep files that something already occupies.
func keptFiles(dir string, files []initOutFile) (map[string]bool, error) {
	kept := map[string]bool{}
	for _, f := range files {
		if !f.Keep {
			continue
		}
		_, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(f.Path)))
		switch {
		case err == nil:
			kept[f.Path] = true
		case !errors.Is(err, fs.ErrNotExist):
			return nil, err
		}
	}
	return kept, nil
}

// refusal decides whether the conflicts stop init. It returns the reason
// (empty when init may write) and the conflicts that caused the refusal.
func refusal(dir string, conflicts []initConflict, force bool) (string, []initConflict) {
	var shown []initConflict
	var exists []string
	other := false
	for _, c := range conflicts {
		if c.Problem == problemExists {
			if force {
				continue // will be overwritten
			}
			exists = append(exists, c.Path)
		} else {
			other = true
		}
		shown = append(shown, c)
	}
	if len(shown) == 0 {
		return "", nil
	}
	var problems []string
	existsDone := false
	for _, c := range shown {
		switch c.Problem {
		case problemExists:
			if !existsDone {
				existsDone = true
				problems = append(problems, joinAnd(exists)+existsVerb(len(exists)))
			}
		case problemSymlink:
			problems = append(problems, c.Path+" is a symlink")
		case problemNotRegularFile:
			problems = append(problems, c.Path+" is not a regular file")
		case problemNotDirectory:
			problems = append(problems, c.Path+" is not a directory")
		}
	}
	reason := "not initializing " + dir + ": " + strings.Join(problems, "; ")
	if other {
		return reason + "; fctl never writes through symlinks or replaces directories, so move them out of the way first", shown
	}
	pronoun := "them"
	if len(exists) == 1 {
		pronoun = "it"
	}
	return reason + "; pass --force to overwrite " + pronoun + " (--force replaces only factory.yaml, workers/foreman/worker.md and runners/linux.yaml)", shown
}

func existsVerb(n int) string {
	if n == 1 {
		return " already exists"
	}
	return " already exist"
}

// joinAnd joins items as "a", "a and b" or "a, b and c".
func joinAnd(items []string) string {
	if len(items) <= 1 {
		return strings.Join(items, "")
	}
	return strings.Join(items[:len(items)-1], ", ") + " and " + items[len(items)-1]
}

// writeInitFiles creates the directories and writes the files, factory.yaml
// last so an interrupted init never leaves a factory.yaml beside missing
// files. Paths in overwrite already exist as regular files and are truncated;
// every other file is created exclusively.
//
// Accepted race: between the conflict check and an overwrite, someone could
// swap the file for a symlink. O_NOFOLLOW is not portable, so it is not used.
func writeInitFiles(dir string, files []initOutFile, overwrite map[string]bool) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for _, f := range files {
		if d := path.Dir(f.Path); d != "." {
			if err := os.MkdirAll(filepath.Join(dir, filepath.FromSlash(d)), 0o755); err != nil {
				return err
			}
		}
	}
	for i := range files {
		// Display order is factory.yaml first; write it last.
		f := files[(i+1)%len(files)]
		flag := os.O_WRONLY | os.O_CREATE | os.O_EXCL
		if overwrite[f.Path] {
			flag = os.O_WRONLY | os.O_CREATE | os.O_TRUNC
		}
		if err := writeInitFile(filepath.Join(dir, filepath.FromSlash(f.Path)), f.Content, flag); err != nil {
			return err
		}
	}
	return nil
}

// writeInitFile writes content to name, checking both the write and the close.
func writeInitFile(name string, content []byte, flag int) error {
	fh, err := os.OpenFile(name, flag, 0o644)
	if err != nil {
		return err
	}
	if _, err := fh.Write(content); err != nil {
		_ = fh.Close() // the write error is the one to report
		return err
	}
	return fh.Close()
}

// initFile is one entry of the report's "files".
type initFile struct {
	Path   string `json:"path"`   // slash-separated, relative to dir
	Action string `json:"action"` // "created", "overwritten" or "kept"
}

// initRepo is the report's "repository".
type initRepo struct {
	Owner string `json:"owner"`
	Name  string `json:"name"`
}

// initReport is the whole --output json document of fctl init.
type initReport struct {
	Dir        string     `json:"dir"` // absolute
	Repository initRepo   `json:"repository"`
	Name       string     `json:"name"`
	Force      bool       `json:"force"`
	Files      []initFile `json:"files"`
	// Conflicts lists only the conflicts that caused a refusal.
	Conflicts []initConflict `json:"conflicts"`
	// Summary reuses graph's summary object; null when refused.
	Summary     *graphSummary     `json:"summary"`
	Diagnostics []diag.Diagnostic `json:"diagnostics"`
	// Reason is the refusal reason, as printed on stderr without "fctl: ".
	Reason string `json:"reason,omitempty"`
}

// writeInit prints the report (text or JSON) and returns exit. For a refusal
// in text mode r is nil and exit carries the message for stderr.
func writeInit(cmd *cobra.Command, gf *globalFlags, rep *initReport, r *validate.Result, exit error) error {
	if gf.output == outputJSON {
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		enc.SetEscapeHTML(false)
		if err := enc.Encode(rep); err != nil {
			return err
		}
		if exit != nil {
			return failed(errReported)
		}
		return nil
	}
	if r == nil {
		return exit // refusal: finish prints it on stderr
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Initialized a factory in %s:\n", rep.Dir)
	for _, f := range rep.Files {
		verb := "created"
		switch f.Action {
		case "overwritten":
			verb = "overwrote"
		case "kept":
			verb = "kept"
		}
		fmt.Fprintf(&b, "  %s %s\n", verb, f.Path)
	}
	b.WriteString("\n")
	if err := writeReportText(&b, r, false); err != nil {
		return err
	}
	if r.Summary.Passes(false) {
		b.WriteString("\nNext: edit the foreman's prompt in workers/foreman/worker.md, then check the factory with fctl validate. A coding agent started here can change the factory for you; AGENTS.md tells it how.\n")
	}
	if _, err := io.WriteString(cmd.OutOrStdout(), b.String()); err != nil {
		return err
	}
	return exit
}
