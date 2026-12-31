package jig

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/stevenpelley/msb-jig/allowlist"
	"github.com/stevenpelley/msb-jig/broker"
	"github.com/stevenpelley/msb-jig/broker/providers"
	"github.com/stevenpelley/msb-jig/egress"
)

// brokerSettings is what a broker needs, with a sandbox of ours or
// without one (brokerCmd).
type brokerSettings struct {
	name, state string
	broker      providers.Config
	egress      []allowlist.Entry
	proxy       bool // the broker's mode is proxy (brokermode.go)
	tailscale   bool // the sandbox has a device in the tailnet (tailscale.go)
}

// loadBrokerSettings are the settings of name's broker: the providers
// login recorded, and the allowlist.
func loadBrokerSettings(name, state string, proxy bool) brokerSettings {
	b := brokerSettings{name: name, state: state, proxy: proxy, broker: brokerConfig()}
	applyAgentLogin(state, &b.broker)
	b.broker.Proxy = proxy
	b.tailscale = loadBrokerMode(state) == modeSocket && tailscaleOn()
	var err error
	if b.egress, err = allowed(b.broker); err != nil {
		fail("%v", err)
	}
	return b
}

// startBroker serves the broker for c: in server mode on
// <state>/broker.sock, which the guest reaches through the vsock route;
// in proxy mode as the sandbox's outbound proxy on a loopback port
// (c.proxyAddr), with no socket; in socket mode the same proxy on
// <state>/broker.sock. It returns what it listens on, and a function that
// closes everything.
func startBroker(ctx context.Context, c *config, log *slog.Logger) (string, func(), error) {
	if c.socket {
		px, closeProxy, err := newProxy(ctx, c.brokerSettings, "", log)
		if err != nil {
			return "", nil, err
		}
		// The socket is the user's alone, and only this sandbox has a route
		// to it.
		px.NoPassword = true
		if c.tailnet != nil {
			px.Sandboxes = c.tailnet
		}
		sock := brokerSocket(c.state)
		l, err := broker.ListenUnix(sock)
		if err != nil {
			closeProxy()
			return "", nil, err
		}
		go func() { _ = px.Serve(l) }()
		log.Info("broker proxy ready", "addr", sock, "hosts", c.broker.Hosts())
		return sock, func() { l.Close(); os.Remove(sock); closeProxy() }, nil
	}
	if c.proxy {
		px, closeProxy, err := newProxy(ctx, c.brokerSettings, newProxyPassword(), log)
		if err != nil {
			return "", nil, err
		}
		pl, err := listenProxy(c.state)
		if err != nil {
			closeProxy()
			return "", nil, err
		}
		go func() { _ = px.Serve(pl) }()
		c.proxyAddr = pl.Addr().String()
		log.Info("broker proxy ready", "addr", c.proxyAddr, "hosts", c.broker.Hosts())
		return c.proxyAddr, func() { pl.Close(); closeProxy() }, nil
	}
	ps, err := buildProviders(ctx, c.brokerSettings, log)
	if err != nil {
		return "", nil, err
	}
	sock := brokerSocket(c.state)
	l, err := broker.ListenUnix(sock)
	if err != nil {
		return "", nil, err
	}
	srv, err := broker.ServeTLS(l, ps, c.state, c.name, log)
	if err != nil {
		l.Close()
		os.Remove(sock)
		return "", nil, err
	}
	return sock, func() { srv.Close(); os.Remove(sock) }, nil
}

// brokerSocket is server and socket mode's Unix socket.
func brokerSocket(state string) string { return filepath.Join(state, "broker.sock") }

// aloneSocket is the socket of a broker without a sandbox of ours
// (brokerCmd), in a folder of its own: a sandbox that mounts the folder
// still reaches the broker after it restarts and makes a new socket, and
// the state directory has the CA's key.
func aloneSocket(state string) string { return filepath.Join(state, "socket", "broker.sock") }

// newProxy is the CONNECT front end over b's providers and allowlist, not
// yet serving. Until closed it follows the allowlist's files, and records
// what it refuses in denials.jsonl.
func newProxy(ctx context.Context, b brokerSettings, password string, log *slog.Logger) (*broker.Proxy, func(), error) {
	ps, err := buildProviders(ctx, b, log)
	if err != nil {
		return nil, nil, err
	}
	// The CA constrained to the real hosts too; replaced when a
	// provider's host is new, and provision gives the guest the new one.
	ca, replaced, err := broker.LoadOrCreateCA(filepath.Join(b.state, "broker-ca"), b.name, b.broker.Hosts()...)
	if err != nil {
		return nil, nil, err
	}
	if replaced {
		log.Warn("a new broker CA, for the hosts the broker now serves: the sandbox must trust it (a sandbox of ours does, from this start's provisioning)", "hosts", b.broker.Hosts())
	}
	denied, closeLog, err := denialLog(b.state, b.name)
	if err != nil {
		return nil, nil, err
	}
	// The allowlist here too, though in proxy mode microsandbox checks its
	// own copy first (docs/broker-split.md).
	policy := egress.Policy{Brokered: b.broker.Hosts(), Allow: b.egress}
	px := broker.NewProxy(&broker.Server{Providers: ps}, ca, policy, password, log)
	px.Denied = denied
	ctx, stop := context.WithCancel(ctx)
	go followAllowlist(ctx, b, px.SetAllow, log)
	return px, func() { stop(); px.Close(); closeLog() }, nil
}

func buildProviders(ctx context.Context, b brokerSettings, log *slog.Logger) (map[string]http.Handler, error) {
	ps, err := providers.Build(ctx, b.broker, b.state, log)
	if err == nil && len(ps) == 0 {
		log.Warn("no broker provider configured (" + cli() + " login)")
	}
	return ps, err
}

// allowlistPoll is how often followAllowlist looks at the files.
var allowlistPoll = 2 * time.Second

// followAllowlist gives set the allowlist again when its files change (a
// layer file, the user's own made or removed), until ctx ends. A list that
// doesn't compile is logged, and the last good one stays.
func followAllowlist(ctx context.Context, b brokerSettings, set func([]allowlist.Entry), log *slog.Logger) {
	seen, now := "", b.egress
	tick := time.NewTicker(allowlistPoll)
	defer tick.Stop()
	for {
		// The first look always compiles: a file may have changed since b
		// was loaded.
		if s := allowlistStamp(); s != seen {
			seen = s
			es, err := allowed(b.broker)
			switch {
			case err != nil:
				log.Error("the allowlist changed but can't be used; keeping the last one", "err", err)
			case !slices.Equal(es, now):
				set(es)
				log.Info("the allowlist changed", "entries", len(es), "before", len(now))
				now = es
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// allowlistStamp changes when one of the allowlist's files does.
func allowlistStamp() string {
	s := "files:"
	for _, f := range allowlistFiles() {
		s += "\n" + f
		if fi, err := os.Stat(f); err == nil {
			s += fmt.Sprintf(" %d %d", fi.Size(), fi.ModTime().UnixNano())
		}
	}
	return s
}

// brokerCmd serves name's broker alone, in the foreground, for a sandbox
// that something else runs (docs/broker-split.md).
func brokerCmd(name, state string) {
	if _, err := os.Stat(brokerModeFile(state)); err == nil {
		fail("%[1]s is a sandbox of %[2]s's, whose broker runs with it (%[2]s start %[1]s): use another name", name, cli())
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := serveBroker(ctx, loadBrokerSettings(name, state, true), os.Stdout, slog.New(slog.NewJSONHandler(os.Stderr, nil))); err != nil {
		stop()
		fail("%v", err)
	}
}

// serveBroker serves b's proxy on its Unix socket until ctx ends, and says
// on out what the sandbox needs.
func serveBroker(ctx context.Context, b brokerSettings, out io.Writer, log *slog.Logger) error {
	if err := os.MkdirAll(b.state, 0o700); err != nil {
		return err
	}
	unlock, err := lockState(b.state)
	if err != nil {
		return err
	}
	defer unlock()
	px, closeProxy, err := newProxy(ctx, b, "", log)
	if err != nil {
		return err
	}
	defer closeProxy()
	// The socket is the user's alone, and the sandbox's that it's given to.
	px.NoPassword = true
	settings, err := guestConfig(config{brokerSettings: b}).JSON()
	if err != nil {
		return err
	}
	guestFile := filepath.Join(b.state, "guest.json")
	if err := os.WriteFile(guestFile, settings, 0o600); err != nil {
		return err
	}
	sock := aloneSocket(b.state)
	l, err := broker.ListenUnix(sock)
	if err != nil {
		return err
	}
	defer os.Remove(sock)
	fmt.Fprintf(out, `serving %[1]s's broker; Ctrl-C stops it
  socket:    %[2]s
             an HTTP CONNECT proxy, with no password: give it to this sandbox only.
             To mount it, mount its folder, so that it survives a restart of the broker;
             never the folder above, which has the CA's private key
  CA:        %[3]s
             for the sandbox to trust, for %[4]v
  settings:  %[5]s
             the environment and files its tools need (guest.Config); no secrets
  refusals:  %[6]s denied %[1]s
`, b.name, sock, broker.CAFile(b.state), b.broker.Hosts(), guestFile, cli())
	served := make(chan error, 1)
	go func() { served <- px.Serve(l) }()
	select {
	case <-ctx.Done():
		l.Close()
		<-served
		return nil
	case err := <-served:
		return err
	}
}
