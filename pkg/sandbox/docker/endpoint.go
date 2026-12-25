package docker

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/moby/moby/client"
)

// Endpoint is the daemon fctl connects to, and where that choice came from.
type Endpoint struct {
	Host   string // such as unix:///var/run/docker.sock
	Source string // "DOCKER_HOST", `context "colima"` or "default"
	// TLSDir holds the context's ca.pem, cert.pem and key.pem; empty for
	// none.
	TLSDir string
}

// ResolveEndpoint picks the daemon the way the docker CLI does: DOCKER_HOST,
// else the context DOCKER_CONTEXT names, else the current context in the
// docker CLI's config ($DOCKER_CONFIG, default ~/.docker), else the default
// socket. Colima, and Docker Desktop with its default socket turned off,
// are reachable only through their context.
func ResolveEndpoint(getenv func(string) string) (Endpoint, error) {
	if h := getenv("DOCKER_HOST"); h != "" {
		return Endpoint{Host: h, Source: "DOCKER_HOST"}, nil
	}
	dir := getenv("DOCKER_CONFIG")
	if dir == "" {
		home := getenv("HOME")
		if home == "" {
			return Endpoint{Host: client.DefaultDockerHost, Source: "default"}, nil
		}
		dir = filepath.Join(home, ".docker")
	}
	name, from := getenv("DOCKER_CONTEXT"), "DOCKER_CONTEXT"
	if name == "" {
		from = filepath.Join(dir, "config.json")
		b, err := os.ReadFile(from)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return Endpoint{}, fmt.Errorf("reading %s: %w", from, err)
		}
		if err == nil {
			var cfg struct {
				CurrentContext string `json:"currentContext"`
			}
			if err := json.Unmarshal(b, &cfg); err != nil {
				return Endpoint{}, fmt.Errorf("reading %s: %w", from, err)
			}
			name = cfg.CurrentContext
		}
	}
	if name == "" || name == "default" {
		return Endpoint{Host: client.DefaultDockerHost, Source: "default"}, nil
	}
	// The docker CLI stores a context under the SHA-256 of its name.
	sum := sha256.Sum256([]byte(name))
	id := hex.EncodeToString(sum[:])
	meta := filepath.Join(dir, "contexts", "meta", id, "meta.json")
	b, err := os.ReadFile(meta)
	if errors.Is(err, os.ErrNotExist) {
		return Endpoint{}, fmt.Errorf("docker context %q (from %s) does not exist; run docker context ls, or set DOCKER_HOST", name, from)
	}
	if err != nil {
		return Endpoint{}, fmt.Errorf("reading docker context %q: %w", name, err)
	}
	var m struct {
		Endpoints map[string]struct {
			Host string `json:"Host"`
		} `json:"Endpoints"`
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return Endpoint{}, fmt.Errorf("reading docker context %q (%s): %w", name, meta, err)
	}
	host := m.Endpoints["docker"].Host
	if host == "" {
		return Endpoint{}, fmt.Errorf("docker context %q has no Docker endpoint; set DOCKER_HOST", name)
	}
	if strings.HasPrefix(host, "ssh://") {
		return Endpoint{}, fmt.Errorf("docker context %q uses %s, and fctl cannot connect over SSH; forward the socket and set DOCKER_HOST", name, host)
	}
	ep := Endpoint{Host: host, Source: fmt.Sprintf("context %q", name)}
	if tls := filepath.Join(dir, "contexts", "tls", id, "docker"); fileExists(filepath.Join(tls, "ca.pem")) || fileExists(filepath.Join(tls, "cert.pem")) {
		ep.TLSDir = tls
	}
	return ep, nil
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// options are the client options that connect to ep.
func (ep Endpoint) options() []client.Opt {
	if ep.Source == "DOCKER_HOST" {
		return []client.Opt{client.WithHostFromEnv()}
	}
	opts := []client.Opt{client.WithHost(ep.Host)}
	if ep.TLSDir != "" {
		opt := func(name string) string {
			if p := filepath.Join(ep.TLSDir, name); fileExists(p) {
				return p
			}
			return ""
		}
		opts = append(opts, client.WithTLSClientConfig(opt("ca.pem"), opt("cert.pem"), opt("key.pem")))
	}
	return opts
}
