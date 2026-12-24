package docker

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/moby/moby/client"
)

// writeContext stores a docker CLI context the way docker context create
// does.
func writeContext(t *testing.T, dir, name, host string, tls bool) {
	t.Helper()
	sum := sha256.Sum256([]byte(name))
	id := hex.EncodeToString(sum[:])
	meta := filepath.Join(dir, "contexts", "meta", id)
	if err := os.MkdirAll(meta, 0o700); err != nil {
		t.Fatal(err)
	}
	body := `{"Name":"` + name + `","Metadata":{"Description":"test"},"Endpoints":{"docker":{"Host":"` + host + `","SkipTLSVerify":false}}}`
	if err := os.WriteFile(filepath.Join(meta, "meta.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if tls {
		d := filepath.Join(dir, "contexts", "tls", id, "docker")
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "ca.pem"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestResolveEndpoint(t *testing.T) {
	home := t.TempDir()
	cfg := filepath.Join(home, ".docker")
	writeContext(t, cfg, "colima", "unix:///Users/me/.colima/default/docker.sock", false)
	writeContext(t, cfg, "remote", "tcp://10.0.0.5:2376", true)
	writeContext(t, cfg, "ssh", "ssh://me@box", false)
	writeContext(t, cfg, "empty", "", false)
	other := t.TempDir()
	writeContext(t, other, "orbstack", "unix:///Users/me/.orbstack/run/docker.sock", false)
	current := func(name string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(cfg, "config.json"), []byte(`{"auths":{},"currentContext":"`+name+`"}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name    string
		env     map[string]string
		current string // config.json's currentContext; "-" for no config.json
		host    string
		source  string
		tls     bool
		err     string
	}{
		{name: "no config", current: "-", host: client.DefaultDockerHost, source: "default"},
		{name: "default context", current: "default", host: client.DefaultDockerHost, source: "default"},
		{name: "DOCKER_HOST wins", env: map[string]string{"DOCKER_HOST": "tcp://1.2.3.4:2375", "DOCKER_CONTEXT": "colima"}, current: "colima", host: "tcp://1.2.3.4:2375", source: "DOCKER_HOST"},
		{name: "current context", current: "colima", host: "unix:///Users/me/.colima/default/docker.sock", source: `context "colima"`},
		{name: "DOCKER_CONTEXT over current", env: map[string]string{"DOCKER_CONTEXT": "remote"}, current: "colima", host: "tcp://10.0.0.5:2376", source: `context "remote"`, tls: true},
		{name: "DOCKER_CONFIG", env: map[string]string{"DOCKER_CONFIG": other, "DOCKER_CONTEXT": "orbstack"}, current: "-", host: "unix:///Users/me/.orbstack/run/docker.sock", source: `context "orbstack"`},
		{name: "missing context", current: "gone", err: `docker context "gone" (from ` + filepath.Join(cfg, "config.json") + `) does not exist`},
		{name: "ssh", current: "ssh", err: "cannot connect over SSH"},
		{name: "no endpoint", current: "empty", err: "has no Docker endpoint"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_ = os.Remove(filepath.Join(cfg, "config.json"))
			if c.current != "-" {
				current(c.current)
			}
			env := map[string]string{"HOME": home}
			for k, v := range c.env {
				env[k] = v
			}
			ep, err := ResolveEndpoint(func(k string) string { return env[k] })
			if c.err != "" {
				if err == nil || !strings.Contains(err.Error(), c.err) {
					t.Fatalf("err %v, want %q", err, c.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if ep.Host != c.host || ep.Source != c.source || (ep.TLSDir != "") != c.tls {
				t.Errorf("%+v, want host %s source %s tls %v", ep, c.host, c.source, c.tls)
			}
			if len(ep.options()) == 0 {
				t.Error("no client options")
			}
		})
	}
	// A broken config.json is an error, not a silent default.
	if err := os.WriteFile(filepath.Join(cfg, "config.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveEndpoint(func(k string) string { return map[string]string{"HOME": home}[k] }); err == nil {
		t.Error("broken config.json accepted")
	}
}
