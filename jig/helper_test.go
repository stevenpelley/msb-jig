package jig

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stevenpelley/msb-jig/allowlist"
	"github.com/stevenpelley/msb-jig/broker/providers"
)

// helperGuest answers awaitHelper's looks: ready after some, or never.
type helperGuest struct {
	fakeGuest
	readyAfter int
	err        error
}

func (g *helperGuest) Run(_ context.Context, s string) (string, int, error) {
	if strings.Contains(s, helperLog) {
		return "Traceback: no veth\n", 0, nil
	}
	g.readyAfter--
	if g.readyAfter < 0 {
		return "", 0, g.err
	}
	return "", 1, g.err
}

func TestAwaitHelper(t *testing.T) {
	defer func(d time.Duration) { helperWait = d }(helperWait)
	helperWait = 500 * time.Millisecond
	if err := awaitHelper(t.Context(), &helperGuest{readyAfter: 1}); err != nil {
		t.Error(err)
	}
	if err := awaitHelper(t.Context(), &helperGuest{readyAfter: 1000}); err == nil || !strings.Contains(err.Error(), "no veth") {
		t.Errorf("never ready: %v, want the helper's log", err)
	}
	gone := errors.New("gone")
	if err := awaitHelper(t.Context(), &helperGuest{err: gone}); !errors.Is(err, gone) {
		t.Errorf("the guest is gone: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := awaitHelper(ctx, &helperGuest{readyAfter: 1000}); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
}

// In socket mode the supervisor's broker is the proxy on the sandbox's
// socket: no password and no port.
func TestStartBrokerSocketMode(t *testing.T) {
	// Not t.TempDir: a Unix socket's path is limited.
	state, err := os.MkdirTemp("/tmp", "jig-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(state)
	t.Setenv("JIG_STATE", state)
	t.Setenv("JIG_LAYERS", "")
	bc := providers.Config{Proxy: true}
	c := config{socket: true, brokerSettings: brokerSettings{name: "s", state: state, proxy: true, broker: bc,
		egress: []allowlist.Entry{{Pattern: "example.org", Port: 443}}}}
	listen, closeBroker, err := startBroker(t.Context(), &c, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	if listen != brokerSocket(state) || c.proxyAddr != "" {
		t.Errorf("listens on %q, proxy address %q", listen, c.proxyAddr)
	}
	if _, err := os.Stat(proxyPortFile(state)); err == nil {
		t.Error("it took a port")
	}
	conn, err := net.Dial("unix", listen)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprint(conn, "CONNECT refused.test:443 HTTP/1.1\r\nHost: refused.test:443\r\n\r\n")
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil || resp.StatusCode != http.StatusForbidden {
		t.Errorf("%v %v, want a 403 for the name and not a 407", resp, err)
	}
	closeBroker()
	if _, err := os.Stat(listen); err == nil {
		t.Error("the socket is left")
	}
	if b, _ := os.ReadFile(filepath.Join(state, "denials.jsonl")); !strings.Contains(string(b), "refused.test") {
		t.Errorf("denials: %s", b)
	}
}
