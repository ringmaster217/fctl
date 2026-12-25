package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/ringmaster217/fctl/pkg/secrets"
)

// stateDirEnv overrides the default state directory, like --state-dir.
const stateDirEnv = "FCTL_STATE_DIR"

// stateDir returns the absolute state directory: --state-dir, then
// $FCTL_STATE_DIR, then ~/.fctl.
func stateDir(gf *globalFlags) (string, error) {
	d := gf.stateDir
	if d == "" {
		d = os.Getenv(stateDirEnv)
	}
	if d == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("finding the state directory: %w (pass --state-dir)", err)
		}
		d = filepath.Join(home, ".fctl")
	}
	return filepath.Abs(d)
}

// secretsFile returns the file provider under the state directory.
func secretsFile(gf *globalFlags) (secrets.FileProvider, error) {
	d, err := stateDir(gf)
	if err != nil {
		return secrets.FileProvider{}, err
	}
	return secrets.FileProvider{Path: filepath.Join(d, "secrets.yaml")}, nil
}

// secretsChain returns fctl's provider chain: FCTL_SECRET_* variables win over
// the file.
func secretsChain(gf *globalFlags) (secrets.Chain, error) {
	fp, err := secretsFile(gf)
	if err != nil {
		return nil, err
	}
	return secrets.Chain{secrets.EnvProvider{}, fp}, nil
}

// terminalFd returns the file descriptor of v (a stream) when it is a terminal.
func terminalFd(v any) (int, bool) {
	f, ok := v.(*os.File)
	if !ok {
		return 0, false
	}
	fd := int(f.Fd()) //nolint:gosec // file descriptors fit in an int
	return fd, term.IsTerminal(fd)
}

// readSecret reads one value from the command's stdin. On a terminal it
// prints prompt to stderr and reads without echo; otherwise it reads all of
// stdin and drops one trailing newline. An empty value is an error.
func readSecret(cmd *cobra.Command, prompt string) (string, error) {
	in := cmd.InOrStdin()
	var v string
	if fd, ok := terminalFd(in); ok {
		_, _ = fmt.Fprint(cmd.ErrOrStderr(), prompt)
		b, err := term.ReadPassword(fd)
		_, _ = fmt.Fprintln(cmd.ErrOrStderr())
		if err != nil {
			return "", err
		}
		v = string(b)
	} else {
		b, err := io.ReadAll(bufio.NewReader(in))
		if err != nil {
			return "", err
		}
		v = strings.TrimSuffix(strings.TrimSuffix(string(b), "\n"), "\r")
	}
	if strings.TrimSpace(v) == "" {
		return "", errors.New("no value given on standard input")
	}
	return v, nil
}
