package validate

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode"

	fixtures "github.com/ringmaster217/fctl/internal/corpus"
	"github.com/ringmaster217/fctl/pkg/diag"
)

func isPolicyDomain(c diag.Code) bool {
	domain, _, _ := strings.Cut(string(c), ".")
	return domain == "policy"
}

func TestPolicyRegistry(t *testing.T) {
	seen := map[diag.Code]bool{}
	for _, p := range policies {
		info, ok := diag.Lookup(p.code)
		if !ok {
			t.Errorf("policy code %q is not registered", p.code)
			continue
		}
		if seen[p.code] {
			t.Errorf("code %q is emitted by two policies", p.code)
		}
		seen[p.code] = true
		if _, ok := policyAnchors[p.code]; !ok {
			t.Errorf("code %q has no anchor", p.code)
		}
		want := diag.Error
		if strings.HasSuffix(string(p.code), "-will-not-fire") || p.code == diag.PolicyScorerToolsWithoutRunner {
			want = diag.Warning
		}
		if info.Severity != want {
			t.Errorf("code %q has severity %v, want %v", p.code, info.Severity, want)
		}
		if slices.ContainsFunc(invariants, func(ck invariant) bool { return ck.code == p.code }) {
			t.Errorf("code %q is also an invariant", p.code)
		}
	}
	for _, info := range diag.Codes() {
		if isPolicyDomain(info.Code) && !seen[info.Code] {
			t.Errorf("code %q is registered but no policy emits it", info.Code)
		}
	}
	for _, ck := range invariants {
		if isPolicyDomain(ck.code) {
			t.Errorf("invariant %q has the policy domain", ck.code)
		}
	}
	if len(policies) != 16 || len(policyAnchors) != 16 {
		t.Errorf("len(policies) = %d, len(policyAnchors) = %d, want 16", len(policies), len(policyAnchors))
	}
}

// slug is the GitHub anchor of a Markdown heading.
func slug(heading string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(heading) {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_':
			b.WriteRune(r)
		case r == ' ':
			b.WriteByte('-')
		}
	}
	return b.String()
}

func TestPolicyNoteSections(t *testing.T) {
	data, err := os.ReadFile("../../" + PolicyNote)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	var slugs []string
	for _, line := range strings.Split(text, "\n") {
		if h, ok := strings.CutPrefix(line, "## "); ok {
			slugs = append(slugs, slug(h))
		}
	}
	for code, anchor := range policyAnchors {
		if !slices.Contains(slugs, anchor) {
			t.Errorf("code %q: %s has no section %q (sections: %q)", code, PolicyNote, anchor, slugs)
		}
		if !strings.Contains(text, "`"+string(code)+"`") {
			t.Errorf("%s does not mention `%s`", PolicyNote, code)
		}
	}
}

const (
	hookYAML  = "  - format: cursor\n    path: /opt/hooks\n"
	sha40     = "0123456789abcdef0123456789abcdef01234567"
	runnerNix = "platform:\n  linux:\n    dockerImage: ubuntu:24.04\n"
	benchTask = "title: T\nprompt: Fix it.\nsuccessCriteria: It works.\n"
)

// workerMD returns a builder worker.md with extra frontmatter lines.
func workerMD(front string) string {
	return "---\nworkerRole: implement\n" + front + "---\nYou build.\n"
}

func benchTree(pins string) map[string]string {
	return tree(map[string]string{
		"benchmarks/s/suite.yaml":   "name: S\nworker: foreman\ntasks: [t]\n",
		"benchmarks/s/tasks/t.yaml": benchTask + "startingRepoRefs:\n" + pins,
	})
}

func scorerDoc(front string) string {
	return "---\n" + front + "workers: [foreman]\nlabels:\n  - value: good\n    score: 1\n  - value: bad\n    score: 0\npassingScore: 1\n---\nJudge.\n"
}

func scorerBench(path, front string) map[string]string {
	t := benchTree("  - github.com:acme/app@" + sha40 + "\n")
	t[path] = scorerDoc(front)
	return t
}

func TestPolicyLevels(t *testing.T) {
	const (
		hooks    = "policy.hooks-unsupported"
		shared   = "policy.shared-worker-ref-unsupported"
		forge    = "policy.code-forge-unsupported"
		netpol   = "policy.network-policy-unsupported"
		harnessC = "policy.harness-unsupported"
		auto     = "policy.automation-will-not-fire"
		secretC  = "policy.secret-name-not-env"
	)
	bp := func(root, stages string) string {
		return baseFactory + "blueprint:\n  worker: " + root + "\n  start:\n    to: s\n  stages:\n" + stages
	}
	leaf := func(worker string) string {
		return "    s:\n      worker: " + worker + "\n      prompt: Do it.\n      to: end\n"
	}
	cases := []struct {
		name     string
		files    map[string]string
		want     []string
		contains []string
	}{
		// hooks
		{"hooks factory", tree(map[string]string{"factory.yaml": baseFactory + "hooks:\n" + hookYAML}),
			[]string{hooks + " factory.yaml:10"}, nil},
		{"hooks workerDefaults", tree(map[string]string{"factory.yaml": baseFactory + "  hooks:\n    - format: cursor\n      path: /opt/hooks\n"}),
			[]string{hooks + " factory.yaml:10"}, nil},
		{"hooks worker", tree(map[string]string{"workers/builder/worker.md": workerMD("hooks:\n" + hookYAML)}),
			[]string{hooks + " workers/builder/worker.md:3"}, nil},
		{"hooks empty everywhere", tree(map[string]string{
			"factory.yaml":              baseFactory + "  hooks: []\nhooks: []\n",
			"workers/builder/worker.md": workerMD("hooks: []\n")}), []string{}, nil},
		// worker extends
		{"worker extends", tree(map[string]string{"workers/reviewer/worker.md": "---\nextends: warp/core/task-worker@^1\n---\nFollow the guide.\n"}),
			[]string{"policy.worker-extends-unsupported workers/reviewer/worker.md:2"}, nil},
		// shared worker refs
		{"shared ref root", tree(map[string]string{"factory.yaml": bp("warp/core/foreman@^1", leaf("foreman"))}),
			[]string{shared + " factory.yaml:11"}, nil},
		{"shared ref leaf", tree(map[string]string{"factory.yaml": bp("foreman", leaf("warp/core/task-worker@^1"))}),
			[]string{shared + " factory.yaml:16"}, nil},
		{"shared ref nested scope", tree(map[string]string{"factory.yaml": bp("foreman",
			"    s:\n      worker: warp/core/task-worker@^1\n      start:\n        to: l\n      stages:\n        l:\n          worker: foreman\n          prompt: Do it.\n          to: end\n      to: end\n")}),
			[]string{shared + " factory.yaml:16"}, nil},
		{"shared ref leaf in nested scope", tree(map[string]string{
			"workers/builder/worker.md": builderMD,
			"factory.yaml": bp("foreman",
				"    s:\n      worker: builder\n      start:\n        to: l\n      stages:\n        l:\n          worker: warp/core/task-worker@^1\n          prompt: Do it.\n          to: end\n      to: end\n")}),
			[]string{shared + " factory.yaml:21"}, nil},
		{"local worker names", tree(map[string]string{"factory.yaml": bp("foreman", leaf("foreman"))}), []string{}, nil},
		// blueprint extends
		{"blueprint extends", tree(map[string]string{"factory.yaml": baseFactory + "blueprint:\n  extends: warp/core@^1\n"}),
			[]string{"policy.blueprint-extends-unsupported factory.yaml:11"}, nil},
		// imported scopes
		{"imported scope root", tree(map[string]string{"factory.yaml": bp("foreman", "    s:\n      extends: warp/core@^1\n      to: end\n")}),
			[]string{"policy.imported-scope-unsupported factory.yaml:16"}, nil},
		{"imported scope nested", tree(map[string]string{"factory.yaml": bp("foreman",
			"    s:\n      worker: foreman\n      start:\n        to: i\n      stages:\n        i:\n          extends: warp/core@^1\n          to: end\n      to: end\n")}),
			[]string{"policy.imported-scope-unsupported factory.yaml:21"}, nil},
		// runners
		{"runner macos", tree(map[string]string{"runners/m.yaml": "platform:\n  os: macos\n  mac:\n    version: \"15.1\"\n"}),
			[]string{"policy.runner-os-unsupported runners/m.yaml:2"}, nil},
		{"runner windows", tree(map[string]string{"runners/w.yaml": "platform:\n  os: windows\n"}),
			[]string{"policy.runner-os-unsupported runners/w.yaml:2"}, nil},
		{"runner linux", tree(map[string]string{"runners/l.yaml": "platform:\n  os: linux\n  linux:\n    dockerImage: ubuntu:24.04\n", "runners/n.yaml": runnerNix}), []string{}, nil},
		{"computerUse true", tree(map[string]string{"runners/l.yaml": "capabilities:\n  computerUse: true\n" + runnerNix}),
			[]string{"policy.computer-use-unsupported runners/l.yaml:2"}, nil},
		{"computerUse false", tree(map[string]string{"runners/l.yaml": "capabilities:\n  computerUse: false\n" + runnerNix}), []string{}, nil},
		{"macos computerUse", tree(map[string]string{"runners/m.yaml": "capabilities:\n  computerUse: true\nplatform:\n  os: macos\n"}),
			[]string{"policy.computer-use-unsupported runners/m.yaml:2", "policy.runner-os-unsupported runners/m.yaml:4"}, nil},
		// network policy
		{"networkPolicy empty factory", tree(map[string]string{"factory.yaml": baseFactory + "networkPolicy: {}\n"}),
			[]string{netpol + " factory.yaml:10"}, []string{"denies all"}},
		{"networkPolicy empty worker", tree(map[string]string{"workers/builder/worker.md": workerMD("networkPolicy: {}\n")}),
			[]string{netpol + " workers/builder/worker.md:3"}, []string{"denies all"}},
		{"networkPolicy allowed", tree(map[string]string{"factory.yaml": baseFactory + "networkPolicy:\n  allowedHosts: [api.github.com]\n"}),
			[]string{netpol + " factory.yaml:10"}, []string{"networkPolicy is set"}},
		{"networkPolicy null", tree(map[string]string{"workers/builder/worker.md": workerMD("networkPolicy: null\n")}), []string{}, nil},
		// harness
		{"harness workerDefaults", tree(map[string]string{"factory.yaml": strings.Replace(baseFactory, "type: claude-code", "type: codex", 1)}),
			[]string{harnessC + " factory.yaml:8"}, []string{"which supports only \"claude-code\""}},
		{"harness worker", tree(map[string]string{"workers/builder/worker.md": workerMD("harness:\n  type: codex\n")}),
			[]string{harnessC + " workers/builder/worker.md:4"}, nil},
		{"harness null type", tree(map[string]string{"workers/builder/worker.md": workerMD("harness:\n  type: null\n  model: x\n")}), []string{}, nil},
		{"harness model only", tree(map[string]string{"workers/builder/worker.md": workerMD("harness:\n  model: x\n")}), []string{}, nil},
		{"harness automation", tree(map[string]string{"automations/a/automation.md": "---\nharness:\n  type: gemini\ntriggers:\n  - provider: github\n    event: issue_labeled\n---\nGo.\n"}),
			[]string{harnessC + " automations/a/automation.md:3", auto + " automations/a/automation.md:4"}, nil},
		{"harness suite configuration", tree(map[string]string{"benchmarks/s/suite.yaml": "name: S\nworker: foreman\nconfigurations:\n  - name: c\n    workers:\n      - worker: foreman\n        harness:\n          type: pi\n          model: m\n"}),
			[]string{harnessC + " benchmarks/s/suite.yaml:8"}, nil},
		{"harness did you mean", tree(map[string]string{"workers/builder/worker.md": workerMD("harness:\n  type: claude_code\n")}),
			[]string{harnessC + " workers/builder/worker.md:4"}, []string{`did you mean "claude-code"?`}},
		// secret names
		{"secret worker", tree(map[string]string{"workers/builder/worker.md": workerMD("secrets:\n  - NPM_TOKEN\n  - _x1\n  - sentry-dsn\n  - 1PASS\n")}),
			[]string{secretC + " workers/builder/worker.md:6", secretC + " workers/builder/worker.md:7"}, []string{"such as SENTRY_DSN", "such as _1PASS"}},
		{"secret workerDefaults", tree(map[string]string{"factory.yaml": baseFactory + "  secrets: [a.b]\n"}),
			[]string{secretC + " factory.yaml:10"}, []string{"workerDefaults uses secret \"a.b\""}},
		{"secret auth", tree(map[string]string{"workers/builder/worker.md": workerMD("harness:\n  auth:\n    source: secret\n    secretName: fctl.claude-code-token\n")}),
			[]string{secretC + " workers/builder/worker.md:6"}, []string{"harness.auth"}},
		{"secret auth environment", tree(map[string]string{"workers/builder/worker.md": workerMD("harness:\n  auth:\n    source: environment\n")}), []string{}, nil},
		{"secret automation", tree(map[string]string{"automations/a/automation.md": "---\nenabled: false\nsecrets: [my-key]\ntriggers:\n  - provider: github\n    event: issue_labeled\n---\nGo.\n"}),
			[]string{secretC + " automations/a/automation.md:3"}, nil},
		{"secret scorer", tree(map[string]string{
			"factory.yaml":        baseFactory + "scorerDefaults:\n  secrets: [x y]\n",
			"scorers/s/scorer.md": "---\nname: S\nscopeMode: task\nsecrets: [k-1]\nlabels:\n  - value: a\n    score: 1\n  - value: b\n    score: 0\npassingScore: 1\n---\nRate.\n"}),
			[]string{secretC + " factory.yaml:11", "policy.scorer-tools-without-runner scorers/s/scorer.md:4", secretC + " scorers/s/scorer.md:4"}, nil},
		{"secret suite auth", tree(map[string]string{"benchmarks/s/suite.yaml": "name: S\nworker: foreman\nconfigurations:\n  - name: c\n    workers:\n      - worker: foreman\n        harness:\n          type: claude-code\n          model: m\n          auth:\n            source: secret\n            secretName: a-b\n"}),
			[]string{secretC + " benchmarks/s/suite.yaml:12"}, nil},
		// code forges
		{"forge gitlab item", tree(map[string]string{"factory.yaml": strings.Replace(baseFactory, "repositories:\n  - owner: acme\n    name: app\n", "codeForges: [github, gitlab]\nrepositories:\n  - owner: acme\n    name: app\n    codeForge: github\n", 1)}),
			[]string{forge + " factory.yaml:3"}, nil},
		{"forge gitlab repository", tree(map[string]string{"factory.yaml": strings.Replace(baseFactory, "repositories:\n  - owner: acme\n    name: app\n", "codeForges: [github, gitlab]\nrepositories:\n  - owner: acme\n    name: app\n    codeForge: github\n  - owner: acme\n    name: lib\n    codeForge: gitlab\n", 1)}),
			[]string{forge + " factory.yaml:3", forge + " factory.yaml:10"}, nil},
		{"forge required repo only", tree(map[string]string{
			"factory.yaml":              strings.Replace(baseFactory, "repositories:\n  - owner: acme\n    name: app\n", "repositories:\n  - owner: acme\n    name: app\n    codeForge: gitlab\n", 1),
			"workers/builder/worker.md": workerMD("requiredRepos:\n  - owner: acme\n    name: app\n    codeForge: gitlab\n")}),
			[]string{forge + " factory.yaml:6"}, nil},
		{"forge case", tree(map[string]string{"factory.yaml": strings.Replace(baseFactory, "repositories:", "codeForges: [GitHub]\nrepositories:", 1)}),
			[]string{forge + " factory.yaml:3"}, nil},
		{"forge pin object", benchTree("  - codeForge: gitlab\n    owner: acme\n    repo: app\n    ref: " + sha40 + "\n"),
			[]string{forge + " benchmarks/s/tasks/t.yaml:5"}, nil},
		{"forge pin shorthand", benchTree("  - gitlab.com:acme/app@" + sha40 + "\n"),
			[]string{forge + " benchmarks/s/tasks/t.yaml:5"}, nil},
		{"forge pin github", benchTree("  - GitHub.com:acme/app@" + sha40 + "\n"), []string{}, nil},
		// benchmark pins
		{"pin undeclared shorthand", benchTree("  - github.com:acme/billing@" + sha40 + "\n"),
			[]string{"policy.bench-pin-repo-undeclared benchmarks/s/tasks/t.yaml:5"}, []string{"acme/billing"}},
		{"pin undeclared object", benchTree("  - codeForge: github\n    owner: other\n    repo: app\n    ref: " + sha40 + "\n"),
			[]string{"policy.bench-pin-repo-undeclared benchmarks/s/tasks/t.yaml:5"}, []string{"other/app"}},
		{"pin declared any case", benchTree("  - github.com:ACME/App@" + sha40 + "\n"), []string{}, nil},
		// the correctness scorer
		{"scorer named correctness", scorerBench("scorers/judge/scorer.md", "name: Correctness\n"),
			[]string{"policy.scorer-name-reserved scorers/judge/scorer.md:2"}, []string{"scorers/judge"}},
		{"scorer dir correctness", scorerBench("scorers/correctness/scorer.md", "name: Criteria\n"),
			[]string{"policy.scorer-name-reserved scorers/correctness/scorer.md:2"}, nil},
		{"scorer correctness without suites", tree(map[string]string{"scorers/correctness/scorer.md": scorerDoc("name: Correctness\n")}), []string{}, nil},
		// scorer tools without a runner
		{"scorer secrets no runner", tree(map[string]string{"scorers/q/scorer.md": scorerDoc("name: Q\nsecrets: [API_KEY]\n")}),
			[]string{"policy.scorer-tools-without-runner scorers/q/scorer.md:3"}, []string{"secrets (scorer)"}},
		{"scorer mcp no runner", tree(map[string]string{"scorers/q/scorer.md": scorerDoc("name: Q\nmcpServers:\n  docs:\n    url: https://docs.test/mcp\n")}),
			[]string{"policy.scorer-tools-without-runner scorers/q/scorer.md:3"}, []string{"mcpServers (scorer)"}},
		{"scorer secrets with runner", tree(map[string]string{"scorers/q/scorer.md": scorerDoc("name: Q\nsecrets: [API_KEY]\nrunner: linux\n"), "runners/linux.yaml": "platform:\n  os: linux\n  linux:\n    dockerImage: x\n"}), []string{}, nil},
		{"scorer defaults secrets no runner", tree(map[string]string{"factory.yaml": strings.Replace(baseFactory, "repositories:", "scorerDefaults:\n  secrets: [API_KEY]\nrepositories:", 1), "scorers/q/scorer.md": scorerDoc("name: Q\n")}),
			[]string{"policy.scorer-tools-without-runner scorers/q/scorer.md:2"}, []string{"secrets (scorerDefaults)"}},
		{"scorer defaults runner", tree(map[string]string{"factory.yaml": strings.Replace(baseFactory, "repositories:", "scorerDefaults:\n  runner: linux\nrepositories:", 1), "scorers/q/scorer.md": scorerDoc("name: Q\nsecrets: [API_KEY]\n"), "runners/linux.yaml": "platform:\n  os: linux\n  linux:\n    dockerImage: x\n"}), []string{}, nil},
		// automations and webhooks
		{"automation default", tree(map[string]string{"automations/a/automation.md": "---\ntriggers:\n  - provider: github\n    event: issue_labeled\n---\nGo.\n"}),
			[]string{auto + " automations/a/automation.md:2"}, nil},
		{"automation enabled", tree(map[string]string{"automations/a/automation.md": "---\nenabled: true\ntriggers:\n  - provider: github\n    event: issue_labeled\n---\nGo.\n"}),
			[]string{auto + " automations/a/automation.md:3"}, nil},
		{"automation disabled", tree(map[string]string{"automations/a/automation.md": "---\nenabled: false\ntriggers:\n  - provider: github\n    event: issue_labeled\n---\nGo.\n"}), []string{}, nil},
		{"webhook default", tree(map[string]string{"webhooks/w.yaml": "secretName: S\n"}),
			[]string{"policy.webhook-will-not-fire webhooks/w.yaml:1"}, nil},
		{"webhook disabled", tree(map[string]string{"webhooks/w.yaml": "secretName: S\nenabled: false\n"}), []string{}, nil},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			ds := pipelineWith(t, writeTree(t, tt.files), Policy)
			got := brief(ds)
			if got == nil {
				got = []string{}
			}
			if !slices.Equal(got, tt.want) {
				t.Fatalf("diagnostics\n got: %q\nwant: %q\n%s", got, tt.want, renderDiags(t, ds))
			}
			assertPolicyPhrases(t, ds)
			for _, sub := range tt.contains {
				if !slices.ContainsFunc(ds, func(d diag.Diagnostic) bool {
					return strings.Contains(d.Message, sub) || strings.Contains(d.Hint, sub)
				}) {
					t.Errorf("no diagnostic contains %q\n%s", sub, renderDiags(t, ds))
				}
			}
		})
	}
}

func assertPolicyPhrases(t *testing.T, ds []diag.Diagnostic) {
	t.Helper()
	for _, d := range ds {
		if !strings.Contains(d.Message, "valid Open Factory Spec but ") || !strings.Contains(d.Message, "fctl v1") {
			t.Errorf("%s: message lacks the v1 phrasing: %s", d.Code, d.Message)
		}
		if !strings.Contains(d.Hint, "see fctl docs/v1-support.md#") {
			t.Errorf("%s: hint does not point to the note: %s", d.Code, d.Hint)
		}
	}
}

func TestPolicyDecodeTrees(t *testing.T) {
	for _, name := range []string{"spec-only", "blueprint-extends"} {
		t.Run(name, func(t *testing.T) {
			ds := pipelineWith(t, "../spec/testdata/decode/"+name, Policy)
			assertPolicyPhrases(t, ds)
			goldenAssert(t, filepath.Join("testdata", "policy", name+".golden"), renderDiags(t, ds))
		})
	}
}

func TestPolicyInvalidCorpus(t *testing.T) {
	n := 0
	for _, name := range subdirs(t, corpus+"/invalid") {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(corpus, "invalid", name)
			ds := pipelineChecks(t, dir)
			extras, err := fixtures.ExtraCodes(dir)
			if err != nil {
				t.Fatal(err)
			}
			if !isPolicyDomain(diag.Code(name)) {
				for _, d := range ds {
					if isPolicyDomain(d.Code) && !slices.Contains(extras, d.Code) {
						t.Errorf("fixture for %s gained policy diagnostic %s", name, d.Code)
					}
				}
				return
			}
			n++
			for _, p := range fixtures.Check(diag.Code(name), extras, fixtures.Codes(ds)) {
				t.Error(p)
			}
		})
	}
	if n != len(policies) {
		t.Errorf("%d policy fixtures, want %d", n, len(policies))
	}
}

func TestPolicyValidCorpus(t *testing.T) {
	for _, group := range []string{"valid", "spec-examples"} {
		for _, name := range subdirs(t, filepath.Join(corpus, group)) {
			t.Run(group+"/"+name, func(t *testing.T) {
				dir := filepath.Join(corpus, group, name)
				extras, err := fixtures.ExtraCodes(dir)
				if err != nil {
					t.Fatal(err)
				}
				for _, p := range fixtures.Check("", extras, fixtures.Codes(pipelineChecks(t, dir))) {
					t.Error(p)
				}
			})
		}
	}
}
