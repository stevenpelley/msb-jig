package broker

import (
	"bufio"
	"bytes"
	"context"
	"crypto/subtle"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/stevenpelley/msb-jig/allowlist"
	"github.com/stevenpelley/msb-jig/egress"
)

// The broker's second front end, for proxy mode (docs/transparent-broker.md):
// an HTTP CONNECT proxy that decides where each connection goes
// (docs/broker-split.md). It finds the name the client wants, asks the
// policy (egress.Policy) about it, and then:
//
//   - a brokered name: terminates its TLS with the broker's CA and serves
//     the requests to the broker (Server), like ServeTLS does;
//   - an allowed name: resolves and dials it here, and copies bytes both
//     ways;
//   - anything else: refuses.
//
// Where the name comes from depends on the CONNECT's target:
//
//   - An address, which is what microsandbox sends (its outbound proxy
//     gets every TCP connection the guest opens, after microsandbox's own
//     policy): the TLS server name, or the first plain HTTP request's Host.
//     A connection that has neither is refused. The address is only logged:
//     a client could send an allowed name to any address.
//   - DNSTarget: DNS, answered here (dns.go).
//   - Another sandbox's SSH server, or this one's (sandboxes.go).
//   - A name, from a client that uses a proxy: that name. A TLS server name
//     or Host must be the same; other protocols are copied if it's allowed.
//
// TLS without a server name (or with a ClientHello it can't read) is
// refused in both forms. Plain HTTP to a brokered host is too: the broker
// never sends a credential in cleartext.

// ProxyUser is the user name microsandbox sends with the password.
const ProxyUser = "jig"

// Proxy is the CONNECT front end. Create it with NewProxy.
type Proxy struct {
	password string
	policy   atomic.Pointer[egress.Policy]
	tls      *tls.Config
	log      *slog.Logger
	conns    *connListener
	srv      *http.Server
	// NoPassword serves connections without the password, for a listener
	// only the sandbox can reach (ListenUnix). Set it, and the fields below,
	// before Serve.
	NoPassword bool
	// Denied, if set, is told of each connection refused for where it goes:
	// the name, or the CONNECT's address if there is none. port is 0 for a
	// DNS query.
	Denied func(host string, port int, reason string)
	// Sandboxes, if set, is the way to the user's other sandboxes, and
	// from them (sandboxes.go).
	Sandboxes Sandboxes
	// Dial opens a spliced connection to a name the policy allowed
	// (egress.Dialer's; tests replace it).
	Dial func(ctx context.Context, name string, port int) (net.Conn, error)
	// FirstWait is how long the guest has to send its first bytes before
	// the connection counts as server-first.
	FirstWait time.Duration
}

// NewProxy serves handler (a Server) for the policy's brokered names over
// TLS under ca, splices what the policy allows and refuses the rest.
// password is what microsandbox sends as ProxyUser's.
func NewProxy(handler http.Handler, ca *CA, policy egress.Policy, password string, log *slog.Logger) *Proxy {
	p := &Proxy{password: password, log: log, conns: newConnListener(), FirstWait: 3 * time.Second,
		Dial: new(egress.Dialer).Dial}
	p.policy.Store(&policy)
	p.tls = ca.TLSConfig(policy.Brokered)
	// gh negotiates h2; http.Server answers it on a *tls.Conn whose
	// config offers it.
	p.tls.NextProtos = []string{"h2", "http/1.1"}
	// No WriteTimeout: model responses stream for minutes.
	p.srv = &http.Server{Handler: handler, ReadHeaderTimeout: 30 * time.Second}
	go func() { _ = p.srv.Serve(p.conns) }()
	return p
}

// SetAllow replaces the policy's allowlist, for connections from now on;
// open ones stay. The brokered names are fixed.
func (p *Proxy) SetAllow(entries []allowlist.Entry) {
	p.policy.Store(&egress.Policy{Brokered: p.policy.Load().Brokered, Allow: entries})
}

// Serve accepts CONNECTs on l until it's closed.
func (p *Proxy) Serve(l net.Listener) error {
	for {
		c, err := l.Accept()
		if err != nil {
			return err
		}
		go p.handle(c)
	}
}

// Close stops the terminated connections' server.
func (p *Proxy) Close() error { p.conns.Close(); return p.srv.Close() }

func (p *Proxy) handle(c net.Conn) {
	_ = c.SetReadDeadline(time.Now().Add(30 * time.Second))
	// Room for a whole TLS record (16 KiB and its header) or HTTP headers.
	br := bufio.NewReaderSize(c, 64<<10)
	req, err := http.ReadRequest(br)
	if err != nil {
		c.Close()
		return
	}
	target := req.Host
	if req.Method != http.MethodConnect {
		p.answer(c, "405 Method Not Allowed", "", "proxy", "method", req.Method)
		return
	}
	if !p.NoPassword && !p.authorized(req.Header.Get("Proxy-Authorization")) {
		p.answer(c, "407 Proxy Authentication Required", "Proxy-Authenticate: Basic realm=\"msb-jig\"\r\n", "proxy", "target", target)
		return
	}
	if target == DNSTarget {
		if _, err := io.WriteString(c, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
			c.Close()
			return
		}
		p.serveDNS(c, br)
		return
	}
	if target == SSHInTarget {
		p.sshIn(c, br)
		return
	}
	host, port, ok := splitTarget(target)
	if !ok {
		p.answer(c, "400 Bad Request", "", "proxy", "target", target)
		return
	}
	if name, ok := sandboxName(host); ok {
		p.sshOut(c, br, target, name, port)
		return
	}
	policy := p.policy.Load() // one list for the whole decision
	// named is the decision for a target that is a name; for an address it
	// waits for the client's first bytes.
	_, err = netip.ParseAddr(host)
	byName := err != nil
	var named egress.Decision
	if byName {
		if named = policy.Decide(host, port); named.Action == egress.Deny {
			p.denied(target, "proxy", named.Name, named.Reason)
			forbid(c, named.Reason)
			return
		}
	}
	if _, err := io.WriteString(c, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		c.Close()
		return
	}
	// decide is the decision for the name in the client's first bytes.
	decide := func(name string) egress.Decision {
		d := policy.Decide(name, port)
		if byName && d.Name != named.Name {
			return egress.Decision{Name: d.Name, Reason: "the connection is for " + strconv.Quote(name) + ", but the CONNECT named " + named.Name}
		}
		return d
	}
	// The guest's first bytes. A server-first protocol sends none.
	_ = c.SetReadDeadline(time.Now().Add(p.FirstWait))
	first, _ := br.Peek(1)
	_ = c.SetReadDeadline(time.Time{})
	in := &prefixConn{Conn: c, r: br}
	switch {
	case len(first) == 1 && first[0] == 0x16: // a TLS handshake record
		_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
		sni := peekSNI(br)
		_ = c.SetReadDeadline(time.Time{})
		if sni == "" {
			p.refuse(c, target, "tls", "", "no server name")
			return
		}
		switch d := decide(sni); d.Action {
		case egress.Terminate:
			p.logf("terminate", target, "tls", d.Name)
			if !p.conns.put(tls.Server(in, p.tls)) {
				c.Close()
			}
		case egress.Splice:
			p.splice(in, target, "tls", d.Name, port)
		default:
			p.refuse(c, target, "tls", sni, d.Reason)
		}
	case len(first) == 1 && isTokenByte(first[0]):
		_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
		name := peekHost(br)
		_ = c.SetReadDeadline(time.Time{})
		if name == "" {
			p.refuse(c, target, "http", "", "no Host header in the first request")
			return
		}
		if h, _, err := net.SplitHostPort(name); err == nil {
			name = h
		}
		d := decide(name)
		if d.Action == egress.Splice {
			p.splice(in, target, "http", d.Name, port)
			return
		}
		why := d.Reason
		if d.Action == egress.Terminate {
			why = d.Name + " is brokered; use https"
		}
		p.denied(target, "http", name, why)
		forbid(c, why)
	case named.Action == egress.Splice:
		p.splice(in, target, "other", named.Name, port)
	case byName:
		p.refuse(c, target, "other", named.Name, "a brokered host takes only https")
	default:
		p.refuse(c, target, "other", "", "neither TLS nor HTTP, so no name to check")
	}
}

// splitTarget splits a CONNECT's target into its host, without an IPv6
// address's brackets, and its port.
func splitTarget(target string) (host string, port int, ok bool) {
	host, p, err := net.SplitHostPort(target)
	if err != nil {
		return "", 0, false
	}
	n, err := strconv.ParseUint(p, 10, 16)
	return host, int(n), err == nil && n > 0 && host != ""
}

// forbid answers 403 with the reason, in plain text, and closes c.
func forbid(c net.Conn, why string) {
	body := "msb-jig broker: " + why + "\n"
	_, _ = io.WriteString(c, "HTTP/1.1 403 Forbidden\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Length: "+
		strconv.Itoa(len(body))+"\r\nConnection: close\r\n\r\n"+body)
	c.Close()
}

// authorized checks the Basic credential microsandbox sends.
func (p *Proxy) authorized(h string) bool {
	b, ok := strings.CutPrefix(h, "Basic ")
	if !ok {
		return false
	}
	raw, err := base64.StdEncoding.DecodeString(b)
	if err != nil {
		return false
	}
	want := ProxyUser + ":" + p.password
	return p.password != "" && subtle.ConstantTimeCompare(raw, []byte(want)) == 1
}

func (p *Proxy) answer(c net.Conn, status, headers string, kind string, kv ...any) {
	_, _ = io.WriteString(c, "HTTP/1.1 "+status+"\r\n"+headers+"Content-Length: 0\r\nConnection: close\r\n\r\n")
	c.Close()
	if p.log != nil {
		p.log.Warn("connect refused", append([]any{"status", status, "kind", kind}, kv...)...)
	}
}

func (p *Proxy) refuse(c net.Conn, target, kind, name, why string) {
	p.denied(target, kind, name, why)
	c.Close()
}

// denied logs a refusal and tells Denied.
func (p *Proxy) denied(target, kind, name, why string) {
	p.logf("refuse", target, kind, name, "reason", why)
	if p.Denied != nil {
		host, port, _ := splitTarget(target)
		if name != "" {
			host = name
		}
		p.Denied(host, port, why)
	}
}

func (p *Proxy) logf(action, target, kind, name string, kv ...any) {
	if p.log != nil {
		p.log.Info("connect", append([]any{"action", action, "target", target, "kind", kind, "name", name}, kv...)...)
	}
}

// splice copies bytes both ways between the guest and name, which the
// policy allowed, dialed here. target, the CONNECT's, is only logged. It
// logs the address it reached and the dial's time,
// and when the connection ends its length and the bytes each way, so a
// stalled connection shows which side went quiet: a "splice" line with
// no "splice done" is still open.
func (p *Proxy) splice(in net.Conn, target, kind, name string, port int) {
	defer in.Close()
	p.logf("splice", target, kind, name)
	start := time.Now()
	up, err := p.Dial(context.Background(), name, port)
	dial := time.Since(start)
	if err != nil {
		p.logf("dial failed", target, kind, name, "dial_s", seconds(dial), "err", err.Error())
		return
	}
	sent, received := relay(in, up)
	p.logf("splice done", target, kind, name, "addr", up.RemoteAddr().String(), "dial_s", seconds(dial), "open_s", seconds(time.Since(start)),
		"sent", sent, "received", received)
}

// seconds rounds d to milliseconds, in seconds.
func seconds(d time.Duration) float64 { return d.Round(time.Millisecond).Seconds() }

// peekSNI reads the server name from the ClientHello at the front of br,
// without consuming it: a TLS server handshake runs on a copy of the
// first record and stops once it has the hello. "" if there's none, or
// the hello isn't in the first record.
func peekSNI(br *bufio.Reader) string {
	hdr, err := br.Peek(5)
	if err != nil || hdr[0] != 0x16 {
		return ""
	}
	n := 5 + (int(hdr[3])<<8 | int(hdr[4]))
	if n > br.Size() {
		return ""
	}
	rec, err := br.Peek(n)
	if err != nil {
		return ""
	}
	var sni string
	errDone := errors.New("done")
	_ = tls.Server(readOnlyConn{r: bytes.NewReader(rec)}, &tls.Config{
		GetConfigForClient: func(hi *tls.ClientHelloInfo) (*tls.Config, error) {
			sni = hi.ServerName
			return nil, errDone
		},
	}).Handshake()
	return sni
}

// peekHost reads the Host of the plain HTTP request at the front of br,
// without consuming it. "" if its headers don't fit in br's buffer.
func peekHost(br *bufio.Reader) string {
	for {
		b, _ := br.Peek(br.Buffered())
		if i := bytes.Index(b, []byte("\r\n\r\n")); i >= 0 {
			req, err := http.ReadRequest(bufio.NewReader(bytes.NewReader(b[:i+4])))
			if err != nil {
				return ""
			}
			return req.Host
		}
		if len(b) >= br.Size() {
			return ""
		}
		// Wait for more.
		if _, err := br.Peek(len(b) + 1); err != nil {
			return ""
		}
	}
}

// isTokenByte reports whether b can start an HTTP method.
func isTokenByte(b byte) bool { return b >= 'A' && b <= 'Z' }

// prefixConn reads what a bufio.Reader holds, then the connection.
type prefixConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *prefixConn) Read(p []byte) (int, error) { return c.r.Read(p) }

func (c *prefixConn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return nil
}

// readOnlyConn is a net.Conn that reads r and discards writes.
type readOnlyConn struct {
	net.Conn
	r io.Reader
}

func (c readOnlyConn) Read(p []byte) (int, error)       { return c.r.Read(p) }
func (c readOnlyConn) Write(p []byte) (int, error)      { return len(p), nil }
func (c readOnlyConn) Close() error                     { return nil }
func (c readOnlyConn) SetDeadline(time.Time) error      { return nil }
func (c readOnlyConn) SetReadDeadline(time.Time) error  { return nil }
func (c readOnlyConn) SetWriteDeadline(time.Time) error { return nil }
func (c readOnlyConn) LocalAddr() net.Addr              { return &net.TCPAddr{} }
func (c readOnlyConn) RemoteAddr() net.Addr             { return &net.TCPAddr{} }

// connListener hands terminated connections to one http.Server.
type connListener struct {
	ch   chan net.Conn
	done chan struct{}
	once sync.Once
}

func newConnListener() *connListener {
	return &connListener{ch: make(chan net.Conn), done: make(chan struct{})}
}

func (l *connListener) put(c net.Conn) bool {
	select {
	case l.ch <- c:
		return true
	case <-l.done:
		return false
	}
}

func (l *connListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.ch:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *connListener) Close() error { l.once.Do(func() { close(l.done) }); return nil }

func (l *connListener) Addr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)} }
