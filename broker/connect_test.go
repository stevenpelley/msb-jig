package broker

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stevenpelley/msb-jig/allowlist"
	"github.com/stevenpelley/msb-jig/egress"
)

const testPassword = "proxy-password"

// proxyEnv is a Proxy brokering github.com and allowing example.com:443
// and deb.example:80, whose splices all go to upstream (a stand-in for
// the hosts).
type proxyEnv struct {
	proxy  *Proxy
	addr   string
	ca     *CA
	dials  atomic.Int32
	dialed atomic.Value       // the last name:port dialed
	seen   chan *http.Request // what the brokered provider got
	splice net.Listener       // where spliced connections go
	log    lockedBuffer       // the proxy's log, JSON lines
}

// lockedBuffer is an io.Writer the test reads while the proxy writes.
type lockedBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

// entry waits up to 2 s for the log line whose action is action.
func (l *lockedBuffer) entry(t *testing.T, action string) map[string]any {
	t.Helper()
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		l.mu.Lock()
		lines := strings.Split(l.b.String(), "\n")
		l.mu.Unlock()
		for _, line := range lines {
			var m map[string]any
			if json.Unmarshal([]byte(line), &m) == nil && m["action"] == action {
				return m
			}
		}
	}
	t.Fatalf("no %q line in the log", action)
	return nil
}

func newProxyEnv(t *testing.T, upstream net.Listener) *proxyEnv {
	t.Helper()
	ca, err := NewCA("test", "github.com")
	if err != nil {
		t.Fatal(err)
	}
	e := &proxyEnv{ca: ca, seen: make(chan *http.Request, 10), splice: upstream}
	provider := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.seen <- r
		_, _ = io.WriteString(w, "brokered "+r.Proto)
	})
	policy := egress.Policy{Brokered: []string{"github.com"}}
	for _, a := range []string{"example.com", "deb.example:80", "*.wild.example"} {
		en, err := allowlist.ParseEntry(a)
		if err != nil {
			t.Fatal(err)
		}
		policy.Allow = append(policy.Allow, en)
	}
	p := NewProxy(&Server{Providers: map[string]http.Handler{"github.com": provider}}, ca, policy, testPassword, slog.New(slog.NewJSONHandler(&e.log, nil)))
	e.proxy = p
	p.FirstWait = 200 * time.Millisecond
	p.Dial = func(_ context.Context, name string, port int) (net.Conn, error) {
		e.dials.Add(1)
		e.dialed.Store(net.JoinHostPort(name, strconv.Itoa(port)))
		if e.splice == nil {
			return nil, io.EOF
		}
		return net.Dial("tcp", e.splice.Addr().String())
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = p.Serve(l) }()
	t.Cleanup(func() { l.Close(); p.Close() })
	e.addr = l.Addr().String()
	return e
}

// client sends HTTPS through the proxy as microsandbox does: CONNECT with
// the password, then TLS to the guest's server name.
func (e *proxyEnv) client(password string, h2 bool, roots *x509.CertPool) *http.Client {
	pool := roots
	if pool == nil {
		pool = x509.NewCertPool()
		pool.AddCert(e.ca.Cert)
	}
	tr := &http.Transport{
		Proxy:             http.ProxyURL(&url.URL{Scheme: "http", User: url.UserPassword(ProxyUser, password), Host: e.addr}),
		TLSClientConfig:   &tls.Config{RootCAs: pool},
		ForceAttemptHTTP2: h2,
	}
	return &http.Client{Transport: tr, Timeout: 5 * time.Second}
}

// connect opens a raw tunnel through the proxy to target.
func (e *proxyEnv) connect(t *testing.T, target string) (net.Conn, *bufio.Reader) {
	t.Helper()
	c, err := net.Dial("tcp", e.addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	req := &http.Request{Method: http.MethodConnect, URL: &url.URL{Opaque: target}, Host: target, Header: http.Header{}}
	req.SetBasicAuth(ProxyUser, testPassword)
	req.Header.Set("Proxy-Authorization", req.Header.Get("Authorization"))
	req.Header.Del("Authorization")
	if err := req.Write(c); err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT: %v %v", resp, err)
	}
	return c, br
}

func TestProxyTerminatesBrokeredNames(t *testing.T) {
	e := newProxyEnv(t, nil)
	for _, h2 := range []bool{false, true} {
		req, _ := http.NewRequest("GET", "https://github.com/o/r/info/refs", nil)
		req.Header.Set("Authorization", "token pasted-in")
		resp, err := e.client(testPassword, h2, nil).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		want := map[bool]string{false: "HTTP/1.1", true: "HTTP/2.0"}[h2]
		if string(b) != "brokered "+want {
			t.Errorf("h2=%v: got %q", h2, b)
		}
		r := <-e.seen
		if r.TLS == nil || r.TLS.ServerName != "github.com" || r.Header.Get("Authorization") != "" {
			t.Errorf("h2=%v: provider saw TLS %v, Authorization %q", h2, r.TLS, r.Header.Get("Authorization"))
		}
	}
	if n := e.dials.Load(); n != 0 {
		t.Errorf("brokered connections were spliced: %d dials", n)
	}
}

func TestProxySplicesOtherNames(t *testing.T) {
	var gotAuth atomic.Value
	up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth.Store(r.Header.Get("Authorization"))
		_, _ = io.WriteString(w, "upstream")
	}))
	defer up.Close()
	e := newProxyEnv(t, up.Listener)
	roots := x509.NewCertPool()
	roots.AddCert(up.Certificate())
	c := e.client(testPassword, false, roots)
	// httptest's certificate is for example.com.
	req, _ := http.NewRequest("GET", "https://example.com/", nil)
	req.Header.Set("Authorization", "token theirs")
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(b) != "upstream" || gotAuth.Load() != "token theirs" || e.dials.Load() != 1 {
		t.Errorf("splice: %q, upstream Authorization %v, dials %d", b, gotAuth.Load(), e.dials.Load())
	}
}

func TestProxyRefusesWithoutPassword(t *testing.T) {
	e := newProxyEnv(t, nil)
	for _, pw := range []string{"wrong", ""} {
		if _, err := e.client(pw, false, nil).Get("https://github.com/x"); err == nil {
			t.Errorf("password %q: no error", pw)
		}
	}
	c, err := net.Dial("tcp", e.addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_, _ = io.WriteString(c, "CONNECT github.com:443 HTTP/1.1\r\nHost: github.com:443\r\n\r\n")
	resp, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil || resp.StatusCode != http.StatusProxyAuthRequired {
		t.Errorf("no credential: %v %v", resp, err)
	}
	if len(e.seen) != 0 || e.dials.Load() != 0 {
		t.Error("an unauthenticated connection got through")
	}
}

func TestProxyRefusesTLSWithoutSNI(t *testing.T) {
	e := newProxyEnv(t, nil)
	c, _ := e.connect(t, "140.82.112.3:443")
	tc := tls.Client(c, &tls.Config{InsecureSkipVerify: true}) // no ServerName: no SNI
	_ = tc.SetDeadline(time.Now().Add(5 * time.Second))
	if err := tc.Handshake(); err == nil {
		t.Error("handshake without SNI succeeded")
	}
	if e.dials.Load() != 0 {
		t.Error("a connection without SNI was spliced")
	}
}

func TestProxyPlainHTTP(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "plain "+r.Host)
	}))
	defer up.Close()
	e := newProxyEnv(t, up.Listener)
	get := func(host string) (int, string) {
		c, br := e.connect(t, "203.0.113.1:80")
		_, _ = io.WriteString(c, "GET / HTTP/1.1\r\nHost: "+host+"\r\nConnection: close\r\n\r\n")
		resp, err := http.ReadResponse(br, nil)
		if err != nil {
			t.Fatalf("%s: %v", host, err)
		}
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	if code, body := get("GitHub.com"); code != http.StatusForbidden || !strings.Contains(body, "brokered") {
		t.Errorf("brokered host over HTTP: %d %q", code, body)
	}
	if e.dials.Load() != 0 {
		t.Error("a brokered host was spliced over HTTP")
	}
	if code, body := get("deb.example:80"); code != http.StatusOK || body != "plain deb.example:80" {
		t.Errorf("other host over HTTP: %d %q", code, body)
	}
}

func TestProxySplicesServerFirst(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		c, err := l.Accept()
		if err == nil {
			_, _ = io.WriteString(c, "SSH-2.0-test\r\n")
			c.Close()
		}
	}()
	e := newProxyEnv(t, l)
	// Only for a name: with an address there would be nothing to check.
	_, br := e.connect(t, "example.com:443")
	line, err := br.ReadString('\n')
	if err != nil || line != "SSH-2.0-test\r\n" {
		t.Errorf("server-first: %q %v", line, err)
	}
}

func TestProxyRefusesOtherMethods(t *testing.T) {
	e := newProxyEnv(t, nil)
	resp, err := e.client(testPassword, false, nil).Transport.(*http.Transport).Clone().RoundTrip(
		&http.Request{Method: "GET", URL: &url.URL{Scheme: "http", Host: "github.com", Path: "/"}, Header: http.Header{}})
	if err != nil || resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("absolute-form GET to the proxy: %v %v", resp, err)
	}
}

func TestPeekSNIOversizeHello(t *testing.T) {
	// A record longer than the buffer can't be read: no SNI, refused.
	r := bufio.NewReaderSize(strings.NewReader("\x16\x03\x01\xff\xff"+strings.Repeat("a", 100)), 16)
	if sni := peekSNI(r); sni != "" {
		t.Errorf("got %q", sni)
	}
}

func TestCAWithRealNames(t *testing.T) {
	dir := t.TempDir()
	ca, _, err := LoadOrCreateCA(dir, "s", "github.com", "API.anthropic.com")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{BrokerDomain, "github.com", "api.anthropic.com"}
	if strings.Join(ca.Cert.PermittedDNSDomains, " ") != strings.Join(want, " ") || !ca.Cert.PermittedDNSDomainsCritical {
		t.Errorf("constraint %q", ca.Cert.PermittedDNSDomains)
	}
	for _, ok := range []string{"github.com", "api.github.com", "api.anthropic.com", "aws.broker.internal"} {
		if _, err := ca.Leaf(ok); err != nil {
			t.Errorf("Leaf(%s): %v", ok, err)
		}
	}
	for _, bad := range []string{"gitlab.com", "evilgithub.com", "anthropic.com"} {
		if _, err := ca.Leaf(bad); err == nil {
			t.Errorf("Leaf(%s) signed", bad)
		}
	}
	// Kept while it covers what's asked now.
	if again, replaced, err := LoadOrCreateCA(dir, "s", "github.com"); err != nil || replaced || !again.Cert.Equal(ca.Cert) {
		t.Errorf("reload: replaced %v, %v", replaced, err)
	}
	// A new host: replaced, constrained to the hosts asked for, the old
	// key gone.
	wider, replaced, err := LoadOrCreateCA(dir, "s", "github.com", "gitlab.com")
	if err != nil || !replaced {
		t.Fatalf("new host: replaced %v, %v", replaced, err)
	}
	if want := BrokerDomain + " github.com gitlab.com"; strings.Join(wider.Cert.PermittedDNSDomains, " ") != want {
		t.Errorf("replacement's constraint %q, want %s", wider.Cert.PermittedDNSDomains, want)
	}
	if wider.Key.Equal(ca.Key) {
		t.Error("the replacement kept the old key")
	}
	if again, replaced, err := LoadOrCreateCA(dir, "s", "gitlab.com"); err != nil || replaced || !again.Cert.Equal(wider.Cert) {
		t.Errorf("the replacement wasn't kept: replaced %v, %v", replaced, err)
	}
	// A key that isn't the certificate's (a crash between the writes): replaced.
	other, _ := NewCA("s")
	der, _ := x509.MarshalECPrivateKey(other.Key)
	if err := os.WriteFile(filepath.Join(dir, "ca-key.pem"), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	if fixed, replaced, err := LoadOrCreateCA(dir, "s", "gitlab.com"); err != nil || !replaced || !fixed.Key.PublicKey.Equal(fixed.Cert.PublicKey) {
		t.Errorf("mismatched key: replaced %v, %v", replaced, err)
	}
}

func TestProxyLogsSpliceEnd(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		c, err := l.Accept()
		if err == nil {
			_, _ = io.ReadFull(c, make([]byte, 4))
			_, _ = io.WriteString(c, "xy")
			c.Close()
		}
	}()
	e := newProxyEnv(t, l)
	c, br := e.connect(t, "example.com:443")
	_, _ = c.Write([]byte("\x00abc")) // neither TLS nor HTTP
	if b, err := io.ReadAll(br); err != nil || string(b) != "xy" {
		t.Fatalf("spliced: %q %v", b, err)
	}
	c.Close()
	m := e.log.entry(t, "splice done")
	if m["sent"] != 4.0 || m["received"] != 2.0 || m["kind"] != "other" || m["target"] != "example.com:443" {
		t.Errorf("splice done: %v", m)
	}
	if _, ok := m["dial_s"].(float64); !ok {
		t.Errorf("no dial_s: %v", m)
	}
	if _, ok := m["open_s"].(float64); !ok {
		t.Errorf("no open_s: %v", m)
	}
}

// hello starts TLS with the server name sni over a tunnel to target, and
// returns the certificate's first name, or an error.
func (e *proxyEnv) hello(t *testing.T, target, sni string) (string, error) {
	t.Helper()
	c, br := e.connect(t, target)
	tc := tls.Client(&prefixConn{Conn: c, r: br}, &tls.Config{InsecureSkipVerify: true, ServerName: sni})
	_ = tc.SetDeadline(time.Now().Add(5 * time.Second))
	if err := tc.Handshake(); err != nil {
		return "", err
	}
	return tc.ConnectionState().PeerCertificates[0].DNSNames[0], nil
}

func TestProxyDecidesByName(t *testing.T) {
	up := httptest.NewTLSServer(http.NotFoundHandler())
	defer up.Close()
	upName := up.Certificate().DNSNames[0]
	e := newProxyEnv(t, up.Listener)
	for _, c := range []struct {
		target, sni string
		cert        string // whose certificate answers; "" if refused
		dialed      string // what the broker dialed
	}{
		// An address, as microsandbox sends: only the SNI counts.
		{"203.0.113.1:443", "example.com", upName, "example.com:443"},
		{"[2001:db8::1]:443", "Example.COM", upName, "example.com:443"},
		{"127.0.0.1:443", "a.wild.example", upName, "a.wild.example:443"},
		{"203.0.113.1:443", "github.com", "github.com", ""},
		{"203.0.113.1:443", "GitHub.com", "github.com", ""},
		{"203.0.113.1:443", "other.example", "", ""},
		{"203.0.113.1:443", "api.github.com", "", ""},
		{"203.0.113.1:80", "example.com", "", ""},
		{"203.0.113.1:8443", "example.com", "", ""},
		{"203.0.113.1:8443", "github.com", "", ""},
		// A name: the SNI must be the same.
		{"example.com:443", "example.com", upName, "example.com:443"},
		{"EXAMPLE.com.:443", "example.com", upName, "example.com:443"},
		{"github.com:443", "github.com", "github.com", ""},
		{"example.com:443", "a.wild.example", "", ""},
		{"example.com:443", "github.com", "", ""},
		{"github.com:443", "example.com", "", ""},
	} {
		e.dials.Store(0)
		e.dialed.Store("")
		got, err := e.hello(t, c.target, c.sni)
		if (err == nil) != (c.cert != "") || got != c.cert {
			t.Errorf("CONNECT %s, SNI %s: certificate %q, err %v; want %q", c.target, c.sni, got, err, c.cert)
		}
		want := int32(1)
		if c.dialed == "" {
			want = 0
		}
		if e.dials.Load() != want || e.dialed.Load() != c.dialed {
			t.Errorf("CONNECT %s, SNI %s: %d dials, %q; want %q", c.target, c.sni, e.dials.Load(), e.dialed.Load(), c.dialed)
		}
	}
}

// A CONNECT to a name that isn't allowed is answered with the reason.
func TestProxyRefusesConnectByName(t *testing.T) {
	e := newProxyEnv(t, nil)
	for target, want := range map[string]struct {
		code int
		body string
	}{
		"other.example:443": {403, "other.example:443 is not on the allowlist"},
		"example.com:80":    {403, "example.com:80 is not on the allowlist"},
		"github.com:22":     {403, "brokered"},
		"0x7f.1:443":        {403, "not a hostname"},
		"2130706433:443":    {403, "not a hostname"},
		"example.com:0":     {400, ""},
		"example.com:99999": {400, ""},
		"example.com":       {400, ""},
	} {
		c, err := net.Dial("tcp", e.addr)
		if err != nil {
			t.Fatal(err)
		}
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		auth := base64.StdEncoding.EncodeToString([]byte(ProxyUser + ":" + testPassword))
		_, _ = io.WriteString(c, "CONNECT "+target+" HTTP/1.1\r\nHost: x\r\nProxy-Authorization: Basic "+auth+"\r\n\r\n")
		resp, err := http.ReadResponse(bufio.NewReader(c), nil)
		if err != nil {
			t.Errorf("%s: %v", target, err)
			c.Close()
			continue
		}
		b, _ := io.ReadAll(resp.Body)
		c.Close()
		if resp.StatusCode != want.code || !strings.Contains(string(b), want.body) {
			t.Errorf("%s: %d %q, want %d %q", target, resp.StatusCode, b, want.code, want.body)
		}
	}
	if e.dials.Load() != 0 {
		t.Error("a refused CONNECT was dialed")
	}
}

func TestProxyPlainHTTPByName(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "up") }))
	defer up.Close()
	e := newProxyEnv(t, up.Listener)
	for _, c := range []struct {
		target, host string
		code         int
	}{
		{"deb.example:80", "deb.example", 200},
		{"deb.example:80", "other.example", 403},
		{"deb.example:80", "github.com", 403},
		{"203.0.113.1:80", "other.example", 403},
		{"203.0.113.1:80", "example.com", 403}, // allowed on 443 only
		{"203.0.113.1:80", "203.0.113.1", 403},
		{"203.0.113.1:443", "github.com", 403}, // plain HTTP on 443
	} {
		e.dials.Store(0)
		conn, br := e.connect(t, c.target)
		_, _ = io.WriteString(conn, "GET / HTTP/1.1\r\nHost: "+c.host+"\r\nConnection: close\r\n\r\n")
		resp, err := http.ReadResponse(br, nil)
		if err != nil {
			t.Errorf("%s, Host %s: %v", c.target, c.host, err)
			continue
		}
		if resp.StatusCode != c.code || (e.dials.Load() == 1) != (c.code == 200) {
			t.Errorf("%s, Host %s: %d, %d dials; want %d", c.target, c.host, resp.StatusCode, e.dials.Load(), c.code)
		}
	}
}

// What is neither TLS nor HTTP has no name of its own.
func TestProxyRefusesNamelessProtocols(t *testing.T) {
	e := newProxyEnv(t, nil)
	for _, c := range []struct{ target, send string }{
		{"203.0.113.1:443", "\x00abc"},
		{"203.0.113.1:22", ""}, // server-first
		{"github.com:443", "\x00abc"},
		{"github.com:443", ""},
	} {
		conn, br := e.connect(t, c.target)
		_, _ = io.WriteString(conn, c.send)
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		if b, err := io.ReadAll(br); len(b) != 0 || errors.Is(err, os.ErrDeadlineExceeded) {
			t.Errorf("%s %q: got %q, %v; want it closed", c.target, c.send, b, err)
		}
	}
	if e.dials.Load() != 0 {
		t.Error("a connection with no name was dialed")
	}
}

// Without a password only when told so; an empty one lets nobody in.
func TestProxyNoPassword(t *testing.T) {
	ca, err := NewCA("test", "github.com")
	if err != nil {
		t.Fatal(err)
	}
	for _, open := range []bool{false, true} {
		p := NewProxy(http.NotFoundHandler(), ca, egress.Policy{Brokered: []string{"github.com"}}, "", nil)
		p.NoPassword = open
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		go func() { _ = p.Serve(l) }()
		c, err := net.Dial("tcp", l.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.WriteString(c, "CONNECT github.com:443 HTTP/1.1\r\nHost: github.com:443\r\nProxy-Authorization: Basic "+
			base64.StdEncoding.EncodeToString([]byte(ProxyUser+":"))+"\r\n\r\n")
		resp, err := http.ReadResponse(bufio.NewReader(c), nil)
		want := map[bool]int{false: http.StatusProxyAuthRequired, true: http.StatusOK}[open]
		if err != nil || resp.StatusCode != want {
			t.Errorf("NoPassword %v: %v %v, want %d", open, resp, err, want)
		}
		c.Close()
		l.Close()
		p.Close()
	}
}

func TestProxySetAllowAndDenied(t *testing.T) {
	up := httptest.NewTLSServer(http.NotFoundHandler())
	defer up.Close()
	e := newProxyEnv(t, up.Listener)
	type refusal struct {
		host string
		port int
	}
	refused := make(chan refusal, 10)
	e.proxy.Denied = func(host string, port int, reason string) {
		if reason == "" {
			t.Error("no reason")
		}
		refused <- refusal{host, port}
	}
	const target = "203.0.113.1:443"
	if _, err := e.hello(t, target, "example.com"); err != nil {
		t.Fatal(err)
	}
	// An open connection outlives the change.
	open, obr := e.connect(t, target)
	tc := tls.Client(&prefixConn{Conn: open, r: obr}, &tls.Config{InsecureSkipVerify: true, ServerName: "example.com"})
	if err := tc.Handshake(); err != nil {
		t.Fatal(err)
	}
	en, err := allowlist.ParseEntry("new.example")
	if err != nil {
		t.Fatal(err)
	}
	e.proxy.SetAllow([]allowlist.Entry{en})
	if _, err := e.hello(t, target, "new.example"); err != nil {
		t.Errorf("an added host: %v", err)
	}
	if _, err := e.hello(t, target, "example.com"); err == nil {
		t.Error("a removed host still connects")
	}
	if got, err := e.hello(t, target, "github.com"); err != nil || got != "github.com" {
		t.Errorf("a brokered host after SetAllow: %q %v", got, err)
	}
	_, _ = io.WriteString(tc, "GET / HTTP/1.1\r\nHost: example.com\r\n\r\n")
	if resp, err := http.ReadResponse(bufio.NewReader(tc), nil); err != nil || resp.StatusCode != http.StatusNotFound {
		t.Errorf("the open connection: %v %v", resp, err)
	}
	if r := <-refused; r != (refusal{"example.com", 443}) {
		t.Errorf("Denied: %+v", r)
	}
	// Nothing names it: the address.
	c, br := e.connect(t, "203.0.113.1:22")
	_, _ = c.Write([]byte("\x00"))
	_, _ = io.ReadAll(br)
	if r := <-refused; r != (refusal{"203.0.113.1", 22}) {
		t.Errorf("Denied: %+v", r)
	}
}
