package jig

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stevenpelley/msb-jig/broker/providers"
)

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}
func (s *syncBuffer) String() string { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for range 200 {
		if ok() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("never: %s", what)
}

// A broker on its own: on its socket, without a password or a sandbox,
// following the allowlist's files and recording what it refuses.
func TestServeBroker(t *testing.T) {
	// Not t.TempDir: a Unix socket's path is limited, to 104 bytes on macOS.
	root, err := os.MkdirTemp("/tmp", "jig-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	t.Setenv("JIG_STATE", root)
	t.Setenv("JIG_LAYERS", "")
	defer func(d time.Duration) { allowlistPoll = d }(allowlistPoll)
	allowlistPoll = 10 * time.Millisecond

	bc := providers.Config{Proxy: true, Providers: []providers.Provider{providers.GitHub{User: "alice", TokenCmd: "true"}}}
	es, err := allowed(bc)
	if err != nil {
		t.Fatal(err)
	}
	b := brokerSettings{name: "alone", state: filepath.Join(root, "alone"), proxy: true, broker: bc, egress: es}
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	var out, logs syncBuffer
	done := make(chan error, 1)
	go func() { done <- serveBroker(ctx, b, &out, slog.New(slog.NewJSONHandler(&logs, nil))) }()
	sock := brokerSocket(b.state)
	eventually(t, "the socket", func() bool { fi, err := os.Stat(sock); return err == nil && fi.Mode().Perm() == 0o600 })

	connect := func(target string) (int, string) {
		t.Helper()
		c, err := net.Dial("unix", sock)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		_, _ = io.WriteString(c, "CONNECT "+target+" HTTP/1.1\r\nHost: "+target+"\r\n\r\n")
		resp, err := http.ReadResponse(bufio.NewReader(c), &http.Request{Method: http.MethodConnect})
		if err != nil {
			t.Fatal(err)
		}
		body := make([]byte, 200)
		n := 0
		if resp.StatusCode != http.StatusOK {
			n, _ = io.ReadFull(resp.Body, body)
		}
		return resp.StatusCode, string(body[:n])
	}
	for _, target := range []string{"github.com:443", "api.github.com:443", "proxy.golang.org:443"} {
		if code, _ := connect(target); code != http.StatusOK {
			t.Errorf("%s: %d", target, code)
		}
	}
	const host = "added.example.org:443"
	if code, _ := connect(host); code != http.StatusForbidden {
		t.Errorf("%s: %d before it's allowed", host, code)
	}
	denials, _ := os.ReadFile(filepath.Join(b.state, "denials.jsonl"))
	if !strings.Contains(string(denials), `"host":"added.example.org","port":443,"reason":"broker: `) {
		t.Errorf("denials: %s", denials)
	}

	// The user's file made, broken, and removed.
	is := func(code int) func() bool { return func() bool { c, _ := connect(host); return c == code } }
	write := func(s string) {
		t.Helper()
		if err := os.WriteFile(userAllowlist(), []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("hosts: [added.example.org]\n")
	eventually(t, "the added host allowed", is(http.StatusOK))
	write("hosts: [not a host!]\n")
	eventually(t, "the error logged", func() bool { return strings.Contains(logs.String(), "keeping the last one") })
	if !is(http.StatusOK)() {
		t.Error("a broken file dropped the last good list")
	}
	if err := os.Remove(userAllowlist()); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the host refused again", is(http.StatusForbidden))

	// One process per state directory.
	if err := serveBroker(ctx, b, io.Discard, slog.New(slog.DiscardHandler)); err == nil || !strings.Contains(err.Error(), "another process holds") {
		t.Errorf("a second broker: %v", err)
	}
	if _, err := os.Stat(sock); err != nil {
		t.Errorf("the second broker took the first's socket: %v", err)
	}
	if pidOf(b.state) != os.Getpid() {
		t.Error("no pid recorded: stop couldn't stop it")
	}

	for _, want := range []string{sock, "ca.pem", "guest.json", "github.com"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the output lacks %s:\n%s", want, out.String())
		}
	}
	if g, err := os.ReadFile(filepath.Join(b.state, "guest.json")); err != nil || !strings.Contains(string(g), `"GH_TOKEN": "placeholder"`) {
		t.Errorf("guest.json: %s %v", g, err)
	}

	stop()
	if err := <-done; err != nil {
		t.Errorf("stopping: %v", err)
	}
	if _, err := os.Stat(sock); !os.IsNotExist(err) {
		t.Errorf("the socket stayed: %v", err)
	}
	if pidOf(b.state) != 0 {
		t.Error("the pid stayed")
	}
}
