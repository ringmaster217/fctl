package deliver

import (
	"bufio"
	"bytes"
	"fmt"
	"strconv"
	"strings"

	"github.com/ringmaster217/fctl/pkg/workspace"
)

// The secret check before delivery (docs/run.md#secrets-in-a-diff): every
// line a push would add, and every commit message, is checked for the
// values the run handed out, in the forms the masker knows. A match blocks
// a push; a local export only warns.

// SecretFinding is a secret's value found in the changes to deliver.
type SecretFinding struct {
	Secret string `json:"secret"` // the secret's name, never its value
	Repo   string `json:"repo"`
	File   string `json:"file"`           // the file's path, or "commit message"
	Line   int    `json:"line,omitempty"` // the line in the new file
}

func (f SecretFinding) String() string {
	where := f.Repo + ": " + f.File
	if f.Line > 0 {
		where += ":" + strconv.Itoa(f.Line)
	}
	return f.Secret + " in " + where
}

// SecretInDiffError blocks a push.
type SecretInDiffError struct {
	Findings []SecretFinding
}

func (e *SecretInDiffError) Error() string {
	parts := make([]string, len(e.Findings))
	for i, f := range e.Findings {
		parts[i] = f.String()
	}
	return "delivery blocked: the changes to push contain the value of " + strings.Join(parts, ", ") +
		"; the agent must not commit secrets (fctl runs resume restarts the stage with a note to leave it out)"
}

// ScanChanges checks the patch series of every changed repository with
// find, which returns the names of the secrets in a line.
func ScanChanges(changes []workspace.Change, find func([]byte) []string) []SecretFinding {
	if find == nil {
		return nil
	}
	var out []SecretFinding
	for _, c := range changes {
		if c.Changed {
			out = append(out, ScanPatch(c.Repo, c.Patch, find)...)
		}
	}
	return out
}

// ScanPatch checks a git format-patch series: the added lines of each
// file's hunks and each commit's message. Removed and context lines are
// not checked: removing a secret is what an agent should do.
func ScanPatch(repo string, patch []byte, find func([]byte) []string) []SecretFinding {
	var out []SecretFinding
	seen := map[string]bool{}
	add := func(file string, line int, b []byte) {
		for _, name := range find(b) {
			k := name + "\x00" + file
			if seen[k] {
				continue
			}
			seen[k] = true
			out = append(out, SecretFinding{Secret: name, Repo: repo, File: file, Line: line})
		}
	}
	sc := bufio.NewScanner(bytes.NewReader(patch))
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	const (
		header = iota // a commit's mail header and message
		files         // after the "---" line: the diffstat, then diffs
		hunk
	)
	state, file, line := header, "", 0
	for sc.Scan() {
		l := sc.Bytes()
		switch {
		case bytes.HasPrefix(l, []byte("From ")) && len(l) > 45 && state != header:
			// "From <sha> Mon Sep 17 00:00:00 2001": the next commit.
			state, file = header, ""
			continue
		case bytes.HasPrefix(l, []byte("diff --git ")):
			state, file = files, ""
			continue
		}
		switch state {
		case header:
			if string(l) == "---" {
				state = files
				continue
			}
			add("commit message", 0, l)
		case files, hunk:
			switch {
			case bytes.HasPrefix(l, []byte("+++ ")):
				file = strings.TrimPrefix(string(l[4:]), "b/")
				if file == "/dev/null" {
					file = ""
				}
			case bytes.HasPrefix(l, []byte("@@ ")):
				state, line = hunk, newStart(l)
			case state == hunk && len(l) > 0 && l[0] == '+':
				if file != "" {
					add(file, line, l[1:])
				}
				line++
			case state == hunk && len(l) > 0 && l[0] == ' ':
				line++
			case state == hunk && string(l) == "-- ":
				// The signature that ends a format-patch mail.
				state = header
			}
		}
	}
	return out
}

// newStart reads the new file's first line from "@@ -a,b +c,d @@".
func newStart(l []byte) int {
	s := string(l)
	i := strings.Index(s, " +")
	if i < 0 {
		return 0
	}
	s = s[i+2:]
	if j := strings.IndexAny(s, ", "); j >= 0 {
		s = s[:j]
	}
	n, _ := strconv.Atoi(s)
	return n
}

// warnSecrets is the note a local export gets for findings.
func warnSecrets(fs []SecretFinding) string {
	parts := make([]string, len(fs))
	for i, f := range fs {
		parts[i] = f.String()
	}
	return fmt.Sprintf("warning: the exported changes contain the value of %s; remove it before you share them", strings.Join(parts, ", "))
}
