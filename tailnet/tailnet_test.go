package tailnet

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tailscale.com/net/netns"
	"tailscale.com/tsnet"
	"tailscale.com/tstest/integration"
	"tailscale.com/tstest/integration/testcontrol"
	"tailscale.com/types/logger"
)

const testTag, testKey = "tag:sandbox", "tskey-auth-test"

// Real devices, with Tailscale's own test control server and relay on
// loopback: two sandboxes, and a device of the user's without the tag. The
// test server allows everything, so what is refused is refused here.
func TestSandboxesReachOnlyEachOther(t *testing.T) {
	netns.SetEnabled(false) // as Tailscale's own tests
	t.Cleanup(func() { netns.SetEnabled(true) })
	t.Setenv("TS_AUTHKEY", "the-user's-own")
	control := &testcontrol.Server{DERPMap: integration.RunDERPAndSTUN(t, logger.Discard, "127.0.0.1"), MagicDNSDomain: "tail.ts.net",
		RequireAuthKey: testKey, TagOwners: map[string][]string{}, AllNodesSameUser: true, AllOnline: true, Logf: logger.Discard}
	control.HTTPTestServer = httptest.NewServer(control)
	t.Cleanup(control.HTTPTestServer.Close)
	url := control.HTTPTestServer.URL
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()

	node := func(name string, tags ...string) *Node {
		n := New(Config{Dir: filepath.Join(t.TempDir(), "id"), Hostname: name, Tag: testTag, controlURL: url, askTags: tags, settle: time.Second})
		t.Cleanup(func() { n.Close() })
		return n
	}
	key := func(k string) func(context.Context) (string, error) {
		return func(context.Context) (string, error) { return k, nil }
	}
	a, b := node("a", testTag), node("b", testTag)
	for name, n := range map[string]*Node{"a": a, "b": b} {
		got, err := n.Join(ctx, key(testKey))
		if err != nil || !strings.HasPrefix(got, name+".tail.ts.net 100.") {
			t.Fatalf("%s: %q, %v", name, got, err)
		}
	}
	if _, err := node("c").Join(ctx, key(testKey)); err == nil || !strings.Contains(err.Error(), "isn't tagged") {
		t.Errorf("a device without the tag: %v", err)
	}
	if _, err := node("d", testTag).Join(ctx, key("wrong")); err == nil {
		t.Error("joined with a wrong key")
	}
	want := errors.New("no key")
	if _, err := node("e").Join(ctx, func(context.Context) (string, error) { return "", want }); !errors.Is(err, want) {
		t.Errorf("without a key: %v", err)
	}

	phone := &tsnet.Server{Dir: t.TempDir(), Hostname: "phone", AuthKey: testKey, ControlURL: url, Logf: logger.Discard, UserLogf: logger.Discard}
	defer phone.Close()
	st, err := phone.Up(ctx)
	if err != nil {
		t.Fatal(err)
	}
	pl, err := phone.Listen("tcp", ":22")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		if c, err := pl.Accept(); err == nil {
			t.Error("a sandbox reached the phone from", c.RemoteAddr())
		}
	}()

	// a to b, once a has heard of b.
	var c net.Conn
	for c == nil {
		if c, err = a.Dial(ctx, "b"); err != nil {
			if ctx.Err() != nil {
				t.Fatal(err)
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
	defer c.Close()
	in, peer, err := b.Accept(ctx)
	if err != nil || peer != "a" {
		t.Fatalf("from %q, %v", peer, err)
	}
	go func() { _, _ = io.WriteString(in, "hello"); in.Close() }()
	if got, err := io.ReadAll(c); err != nil || string(got) != "hello" {
		t.Errorf("%q, %v", got, err)
	}

	for _, name := range []string{"phone", "phone.tail.ts.net", "b.tail.ts.net", st.TailscaleIPs[0].String(), ""} {
		if _, err := a.Dial(ctx, name); err == nil || !strings.Contains(err.Error(), "there are: b") {
			t.Errorf("%q: %v", name, err)
		}
	}
	// The phone's connection is made, by the network, and dropped here.
	addr := net.JoinHostPort(strings.Fields(mustStatus(t, ctx, b))[0], "22")
	if pc, err := phone.Dial(ctx, "tcp", addr); err == nil {
		if n, err := io.Copy(io.Discard, pc); n > 0 {
			t.Errorf("the phone got %d bytes, %v", n, err)
		}
	}
	short, stop := context.WithTimeout(ctx, time.Second)
	defer stop()
	if _, peer, err := b.Accept(short); err == nil {
		t.Errorf("a connection from %s was handed over", peer)
	}
	if _, err := a.srv.Dial(ctx, "tcp", strings.TrimSuffix(addr, "22")+"8080"); err == nil {
		t.Error("another port is open")
	}
	b.Close()
	if _, _, err := b.Accept(ctx); !errors.Is(err, net.ErrClosed) {
		t.Errorf("Accept after Close: %v", err)
	}
}

func mustStatus(t *testing.T, ctx context.Context, n *Node) string {
	t.Helper()
	st, err := n.lc.StatusWithoutPeers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return st.Self.TailscaleIPs[0].String()
}
