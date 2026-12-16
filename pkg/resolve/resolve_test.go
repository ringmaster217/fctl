package resolve_test

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/pkg/harness"
	"github.com/ringmaster217/fctl/pkg/resolve"
)

const (
	fy = "factory.yaml"
	bw = "workers/builder/worker.md"
	an = "automations/nightly/automation.md"
	sq = "scorers/quality/scorer.md"
)

type cascade string

const (
	cWorker     cascade = "worker"
	cAutomation cascade = "automation"
	cScorer     cascade = "scorer"
)

// srcWant is the expected provenance of one value.
type srcWant struct {
	file      string
	line      string // exact source line text (see lineOf)
	after     string // optional anchor for lineOf
	level     resolve.Level
	shorthand bool
}

type want struct {
	state resolve.State
	value any // compared with reflect.DeepEqual to Setting.Value; nil unless Set
	src   srcWant
}

func setW(value any, file, line string, level resolve.Level) want {
	return want{resolve.Set, value, srcWant{file: file, line: line, level: level}}
}

func shortW(value any, file, line string, level resolve.Level) want {
	return want{resolve.Set, value, srcWant{file: file, line: line, level: level, shorthand: true}}
}

func clearW(file, line string, level resolve.Level) want {
	return want{state: resolve.Cleared, src: srcWant{file: file, line: line, level: level}}
}

func clearShortW(file, line string, level resolve.Level) want {
	return want{state: resolve.Cleared, src: srcWant{file: file, line: line, level: level, shorthand: true}}
}

var unsetW = want{state: resolve.Unset}

type row struct {
	id      string
	rule    string
	cascade cascade
	fac     string            // factory variant, "" for the base
	b, a, s string            // extra frontmatter for builder, nightly, quality
	extra   map[string]string // file overrides applied last ("" deletes)
	key     string            // a Settings key; "" for check rows
	want    want
	check   func(t *testing.T, r *resolve.Resolution, files map[string]string)
}

func (r row) subject() string {
	switch r.cascade {
	case cAutomation:
		return "nightly"
	case cScorer:
		return "quality"
	}
	return "builder"
}

func variant(t *testing.T, name string) string {
	t.Helper()
	switch name {
	case "":
		return baseFactory
	case "model":
		return swap(t, baseFactory, "  harness:\n    type: claude-code\n    model: base-model\n    reasoningLevel: medium\n    auth:\n      source: environment\n", "  model: base-model\n")
	case "nonp":
		return swap(t, baseFactory, "networkPolicy:\n  allowedHosts: [factory.example.com]\n", "")
	case "nullrunner":
		return swap(t, baseFactory, "  runner: linux\n", "  runner: null\n")
	case "noscorer":
		return baseFactory[:strings.Index(baseFactory, "scorerDefaults:")]
	case "hooks":
		f := swap(t, baseFactory, "workerDefaults:\n", "hooks:\n  - format: cursor\n    path: /etc/factory-hooks\nworkerDefaults:\n")
		return swap(t, f, "  secrets: [BASE_SECRET]\n", "  secrets: [BASE_SECRET]\n  hooks:\n    - format: cursor\n      path: /etc/default-hooks\n")
	case "blueprint":
		return baseFactory + "blueprint:\n  worker: foreman\n  start:\n    to: triage\n  stages:\n    triage:\n      worker: builder\n      prompt: Triage it.\n      to: end\n"
	}
	t.Fatalf("unknown factory variant %q", name)
	return ""
}

func (r row) files(t *testing.T) map[string]string {
	t.Helper()
	files := tree(nil)
	files[fy] = variant(t, r.fac)
	if r.b != "" {
		files[bw] = builder(r.b)
	}
	if r.cascade == cAutomation {
		files[an] = nightly(r.a)
	}
	if r.cascade == cScorer {
		files[sq] = quality(r.s)
	}
	for p, c := range r.extra {
		if c == "" {
			delete(files, p)
		} else {
			files[p] = c
		}
	}
	return files
}

func checkSrc(t *testing.T, what string, got resolve.Source, files map[string]string, w srcWant) {
	t.Helper()
	if got.File != w.file {
		t.Errorf("%s: file = %q, want %q", what, got.File, w.file)
		return
	}
	if got.Level != w.level {
		t.Errorf("%s: level = %q, want %q", what, got.Level, w.level)
	}
	if got.Shorthand != w.shorthand {
		t.Errorf("%s: shorthand = %v, want %v", what, got.Shorthand, w.shorthand)
	}
	if w.line == "" { // a skill: a path, not a key
		if got.Line != 0 {
			t.Errorf("%s: line = %d, want 0", what, got.Line)
		}
		return
	}
	if line := lineOf(t, files[w.file], w.line, w.after); got.Line != line {
		t.Errorf("%s: line = %d, want %d (%q)", what, got.Line, line, w.line)
	}
	if got.Column == 0 {
		t.Errorf("%s: column = 0", what)
	}
}

func srcs(file string, level resolve.Level, lines ...string) []srcWant {
	var out []srcWant
	for _, l := range lines {
		out = append(out, srcWant{file: file, line: l, level: level})
	}
	return out
}

func checkSrcs(t *testing.T, what string, got []resolve.Source, files map[string]string, want []srcWant) {
	t.Helper()
	if len(got) != len(want) {
		t.Errorf("%s: %d sources, want %d: %v", what, len(got), len(want), got)
		return
	}
	for i := range want {
		checkSrc(t, what, got[i], files, want[i])
	}
}

func hook(path string) resolve.Hook {
	return resolve.Hook{Format: "cursor", Path: path, OnAsk: "deny"}
}

func mustWorker(t *testing.T, r *resolve.Resolution, name string) *resolve.Worker {
	t.Helper()
	w, ok := r.Worker(name)
	if !ok {
		t.Fatalf("no worker %q", name)
	}
	return w
}

func mustAutomation(t *testing.T, r *resolve.Resolution, name string) *resolve.Automation {
	t.Helper()
	a, ok := r.Automation(name)
	if !ok {
		t.Fatalf("no automation %q", name)
	}
	return a
}

type repoWant struct {
	owner, name string
	deferred    bool
	declared    string // the "  - owner: x" line in factory.yaml
	required    []srcWant
}

func checkRepos(t *testing.T, files map[string]string, got []resolve.Repository, want []repoWant) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("repositories = %d, want %d: %+v", len(got), len(want), got)
	}
	for i, w := range want {
		g := got[i]
		if g.Owner != w.owner || g.Name != w.name || g.Deferred != w.deferred {
			t.Errorf("repository %d = %s/%s deferred=%v, want %s/%s deferred=%v", i, g.Owner, g.Name, g.Deferred, w.owner, w.name, w.deferred)
		}
		checkSrc(t, w.owner+"/"+w.name+" declared", g.Declared, files, srcWant{file: fy, line: w.declared, level: resolve.LevelFactory})
		checkSrcs(t, w.owner+"/"+w.name+" requiredBy", g.RequiredBy, files, w.required)
	}
}

func checkRequired(t *testing.T, files map[string]string, got []resolve.RequiredRepo, want []resolve.RepoRef, at []srcWant) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("requiredRepos = %d, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if got[i].RepoRef != want[i] {
			t.Errorf("requiredRepos[%d] = %+v, want %+v", i, got[i].RepoRef, want[i])
		}
		checkSrc(t, "requiredRepos", got[i].Source, files, at[i])
	}
}

func checkSkills(t *testing.T, got []resolve.Skill, want []resolve.Skill) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("skills = %+v, want %+v", got, want)
	}
	for i, w := range want {
		g := got[i]
		if !reflect.DeepEqual(g, w) {
			t.Errorf("skill %d = %+v, want %+v", i, g, w)
		}
	}
}

func skillAt(level resolve.Level, name, path string, shadows ...resolve.Source) resolve.Skill {
	s := resolve.Skill{Name: name, Source: skillSrc(level, path)}
	if len(shadows) > 0 {
		s.Shadows = shadows
	}
	return s
}

var skillBody = skill

var rows = []row{
	// Worker cascade.
	{id: "W01", rule: "absent-inherits", cascade: cWorker, key: "runner", want: setW("linux", fy, "  runner: linux", resolve.LevelWorkerDefaults)},
	{id: "W02", rule: "absent-inherits", cascade: cWorker, key: "harness.reasoningLevel", want: setW("medium", fy, "    reasoningLevel: medium", resolve.LevelWorkerDefaults)},
	{id: "W03", rule: "absent-inherits", cascade: cWorker, key: "networkPolicy", want: setW(resolve.NetworkPolicy{AllowedHosts: []string{"factory.example.com"}}, fy, "networkPolicy:", resolve.LevelFactory)},
	{id: "W04", rule: "null-inherits/model", cascade: cWorker, b: "model: null\n", key: "harness.model", want: setW("base-model", fy, "    model: base-model", resolve.LevelWorkerDefaults)},
	{id: "W05", rule: "null-inherits/runner", cascade: cWorker, b: "runner: null\n", key: "runner", want: setW("linux", fy, "  runner: linux", resolve.LevelWorkerDefaults)},
	{id: "W06", rule: "null-inherits/networkPolicy", cascade: cWorker, b: "networkPolicy: null\n", key: "networkPolicy", want: setW(resolve.NetworkPolicy{AllowedHosts: []string{"factory.example.com"}}, fy, "networkPolicy:", resolve.LevelFactory)},
	{id: "W07", rule: "null-inherits/harness.type", cascade: cWorker, b: "harness:\n  type: null\n  model: worker-model\n", key: "harness.type", want: setW("claude-code", fy, "    type: claude-code", resolve.LevelWorkerDefaults)},
	{id: "W08", rule: "null-inherits/harness.type", cascade: cWorker, b: "harness:\n  type: null\n  model: worker-model\n", key: "harness.model", want: setW("worker-model", bw, "  model: worker-model", resolve.LevelWorker)},
	{id: "W09", rule: "null-inherits/harness.model", cascade: cWorker, b: "harness:\n  model: null\n  reasoningLevel: low\n", key: "harness.model", want: setW("base-model", fy, "    model: base-model", resolve.LevelWorkerDefaults)},
	{id: "W10", rule: "null-clears/reasoningLevel", cascade: cWorker, b: "harness:\n  reasoningLevel: null\n", key: "harness.reasoningLevel", want: clearW(bw, "  reasoningLevel: null", resolve.LevelWorker)},
	{id: "W11", rule: "null-clears/reasoningLevel", cascade: cWorker, b: "harness:\n  reasoningLevel: \"\"\n", key: "harness.reasoningLevel", want: clearW(bw, "  reasoningLevel: \"\"", resolve.LevelWorker)},
	{id: "W12", rule: "null-clears/auth", cascade: cWorker, b: "harness:\n  auth: null\n", key: "harness.auth", want: clearW(bw, "  auth: null", resolve.LevelWorker)},
	{id: "W13", rule: "list-replaces/secrets", cascade: cWorker, b: "secrets: [WORKER_SECRET]\n", key: "secrets", want: setW([]string{"WORKER_SECRET"}, bw, "secrets: [WORKER_SECRET]", resolve.LevelWorker)},
	{id: "W14", rule: "list-replaces/mcpServers", cascade: cWorker, b: "mcpServers:\n  own:\n    command: own-mcp\n", key: "mcpServers", want: setW([]resolve.MCPServer{{Name: "own", Command: "own-mcp"}}, bw, "mcpServers:", resolve.LevelWorker)},
	{id: "W15", rule: "empty-clears/secrets", cascade: cWorker, b: "secrets: []\n", key: "secrets", want: clearW(bw, "secrets: []", resolve.LevelWorker)},
	{id: "W16", rule: "empty-clears/mcpServers", cascade: cWorker, b: "mcpServers: {}\n", key: "mcpServers", want: clearW(bw, "mcpServers: {}", resolve.LevelWorker)},
	{id: "W17", rule: "model-shorthand", cascade: cWorker, b: "model: worker-model\n", key: "harness.type", want: shortW(harness.Default, bw, "model: worker-model", resolve.LevelWorker)},
	{id: "W18", rule: "model-shorthand", cascade: cWorker, b: "model: worker-model\n", key: "harness.model", want: shortW("worker-model", bw, "model: worker-model", resolve.LevelWorker)},
	{id: "W19", rule: "model-shorthand", cascade: cWorker, b: "model: worker-model\n", key: "harness.reasoningLevel", want: clearShortW(bw, "model: worker-model", resolve.LevelWorker)},
	{id: "W20", rule: "model-shorthand", cascade: cWorker, b: "model: worker-model\n", key: "harness.auth", want: clearShortW(bw, "model: worker-model", resolve.LevelWorker)},
	{id: "W21", rule: "harness-sparse", cascade: cWorker, fac: "model", b: "harness:\n  reasoningLevel: high\n", key: "harness.type", want: shortW(harness.Default, fy, "  model: base-model", resolve.LevelWorkerDefaults)},
	{id: "W22", rule: "harness-sparse", cascade: cWorker, fac: "model", b: "harness:\n  reasoningLevel: high\n", key: "harness.model", want: shortW("base-model", fy, "  model: base-model", resolve.LevelWorkerDefaults)},
	{id: "W23", rule: "harness-sparse", cascade: cWorker, fac: "model", b: "harness:\n  reasoningLevel: high\n", key: "harness.reasoningLevel", want: setW("high", bw, "  reasoningLevel: high", resolve.LevelWorker)},
	{id: "W24", rule: "harness-sparse", cascade: cWorker, b: "harness:\n  type: codex\n", key: "harness.model", want: setW("base-model", fy, "    model: base-model", resolve.LevelWorkerDefaults)},
	{id: "W25", rule: "harness-model-empty", cascade: cWorker, b: "harness:\n  model: \"\"\n", key: "harness.model", want: setW("", bw, "  model: \"\"", resolve.LevelWorker)},
	{id: "W26", rule: "network-policy-empty-is-value", cascade: cWorker, b: "networkPolicy: {}\n", key: "networkPolicy", want: setW(resolve.NetworkPolicy{}, bw, "networkPolicy: {}", resolve.LevelWorker)},
	{id: "W27", rule: "null-inherits/runner", cascade: cWorker, fac: "nullrunner", key: "runner", want: unsetW},
	{id: "W28", rule: "absent-inherits", cascade: cWorker, fac: "nonp", key: "networkPolicy", want: unsetW},
	{id: "W29", rule: "hooks", cascade: cWorker, fac: "hooks", key: "hooks", want: setW([]resolve.Hook{hook("/etc/default-hooks")}, fy, "  hooks:", resolve.LevelWorkerDefaults)},
	{id: "W30", rule: "hooks", cascade: cWorker, fac: "hooks", key: "factoryHooks", want: setW([]resolve.Hook{hook("/etc/factory-hooks")}, fy, "hooks:", resolve.LevelFactory)},
	{id: "W31", rule: "hooks", cascade: cWorker, fac: "hooks", b: "hooks:\n  - format: cursor\n    path: /opt/worker-hooks\n", key: "hooks", want: setW([]resolve.Hook{hook("/opt/worker-hooks")}, bw, "hooks:", resolve.LevelWorker)},
	{id: "W32", rule: "hooks", cascade: cWorker, fac: "hooks", b: "hooks: []\n", key: "hooks", want: clearW(bw, "hooks: []", resolve.LevelWorker)},
	{id: "W33", rule: "hooks", cascade: cWorker, fac: "hooks", b: "hooks: []\n", key: "factoryHooks", want: setW([]resolve.Hook{hook("/etc/factory-hooks")}, fy, "hooks:", resolve.LevelFactory)},
	{id: "W34", rule: "repos", cascade: cWorker, b: "requiredRepos:\n  - owner: docs-team\n    name: docs\n", check: func(t *testing.T, r *resolve.Resolution, files map[string]string) {
		b := mustWorker(t, r, "builder")
		checkRepos(t, files, b.Config.Repositories, []repoWant{
			{owner: "acme", name: "app", declared: "  - owner: acme"},
			{owner: "docs-team", name: "docs", deferred: true, declared: "  - owner: docs-team", required: srcs(bw, resolve.LevelWorker, "  - owner: docs-team")},
		})
		checkRequired(t, files, b.Config.RequiredRepos, []resolve.RepoRef{{Owner: "docs-team", Name: "docs"}}, srcs(bw, resolve.LevelWorker, "  - owner: docs-team"))
		f := mustWorker(t, r, "foreman")
		checkRepos(t, files, f.Config.Repositories, []repoWant{{owner: "acme", name: "app", declared: "  - owner: acme"}})
	}},
	{id: "W35", rule: "repos", cascade: cWorker, b: "requiredRepos:\n  - owner: acme\n    name: app\n", check: func(t *testing.T, r *resolve.Resolution, files map[string]string) {
		b := mustWorker(t, r, "builder")
		checkRepos(t, files, b.Config.Repositories, []repoWant{
			{owner: "acme", name: "app", declared: "  - owner: acme", required: srcs(bw, resolve.LevelWorker, "  - owner: acme")},
		})
	}},
	{id: "W36", rule: "skills", cascade: cWorker, extra: map[string]string{
		"skills/go/SKILL.md": skillBody("go"), "skills/lint/SKILL.md": skillBody("lint"), "workers/builder/skills/go/SKILL.md": skillBody("go"),
	}, check: func(t *testing.T, r *resolve.Resolution, _ map[string]string) {
		checkSkills(t, mustWorker(t, r, "builder").Config.Skills, []resolve.Skill{
			skillAt(resolve.LevelWorker, "go", "workers/builder/skills/go/SKILL.md", skillSrc(resolve.LevelFactory, "skills/go/SKILL.md")),
			skillAt(resolve.LevelFactory, "lint", "skills/lint/SKILL.md"),
		})
		checkSkills(t, mustWorker(t, r, "foreman").Config.Skills, []resolve.Skill{
			skillAt(resolve.LevelFactory, "go", "skills/go/SKILL.md"),
			skillAt(resolve.LevelFactory, "lint", "skills/lint/SKILL.md"),
		})
	}},
	{id: "W37", rule: "skills", cascade: cWorker, extra: map[string]string{
		"skills/a/x/SKILL.md": skillBody("x"), "skills/b/x/SKILL.md": skillBody("x"),
	}, check: func(t *testing.T, r *resolve.Resolution, _ map[string]string) {
		checkSkills(t, mustWorker(t, r, "foreman").Config.Skills, []resolve.Skill{
			skillAt(resolve.LevelFactory, "x", "skills/a/x/SKILL.md", skillSrc(resolve.LevelFactory, "skills/b/x/SKILL.md")),
		})
	}},

	// Automation cascade (nightly targets builder).
	{id: "A01", rule: "absent-inherits", cascade: cAutomation, b: "runner: big\n", key: "runner", want: setW("big", bw, "runner: big", resolve.LevelWorker)},
	{id: "A02", rule: "absent-inherits", cascade: cAutomation, key: "harness.model", want: setW("base-model", fy, "    model: base-model", resolve.LevelWorkerDefaults)},
	{id: "A03", rule: "absent-inherits", cascade: cAutomation, b: "networkPolicy:\n  allowedHosts: [worker.example.com]\n", key: "networkPolicy", want: setW(resolve.NetworkPolicy{AllowedHosts: []string{"worker.example.com"}}, bw, "networkPolicy:", resolve.LevelWorker)},
	{id: "A04", rule: "null-inherits/model", cascade: cAutomation, b: "model: worker-model\n", a: "model: null\n", key: "harness.model", want: shortW("worker-model", bw, "model: worker-model", resolve.LevelWorker)},
	{id: "A05", rule: "null-inherits/runner", cascade: cAutomation, b: "runner: big\n", a: "runner: null\n", key: "runner", want: setW("big", bw, "runner: big", resolve.LevelWorker)},
	{id: "A06", rule: "null-inherits/harness.type", cascade: cAutomation, a: "harness:\n  type: null\n  model: auto-model\n", key: "harness.type", want: setW("claude-code", fy, "    type: claude-code", resolve.LevelWorkerDefaults)},
	{id: "A07", rule: "null-inherits/harness.model", cascade: cAutomation, b: "harness:\n  model: worker-model\n", a: "harness:\n  model: null\n  reasoningLevel: low\n", key: "harness.model", want: setW("worker-model", bw, "  model: worker-model", resolve.LevelWorker)},
	{id: "A08", rule: "null-clears/reasoningLevel", cascade: cAutomation, b: "harness:\n  reasoningLevel: high\n", a: "harness:\n  reasoningLevel: null\n", key: "harness.reasoningLevel", want: clearW(an, "  reasoningLevel: null", resolve.LevelAutomation)},
	{id: "A09", rule: "null-clears/auth", cascade: cAutomation, a: "harness:\n  auth: null\n", key: "harness.auth", want: clearW(an, "  auth: null", resolve.LevelAutomation)},
	{id: "A10", rule: "list-replaces/secrets", cascade: cAutomation, b: "secrets: [WORKER_SECRET]\n", a: "secrets: [AUTO_SECRET]\n", key: "secrets", want: setW([]string{"AUTO_SECRET"}, an, "secrets: [AUTO_SECRET]", resolve.LevelAutomation)},
	{id: "A11", rule: "list-replaces/mcpServers", cascade: cAutomation, a: "mcpServers:\n  auto:\n    url: https://auto.example.com\n", key: "mcpServers", want: setW([]resolve.MCPServer{{Name: "auto", URL: "https://auto.example.com"}}, an, "mcpServers:", resolve.LevelAutomation)},
	{id: "A12", rule: "empty-clears/secrets", cascade: cAutomation, b: "secrets: [WORKER_SECRET]\n", a: "secrets: []\n", key: "secrets", want: clearW(an, "secrets: []", resolve.LevelAutomation)},
	{id: "A13", rule: "empty-clears/mcpServers", cascade: cAutomation, a: "mcpServers: {}\n", key: "mcpServers", want: clearW(an, "mcpServers: {}", resolve.LevelAutomation)},
	{id: "A14", rule: "model-shorthand", cascade: cAutomation, a: "model: auto-model\n", key: "harness.type", want: shortW(harness.Default, an, "model: auto-model", resolve.LevelAutomation)},
	{id: "A15", rule: "model-shorthand", cascade: cAutomation, a: "model: auto-model\n", key: "harness.reasoningLevel", want: clearShortW(an, "model: auto-model", resolve.LevelAutomation)},
	{id: "A16", rule: "harness-sparse", cascade: cAutomation, b: "model: worker-model\n", a: "harness:\n  reasoningLevel: low\n", key: "harness.model", want: shortW("worker-model", bw, "model: worker-model", resolve.LevelWorker)},
	{id: "A17", rule: "harness-sparse", cascade: cAutomation, b: "model: worker-model\n", a: "harness:\n  reasoningLevel: low\n", key: "harness.reasoningLevel", want: setW("low", an, "  reasoningLevel: low", resolve.LevelAutomation)},
	{id: "A18", rule: "repos-additive", cascade: cAutomation, b: "requiredRepos:\n  - owner: docs-team\n    name: docs\n", a: "requiredRepos:\n  - owner: tools\n    name: cli\n", check: func(t *testing.T, r *resolve.Resolution, files map[string]string) {
		a := mustAutomation(t, r, "nightly")
		if a.Config == nil {
			t.Fatal("no config")
		}
		checkRequired(t, files, a.Config.RequiredRepos,
			[]resolve.RepoRef{{Owner: "docs-team", Name: "docs"}, {Owner: "tools", Name: "cli"}},
			[]srcWant{{file: bw, line: "  - owner: docs-team", level: resolve.LevelWorker}, {file: an, line: "  - owner: tools", level: resolve.LevelAutomation}})
		checkRepos(t, files, a.Config.Repositories, []repoWant{
			{owner: "acme", name: "app", declared: "  - owner: acme"},
			{owner: "docs-team", name: "docs", deferred: true, declared: "  - owner: docs-team", required: srcs(bw, resolve.LevelWorker, "  - owner: docs-team")},
			{owner: "tools", name: "cli", deferred: true, declared: "  - owner: tools", required: srcs(an, resolve.LevelAutomation, "  - owner: tools")},
		})
		b := mustWorker(t, r, "builder")
		if len(b.Config.RequiredRepos) != 1 || len(b.Config.Repositories) != 2 {
			t.Errorf("builder changed: %d requiredRepos, %d repositories", len(b.Config.RequiredRepos), len(b.Config.Repositories))
		}
	}},
	{id: "A19", rule: "hooks", cascade: cAutomation, fac: "hooks", b: "hooks:\n  - format: cursor\n    path: /opt/worker-hooks\n", key: "hooks", want: setW([]resolve.Hook{hook("/opt/worker-hooks")}, bw, "hooks:", resolve.LevelWorker)},
	{id: "A20", rule: "target", cascade: cAutomation, extra: map[string]string{
		an: "---\ntriggers:\n  - provider: github\n    event: issue_opened\n---\nRun it.\n",
	}, check: func(t *testing.T, r *resolve.Resolution, files map[string]string) {
		a := mustAutomation(t, r, "nightly")
		if a.Target.Kind != resolve.TargetWorker || a.Target.Name != "foreman" {
			t.Errorf("target = %+v", a.Target)
		}
		checkSrc(t, "target", a.Target.Source, files, srcWant{file: "workers/foreman/worker.md", line: "workerRole: foreman", level: resolve.LevelDefault})
		if a.Config == nil {
			t.Fatal("no config")
		}
		checkSettingValue(t, a.Config.Settings(), "runner", setW("linux", fy, "  runner: linux", resolve.LevelWorkerDefaults), files)
	}},
	{id: "A21", rule: "target", cascade: cAutomation, fac: "blueprint", extra: map[string]string{
		an: "---\nstage: triage\ntriggers:\n  - provider: github\n    event: issue_opened\n---\nRun it.\n",
	}, check: func(t *testing.T, r *resolve.Resolution, files map[string]string) {
		a := mustAutomation(t, r, "nightly")
		if a.Target.Kind != resolve.TargetStage || a.Target.Name != "triage" || a.Target.StageWorker != "builder" {
			t.Errorf("target = %+v", a.Target)
		}
		checkSrc(t, "target", a.Target.Source, files, srcWant{file: an, line: "stage: triage", level: resolve.LevelAutomation})
		if a.Config != nil {
			t.Error("stage target has a config")
		}
	}},
	{id: "A22", rule: "skills", cascade: cAutomation, extra: map[string]string{"workers/builder/skills/go/SKILL.md": skillBody("go")}, check: func(t *testing.T, r *resolve.Resolution, _ map[string]string) {
		a := mustAutomation(t, r, "nightly")
		if a.Config == nil || len(a.Config.Skills) != 1 {
			t.Fatalf("config = %+v", a.Config)
		}
		if !reflect.DeepEqual(a.Config.Skills, mustWorker(t, r, "builder").Config.Skills) {
			t.Error("automation skills differ from the worker's")
		}
	}},
	{id: "A23", rule: "target", cascade: cAutomation, a: "enabled: false\n", check: func(t *testing.T, r *resolve.Resolution, _ map[string]string) {
		a := mustAutomation(t, r, "nightly")
		if a.Enabled || a.Config == nil {
			t.Errorf("enabled = %v, config nil = %v", a.Enabled, a.Config == nil)
		}
	}},

	// Scorer cascade.
	{id: "S01", rule: "absent-inherits", cascade: cScorer, key: "model", want: setW("judge-model", fy, "  model: judge-model", resolve.LevelScorerDefaults)},
	{id: "S02", rule: "absent-inherits", cascade: cScorer, key: "runner", want: setW("judge-box", fy, "  runner: judge-box", resolve.LevelScorerDefaults)},
	{id: "S03", rule: "absent-inherits", cascade: cScorer, key: "mcpServers", want: want{resolve.Set, []resolve.MCPServer{{Name: "judge", URL: "https://judge.example.com"}}, srcWant{file: fy, line: "  mcpServers:", after: "scorerDefaults:", level: resolve.LevelScorerDefaults}}},
	{id: "S04", rule: "set-overrides", cascade: cScorer, s: "model: own-judge\n", key: "model", want: setW("own-judge", sq, "model: own-judge", resolve.LevelScorer)},
	{id: "S05", rule: "null-inherits/runner", cascade: cScorer, s: "runner: null\n", key: "runner", want: setW("judge-box", fy, "  runner: judge-box", resolve.LevelScorerDefaults)},
	{id: "S06", rule: "list-replaces/secrets", cascade: cScorer, s: "secrets: [SCORER_SECRET]\n", key: "secrets", want: setW([]string{"SCORER_SECRET"}, sq, "secrets: [SCORER_SECRET]", resolve.LevelScorer)},
	{id: "S07", rule: "list-replaces/mcpServers", cascade: cScorer, s: "mcpServers:\n  own:\n    command: judge-mcp\n", key: "mcpServers", want: setW([]resolve.MCPServer{{Name: "own", Command: "judge-mcp"}}, sq, "mcpServers:", resolve.LevelScorer)},
	{id: "S08", rule: "empty-clears/secrets", cascade: cScorer, s: "secrets: []\n", key: "secrets", want: clearW(sq, "secrets: []", resolve.LevelScorer)},
	{id: "S09", rule: "empty-clears/mcpServers", cascade: cScorer, s: "mcpServers: {}\n", key: "mcpServers", want: clearW(sq, "mcpServers: {}", resolve.LevelScorer)},
	{id: "S10", rule: "scorer-no-worker-defaults", cascade: cScorer, fac: "noscorer", key: "model", want: unsetW},
	{id: "S11", rule: "scorer-no-worker-defaults", cascade: cScorer, fac: "noscorer", key: "runner", want: unsetW},
	{id: "S12", rule: "scorer-no-worker-defaults", cascade: cScorer, fac: "noscorer", key: "secrets", want: unsetW},
	{id: "S13", rule: "scorer-no-worker-defaults", cascade: cScorer, fac: "noscorer", key: "mcpServers", want: unsetW},
}

func checkSettingValue(t *testing.T, ss []resolve.Setting, key string, w want, files map[string]string) {
	t.Helper()
	i := slices.IndexFunc(ss, func(s resolve.Setting) bool { return s.Key == key })
	if i < 0 {
		t.Fatalf("no setting %q", key)
	}
	s := ss[i]
	if s.State != w.state {
		t.Errorf("%s: state = %v, want %v", key, s.State, w.state)
		return
	}
	if !reflect.DeepEqual(s.Value, w.value) {
		t.Errorf("%s: value = %#v, want %#v", key, s.Value, w.value)
	}
	if w.state == resolve.Unset {
		if s.Source != (resolve.Source{}) {
			t.Errorf("%s: unset value has source %v", key, s.Source)
		}
		return
	}
	checkSrc(t, key, s.Source, files, w.src)
}

func TestResolveCascades(t *testing.T) {
	for _, row := range rows {
		t.Run(row.id+"/"+row.rule, func(t *testing.T) {
			files := row.files(t)
			r := Resolve(t, files)
			if row.check != nil {
				row.check(t, r, files)
				return
			}
			var ss []resolve.Setting
			switch row.cascade {
			case cWorker:
				ss = mustWorker(t, r, row.subject()).Config.Settings()
			case cAutomation:
				a := mustAutomation(t, r, row.subject())
				if a.Config == nil {
					t.Fatal("automation has no config")
				}
				ss = a.Config.Settings()
			case cScorer:
				s, ok := r.Scorer(row.subject())
				if !ok {
					t.Fatal("no scorer")
				}
				ss = s.Config.Settings()
			}
			checkSettingValue(t, ss, row.key, row.want, files)
		})
	}
}

// Resolve loads files as a valid factory and resolves it.
func Resolve(t *testing.T, files map[string]string) *resolve.Resolution {
	t.Helper()
	return resolve.Resolve(load(t, writeTree(t, files)))
}

var requiredRules = map[cascade][]string{
	cWorker: {
		"absent-inherits", "null-inherits/model", "null-inherits/runner", "null-inherits/networkPolicy",
		"null-inherits/harness.type", "null-inherits/harness.model", "null-clears/reasoningLevel", "null-clears/auth",
		"list-replaces/secrets", "list-replaces/mcpServers", "empty-clears/secrets", "empty-clears/mcpServers",
		"model-shorthand", "harness-sparse", "harness-model-empty", "network-policy-empty-is-value", "hooks", "repos", "skills",
	},
	cAutomation: {
		"absent-inherits", "null-inherits/model", "null-inherits/runner", "null-inherits/harness.type",
		"null-inherits/harness.model", "null-clears/reasoningLevel", "null-clears/auth", "list-replaces/secrets",
		"list-replaces/mcpServers", "empty-clears/secrets", "empty-clears/mcpServers", "model-shorthand",
		"harness-sparse", "repos-additive", "hooks", "skills", "target",
	},
	cScorer: {
		"absent-inherits", "set-overrides", "null-inherits/runner", "list-replaces/secrets", "list-replaces/mcpServers",
		"empty-clears/secrets", "empty-clears/mcpServers", "scorer-no-worker-defaults",
	},
}

func TestRuleCoverage(t *testing.T) {
	have := map[cascade]map[string]bool{}
	ids := map[string]bool{}
	for _, r := range rows {
		if ids[r.id] {
			t.Errorf("duplicate row id %s", r.id)
		}
		ids[r.id] = true
		if !slices.Contains(requiredRules[r.cascade], r.rule) {
			t.Errorf("row %s: unknown rule %q for %s", r.id, r.rule, r.cascade)
		}
		if have[r.cascade] == nil {
			have[r.cascade] = map[string]bool{}
		}
		have[r.cascade][r.rule] = true
	}
	for c, rules := range requiredRules {
		for _, rule := range rules {
			if !have[c][rule] {
				t.Errorf("no row for %s rule %q", c, rule)
			}
		}
	}
}

func TestSettingsKeys(t *testing.T) {
	var keys []string
	for _, s := range (&resolve.Config{}).Settings() {
		keys = append(keys, s.Key)
	}
	want := []string{"harness.type", "harness.model", "harness.reasoningLevel", "harness.auth", "runner", "secrets", "mcpServers", "networkPolicy", "hooks", "factoryHooks"}
	if !slices.Equal(keys, want) {
		t.Errorf("Config keys = %v", keys)
	}
	keys = nil
	for _, s := range (&resolve.ScorerConfig{}).Settings() {
		keys = append(keys, s.Key)
	}
	want = []string{"model", "runner", "secrets", "mcpServers"}
	if !slices.Equal(keys, want) {
		t.Errorf("ScorerConfig keys = %v", keys)
	}
}

func TestEffectiveHooks(t *testing.T) {
	files := tree(map[string]string{fy: variant(t, "hooks")})
	r := Resolve(t, files)
	got := mustWorker(t, r, "builder").Config.EffectiveHooks()
	want := []resolve.Hook{hook("/etc/default-hooks"), hook("/etc/factory-hooks")}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("EffectiveHooks = %+v", got)
	}
}
