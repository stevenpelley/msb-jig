package jig

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// The broker's mode, chosen when a sandbox is created
// (docs/transparent-broker.md):
//
//   - server (the default): the guest calls the broker by its own names
//     (gitlab.broker.internal, ...) over a vsock route, with git's
//     insteadOf, GH_HOST and the like pointing there;
//   - proxy: the broker is microsandbox's outbound proxy. The guest calls
//     gitlab.com, github.com and api.anthropic.com by their real names;
//     the broker terminates those (its CA is trusted for them alone) and
//     passes other connections on if the allowlist has their name. AWS too, at the AWS MCP
//     Server's own host, which the broker answers itself. No vsock route.
//   - socket (docs/broker-split.md; new, 2026-12-24): as proxy, but the
//     broker's Unix socket, over a vsock route, is the guest's only way out.
//     microsandbox denies everything else, and guest/helper.py carries the
//     guest's DNS, HTTP and HTTPS to the socket. The broker's allowlist is
//     the only one, so a change to it reaches a running sandbox.
//
// The track chooses it (Track.BrokerMode), and JIG_BROKER_MODE overrides
// it at create. microsandbox fixes a sandbox's network at create, so the
// mode is saved in <state>/broker-mode, like the mounts (<cli> rm and
// create again to change it).

const (
	modeServer = "server"
	modeProxy  = "proxy"
	modeSocket = "socket"
	// proxyPasswordEnv carries the proxy's password from the supervisor
	// to microsandbox (SecretSourceEnv): never into the guest.
	proxyPasswordEnv = "JIG_PROXY_PASSWORD"
)

func brokerModeFile(state string) string { return filepath.Join(state, "broker-mode") }

// proxyPortFile holds proxy mode's port, fixed at create: microsandbox
// keeps the proxy's address with the sandbox.
func proxyPortFile(state string) string { return filepath.Join(state, "proxy-port") }

// writeBrokerMode records the mode for a sandbox about to be created.
func writeBrokerMode(state, mode string) {
	if err := os.WriteFile(brokerModeFile(state), []byte(mode+"\n"), 0o600); err != nil {
		fail("%v", err)
	}
}

// loadBrokerMode is the sandbox's mode: server unless saved otherwise.
func loadBrokerMode(state string) string {
	b, err := os.ReadFile(brokerModeFile(state))
	if err != nil {
		return modeServer
	}
	if m := strings.TrimSpace(string(b)); validBrokerMode(m) {
		return m
	}
	return modeServer
}

func validBrokerMode(m string) bool { return m == modeServer || m == modeProxy || m == modeSocket }

// listenProxy listens on the sandbox's proxy port on loopback: the one
// saved, or a free one, saved for the next start.
func listenProxy(state string) (net.Listener, error) {
	if b, err := os.ReadFile(proxyPortFile(state)); err == nil {
		port, err := strconv.Atoi(strings.TrimSpace(string(b)))
		if err != nil {
			return nil, fmt.Errorf("%s: %v", proxyPortFile(state), err)
		}
		l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if err != nil {
			return nil, fmt.Errorf("the sandbox's proxy port, fixed when it was made: %w (free it, or %s rm and create it again)", err, cli())
		}
		return l, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	port := l.Addr().(*net.TCPAddr).Port
	if err := os.WriteFile(proxyPortFile(state), []byte(strconv.Itoa(port)+"\n"), 0o600); err != nil {
		l.Close()
		return nil, err
	}
	return l, nil
}

// newProxyPassword makes this run's password and puts it where
// microsandbox reads it.
func newProxyPassword() string {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		fail("%v", err)
	}
	pw := hex.EncodeToString(b)
	os.Setenv(proxyPasswordEnv, pw)
	return pw
}
