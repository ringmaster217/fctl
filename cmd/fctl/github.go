package main

import (
	"os"

	"github.com/ringmaster217/fctl/pkg/secrets"
)

// githubToken returns the GitHub token and where it came from: the token
// stored with `fctl auth github` (secret fctl.github-token, which
// FCTL_SECRET_FCTL_GITHUB_TOKEN overrides), then GH_TOKEN, then GITHUB_TOKEN.
// fctl never falls back to `gh auth token`. It returns "" when there is none.
func githubToken(gf *globalFlags) (token, source string, err error) {
	chain, err := secretsChain(gf)
	if err != nil {
		return "", "", err
	}
	s, ok, err := chain.Get(secrets.GitHubToken)
	if err != nil {
		return "", "", err
	}
	if ok && s.Value != "" {
		return s.Value, s.Source, nil
	}
	for _, env := range []string{"GH_TOKEN", "GITHUB_TOKEN"} {
		if v := os.Getenv(env); v != "" {
			return v, "$" + env, nil
		}
	}
	return "", "", nil
}
