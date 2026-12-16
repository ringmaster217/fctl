package spec

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ringmaster217/fctl/pkg/diag"
	"github.com/ringmaster217/fctl/pkg/spec/schemas"
)

// ResourceKind names a kind of file or directory found in a factory tree.
type ResourceKind string

// The resource kinds. The first eight share their strings with schemas.Kind,
// so SchemaKind needs no lookup table.
const (
	KindFactory        ResourceKind = ResourceKind(schemas.KindFactory)
	KindWorker         ResourceKind = ResourceKind(schemas.KindWorker)
	KindAutomation     ResourceKind = ResourceKind(schemas.KindAutomation)
	KindRunner         ResourceKind = ResourceKind(schemas.KindRunner)
	KindWebhook        ResourceKind = ResourceKind(schemas.KindWebhook)
	KindScorer         ResourceKind = ResourceKind(schemas.KindScorer)
	KindBenchmarkSuite ResourceKind = ResourceKind(schemas.KindBenchmarkSuite)
	KindBenchmarkTask  ResourceKind = ResourceKind(schemas.KindBenchmarkTask)

	// KindSkill is a directory holding a SKILL.md.
	KindSkill ResourceKind = "skill"
	// KindStagePrompt is a file under stages/.
	KindStagePrompt ResourceKind = "stage-prompt"
)

// SchemaKind returns the schema kind for k. It reports false for kinds that
// have no schema of their own (skills and stage prompts).
func (k ResourceKind) SchemaKind() (schemas.Kind, bool) {
	switch k {
	case KindSkill, KindStagePrompt:
		return "", false
	}
	return schemas.Kind(k), true
}

// Entry is one resource found by Discover. No file contents have been read.
type Entry struct {
	Kind ResourceKind
	// Name is the identity derived from the path: the name of a worker,
	// automation, runner or webhook; the slug of a scorer, benchmark suite or
	// benchmark task; the directory name of a skill. Empty for the factory
	// and for stage prompts.
	Name string
	// Owner is the worker that owns a worker-scoped skill, or the suite slug
	// of a benchmark task. Empty otherwise.
	Owner string
	// Path is the definition file, slash-separated and relative to the
	// factory root (SKILL.md for a skill).
	Path string
}

// Inventory is the result of discovering a factory tree.
type Inventory struct {
	// Root is the absolute factory directory, with symlinks in the path itself resolved.
	Root string
	// Entries is every resource found, sorted by Path.
	Entries []Entry
	// Symlinks is every symlink the walk skipped, sorted, slash-separated and
	// relative to Root.
	Symlinks []string
}

// ByKind returns the entries of kind k, in path order.
func (inv *Inventory) ByKind(k ResourceKind) []Entry {
	var out []Entry
	for _, e := range inv.Entries {
		if e.Kind == k {
			out = append(out, e)
		}
	}
	return out
}

// Lookup returns the entry of kind k named name. For skills and benchmark
// tasks, whose names are only unique within an owner, it returns the first
// match in path order.
func (inv *Inventory) Lookup(k ResourceKind, name string) (Entry, bool) {
	for _, e := range inv.Entries {
		if e.Kind == k && e.Name == name {
			return e, true
		}
	}
	return Entry{}, false
}

const (
	factoryFileName = "factory.yaml"
	workerFileName  = "worker.md"
	skillFileName   = "SKILL.md"
	yamlExt         = ".yaml"
)

// Discover walks the factory tree at root and returns an inventory of its
// resources. It never reads file contents and never follows symlinks, apart
// from root itself.
//
// Layout problems (see the tree.* codes) are added to c and the walk goes on,
// so one run reports all of them. Discover returns an error only when the
// filesystem cannot be read, which is not a problem with the factory.
func Discover(root string, c *diag.Collector) (*Inventory, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, fmt.Errorf("factory directory: %w", err)
	}
	if fi, err := os.Stat(resolved); err != nil {
		return nil, fmt.Errorf("factory directory: %w", err)
	} else if !fi.IsDir() {
		return nil, fmt.Errorf("factory directory: %s is not a directory", root)
	}
	w := &walker{root: resolved, c: c, inv: &Inventory{Root: resolved}}
	if err := w.run(); err != nil {
		return nil, err
	}
	slices.SortStableFunc(w.inv.Entries, func(a, b Entry) int { return strings.Compare(a.Path, b.Path) })
	slices.Sort(w.inv.Symlinks)
	return w.inv, nil
}

type walker struct {
	root string
	c    *diag.Collector
	inv  *Inventory
}

// child is a directory entry that survived the common filtering.
type child struct {
	name  string
	rel   string // slash-separated, relative to the factory root
	isDir bool
}

func (w *walker) add(k ResourceKind, name, owner, rel string) {
	w.inv.Entries = append(w.inv.Entries, Entry{Kind: k, Name: name, Owner: owner, Path: rel})
}

func (w *walker) unexpected(ch child, hint string) {
	what := "file"
	if ch.isDir {
		what = "directory"
	}
	w.c.Add(diag.Diagnostic{
		Code:    diag.TreeUnexpectedFile,
		Pos:     diag.Pos{File: ch.rel},
		Message: fmt.Sprintf("unexpected %s %q is not part of the factory layout and is ignored", what, ch.rel),
		Hint:    hint,
	})
}

func (w *walker) symlink(rel string) {
	w.inv.Symlinks = append(w.inv.Symlinks, rel)
	w.c.Add(diag.Diagnostic{
		Code:    diag.TreeSymlinkSkipped,
		Pos:     diag.Pos{File: rel},
		Message: fmt.Sprintf("symlink %q is not followed", rel),
		Hint:    "replace the symlink with the real file or directory",
	})
}

// children lists dir (a path relative to the root, "" for the root) in name
// order. Dot entries and README files are dropped, symlinks are reported and
// dropped, and special files (FIFOs, sockets, devices) are reported as
// unexpected and dropped.
func (w *walker) children(dir string) ([]child, error) {
	ents, err := os.ReadDir(filepath.Join(w.root, filepath.FromSlash(dir)))
	if err != nil {
		return nil, err
	}
	var out []child
	for _, e := range ents {
		name := e.Name()
		if strings.HasPrefix(name, ".") || isReadme(name) {
			continue
		}
		ch := child{name: name, rel: path.Join(dir, name), isDir: e.IsDir()}
		switch {
		case e.Type()&fs.ModeSymlink != 0:
			w.symlink(ch.rel)
		case e.IsDir() || e.Type().IsRegular():
			out = append(out, ch)
		default:
			w.unexpected(ch, "")
		}
	}
	return out, nil
}

func isReadme(name string) bool {
	return strings.EqualFold(strings.TrimSuffix(name, path.Ext(name)), "README")
}

func (w *walker) run() error {
	ents, err := w.children("")
	if err != nil {
		return err
	}
	var haveFactory, haveFactoryYML bool
	for _, ch := range ents {
		switch {
		case ch.name == factoryFileName && !ch.isDir:
			haveFactory = true
			w.add(KindFactory, "", "", ch.rel)
		case ch.name == "factory.yml" && !ch.isDir:
			haveFactoryYML = true
		case !ch.isDir && isResourceDir(ch.name):
			w.unexpected(ch, fmt.Sprintf("%s must be a directory", ch.name))
		case ch.isDir:
			if err := w.resourceDir(ch); err != nil {
				return err
			}
		}
		// Any other root file or directory (docs/, LICENSE, ...) is not part
		// of the factory and is ignored without a warning.
	}
	if !haveFactory {
		d := diag.Diagnostic{
			Code:    diag.TreeFactoryMissing,
			Pos:     diag.Pos{File: factoryFileName},
			Message: "factory.yaml not found at the factory root",
		}
		if haveFactoryYML {
			d.Hint = "found factory.yml; rename it to factory.yaml"
		}
		w.c.Add(d)
	}
	return nil
}

func isResourceDir(name string) bool {
	switch name {
	case "stages", "workers", "skills", "automations", "runners", "webhooks", "scorers", "benchmarks":
		return true
	}
	return false
}

func (w *walker) resourceDir(ch child) error {
	switch ch.name {
	case "stages":
		return w.stages(ch.rel)
	case "skills":
		return w.skills(ch.rel, "")
	case "workers":
		return w.namedDirs(ch.rel, w.worker)
	case "automations":
		return w.namedDirs(ch.rel, func(d child) error {
			return w.definition(d, "automation.md", KindAutomation, d.name, "")
		})
	case "scorers":
		return w.namedDirs(ch.rel, func(d child) error {
			return w.definition(d, "scorer.md", KindScorer, d.name, "")
		})
	case "benchmarks":
		return w.namedDirs(ch.rel, w.suite)
	case "runners":
		return w.yamlFiles(ch.rel, KindRunner, "")
	case "webhooks":
		return w.yamlFiles(ch.rel, KindWebhook, "")
	}
	return nil
}

// stages records every file under stages/. Nothing is flagged: a prompt's
// {file} reference may point anywhere under the root and is checked later.
func (w *walker) stages(dir string) error {
	cs, err := w.children(dir)
	if err != nil {
		return err
	}
	for _, ch := range cs {
		if ch.isDir {
			if err := w.stages(ch.rel); err != nil {
				return err
			}
			continue
		}
		w.add(KindStagePrompt, "", "", ch.rel)
	}
	return nil
}

// skills records each directory under dir that holds a SKILL.md.
func (w *walker) skills(dir, owner string) error {
	return w.skillsIn(dir, owner, true)
}

func (w *walker) skillsIn(dir, owner string, top bool) error {
	cs, err := w.children(dir)
	if err != nil {
		return err
	}
	for _, ch := range cs {
		switch {
		case ch.isDir:
			if err := w.skillsIn(ch.rel, owner, false); err != nil {
				return err
			}
		case ch.name == skillFileName && top:
			w.unexpected(ch, "a skill is a directory that holds SKILL.md; move this file into skills/<name>/")
		case ch.name == skillFileName:
			w.add(KindSkill, path.Base(dir), owner, ch.rel)
		}
		// Other files are skill contents.
	}
	return nil
}

// namedDirs calls fn for each subdirectory of dir. Files directly in dir are unexpected.
func (w *walker) namedDirs(dir string, fn func(child) error) error {
	cs, err := w.children(dir)
	if err != nil {
		return err
	}
	for _, ch := range cs {
		if !ch.isDir {
			w.unexpected(ch, fmt.Sprintf("%s/ holds one subdirectory per resource", path.Base(dir)))
			continue
		}
		if err := fn(ch); err != nil {
			return err
		}
	}
	return nil
}

// definition handles a resource directory whose only meaningful file is def.
func (w *walker) definition(dir child, def string, kind ResourceKind, name, owner string) error {
	cs, err := w.children(dir.rel)
	if err != nil {
		return err
	}
	found := false
	for _, ch := range cs {
		if ch.name == def && !ch.isDir {
			found = true
			w.add(kind, name, owner, ch.rel)
			continue
		}
		w.unexpected(ch, "")
	}
	if !found {
		w.missingDefinition(dir, def)
	}
	return nil
}

func (w *walker) missingDefinition(dir child, def string) {
	w.c.Add(diag.Diagnostic{
		Code:    diag.TreeDefinitionMissing,
		Pos:     diag.Pos{File: dir.rel},
		Message: fmt.Sprintf("%s has no %s, so it defines no resource", dir.rel, def),
		Hint:    fmt.Sprintf("add %s/%s, or remove the directory", dir.rel, def),
	})
}

func (w *walker) worker(dir child) error {
	cs, err := w.children(dir.rel)
	if err != nil {
		return err
	}
	found := false
	for _, ch := range cs {
		switch {
		case ch.name == workerFileName && !ch.isDir:
			found = true
			w.add(KindWorker, dir.name, "", ch.rel)
		case ch.name == "skills" && ch.isDir:
			if err := w.skills(ch.rel, dir.name); err != nil {
				return err
			}
		default:
			w.unexpected(ch, "")
		}
	}
	if !found {
		w.missingDefinition(dir, workerFileName)
	}
	return nil
}

func (w *walker) suite(dir child) error {
	cs, err := w.children(dir.rel)
	if err != nil {
		return err
	}
	found := false
	for _, ch := range cs {
		switch {
		case ch.name == "suite.yaml" && !ch.isDir:
			found = true
			w.add(KindBenchmarkSuite, dir.name, "", ch.rel)
		case ch.name == "tasks" && ch.isDir:
			if err := w.yamlFiles(ch.rel, KindBenchmarkTask, dir.name); err != nil {
				return err
			}
		default:
			w.unexpected(ch, "")
		}
	}
	if !found {
		w.missingDefinition(dir, "suite.yaml")
	}
	return nil
}

// yamlFiles records every <name>.yaml directly in dir.
func (w *walker) yamlFiles(dir string, kind ResourceKind, owner string) error {
	cs, err := w.children(dir)
	if err != nil {
		return err
	}
	for _, ch := range cs {
		switch {
		case !ch.isDir && strings.HasSuffix(ch.name, yamlExt):
			w.add(kind, strings.TrimSuffix(ch.name, yamlExt), owner, ch.rel)
		case !ch.isDir && strings.HasSuffix(ch.name, ".yml"):
			w.unexpected(ch, fmt.Sprintf("rename it to %s",
				strings.TrimSuffix(ch.name, ".yml")+yamlExt))
		default:
			w.unexpected(ch, fmt.Sprintf("%s holds <name>%s files", path.Base(dir), yamlExt))
		}
	}
	return nil
}
