// Package egress is fctl's egress proxy: a small forward proxy that holds a
// sandbox to its networkPolicy (docs/network.md). It serves HTTP CONNECT and
// plain HTTP requests with an absolute URL, checks the requested host against
// the policy, resolves names itself and dials only an address it checked, and
// writes one JSON line per decision. It never terminates TLS.
//
// cmd/fctl-egress wraps it in a binary, which images/egress packages as a
// FROM scratch image.
package egress

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ringmaster217/fctl/pkg/netpol"
)

// Default ports. The health endpoint listens on loopback only, so nothing
// outside the proxy's own container can reach it; the backend checks it by
// running "fctl-egress health" in the container.
const (
	DefaultListen = ":3128"
	DefaultHealth = "127.0.0.1:3129"
)

// Config is the proxy's configuration file.
type Config struct {
	Listen string        `json:"listen,omitempty"` // default DefaultListen
	Health string        `json:"health,omitempty"` // default DefaultHealth
	Policy netpol.Policy `json:"policy"`
}

// LoadConfig reads and checks a configuration file. Every host must already
// be normalized.
func LoadConfig(path string) (Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	return ParseConfig(b)
}

// ParseConfig parses and checks a configuration.
func ParseConfig(b []byte) (Config, error) {
	var c Config
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return Config{}, fmt.Errorf("egress config: %w", err)
	}
	p, err := netpol.New(c.Policy.Platform, c.Policy.Allowed, c.Policy.Denied)
	if err != nil {
		return Config{}, fmt.Errorf("egress config: %w", err)
	}
	c.Policy = p
	if c.Listen == "" {
		c.Listen = DefaultListen
	}
	if c.Health == "" {
		c.Health = DefaultHealth
	}
	return c, nil
}

// Decision is one line of the decision log.
type Decision struct {
	Time    time.Time `json:"time"`
	Client  string    `json:"client"`       // the client's IP address
	ID      string    `json:"id,omitempty"` // the user name in the client's proxy URL, which fctl sets per container
	Method  string    `json:"method"`       // CONNECT, or the HTTP method of a forwarded request
	Host    string    `json:"host"`         // normalized when it normalizes, else as requested
	Port    int       `json:"port"`
	Allowed bool      `json:"allowed"`
	Rule    string    `json:"rule"`           // a netpol.Rule* value
	Addr    string    `json:"addr,omitempty"` // the address dialled (allowed requests)
	Error   string    `json:"error,omitempty"`
}

// Stats counts decisions.
type Stats struct {
	Allowed int64 `json:"allowed"`
	Denied  int64 `json:"denied"`
}

// Resolver looks up a host's addresses.
type Resolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

// Proxy serves one policy.
type Proxy struct {
	Policy netpol.Policy
	// Log receives one JSON Decision per line. Writes are serialized.
	Log io.Writer
	// Resolver defaults to net.DefaultResolver.
	Resolver Resolver
	// Dial defaults to a net.Dialer with a 15-second timeout.
	Dial func(ctx context.Context, network, addr string) (net.Conn, error)
	// Refused reports addresses never dialled. Defaults to netpol.RefusedAddr;
	// tests replace it to reach httptest servers on loopback.
	Refused func(netip.Addr) bool
	// Now defaults to time.Now.
	Now func() time.Time

	mu      sync.Mutex
	allowed atomic.Int64
	denied  atomic.Int64
}

// Stats returns the counters so far.
func (p *Proxy) Stats() Stats { return Stats{Allowed: p.allowed.Load(), Denied: p.denied.Load()} }

func (p *Proxy) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

func (p *Proxy) log(d Decision) {
	if d.Allowed {
		p.allowed.Add(1)
	} else {
		p.denied.Add(1)
	}
	if p.Log == nil {
		return
	}
	d.Time = p.now().UTC()
	b, _ := json.Marshal(d)
	p.mu.Lock()
	defer p.mu.Unlock()
	_, _ = p.Log.Write(append(b, '\n'))
}

// ErrBadTarget is a request that names no usable host and port.
var ErrBadTarget = errors.New("the request names no host and port")

// Target returns the host and port a proxy request asks for: the authority
// of a CONNECT, or the URL of an absolute-URI request. The host is returned
// as written (brackets removed); the caller normalizes it.
func Target(r *http.Request) (string, int, error) {
	var hostport string
	defaultPort := 0
	switch {
	case r.Method == http.MethodConnect:
		hostport = r.Host
		if hostport == "" && r.URL != nil {
			hostport = r.URL.Host
		}
	case r.URL != nil && r.URL.IsAbs():
		switch strings.ToLower(r.URL.Scheme) {
		case "http":
			defaultPort = 80
		default:
			return "", 0, fmt.Errorf("%w: only http:// URLs are forwarded; use CONNECT for %s", ErrBadTarget, r.URL.Scheme)
		}
		hostport = r.URL.Host
	default:
		return "", 0, ErrBadTarget
	}
	if hostport == "" {
		return "", 0, ErrBadTarget
	}
	host, portStr, err := net.SplitHostPort(hostport)
	if err != nil {
		if defaultPort == 0 {
			return "", 0, fmt.Errorf("%w: %q has no port", ErrBadTarget, hostport)
		}
		host, portStr = strings.TrimSuffix(strings.TrimPrefix(hostport, "["), "]"), strconv.Itoa(defaultPort)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return "", 0, fmt.Errorf("%w: bad port %q", ErrBadTarget, portStr)
	}
	if host == "" {
		return "", 0, ErrBadTarget
	}
	return host, port, nil
}

// clientID is the user name the client sent in Proxy-Authorization. fctl
// puts a per-container ID in each container's proxy URL so decisions can be
// traced to the container even after it exits. It is not a credential.
func clientID(r *http.Request) string {
	h := r.Header.Get("Proxy-Authorization")
	scheme, enc, ok := strings.Cut(h, " ")
	if !ok || !strings.EqualFold(scheme, "Basic") {
		return ""
	}
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(enc))
	if err != nil {
		return ""
	}
	user, _, _ := strings.Cut(string(b), ":")
	if len(user) > 64 {
		return ""
	}
	for _, c := range user {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return ""
		}
	}
	return user
}

func clientIP(r *http.Request) string {
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return h
}

// check decides a request and, when allowed, picks the address to dial. It
// logs denials itself; the caller logs the outcome of an allowed request.
func (p *Proxy) check(ctx context.Context, r *http.Request) (Decision, netip.AddrPort, bool) {
	d := Decision{Client: clientIP(r), ID: clientID(r), Method: r.Method}
	host, port, err := Target(r)
	if err != nil {
		d.Rule, d.Error = netpol.RuleInvalid, err.Error()
		p.log(d)
		return d, netip.AddrPort{}, false
	}
	d.Host, d.Port = host, port
	allowed, rule := p.Policy.Decide(host)
	if n, err := netpol.Normalize(host); err == nil {
		d.Host = n
	}
	d.Rule = rule
	if !allowed {
		p.log(d)
		return d, netip.AddrPort{}, false
	}
	addr, err := p.resolve(ctx, d.Host)
	if err != nil {
		d.Rule, d.Error = netpol.RulePrivate, err.Error()
		if !errors.Is(err, errRefused) {
			d.Rule = netpol.RuleUnresolved
		}
		p.log(d)
		return d, netip.AddrPort{}, false
	}
	ap := netip.AddrPortFrom(addr, uint16(port))
	d.Allowed, d.Addr = true, ap.String()
	return d, ap, true
}

var errRefused = errors.New("resolves only to loopback, link-local or other refused addresses")

func (p *Proxy) refused(a netip.Addr) bool {
	if p.Refused != nil {
		return p.Refused(a)
	}
	return netpol.RefusedAddr(a)
}

// resolve returns the first address of host the proxy may dial. An IP
// literal is its own address.
func (p *Proxy) resolve(ctx context.Context, host string) (netip.Addr, error) {
	var addrs []netip.Addr
	if a, err := netip.ParseAddr(host); err == nil {
		addrs = []netip.Addr{a}
	} else {
		res := p.Resolver
		if res == nil {
			res = net.DefaultResolver
		}
		lctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		addrs, err = res.LookupNetIP(lctx, "ip", host)
		if err != nil {
			return netip.Addr{}, fmt.Errorf("resolving %s: %w", host, err)
		}
	}
	for _, a := range addrs {
		if !p.refused(a) {
			return a.Unmap(), nil
		}
	}
	return netip.Addr{}, errRefused
}

func (p *Proxy) dial(ctx context.Context, ap netip.AddrPort) (net.Conn, error) {
	if p.Dial != nil {
		return p.Dial(ctx, "tcp", ap.String())
	}
	d := net.Dialer{Timeout: 15 * time.Second}
	return d.DialContext(ctx, "tcp", ap.String())
}

// DeniedHeader is set on every response the proxy itself refuses, so a client
// (and a person reading curl -v) can tell a policy denial from an upstream
// error.
const DeniedHeader = "X-Fctl-Egress"

func deny(w http.ResponseWriter, d Decision) {
	w.Header().Set(DeniedHeader, "denied; rule="+d.Rule)
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	code := http.StatusForbidden
	if d.Rule == netpol.RuleInvalid {
		code = http.StatusBadRequest
	}
	w.WriteHeader(code)
	msg := fmt.Sprintf("fctl egress proxy: %s:%d is not allowed by the networkPolicy (%s)\n", d.Host, d.Port, d.Rule)
	if d.Error != "" {
		msg = fmt.Sprintf("fctl egress proxy: %s\n", d.Error)
	}
	_, _ = io.WriteString(w, msg)
}

// ServeHTTP implements http.Handler.
func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	d, ap, ok := p.check(r.Context(), r)
	if !ok {
		deny(w, d)
		return
	}
	if r.Method == http.MethodConnect {
		p.tunnel(w, r, d, ap)
		return
	}
	p.forward(w, r, d, ap)
}

func (p *Proxy) tunnel(w http.ResponseWriter, r *http.Request, d Decision, ap netip.AddrPort) {
	up, err := p.dial(r.Context(), ap)
	if err != nil {
		d.Error = err.Error()
		p.log(d)
		http.Error(w, "fctl egress proxy: cannot connect to "+d.Host+": "+err.Error(), http.StatusBadGateway)
		return
	}
	p.log(d)
	hj, ok := w.(http.Hijacker)
	if !ok {
		_ = up.Close()
		http.Error(w, "fctl egress proxy: cannot tunnel", http.StatusInternalServerError)
		return
	}
	conn, buf, err := hj.Hijack()
	if err != nil {
		_ = up.Close()
		return
	}
	_, _ = conn.Write([]byte("HTTP/1.1 200 Connection established\r\n\r\n"))
	done := make(chan struct{}, 2)
	go func() {
		// Bytes the client sent after the CONNECT line are already buffered.
		if n := buf.Reader.Buffered(); n > 0 {
			b, _ := buf.Peek(n)
			_, _ = up.Write(b)
		}
		_, _ = io.Copy(up, conn)
		closeWrite(up)
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(conn, up)
		closeWrite(conn)
		done <- struct{}{}
	}()
	<-done
	<-done
	_ = up.Close()
	_ = conn.Close()
}

func closeWrite(c net.Conn) {
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
		return
	}
	_ = c.Close()
}

// hopHeaders are removed before a request is forwarded (RFC 9110 §7.6.1).
var hopHeaders = []string{"Connection", "Proxy-Connection", "Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization", "Te", "Trailer", "Transfer-Encoding", "Upgrade"}

func (p *Proxy) forward(w http.ResponseWriter, r *http.Request, d Decision, ap netip.AddrPort) {
	out := r.Clone(r.Context())
	out.RequestURI = ""
	for _, h := range hopHeaders {
		out.Header.Del(h)
	}
	tr := &http.Transport{
		Proxy:             nil,
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return p.dial(ctx, ap)
		},
		ResponseHeaderTimeout: 5 * time.Minute,
	}
	defer tr.CloseIdleConnections()
	resp, err := tr.RoundTrip(out)
	if err != nil {
		d.Error = err.Error()
		p.log(d)
		http.Error(w, "fctl egress proxy: "+d.Host+": "+err.Error(), http.StatusBadGateway)
		return
	}
	p.log(d)
	defer func() { _ = resp.Body.Close() }()
	for _, h := range hopHeaders {
		resp.Header.Del(h)
	}
	for k, vs := range resp.Header {
		for _, v := range vs {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

// HealthHandler serves GET /healthz with the counters.
func (p *Proxy) HealthHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(struct {
			OK bool `json:"ok"`
			Stats
		}{true, p.Stats()})
	})
	return mux
}

// Serve runs the proxy and its health endpoint until ctx is done.
func Serve(ctx context.Context, c Config, log io.Writer) error {
	p := &Proxy{Policy: c.Policy, Log: log}
	ln, err := net.Listen("tcp", c.Listen)
	if err != nil {
		return fmt.Errorf("listening on %s: %w", c.Listen, err)
	}
	hln, err := net.Listen("tcp", c.Health)
	if err != nil {
		_ = ln.Close()
		return fmt.Errorf("listening on %s: %w", c.Health, err)
	}
	srv := &http.Server{Handler: p, ReadHeaderTimeout: 30 * time.Second}
	hsrv := &http.Server{Handler: p.HealthHandler(), ReadHeaderTimeout: 5 * time.Second}
	errs := make(chan error, 2)
	go func() { errs <- srv.Serve(ln) }()
	go func() { errs <- hsrv.Serve(hln) }()
	select {
	case <-ctx.Done():
	case err := <-errs:
		_ = srv.Close()
		_ = hsrv.Close()
		return err
	}
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = hsrv.Shutdown(sctx)
	_ = srv.Shutdown(sctx)
	return nil
}

// CheckHealth asks a running proxy's health endpoint whether it is up.
func CheckHealth(ctx context.Context, addr string) (Stats, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/healthz", nil)
	if err != nil {
		return Stats{}, err
	}
	resp, err := (&http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: nil}}).Do(req)
	if err != nil {
		return Stats{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return Stats{}, fmt.Errorf("health check: %s", resp.Status)
	}
	var out struct {
		OK bool `json:"ok"`
		Stats
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || !out.OK {
		return Stats{}, fmt.Errorf("health check: bad answer")
	}
	return out.Stats, nil
}
