package validate

import "testing"

func repoFactory(forges, repos string) string {
	return "schemaVersion: \"0.2.0\"\nname: fixture\n" + forges + "repositories:\n" + repos +
		"workerDefaults:\n  harness:\n    type: claude-code\n    model: claude-sonnet-4-5\n"
}

func builderRepos(refs string) string {
	return "---\nrequiredRepos:\n" + refs + "---\nYou build.\n"
}

const acmeApp = "  - owner: acme\n    name: app\n"

func TestInvariantsRepos(t *testing.T) {
	const gh = "    codeForge: github\n"
	const gl = "    codeForge: gitlab\n"
	runInvCases(t, []invCase{
		{name: "single forge inherited", files: tree(map[string]string{
			"factory.yaml":              repoFactory("codeForges: [github]\n", acmeApp),
			"workers/builder/worker.md": builderRepos(acmeApp + gh),
		}), want: []string{}},
		{name: "no forges, unknown matches any", files: tree(map[string]string{
			"workers/builder/worker.md": builderRepos(acmeApp + gl),
		}), want: []string{}},
		{name: "explicit github, ref gitlab", files: tree(map[string]string{
			"factory.yaml":              repoFactory("", acmeApp+gh),
			"workers/builder/worker.md": builderRepos(acmeApp + gl),
		}), want: []string{"repo.not-declared workers/builder/worker.md:3"}, contains: []string{`declares "acme/app" on "github"`}},
		{name: "both copies, ref gitlab", files: tree(map[string]string{
			"factory.yaml":              repoFactory("codeForges: [github, gitlab]\n", acmeApp+gh+acmeApp+gl),
			"workers/builder/worker.md": builderRepos(acmeApp + gl),
		}), want: []string{}},
		{name: "ambiguous via automation", files: tree(map[string]string{
			"factory.yaml": repoFactory("codeForges: [github, gitlab]\n", acmeApp+gh+acmeApp+gl),
			"automations/a/automation.md": "---\nrequiredRepos:\n" + acmeApp +
				"triggers:\n  - provider: github\n    event: issue_labeled\n---\nGo.\n",
		}), want: []string{"repo.ambiguous automations/a/automation.md:3"}},
		{name: "undeclared hook repositories", files: tree(map[string]string{
			"factory.yaml":              repoFactory("", acmeApp) + "hooks:\n  - format: claude\n    path: .claude\n    repository:\n      owner: acme\n      name: x\n",
			"workers/foreman/worker.md": "---\nworkerRole: foreman\nhooks:\n  - format: claude\n    path: .claude\n    repository:\n      owner: acme\n      name: y\n---\nGo.\n",
		}), want: []string{"repo.not-declared factory.yaml:14", "repo.not-declared workers/foreman/worker.md:7"}, contains: []string{`hook repository "acme/x"`}},
		{name: "undeclared workerDefaults hook repository", files: tree(map[string]string{
			"factory.yaml": baseFactory + "  hooks:\n    - format: claude\n      path: .claude\n      repository:\n        owner: acme\n        name: z\n",
		}), want: []string{"repo.not-declared factory.yaml:14"}, contains: []string{`hook repository "acme/z"`}},
		{name: "owner is case sensitive", files: tree(map[string]string{
			"workers/builder/worker.md": builderRepos("  - owner: Acme\n    name: app\n"),
		}), want: []string{"repo.not-declared workers/builder/worker.md:3"}},
		{name: "every repo declares a forge", files: tree(map[string]string{
			"factory.yaml": repoFactory("codeForges: [github, gitlab]\n", acmeApp+gh),
		}), want: []string{}},
		{name: "forge missing", files: tree(map[string]string{
			"factory.yaml": repoFactory("codeForges: [github, gitlab]\n", acmeApp),
		}), want: []string{"repo.forge-missing factory.yaml:5"}},
	})
}
