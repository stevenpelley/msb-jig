package broker

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

// fakeSandboxes has one other sandbox, "web", whose end of each connection
// is on out, and gives those on in to Accept.
type fakeSandboxes struct{ out, in chan net.Conn }

func (f fakeSandboxes) Dial(_ context.Context, name string) (net.Conn, error) {
	if name != "web" {
		return nil, errors.New("there are: web")
	}
	a, b := net.Pipe()
	f.out <- b
	return a, nil
}

func (f fakeSandboxes) Accept(ctx context.Context) (net.Conn, string, error) {
	select {
	case c := <-f.in:
		return c, "web", nil
	case <-ctx.Done():
		return nil, "", ctx.Err()
	}
}

// connectTo sends a CONNECT for target, and returns the connection.
func connectTo(t *testing.T, addr, target string) (net.Conn, *bufio.Reader) {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	_, _ = io.WriteString(c, "CONNECT "+target+" HTTP/1.1\r\nHost: "+target+"\r\n\r\n")
	return c, bufio.NewReader(c)
}

// sandboxProxy is a proxyEnv's with sandboxes, on a listener of its own.
func sandboxProxy(t *testing.T, s Sandboxes) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	p := newProxyEnv(t, l).proxy
	q := &Proxy{log: p.log, tls: p.tls, conns: p.conns, NoPassword: true, Sandboxes: s, FirstWait: p.FirstWait,
		Dial: func(context.Context, string, int) (net.Conn, error) {
			t.Error("dialed the internet")
			return nil, io.EOF
		}}
	q.policy.Store(p.policy.Load())
	go func() { _ = q.Serve(l) }()
	return l.Addr().String()
}

func echoOnce(t *testing.T, a io.Writer, b io.Reader, s string) {
	t.Helper()
	go func() { _, _ = io.WriteString(a, s) }()
	got := make([]byte, len(s))
	if _, err := io.ReadFull(b, got); err != nil || string(got) != s {
		t.Errorf("got %q, %v; want %q", got, err, s)
	}
}

func TestSandboxOut(t *testing.T) {
	s := fakeSandboxes{out: make(chan net.Conn, 1), in: make(chan net.Conn)}
	addr := sandboxProxy(t, s)
	for target, why := range map[string]string{
		"web.sandbox:443":  "only port 22",
		"db.sandbox:22":    "there are: web",
		"x.web.sandbox:22": "there are: web",
		"web:22":           "not on the allowlist",
		"100.64.0.1:22":    "", // an address has no name: refused without an answer
	} {
		_, br := connectTo(t, addr, target)
		resp, err := http.ReadResponse(br, nil)
		if err != nil {
			t.Fatalf("%s: %v", target, err)
		}
		if why == "" {
			if _, err := br.ReadByte(); err != io.EOF {
				t.Errorf("%s: stays open (%v)", target, err)
			}
			continue
		}
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != 403 || !strings.Contains(string(b), why) {
			t.Errorf("%s: %d %q, want 403, %q", target, resp.StatusCode, b, why)
		}
	}
	c, br := connectTo(t, addr, "WEB.sandbox.:22")
	if resp, err := http.ReadResponse(br, nil); err != nil || resp.StatusCode != 200 {
		t.Fatalf("%v, %v", resp, err)
	}
	peer := <-s.out
	echoOnce(t, c, peer, "SSH-2.0-client")
	echoOnce(t, peer, br, "SSH-2.0-server")
}

// The guest's request waits for a sandbox; one whose guest has gone gets
// none.
func TestSandboxIn(t *testing.T) {
	s := fakeSandboxes{in: make(chan net.Conn)}
	addr := sandboxProxy(t, s)
	gone, _ := connectTo(t, addr, SSHInTarget)
	time.Sleep(100 * time.Millisecond)
	gone.Close()
	time.Sleep(200 * time.Millisecond)
	select {
	case s.in <- nil:
		t.Fatal("a connection was taken for a guest that has gone")
	default:
	}
	c, br := connectTo(t, addr, SSHInTarget)
	time.Sleep(200 * time.Millisecond)
	if br.Buffered() != 0 {
		t.Fatal("answered without a connection")
	}
	ours, theirs := net.Pipe()
	s.in <- ours
	if resp, err := http.ReadResponse(br, nil); err != nil || resp.StatusCode != 200 {
		t.Fatalf("%v, %v", resp, err)
	}
	echoOnce(t, theirs, br, "SSH-2.0-client")
	echoOnce(t, c, theirs, "SSH-2.0-server")
}

// Without a tailnet, both are refused.
func TestNoSandboxes(t *testing.T) {
	addr := sandboxProxy(t, nil)
	for _, target := range []string{"web.sandbox:22", SSHInTarget} {
		_, br := connectTo(t, addr, target)
		if resp, err := http.ReadResponse(br, nil); err != nil || resp.StatusCode != 403 {
			t.Errorf("%s: %v, %v", target, resp, err)
		}
	}
}
