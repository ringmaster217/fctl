package spec

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/ringmaster217/fctl/pkg/diag"
)

// Factory is a loaded factory: every resource that passed schema validation,
// decoded, plus the inventory. Assemble builds it; nothing changes it
// afterwards. Accessors return fresh slices, but the resources they point to
// are shared: callers must treat them as read-only. A Factory is safe for
// concurrent reads.
type Factory struct {
	inv         Inventory
	docs        map[string]*Document // by Path, for Pos
	manifest    *Manifest
	workers     []*Worker
	automations []*Automation
	runners     []*Runner
	webhooks    []*Webhook
	scorers     []*Scorer
	suites      []*BenchmarkSuite
	tasks       []*BenchmarkTask
	missing     []Entry
	exts        []ExtensionUse
}

func cloneInventory(inv *Inventory) Inventory {
	return Inventory{
		Root:     inv.Root,
		Entries:  slices.Clone(inv.Entries),
		Symlinks: slices.Clone(inv.Symlinks),
	}
}

// Assemble decodes docs into a Factory. docs must be the documents returned
// by validate.Schemas for inv: decoding assumes each one passed schema
// validation and reports nothing. Files that failed to parse or validate are
// simply absent (see Missing). The error is non-nil only for internal
// failures: a document that is not in inv, has the wrong kind, appears twice,
// has no schema, or does not decode (an fctl bug).
func Assemble(inv *Inventory, docs []*Document) (*Factory, error) {
	f := &Factory{inv: cloneInventory(inv), docs: map[string]*Document{}}
	byPath := make(map[string]Entry, len(f.inv.Entries))
	for _, e := range f.inv.Entries {
		byPath[e.Path] = e
	}
	for _, doc := range docs {
		if doc == nil {
			return nil, fmt.Errorf("spec: Assemble got a nil document")
		}
		e, ok := byPath[doc.Path]
		switch {
		case !ok:
			return nil, fmt.Errorf("spec: Assemble got %s, which is not in the inventory", doc.Path)
		case e.Kind != doc.Kind:
			return nil, fmt.Errorf("spec: Assemble got %s as %s, but the inventory has it as %s", doc.Path, doc.Kind, e.Kind)
		}
		if _, dup := f.docs[doc.Path]; dup {
			return nil, fmt.Errorf("spec: Assemble got %s twice", doc.Path)
		}
		if _, ok := doc.Kind.SchemaKind(); !ok {
			return nil, fmt.Errorf("spec: Assemble got %s, which has no schema (kind %s)", doc.Path, doc.Kind)
		}
		if doc.Root == nil {
			return nil, fmt.Errorf("spec: Assemble got %s without a parsed document", doc.Path)
		}
		d := &decoder{file: doc.Path}
		switch doc.Kind {
		case KindFactory:
			f.manifest = decManifest(d, doc)
		case KindWorker:
			f.workers = append(f.workers, decWorker(d, doc))
		case KindAutomation:
			f.automations = append(f.automations, decAutomation(d, doc))
		case KindRunner:
			f.runners = append(f.runners, decRunner(d, doc))
		case KindWebhook:
			f.webhooks = append(f.webhooks, decWebhook(d, doc))
		case KindScorer:
			f.scorers = append(f.scorers, decScorer(d, doc))
		case KindBenchmarkSuite:
			f.suites = append(f.suites, decSuite(d, doc))
		case KindBenchmarkTask:
			f.tasks = append(f.tasks, decTask(d, doc))
		default:
			return nil, fmt.Errorf("spec: Assemble got %s of unknown kind %s", doc.Path, doc.Kind)
		}
		if d.err != nil {
			return nil, d.err
		}
		f.docs[doc.Path] = doc
		f.exts = append(f.exts, d.exts...)
	}
	slices.SortFunc(f.exts, func(a, b ExtensionUse) int {
		return cmp.Or(strings.Compare(a.File, b.File), cmp.Compare(a.KeyPos.Line, b.KeyPos.Line), cmp.Compare(a.KeyPos.Column, b.KeyPos.Column))
	})
	sortByPath(f.workers, func(w *Worker) string { return w.Path })
	sortByPath(f.automations, func(a *Automation) string { return a.Path })
	sortByPath(f.runners, func(r *Runner) string { return r.Path })
	sortByPath(f.webhooks, func(w *Webhook) string { return w.Path })
	sortByPath(f.scorers, func(s *Scorer) string { return s.Path })
	sortByPath(f.suites, func(s *BenchmarkSuite) string { return s.Path })
	sortByPath(f.tasks, func(t *BenchmarkTask) string { return t.Path })
	for _, e := range f.inv.Entries {
		if _, hasSchema := e.Kind.SchemaKind(); hasSchema && f.docs[e.Path] == nil {
			f.missing = append(f.missing, e)
		}
	}
	return f, nil
}

func sortByPath[T any](s []T, path func(T) string) {
	slices.SortFunc(s, func(a, b T) int { return strings.Compare(path(a), path(b)) })
}

// Root returns the absolute factory directory.
func (f *Factory) Root() string { return f.inv.Root }

// Inventory returns a copy of the inventory the factory was assembled from.
func (f *Factory) Inventory() *Inventory {
	inv := cloneInventory(&f.inv)
	return &inv
}

// Manifest returns factory.yaml, or nil when it is missing or failed parsing
// or schema validation.
func (f *Factory) Manifest() *Manifest { return f.manifest }

// Blueprint returns the blueprint. It reports false when there is no
// manifest or no blueprint key.
func (f *Factory) Blueprint() (Blueprint, bool) {
	if f.manifest == nil {
		return Blueprint{}, false
	}
	return f.manifest.Blueprint.Get()
}

// Workers returns the decoded workers, in path order.
func (f *Factory) Workers() []*Worker { return slices.Clone(f.workers) }

// Worker returns the worker with the given directory name.
func (f *Factory) Worker(name string) (*Worker, bool) {
	return find(f.workers, func(w *Worker) bool { return w.Name == name })
}

// Automations returns the decoded automations, in path order.
func (f *Factory) Automations() []*Automation { return slices.Clone(f.automations) }

// Automation returns the automation with the given directory name.
func (f *Factory) Automation(name string) (*Automation, bool) {
	return find(f.automations, func(a *Automation) bool { return a.Name == name })
}

// Runners returns the decoded runners, in path order.
func (f *Factory) Runners() []*Runner { return slices.Clone(f.runners) }

// Runner returns the runner with the given name.
func (f *Factory) Runner(name string) (*Runner, bool) {
	return find(f.runners, func(r *Runner) bool { return r.Name == name })
}

// Webhooks returns the decoded webhooks, in path order.
func (f *Factory) Webhooks() []*Webhook { return slices.Clone(f.webhooks) }

// Webhook returns the webhook with the given name.
func (f *Factory) Webhook(name string) (*Webhook, bool) {
	return find(f.webhooks, func(w *Webhook) bool { return w.Name == name })
}

// Scorers returns the decoded scorers, in path order.
func (f *Factory) Scorers() []*Scorer { return slices.Clone(f.scorers) }

// Scorer returns the scorer in the directory slug.
func (f *Factory) Scorer(slug string) (*Scorer, bool) {
	return find(f.scorers, func(s *Scorer) bool { return s.Slug == slug })
}

// Suites returns the decoded benchmark suites, in path order.
func (f *Factory) Suites() []*BenchmarkSuite { return slices.Clone(f.suites) }

// Suite returns the benchmark suite in the directory slug.
func (f *Factory) Suite(slug string) (*BenchmarkSuite, bool) {
	return find(f.suites, func(s *BenchmarkSuite) bool { return s.Slug == slug })
}

// Tasks returns the decoded tasks of one suite, in path order.
func (f *Factory) Tasks(suite string) []*BenchmarkTask {
	var out []*BenchmarkTask
	for _, t := range f.tasks {
		if t.Suite == suite {
			out = append(out, t)
		}
	}
	return out
}

// Task returns one task of a suite.
func (f *Factory) Task(suite, slug string) (*BenchmarkTask, bool) {
	return find(f.tasks, func(t *BenchmarkTask) bool { return t.Suite == suite && t.Slug == slug })
}

func find[T any](s []T, match func(T) bool) (T, bool) {
	if i := slices.IndexFunc(s, match); i >= 0 {
		return s[i], true
	}
	var zero T
	return zero, false
}

// Skills returns the skill entries of the inventory (Owner is the worker for
// worker skills).
func (f *Factory) Skills() []Entry { return f.inv.ByKind(KindSkill) }

// StagePrompts returns the stage prompt files of the inventory.
func (f *Factory) StagePrompts() []Entry { return f.inv.ByKind(KindStagePrompt) }

// Exists reports whether the inventory holds a resource of kind k named name,
// whether or not it decoded. Use it for "does X exist" checks so a runner
// that failed schema validation is not also reported as missing. Not for
// tasks or skills, whose names are only unique per owner.
func (f *Factory) Exists(k ResourceKind, name string) bool {
	_, ok := f.inv.Lookup(k, name)
	return ok
}

// Missing returns the inventory entries with a schema that were not decoded
// because they failed parsing or schema validation, in path order.
func (f *Factory) Missing() []Entry { return slices.Clone(f.missing) }

// Complete reports whether every inventory entry of kind k decoded. Checks
// that count resources (exactly one foreman) should skip when it is false.
func (f *Factory) Complete(k ResourceKind) bool {
	for _, e := range f.missing {
		if e.Kind == k {
			return false
		}
	}
	return true
}

// Pos returns the position of the JSON pointer ptr in file, like
// Document.Pos, or a Pos with only File and Pointer when the file was not
// decoded.
func (f *Factory) Pos(file, ptr string) diag.Pos {
	if doc, ok := f.docs[file]; ok {
		return doc.Pos(ptr)
	}
	return diag.Pos{File: file, Pointer: ptr}
}

// ExtensionKeys returns every x-* key in the decoded files, sorted by file
// and position. Only objects whose schema allows ^x- keys are listed; keys of
// data maps (env, headers, mcpServers, filter...) never are.
func (f *Factory) ExtensionKeys() []ExtensionUse { return slices.Clone(f.exts) }

// Document returns the parsed document for file when it was decoded.
// Callers must not modify it.
func (f *Factory) Document(file string) (*Document, bool) {
	d, ok := f.docs[file]
	return d, ok
}
