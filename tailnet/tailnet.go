// Package tailnet runs a sandbox's device in the user's tailnet, in the
// host's process, with Tailscale's library (docs/tailscale.md). The sandbox
// has no part of Tailscale: its broker gives the package the names it wants
// to connect to, and the connections that come in for it.
//
// It is a module of its own: Tailscale's library needs a newer Go and many
// more modules than the rest, and only a track that wants it (jig.Track's
// Tailnet) takes them. It imports nothing of msb-jig's, so the two need no
// particular version of each other.
package tailnet

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"tailscale.com/client/local"
	"tailscale.com/envknob"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tsnet"
)

// sshPort is the only port used, either way.
const sshPort = 22

// Config is one sandbox's device.
type Config struct {
	// Dir keeps the device's identity, its private keys included: the
	// user's alone, and never mounted in a sandbox.
	Dir string
	// Hostname is the name it asks for.
	Hostname string
	// Tag ("tag:sandbox") is what the device must carry, and the only
	// devices it connects to or takes connections from.
	Tag string
	// Logf gets Tailscale's own log lines; nil drops them.
	Logf func(format string, args ...any)

	// For the tests: another control server, tags the device asks for
	// itself (an auth key brings its own), and how long NeedsLogin must last
	// to be believed.
	controlURL string
	askTags    []string
	settle     time.Duration
}

// Node is the device. Create it with New; it isn't in the tailnet until
// Join.
type Node struct {
	c     Config
	conns chan incoming
	done  chan struct{}

	mu     sync.Mutex
	srv    *tsnet.Server
	lc     *local.Client
	closed bool
}

type incoming struct {
	net.Conn
	peer string
}

// New is a device for c, not started.
func New(c Config) *Node {
	if c.Logf == nil {
		c.Logf = func(string, ...any) {}
	}
	if c.settle == 0 {
		c.settle = 3 * time.Second
	}
	return &Node{c: c, conns: make(chan incoming), done: make(chan struct{})}
}

// errNeedsLogin: Tailscale doesn't know the device, or no longer does.
var errNeedsLogin = errors.New("the device isn't in the tailnet")

// Join brings the device into the tailnet and returns its name and address.
// authKey is called only if it has no identity yet, or Tailscale has
// dropped it (pruned): then it joins as a new device. After an error that
// is only slowness (ctx ended), the device keeps trying, and works once
// it's in.
func (n *Node) Join(ctx context.Context, authKey func(context.Context) (string, error)) (string, error) {
	// tsnet takes auth keys, a control server and more from the
	// environment. The user's own don't belong here.
	for _, kv := range os.Environ() {
		if k, _, _ := strings.Cut(kv, "="); strings.HasPrefix(k, "TS_") || strings.HasPrefix(k, "TSNET_") {
			envknob.Setenv(k, "")
			_ = os.Unsetenv(k)
		}
	}
	// So that Running means Tailscale has answered: from its cached network
	// map, a device that was pruned would be Running for a moment too.
	envknob.Setenv("TS_USE_CACHED_NETMAP", "false")

	if _, err := os.Stat(filepath.Join(n.c.Dir, "tailscaled.state")); err == nil {
		st, err := n.start(ctx, "")
		if !errors.Is(err, errNeedsLogin) {
			return st, err
		}
		n.stop()
	}
	key, err := authKey(ctx)
	if err != nil {
		return "", err
	}
	if key == "" {
		return "", errors.New("no auth key")
	}
	// A new device. The old one's identity, if any, is of no use.
	if err := os.RemoveAll(n.c.Dir); err != nil {
		return "", err
	}
	st, err := n.start(ctx, key)
	if errors.Is(err, errNeedsLogin) {
		err = errors.New("Tailscale didn't take the auth key")
	}
	return st, err
}

// start runs the device and waits for it to be in the tailnet. It never
// asks for a login by hand: without key, a device that needs one is an error.
func (n *Node) start(ctx context.Context, key string) (string, error) {
	srv := &tsnet.Server{Dir: n.c.Dir, Hostname: n.c.Hostname, AuthKey: key, ControlURL: n.c.controlURL,
		AdvertiseTags: n.c.askTags, Logf: n.c.Logf,
		// Its lines for a person name a login URL, which would make the
		// device the user's own, without the tag.
		UserLogf: func(string, ...any) {}}
	if srv.ControlURL == "" {
		srv.ControlURL = ipn.DefaultControlURL
	}
	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		return "", net.ErrClosed
	}
	err := srv.Start()
	if err == nil {
		n.lc, err = srv.LocalClient()
	}
	var l net.Listener
	if err == nil {
		l, err = srv.Listen("tcp", fmt.Sprintf(":%d", sshPort))
	}
	if err != nil {
		n.mu.Unlock()
		_ = srv.Close()
		return "", err
	}
	n.srv = srv
	lc := n.lc
	n.mu.Unlock()
	go n.serve(l, lc)

	var needsLogin time.Time
	state := ""
	for {
		st, err := lc.StatusWithoutPeers(ctx)
		if err == nil {
			state = st.BackendState
			switch state {
			case ipn.Running.String():
				if st.Self == nil || len(st.Self.TailscaleIPs) == 0 {
					break
				}
				if !n.tagged(st.Self) {
					n.stop()
					return "", fmt.Errorf("the device isn't tagged %s; delete it in Tailscale's admin console and start the sandbox again", n.c.Tag)
				}
				return strings.TrimSuffix(st.Self.DNSName, ".") + " " + st.Self.TailscaleIPs[0].String(), nil
			case ipn.NeedsMachineAuth.String():
				return "", errors.New("the device waits for approval in Tailscale's admin console")
			case ipn.NeedsLogin.String():
				// It says so for a moment at every start.
				if needsLogin.IsZero() {
					needsLogin = time.Now()
				}
				if wait := n.c.settle; time.Since(needsLogin) > wait && (key == "" || time.Since(needsLogin) > 5*wait) {
					return "", errNeedsLogin
				}
			}
			if state != ipn.NeedsLogin.String() {
				needsLogin = time.Time{}
			}
		}
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("no answer from Tailscale yet (state %s); it keeps trying", state)
		case <-time.After(200 * time.Millisecond):
		}
	}
}

func (n *Node) tagged(p *ipnstate.PeerStatus) bool {
	return p.Tags != nil && slices.Contains(p.Tags.AsSlice(), n.c.Tag)
}

// serve takes l's connections, from tagged devices of this tailnet only,
// for Accept. The tailnet's policy should say the same; this holds without
// it.
func (n *Node) serve(l net.Listener, lc *local.Client) {
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			peer, err := n.peer(ctx, lc, c.RemoteAddr().String())
			if err != nil {
				n.c.Logf("refused a connection from %s: %v", c.RemoteAddr(), err)
				c.Close()
				return
			}
			select {
			case n.conns <- incoming{c, peer}:
			case <-ctx.Done(): // the sandbox isn't taking connections
				c.Close()
			case <-n.done:
				c.Close()
			}
		}()
	}
}

// peer is the name of the sandbox at addr, or an error if it isn't one.
func (n *Node) peer(ctx context.Context, lc *local.Client, addr string) (string, error) {
	ap, err := netip.ParseAddrPort(addr)
	if err != nil {
		return "", err
	}
	sandboxes, err := n.sandboxes(ctx, lc)
	if err != nil {
		return "", err
	}
	for name, p := range sandboxes {
		if slices.Contains(p.TailscaleIPs, ap.Addr().Unmap()) {
			return name, nil
		}
	}
	return "", errors.New("not a sandbox")
}

// sandboxes are the tailnet's other devices with the tag, by the first
// label of their names. A device shared from another tailnet, which has
// that one's domain, isn't one.
func (n *Node) sandboxes(ctx context.Context, lc *local.Client) (map[string]*ipnstate.PeerStatus, error) {
	st, err := lc.Status(ctx)
	if err != nil {
		return nil, err
	}
	if st.BackendState != ipn.Running.String() || st.CurrentTailnet == nil || st.Self == nil || !n.tagged(st.Self) {
		return nil, fmt.Errorf("this sandbox isn't in the tailnet (state %s)", st.BackendState)
	}
	m := map[string]*ipnstate.PeerStatus{}
	for _, p := range st.Peer {
		name, domain, _ := strings.Cut(strings.TrimSuffix(p.DNSName, "."), ".")
		if name != "" && domain == strings.TrimSuffix(st.CurrentTailnet.MagicDNSSuffix, ".") && !p.ShareeNode && n.tagged(p) && len(p.TailscaleIPs) > 0 {
			m[name] = p
		}
	}
	return m, nil
}

// Dial connects to another sandbox's SSH server, by its device's name.
func (n *Node) Dial(ctx context.Context, name string) (net.Conn, error) {
	n.mu.Lock()
	srv, lc := n.srv, n.lc
	n.mu.Unlock()
	if srv == nil {
		return nil, errors.New("this sandbox isn't in the tailnet")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	sandboxes, err := n.sandboxes(ctx, lc)
	if err != nil {
		return nil, err
	}
	p, ok := sandboxes[name]
	if !ok {
		var names []string
		for s, p := range sandboxes {
			if !p.Online {
				s += " (offline)"
			}
			names = append(names, s)
		}
		slices.Sort(names)
		if len(names) == 0 {
			return nil, errors.New("the tailnet has no other sandbox")
		}
		return nil, fmt.Errorf("no sandbox %q in the tailnet; there are: %s", name, strings.Join(names, ", "))
	}
	c, err := srv.Dial(ctx, "tcp", netip.AddrPortFrom(p.TailscaleIPs[0], sshPort).String())
	if err != nil && !p.Online {
		return nil, fmt.Errorf("%s is offline", name)
	}
	return c, err
}

// Accept waits for a connection from another sandbox to this one's SSH
// server, and returns it with that sandbox's name.
func (n *Node) Accept(ctx context.Context) (net.Conn, string, error) {
	select {
	case c := <-n.conns:
		return c.Conn, c.peer, nil
	case <-ctx.Done():
		return nil, "", ctx.Err()
	case <-n.done:
		return nil, "", net.ErrClosed
	}
}

// stop ends the running device, for another start.
func (n *Node) stop() {
	n.mu.Lock()
	srv := n.srv
	n.srv, n.lc = nil, nil
	n.mu.Unlock()
	if srv != nil {
		_ = srv.Close()
	}
}

// Close takes the device offline. Its identity stays in Dir.
func (n *Node) Close() error {
	n.mu.Lock()
	if !n.closed {
		n.closed = true
		close(n.done)
	}
	n.mu.Unlock()
	n.stop()
	return nil
}
