package broker

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"time"
)

// SSH between the user's sandboxes (docs/tailscale.md), over the CONNECT
// front end. The host has the way to the others (Sandboxes); the guest only
// names them:
//
//   - CONNECT <name>.sandbox:22 is a connection to that sandbox's SSH
//     server. No other port, and the allowlist has no say.
//   - CONNECT SSHInTarget waits, and answers 200 when another sandbox
//     connects to this one: the guest gives the connection to its sshd, and
//     asks again.

// SandboxDomain ends the names of the other sandboxes.
const SandboxDomain = ".sandbox"

// SSHInTarget is the CONNECT target that takes one incoming connection.
const SSHInTarget = "ssh-in.broker.internal:22"

// Sandboxes reaches the user's other sandboxes, and is reached by them.
type Sandboxes interface {
	// Dial connects to the SSH server of the sandbox with that name.
	Dial(ctx context.Context, name string) (net.Conn, error)
	// Accept waits for a connection to this one's, and says who it's from.
	Accept(ctx context.Context) (net.Conn, string, error)
}

const established = "HTTP/1.1 200 Connection Established\r\n\r\n"

// sandboxName is the name in a CONNECT's host if it's another sandbox's.
func sandboxName(host string) (string, bool) {
	return strings.CutSuffix(strings.ToLower(strings.TrimSuffix(host, ".")), SandboxDomain)
}

// sshOut connects the guest to another sandbox.
func (p *Proxy) sshOut(c net.Conn, br *bufio.Reader, target, name string, port int) {
	switch {
	case p.Sandboxes == nil:
		p.logf("refuse", target, "sandbox", name, "reason", "not in a tailnet")
		forbid(c, "this sandbox isn't in the user's tailnet")
		return
	case port != 22:
		p.logf("refuse", target, "sandbox", name, "reason", "port")
		forbid(c, "between sandboxes only port 22 is open; forward another port over ssh (ssh -L)")
		return
	}
	_ = c.SetReadDeadline(time.Time{})
	up, err := p.Sandboxes.Dial(context.Background(), name)
	if err != nil {
		p.logf("dial failed", target, "sandbox", name, "err", err.Error())
		forbid(c, err.Error())
		return
	}
	if _, err := io.WriteString(c, established); err != nil {
		c.Close()
		up.Close()
		return
	}
	p.logf("sandbox", target, "out", name)
	sent, received := relay(&prefixConn{Conn: c, r: br}, up)
	p.logf("sandbox done", target, "out", name, "sent", sent, "received", received)
}

// sshIn holds the guest's request until another sandbox connects.
func (p *Proxy) sshIn(c net.Conn, br *bufio.Reader) {
	if p.Sandboxes == nil {
		forbid(c, "this sandbox isn't in the user's tailnet")
		return
	}
	_ = c.SetReadDeadline(time.Time{})
	// The guest says nothing until it's answered. A read that ends says it
	// has gone, and a connection mustn't be given to it.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	read := make(chan struct{})
	go func() {
		defer close(read)
		if _, err := br.Peek(1); err != nil {
			cancel()
		}
	}()
	in, peer, err := p.Sandboxes.Accept(ctx)
	if err != nil {
		c.Close()
		<-read
		if !errors.Is(err, context.Canceled) {
			p.logf("refuse", SSHInTarget, "sandbox", "", "err", err.Error())
		}
		return
	}
	_ = c.SetReadDeadline(time.Now()) // ends the read
	<-read
	_ = c.SetReadDeadline(time.Time{})
	if _, err := io.WriteString(c, established); err != nil {
		c.Close()
		in.Close()
		return
	}
	p.logf("sandbox", SSHInTarget, "in", peer)
	sent, received := relay(&prefixConn{Conn: c, r: bufio.NewReader(io.MultiReader(buffered(br), c))}, in)
	p.logf("sandbox done", SSHInTarget, "in", peer, "sent", sent, "received", received)
}

// buffered is what br holds already, without the error it ended with.
func buffered(br *bufio.Reader) io.Reader {
	b, _ := br.Peek(br.Buffered())
	return strings.NewReader(string(b))
}

// relay copies both ways between a and b until both are done, and closes
// them. It returns the bytes from a and from b.
func relay(a, b net.Conn) (fromA, fromB int64) {
	defer a.Close()
	defer b.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		fromA, _ = io.Copy(b, a)
		closeWrite(b)
	}()
	fromB, _ = io.Copy(a, b)
	closeWrite(a)
	<-done
	return fromA, fromB
}

func closeWrite(c net.Conn) {
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	}
}
