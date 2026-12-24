// Command socket-only checks, on the Mac, that a microsandbox sandbox can
// have the broker's socket as its only way out (docs/broker-split.md,
// "microsandbox on the same path"): a policy that denies everything, a
// vsock route to a Unix socket here, and a helper in the guest that gives
// clients ordinary HTTP and HTTPS over it.
//
//	go run ./checks/socket-only                  # microsandbox
//	go run ./checks/socket-only -engine docker   # the same on --network none
//
// It creates one throwaway sandbox, socket-only-check, and removes it. It
// uses no credentials and reads no settings. The broker is a small one,
// here, around the real policy and dialer (egress/).
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	_ "embed"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/stevenpelley/msb-jig/allowlist"
	"github.com/stevenpelley/msb-jig/broker"
	"github.com/stevenpelley/msb-jig/egress"
	"github.com/stevenpelley/msb-jig/sandbox"
)

const (
	name      = "socket-only-check"
	image     = "docker.io/library/python:3.13-alpine"
	vsockPort = 443
	allowed   = "pypi.org"
	notListed = "example.com"
)

//go:embed helper.py
var helperPy []byte

//go:embed probe.py
var probePy []byte

func main() {
	engine := flag.String("engine", "microsandbox", "microsandbox, or docker (a control)")
	quick := flag.Bool("quick", false, "skip the slow checks: throughput, streams, waiting on resolv.conf")
	flag.Parse()
	if err := check(*engine, *quick); err != nil {
		fmt.Fprintln(os.Stderr, "socket-only:", err)
		os.Exit(1)
	}
}

func check(engine string, quick bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	// Short: a Unix socket's path has a limit of about 104 bytes.
	dir, err := os.MkdirTemp("/tmp", "socket-only-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	b, err := startBroker(filepath.Join(dir, "broker.sock"))
	if err != nil {
		return err
	}
	// What the guest must not reach: a listener on this machine's loopback.
	local, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer local.Close()
	var reached atomic.Int32
	go func() {
		for {
			c, err := local.Accept()
			if err != nil {
				return
			}
			reached.Add(1)
			_, _ = io.WriteString(c, "reached the host\n")
			c.Close()
		}
	}()
	localPort := strconv.Itoa(local.Addr().(*net.TCPAddr).Port)

	var backend sandbox.Backend
	var hop string // how the helper reaches the socket
	switch engine {
	case "microsandbox":
		sandbox.FindRuntime()
		backend, hop = sandbox.Microsandbox{}, fmt.Sprintf("vsock:2:%d", vsockPort)
	case "docker":
		backend, hop = dockerBackend{}, "unix:/broker/broker.sock"
	default:
		return fmt.Errorf("engine %q", engine)
	}
	if ok, err := backend.Exists(ctx, name); err != nil {
		return err
	} else if ok {
		return fmt.Errorf("a sandbox named %s exists, from an earlier run perhaps: remove it first", name)
	}
	spec := sandbox.Spec{Name: name, Image: image, MemoryMiB: 1024, CPUs: 2, DiskGiB: 8,
		Egress:      nil, // no rules: deny everything
		VsockSocket: b.sock, VsockPort: vsockPort}
	defer func() {
		if err := backend.Remove(context.Background(), name); err != nil {
			fmt.Fprintf(os.Stderr, "removing %s: %v\n", name, err)
		}
	}()
	fmt.Printf("engine %s, image %s\n", engine, image)
	g, _, err := backend.Open(ctx, spec)
	if err != nil {
		return fmt.Errorf("creating the sandbox: %w", err)
	}
	defer func() {
		_ = g.Stop(context.Background(), 20*time.Second)
		g.Close()
	}()

	failed := 0
	report := func(ok bool, what, detail string) {
		s := "PASS"
		if !ok {
			s = "FAIL"
			failed++
		}
		fmt.Printf("%s  %-58s %s\n", s, what, detail)
	}
	probe := func(args string) (string, bool) {
		out, code, err := g.Run(ctx, "python3 /tmp/probe.py "+args)
		if err != nil {
			return err.Error(), false
		}
		return strings.TrimSpace(out), code == 0
	}
	yes := func(what, args string) { out, ok := probe(args); report(ok, what, out) }
	no := func(what, args string) { out, ok := probe(args); report(!ok, what, out) }

	// start writes the scripts and runs the helper, as the supervisor's
	// jobs would. It returns resolv.conf as the sandbox had it.
	start := func() (string, error) {
		had, _ := g.ReadFile(ctx, "/etc/resolv.conf")
		for p, body := range map[string][]byte{"/tmp/helper.py": helperPy, "/tmp/probe.py": probePy} {
			if err := g.WriteFile(ctx, p, body); err != nil {
				return "", err
			}
		}
		h := g
		go func() { _, _ = h.Job(ctx, "exec python3 /tmp/helper.py "+hop+" >/tmp/helper.log 2>&1") }()
		for range 40 {
			if out, _, _ := g.Run(ctx, "cat /tmp/helper.log"); strings.Contains(out, "helper ready") {
				return had, nil
			}
			time.Sleep(250 * time.Millisecond)
		}
		out, _, _ := g.Run(ctx, "cat /tmp/helper.log")
		return "", fmt.Errorf("the helper didn't start: %s", out)
	}
	resolvConf, err := start()
	if err != nil {
		return err
	}
	fmt.Printf("resolv.conf before the helper: %q\n", resolvConf)
	ours := func(what string) {
		s, err := g.ReadFile(ctx, "/etc/resolv.conf")
		report(err == nil && s == "nameserver 198.18.0.1\n", what, strings.TrimSpace(s))
	}

	fmt.Println("\n-- through the socket")
	yes("a name resolves to the helper", "resolve "+allowed)
	yes("HTTPS to an allowed host", "https "+allowed)
	no("HTTPS to a host that isn't listed", "https "+notListed)
	report(b.denied(notListed), "  and the broker is what refused it", "")

	fmt.Println("\n-- any other way (these must fail in the sandbox)")
	no("TCP to an address, port 443", "tcp 1.1.1.1 443")
	no("TCP to an address, port 22", "tcp 140.82.112.3 22")
	no("DNS to a public resolver", "dns 1.1.1.1 "+allowed)
	for _, f := range strings.Split(resolvConf, "\n") {
		if ns, ok := strings.CutPrefix(f, "nameserver "); ok && !strings.HasPrefix(ns, "198.18.") {
			ns = strings.TrimSpace(ns)
			no("DNS to the sandbox's original resolver, "+ns, "dns "+ns+" "+allowed)
			no("this machine's loopback, by that address", "tcp "+ns+" "+localPort)
		}
	}
	if engine == "microsandbox" {
		// The host alias. The helper's DNS hides it, so read /etc/hosts too.
		out, _, _ := g.Run(ctx, "grep microsandbox /etc/hosts; ip route")
		fmt.Printf("      hosts and routes: %q\n", out)
		if gw, _, _ := g.Run(ctx, "ip route | awk '/default/{print $3}'"); strings.TrimSpace(gw) != "" {
			no("this machine's loopback, by the gateway", "tcp "+strings.TrimSpace(gw)+" "+localPort)
		}
		if ip, _, _ := g.Run(ctx, "awk '/host.microsandbox.internal/{print $1; exit}' /etc/hosts"); strings.TrimSpace(ip) != "" {
			no("this machine's loopback, by the host alias", "tcp "+strings.TrimSpace(ip)+" "+localPort)
		}
	}
	report(reached.Load() == 0, "nothing reached this machine's loopback", fmt.Sprintf("%d connections", reached.Load()))

	if engine == "microsandbox" {
		fmt.Println("\n-- the editor's way in")
		banner, err := sshBanner(ctx)
		report(err == nil, "msb ssh serve --stdio answers", banner)
	}

	if !quick {
		fmt.Println("\n-- load")
		yes("1 GB down", "download 1000000000")
		yes("1 GB down, without the helper's relay", "raw 1000000000 "+hop)
		yes("200 MB up", "upload 200000000")
		yes("2,000 connections, one at a time", "many 2000 1")
		yes("2,000 connections, 100 at a time", "many 2000 100")
		yes("a stream, 100 ms ticks", "stream 100 0")
		yes("a stream after 45 s of silence", "stream 5 45")
	}
	ours("resolv.conf is still ours")

	fmt.Println("\n-- after a restart")
	if err := g.Stop(ctx, 30*time.Second); err != nil {
		return fmt.Errorf("stopping: %w", err)
	}
	if _, err := g.Wait(ctx); err != nil {
		return fmt.Errorf("waiting for the stop: %w", err)
	}
	again, _, err := backend.Open(ctx, spec)
	if err != nil {
		return fmt.Errorf("starting again: %w", err)
	}
	g.Close()
	g = again
	if resolvConf, err = start(); err != nil {
		return err
	}
	fmt.Printf("resolv.conf before the helper: %q\n", resolvConf)
	yes("HTTPS to an allowed host", "https "+allowed)
	no("TCP to an address, port 443", "tcp 1.1.1.1 443")
	ours("resolv.conf is ours")

	if failed > 0 {
		return fmt.Errorf("%d checks failed", failed)
	}
	fmt.Println("\nall passed")
	return nil
}

// sshBanner reads the greeting of msb's SSH server for the sandbox. It
// doesn't log in: that needs a key authorized for every sandbox.
func sshBanner(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "msb", "ssh", "serve", name, "--stdio")
	in, err := cmd.StdinPipe() // held open: the server ends with its input
	if err != nil {
		return "", err
	}
	defer in.Close()
	out, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	if err := cmd.Start(); err != nil {
		return "", err
	}
	defer func() { cancel(); _ = cmd.Wait() }()
	line, err := bufio.NewReader(out).ReadString('\n')
	if err == nil && !strings.HasPrefix(line, "SSH-2.0-") {
		err = errors.New("not an SSH greeting")
	}
	return strings.TrimSpace(line), err
}

// checkBroker is the broker's side: CONNECT on a Unix socket, the name
// from the SNI or Host, then egress's policy and dialer. speed.test is
// served here, so the load checks measure the path and not the internet.
type checkBroker struct {
	sock   string
	policy egress.Policy
	dialer egress.Dialer
	speed  string // where speed.test is

	mu      sync.Mutex
	refused map[string]bool
}

func (b *checkBroker) denied(host string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.refused[host]
}

func startBroker(sock string) (*checkBroker, error) {
	e, err := allowlist.ParseEntry(allowed)
	if err != nil {
		return nil, err
	}
	b := &checkBroker{sock: sock, policy: egress.Policy{Allow: []allowlist.Entry{e}}, refused: map[string]bool{}}
	sl, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	b.speed = sl.Addr().String()
	go func() { _ = http.Serve(sl, http.HandlerFunc(speedTest)) }()
	l, err := broker.ListenUnix(sock)
	if err != nil {
		return nil, err
	}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go b.handle(c)
		}
	}()
	return b, nil
}

func (b *checkBroker) handle(c net.Conn) {
	defer c.Close()
	br := bufio.NewReader(c)
	req, err := http.ReadRequest(br)
	if err != nil || req.Method != http.MethodConnect {
		return
	}
	_, p, _ := net.SplitHostPort(req.Host)
	port, _ := strconv.Atoi(p)
	if _, err := io.WriteString(c, "HTTP/1.1 200 OK\r\n\r\n"); err != nil {
		return
	}
	// The name, from the first bytes, which are kept to be sent on.
	var first bytes.Buffer
	tee := io.TeeReader(br, &first)
	host := ""
	if port == 443 {
		_ = tls.Server(helloConn{c, tee}, &tls.Config{GetConfigForClient: func(h *tls.ClientHelloInfo) (*tls.Config, error) {
			host = h.ServerName
			return nil, errors.New("only the name")
		}}).Handshake()
	} else if r, err := http.ReadRequest(bufio.NewReader(tee)); err == nil {
		host = r.Host
	}
	var up net.Conn
	if host == "speed.test" && port == 80 {
		up, err = net.Dial("tcp", b.speed)
	} else {
		d := b.policy.Decide(host, port)
		if d.Action != egress.Splice {
			b.mu.Lock()
			b.refused[host] = true
			b.mu.Unlock()
			return
		}
		up, err = b.dialer.Dial(context.Background(), d.Name, port)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "broker:", host, err)
		return
	}
	defer up.Close()
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(up, io.MultiReader(&first, br))
		_ = up.(*net.TCPConn).CloseWrite()
		close(done)
	}()
	_, _ = io.Copy(c, up)
	_ = c.(*net.UnixConn).CloseWrite()
	<-done
}

// helloConn lets a TLS server read a ClientHello and answer nothing.
type helloConn struct {
	net.Conn
	r io.Reader
}

func (h helloConn) Read(p []byte) (int, error)  { return h.r.Read(p) }
func (h helloConn) Write(p []byte) (int, error) { return len(p), nil }

func speedTest(w http.ResponseWriter, r *http.Request) {
	num := func(k string) int { n, _ := strconv.Atoi(r.URL.Query().Get(k)); return n }
	switch r.URL.Path {
	case "/zeros":
		buf := make([]byte, 256<<10)
		for n := num("n"); n > 0; n -= len(buf) {
			if _, err := w.Write(buf[:min(n, len(buf))]); err != nil {
				return
			}
		}
	case "/sink":
		n, _ := io.Copy(io.Discard, r.Body)
		fmt.Fprint(w, n)
	case "/ticks":
		_ = http.NewResponseController(w).Flush()
		time.Sleep(time.Duration(num("quiet")) * time.Second)
		for i := range num("n") {
			fmt.Fprintln(w, i)
			_ = http.NewResponseController(w).Flush()
			time.Sleep(100 * time.Millisecond)
		}
	}
}
