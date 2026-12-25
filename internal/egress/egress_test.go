package egress

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ringmaster217/fctl/pkg/netpol"
)

// fakeResolver maps names to addresses.
type fakeResolver map[string][]string

func (f fakeResolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	addrs, ok := f[host]
	if !ok {
		return nil, fmt.Errorf("no such host %s", host)
	}
	var out []netip.Addr
	for _, a := range addrs {
		out = append(out, netip.MustParseAddr(a))
	}
	return out, nil
}

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) decisions(t *testing.T) []Decision {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Decision
	sc := bufio.NewScanner(bytes.NewReader(s.b.Bytes()))
	for sc.Scan() {
		var d Decision
		dec := json.NewDecoder(bytes.NewReader(sc.Bytes()))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&d); err != nil {
			t.Fatalf("decision line %q: %v", sc.Text(), err)
		}
		out = append(out, d)
	}
	return out
}

type harness struct {
	proxy    *Proxy
	log      *syncBuf
	proxyURL *url.URL
	dialled  []string
	mu       sync.Mutex
}

// newHarness starts a proxy whose dialer sends every connection to upstream,
// recording the address it was asked for.
func newHarness(t *testing.T, platform, allowed, denied []string, upstream string) *harness {
	t.Helper()
	pol, err := netpol.New(platform, allowed, denied)
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{log: &syncBuf{}}
	h.proxy = &Proxy{
		Policy: pol,
		Log:    h.log,
		Resolver: fakeResolver{
			"api.anthropic.com":  {"203.0.113.10"},
			"registry.npmjs.org": {"203.0.113.20"},
			"mirror.internal":    {"10.1.2.3"},
			"mixed.example":      {"127.0.0.1", "203.0.113.30"},
			"sneaky.example":     {"127.0.0.1"},
			"metadata.example":   {"169.254.169.254"},
			"v6local.example":    {"::1"},
			"denied.example":     {"203.0.113.40"},
		},
		Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			h.mu.Lock()
			h.dialled = append(h.dialled, addr)
			h.mu.Unlock()
			var d net.Dialer
			return d.DialContext(ctx, network, upstream)
		},
		Now: func() time.Time { return time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC) },
	}
	srv := httptest.NewServer(h.proxy)
	t.Cleanup(srv.Close)
	h.proxyURL, _ = url.Parse(srv.URL)
	return h
}

func (h *harness) client() *http.Client {
	return &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{
			Proxy:           http.ProxyURL(h.proxyURL),
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // test upstream's self-signed certificate
		},
	}
}

func upstreams(t *testing.T) (plain, secure *httptest.Server) {
	t.Helper()
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Proxy-Authorization") != "" || r.Header.Get("Proxy-Connection") != "" {
			http.Error(w, "proxy headers leaked", http.StatusTeapot)
			return
		}
		_, _ = fmt.Fprintf(w, "hello from %s%s", r.Host, r.URL.Path)
	})
	plain = httptest.NewServer(handler)
	secure = httptest.NewTLSServer(handler)
	t.Cleanup(plain.Close)
	t.Cleanup(secure.Close)
	return plain, secure
}

func get(t *testing.T, c *http.Client, u string) (int, string, http.Header, error) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, u, nil)
	if strings.HasPrefix(u, "http://") {
		// The proxy must strip this from a forwarded request. (Inside a
		// CONNECT tunnel it is the client's business.)
		req.Header.Set("Proxy-Authorization", "Basic c2VjcmV0")
	}
	resp, err := c.Do(req)
	if err != nil {
		return 0, "", nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), resp.Header, nil
}

func TestConnectAllowedAndDenied(t *testing.T) {
	_, secure := upstreams(t)
	h := newHarness(t, []string{"api.anthropic.com"}, []string{"registry.npmjs.org"}, nil, secure.Listener.Addr().String())
	c := h.client()

	code, body, _, err := get(t, c, "https://registry.npmjs.org/left-pad")
	if err != nil || code != 200 || !strings.Contains(body, "hello from registry.npmjs.org/left-pad") {
		t.Fatalf("allowed CONNECT: %d %q %v", code, body, err)
	}
	if _, _, _, err := get(t, c, "https://api.anthropic.com/v1/messages"); err != nil {
		t.Fatalf("platform CONNECT: %v", err)
	}
	_, _, _, err = get(t, c, "https://pypi.org/simple/")
	if err == nil || !strings.Contains(err.Error(), "Forbidden") {
		t.Fatalf("denied CONNECT: err = %v; want Forbidden", err)
	}
	ds := h.log.decisions(t)
	if len(ds) != 3 {
		t.Fatalf("decisions = %+v", ds)
	}
	want := []struct {
		host    string
		allowed bool
		rule    string
		addr    string
	}{
		{"registry.npmjs.org", true, netpol.RuleAllowed, "203.0.113.20:443"},
		{"api.anthropic.com", true, netpol.RulePlatform, "203.0.113.10:443"},
		{"pypi.org", false, netpol.RuleNotListed, ""},
	}
	for i, w := range want {
		d := ds[i]
		if d.Method != http.MethodConnect || d.Host != w.host || d.Port != 443 || d.Allowed != w.allowed || d.Rule != w.rule || d.Addr != w.addr || d.Client != "127.0.0.1" {
			t.Errorf("decision %d = %+v; want %+v", i, d, w)
		}
		if !d.Time.Equal(time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)) {
			t.Errorf("decision %d time = %v", i, d.Time)
		}
	}
	if st := h.proxy.Stats(); st.Allowed != 2 || st.Denied != 1 {
		t.Errorf("stats = %+v", st)
	}
	if len(h.dialled) != 2 {
		t.Errorf("dialled %v; a denied request must not dial", h.dialled)
	}
}

func TestClientID(t *testing.T) {
	plain, _ := upstreams(t)
	h := newHarness(t, nil, []string{"registry.npmjs.org"}, nil, plain.Listener.Addr().String())
	u := *h.proxyURL
	u.User = url.User("c-0123abcd")
	c := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{Proxy: http.ProxyURL(&u)}}
	resp, err := c.Get("http://registry.npmjs.org/x")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	u.User = url.User("Not An ID!")
	resp, err = c.Get("http://registry.npmjs.org/y")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	ds := h.log.decisions(t)
	if len(ds) != 2 || ds[0].ID != "c-0123abcd" || ds[1].ID != "" {
		t.Errorf("decisions = %+v", ds)
	}
}

func TestPlainHTTP(t *testing.T) {
	plain, _ := upstreams(t)
	h := newHarness(t, nil, []string{"registry.npmjs.org"}, nil, plain.Listener.Addr().String())
	c := h.client()
	code, body, _, err := get(t, c, "http://registry.npmjs.org/pkg")
	if err != nil || code != 200 || body != "hello from registry.npmjs.org/pkg" {
		t.Fatalf("allowed GET: %d %q %v (proxy headers must be stripped)", code, body, err)
	}
	code, body, hdr, err := get(t, c, "http://denied.example/")
	if err != nil || code != http.StatusForbidden || !strings.HasPrefix(hdr.Get(DeniedHeader), "denied") || !strings.Contains(body, "denied.example:80 is not allowed") {
		t.Fatalf("denied GET: %d %q %v %v", code, body, hdr, err)
	}
	ds := h.log.decisions(t)
	if len(ds) != 2 || ds[0].Method != "GET" || ds[0].Port != 80 || !ds[0].Allowed || ds[1].Allowed {
		t.Fatalf("decisions = %+v", ds)
	}
}

func TestIPLiteral(t *testing.T) {
	_, secure := upstreams(t)
	h := newHarness(t, nil, []string{"203.0.113.50", "[2001:db8::5]"}, nil, secure.Listener.Addr().String())
	c := h.client()
	if _, _, _, err := get(t, c, "https://203.0.113.50/"); err != nil {
		t.Fatalf("listed IPv4: %v", err)
	}
	if _, _, _, err := get(t, c, "https://[2001:db8::5]:8443/"); err != nil {
		t.Fatalf("listed IPv6: %v", err)
	}
	if _, _, _, err := get(t, c, "https://203.0.113.51/"); err == nil {
		t.Fatal("unlisted IP was allowed")
	}
	ds := h.log.decisions(t)
	if ds[0].Addr != "203.0.113.50:443" || ds[1].Addr != "[2001:db8::5]:8443" || ds[1].Host != "2001:db8::5" {
		t.Errorf("decisions = %+v", ds)
	}
}

func TestRefusedAddresses(t *testing.T) {
	_, secure := upstreams(t)
	h := newHarness(t, nil, []string{"sneaky.example", "metadata.example", "v6local.example", "mixed.example", "127.0.0.1", "169.254.169.254", "mirror.internal"}, nil, secure.Listener.Addr().String())
	c := h.client()
	for _, u := range []string{"https://sneaky.example/", "https://metadata.example/", "https://v6local.example/", "https://127.0.0.1/", "http://169.254.169.254/latest/meta-data/"} {
		code, _, _, err := get(t, c, u)
		if err == nil && code != http.StatusForbidden {
			t.Errorf("%s: reached (code %d); loopback and link-local must be refused", u, code)
		}
	}
	// A host with a public address beside a loopback one dials the public one.
	if _, _, _, err := get(t, c, "https://mixed.example/"); err != nil {
		t.Errorf("mixed.example: %v", err)
	}
	// RFC 1918 is allowed for a listed host.
	if _, _, _, err := get(t, c, "https://mirror.internal/"); err != nil {
		t.Errorf("mirror.internal: %v", err)
	}
	ds := h.log.decisions(t)
	for _, d := range ds[:5] {
		if d.Allowed || d.Rule != netpol.RulePrivate {
			t.Errorf("decision %+v; want denied with rule private", d)
		}
	}
	if ds[5].Addr != "203.0.113.30:443" || ds[6].Addr != "10.1.2.3:443" {
		t.Errorf("decisions = %+v", ds[5:])
	}
	for _, a := range h.dialled {
		if strings.HasPrefix(a, "127.") || strings.HasPrefix(a, "169.254.") || strings.HasPrefix(a, "[::1]") {
			t.Errorf("dialled refused address %s", a)
		}
	}
}

func TestCaseTrailingDotAndDenyWins(t *testing.T) {
	_, secure := upstreams(t)
	h := newHarness(t, []string{"api.anthropic.com"}, []string{"Registry.NPMJS.org.", "denied.example"}, []string{"DENIED.example"}, secure.Listener.Addr().String())
	c := h.client()
	if _, _, _, err := get(t, c, "https://REGISTRY.npmjs.org./x"); err != nil {
		t.Fatalf("case and trailing dot: %v", err)
	}
	if _, _, _, err := get(t, c, "https://denied.example/"); err == nil {
		t.Fatal("deniedHosts did not win over allowedHosts")
	}
	ds := h.log.decisions(t)
	if ds[0].Host != "registry.npmjs.org" || ds[1].Rule != netpol.RuleDenied {
		t.Errorf("decisions = %+v", ds)
	}
}

func TestUnresolvedHost(t *testing.T) {
	_, secure := upstreams(t)
	h := newHarness(t, nil, []string{"nowhere.example"}, nil, secure.Listener.Addr().String())
	if _, _, _, err := get(t, h.client(), "https://nowhere.example/"); err == nil {
		t.Fatal("unresolvable host was reached")
	}
	if ds := h.log.decisions(t); len(ds) != 1 || ds[0].Rule != netpol.RuleUnresolved || ds[0].Error == "" {
		t.Errorf("decisions = %+v", ds)
	}
}

func TestMalformedRequests(t *testing.T) {
	h := newHarness(t, nil, []string{"registry.npmjs.org"}, nil, "127.0.0.1:1")
	raw := []string{
		"GET / HTTP/1.1\r\nHost: registry.npmjs.org\r\n\r\n",                          // not a proxy request
		"CONNECT registry.npmjs.org HTTP/1.1\r\nHost: registry.npmjs.org\r\n\r\n",     // no port
		"CONNECT registry.npmjs.org:0 HTTP/1.1\r\nHost: registry.npmjs.org:0\r\n\r\n", // bad port
		"GET ftp://registry.npmjs.org/x HTTP/1.1\r\nHost: registry.npmjs.org\r\n\r\n", // not http
		"CONNECT *.npmjs.org:443 HTTP/1.1\r\nHost: *.npmjs.org:443\r\n\r\n",           // wildcard host
	}
	for _, r := range raw {
		conn, err := net.Dial("tcp", h.proxyURL.Host)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.WriteString(conn, r)
		resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
		_ = conn.Close()
		if err != nil {
			t.Errorf("%q: %v", r, err)
			continue
		}
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%q: status %d; want 400", r, resp.StatusCode)
		}
	}
	for _, d := range h.log.decisions(t) {
		if d.Allowed || d.Rule != netpol.RuleInvalid {
			t.Errorf("decision %+v; want invalid", d)
		}
	}
	if len(h.dialled) != 0 {
		t.Errorf("dialled %v", h.dialled)
	}
}

func TestParseConfig(t *testing.T) {
	c, err := ParseConfig([]byte(`{"policy":{"platform":["API.anthropic.com"],"allowedHosts":["b.org","a.org."]}}`))
	if err != nil {
		t.Fatal(err)
	}
	if c.Listen != DefaultListen || c.Health != DefaultHealth || c.Policy.Platform[0] != "api.anthropic.com" || c.Policy.Allowed[0] != "a.org" {
		t.Errorf("config = %+v", c)
	}
	for _, bad := range []string{`{"policy":{"allowedHosts":["*.x.org"]}}`, `{"policy":{},"extra":1}`, `not json`} {
		if _, err := ParseConfig([]byte(bad)); err == nil {
			t.Errorf("ParseConfig(%s) succeeded", bad)
		}
	}
}

func TestServeAndHealth(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	pol, _ := netpol.New([]string{"api.anthropic.com"}, nil, nil)
	c := Config{Listen: "127.0.0.1:0", Health: "127.0.0.1:0", Policy: pol}
	// Find free ports for the health endpoint.
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	c.Health = ln.Addr().String()
	_ = ln.Close()
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, c, io.Discard) }()
	var err error
	for range 50 {
		if _, err = CheckHealth(context.Background(), c.Health); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("health: %v", err)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Serve: %v", err)
	}
}

func FuzzTarget(f *testing.F) {
	for _, s := range []string{
		"CONNECT registry.npmjs.org:443 HTTP/1.1\r\nHost: registry.npmjs.org:443\r\n\r\n",
		"GET http://example.com/x HTTP/1.1\r\nHost: example.com\r\n\r\n",
		"CONNECT [::1]:443 HTTP/1.1\r\nHost: [::1]:443\r\n\r\n",
		"GET / HTTP/1.1\r\nHost: x\r\n\r\n",
		"CONNECT :443 HTTP/1.1\r\n\r\n",
	} {
		f.Add([]byte(s))
	}
	pol, _ := netpol.New([]string{"api.anthropic.com"}, []string{"registry.npmjs.org"}, nil)
	f.Fuzz(func(t *testing.T, b []byte) {
		r, err := http.ReadRequest(bufio.NewReader(bytes.NewReader(b)))
		if err != nil {
			return
		}
		host, port, err := Target(r)
		if err != nil {
			return
		}
		if host == "" || port < 1 || port > 65535 {
			t.Fatalf("Target(%q) = %q, %d", b, host, port)
		}
		// Decide must never panic and never allow a host outside the lists.
		if ok, rule := pol.Decide(host); ok {
			n, _ := netpol.Normalize(host)
			if n != "api.anthropic.com" && n != "registry.npmjs.org" {
				t.Fatalf("allowed %q (%s)", host, rule)
			}
		}
	})
}
