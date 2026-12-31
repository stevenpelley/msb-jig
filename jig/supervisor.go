package jig

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/stevenpelley/msb-jig/allowlist"
	"github.com/stevenpelley/msb-jig/broker/providers"
	"github.com/stevenpelley/msb-jig/guest"
	"github.com/stevenpelley/msb-jig/sandbox"
)

// The supervisor (started by <cli> start or create, as this executable
// with JIG_SUPERVISOR=<name>): one process per sandbox that serves
// the broker and owns the VM (docs/microsandbox.md, "Tying the broker's
// lifecycle to the sandbox's").
//
// It serves the broker (brokerhost.go) and holds the sandbox through the
// backend (Track.Backend; sandbox.Microsandbox, the SDK, attached: if the
// process dies, the VM stops with it), from the spec in spec.go, then
// provisions it (provision.go). In server mode the broker is on
// <state>/broker.sock, which the guest reaches through a vsock route and
// a socat bridge. In proxy mode (brokermode.go) it is microsandbox's
// outbound proxy, on a loopback port, instead: every connection the
// policy allows goes through it, and it terminates the providers' real
// hosts; the guest has no route or bridge. Other egress is microsandbox's
// policy, compiled from the allowlist. In socket mode that proxy is on
// <state>/broker.sock instead, microsandbox's policy denies everything, and a
// helper in the guest (helper.go) uses the route. Network rules, mounts, the vsock
// route and the proxy are set when the sandbox is created; rm and
// create again to change them.
//
// The providers come from <cli> login (settings.json and the
// Keychain; registry.go and login_<provider>.go); the JIG_* variables
// below override them.
//
// Environment:
//
//	JIG_STATE                 state directories (default ~/.<cli>, Track.Name)
//	JIG_IMAGE                 the OCI image (default: the one <cli> build made, else JIG_BASE_IMAGE)
//	JIG_BASE_IMAGE            what the base image builds on (default ubuntu:26.04; base uses apt)
//	JIG_MEMORY                MiB (default 4096)
//	JIG_CPUS                  vCPUs (default 4)
//	JIG_DISK                  root disk, GiB (default 32; sparse)
//	JIG_DOCKER_DISK           the ext4 disk for /var/lib/docker, GiB (default 64; sparse); 0: no Docker
//	JIG_LAYERS                more allowlist layer files (an org's), before the user's (<state root>/allowlist.yaml)
//	JIG_GITLAB_USER           the GitLab user the agent acts for; empty: no GitLab provider
//	JIG_GITLAB_URL            default https://gitlab.com
//	JIG_GITLAB_TOKEN_COMMAND  default: glab's own login, or the Keychain item <cli>-gitlab
//	JIG_GITHUB_USER           the GitHub user the agent acts for; empty: no GitHub provider
//	JIG_GITHUB_HOST           default github.com; the API is at api.<host>
//	JIG_GITHUB_TOKEN_COMMAND  default: gh's own login, or the Keychain item <cli>-github
//	JIG_CLAUDE_TOKEN_COMMAND  default: the Keychain item <cli>-claude, if it exists
//	JIG_AWS_PROFILES          AWS profiles for the AWS MCP proxy, the first the default, space-separated; empty: no AWS
//	JIG_AWS_MCP_COMMAND       default: the embedded aws-mcp-proxy wrapper under uv

const (
	guestUser  = "agent"
	brokerPort = 443 // the vsock port, and in server mode the guest's loopback port
	guestCA    = "/usr/local/share/ca-certificates/msb-jig-broker-src.crt"
	// guestBrokerCA is where provision.sh's broker component installs it.
	guestBrokerCA = "/usr/local/share/ca-certificates/msb-jig-broker.crt"
	provisioned   = "/var/lib/msb-jig/provisioned"
	// provisionDir is where the supervisor writes provision/, every start.
	provisionDir = "/root/provision"
	// dockerDir is on its own ext4 disk: the root is overlayfs, and Docker's
	// overlay snapshots can't sit on overlayfs ("invalid argument").
	dockerDir = "/var/lib/docker"
)

// config is a sandbox: its broker, and its VM.
type config struct {
	brokerSettings
	image     string
	memory    uint32
	cpus      uint8
	diskGiB   uint32   // the root disk
	dockerGiB uint32   // 0: no Docker
	mounts    []Mount  // host folders (mounts.go)
	cas       []string // extra CA certificates, PEM (ca.go)
	proxyAddr string   // in proxy mode, where the broker's proxy listens
	// socket: the broker's mode is socket. proxy is set too: the providers
	// and the guest's settings are the same.
	socket bool
	// tailnet is the sandbox's device, if it has one (tailscale.go).
	tailnet Tailnet
}

func loadConfig(name, state string) config {
	mode := loadBrokerMode(state)
	c := config{brokerSettings: loadBrokerSettings(name, state, mode != modeServer), socket: mode == modeSocket}
	c.image, _ = sandboxImage()
	mem, err := strconv.ParseUint(env("JIG_MEMORY", "4096"), 10, 32)
	if err != nil {
		fail("JIG_MEMORY: %v", err)
	}
	cpus, err := strconv.ParseUint(env("JIG_CPUS", "4"), 10, 8)
	if err != nil {
		fail("JIG_CPUS: %v", err)
	}
	c.memory, c.cpus = uint32(mem), uint8(cpus)
	disk, err := strconv.ParseUint(env("JIG_DISK", "32"), 10, 16)
	if err != nil || disk < 8 {
		fail("JIG_DISK: want GiB, at least 8")
	}
	docker, err := strconv.ParseUint(env("JIG_DOCKER_DISK", "64"), 10, 16)
	if err != nil {
		fail("JIG_DOCKER_DISK: %v", err)
	}
	c.diskGiB, c.dockerGiB = uint32(disk), uint32(docker)
	c.cas = extraCAs()
	if c.mounts, err = loadMounts(state); err != nil {
		fail("%v", err)
	}
	return c
}

// userAllowlist is the user's own allowlist layer: hosts to add to the
// base (allowlist/lists/base.yaml), in the layer format.
func userAllowlist() string { return filepath.Join(stateRoot(), "allowlist.yaml") }

// allowlistFiles are the layer files: JIG_LAYERS's, then the user's if
// there is one.
func allowlistFiles() []string {
	files := strings.Fields(env("JIG_LAYERS", ""))
	if _, err := os.Stat(userAllowlist()); err == nil {
		files = append(files, userAllowlist())
	}
	return files
}

// allowed compiles the allowlist: the base, the JIG_LAYERS files, then the
// user's own layer if there is one. The hosts of the providers the broker
// serves are left out. In proxy mode they stay, and the providers' real
// hosts are added on 443: microsandbox must allow them for their
// connections to reach the broker, which decides (in socket mode it has no
// list, and the broker's policy puts these hosts first anyway). Only the SelfServed
// providers' go (AWS's): the agent reaches them through the broker alone.
func allowed(b providers.Config) ([]allowlist.Entry, error) {
	layers, err := allowlist.Layers(track.Allowlist, allowlistFiles()...)
	if err != nil {
		return nil, err
	}
	if !b.Proxy {
		return allowlist.Compile(layers, b.Brokered()...)
	}
	es, err := allowlist.Compile(layers, b.SelfServed()...)
	if err != nil {
		return nil, err
	}
	for _, h := range b.Hosts() {
		e := allowlist.Entry{Pattern: h, Port: 443, Layer: "broker", Group: "proxy"}
		if !slices.ContainsFunc(es, func(o allowlist.Entry) bool { return o.String() == e.String() }) {
			es = append(es, e)
		}
	}
	return es, nil
}

func run(name, state string) {
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	c := loadConfig(name, state)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := os.MkdirAll(state, 0o700); err != nil {
		fail("%v", err)
	}
	unlock, err := lockState(state)
	if err != nil {
		fail("%v", err)
	}
	defer unlock()
	defer os.Remove(filepath.Join(state, "ready"))

	// The device joins while the sandbox starts: it's all on this side.
	var joined <-chan string
	if c.tailscale {
		c.tailnet = newTailnet(c, log)
		defer c.tailnet.Close()
		joined = joinTailnet(ctx, c.tailnet, name, log)
	}

	// The broker first: the guest's route needs the socket to exist, and
	// the proxy's address goes in the sandbox's spec.
	listen, closeBroker, err := startBroker(ctx, &c, log)
	if err != nil {
		fail("%v", err)
	}
	defer closeBroker()

	// Denials from this run start here (denials.go).
	var logStart int64
	if fi, err := os.Stat(runtimeLog(name)); err == nil {
		logStart = fi.Size()
	}
	t0 := time.Now()
	sb, created, err := openSandbox(ctx, track.Backend, c, log)
	if err != nil {
		fail("sandbox: %v", err)
	}
	defer sb.Close()
	log.Info("sandbox running", "name", name, "created", created, "seconds", secondsSince(t0))

	stopped := make(chan struct{})
	go func() {
		res, err := sb.Wait(context.Background())
		log.Info("sandbox stopped", "result", res, "err", err)
		close(stopped)
	}()
	var jobsDone sync.WaitGroup
	if c.socket {
		// Before provisioning, which may download.
		if err := sb.WriteFile(ctx, helperFile, guest.Helper); err != nil {
			_ = sb.Stop(context.Background(), 30*time.Second)
			fail("the helper: %v", err)
		}
		jobsDone.Add(1)
		go func() { defer jobsDone.Done(); keep(ctx, sb, log, stopped, "helper", helperJob(c.tailnet != nil)) }()
		if err := awaitHelper(ctx, sb); err != nil {
			_ = sb.Stop(context.Background(), 30*time.Second)
			fail("%v", err)
		}
	}

	t0 = time.Now()
	if err := provision(ctx, sb, c, log); err != nil {
		_ = sb.Stop(context.Background(), 30*time.Second)
		fail("provision: %v", err)
	}
	log.Info("provisioned", "seconds", secondsSince(t0))
	// Server mode's bridge to the broker, and dockerd: root exec jobs,
	// restarted if they end (there's no systemd; the guest's init is
	// microsandbox's). Proxy mode needs no bridge: microsandbox sends
	// the guest's connections to the broker. Socket mode has the helper.
	jobs := map[string]string{}
	if !c.proxy {
		jobs["bridge"] = hostsLine(c) + fmt.Sprintf(
			"\nexec socat TCP-LISTEN:%d,bind=127.0.0.1,fork,reuseaddr VSOCK-CONNECT:2:%d", brokerPort, brokerPort)
	}
	if c.dockerGiB > 0 {
		// A sandbox provisioned before Docker was added has no dockerd.
		jobs["dockerd"] = "command -v dockerd >/dev/null || exec sleep infinity\n" +
			"rm -f /var/run/docker.pid; exec dockerd >>/var/log/dockerd.log 2>&1"
	}
	if guestSSHD() {
		// The editor's sshd (jig/sshd.go): set up before it starts.
		if err := sshdSetup(ctx, sb, name, state); err != nil {
			log.Warn("the editor's sshd isn't set up; the editor can't connect", "err", err)
		}
		jobs["sshd"] = sshdJob
	}
	if !c.socket {
		// In socket mode the broker sees, and records, every name.
		jobsDone.Add(1)
		go func() { defer jobsDone.Done(); followDenials(ctx, name, state, logStart, log, stopped) }()
	}
	for name, cmd := range jobs {
		jobsDone.Add(1)
		go func() { defer jobsDone.Done(); keep(ctx, sb, log, stopped, name, cmd) }()
	}
	if tailscaleOn() {
		// Before ready, for start to say how it went.
		startTailscale(ctx, sb, c, log, joined)
	}
	_ = os.WriteFile(filepath.Join(state, "ready"), nil, 0o600)
	log.Info("ready", "name", name, "broker", listen)

	select {
	case <-stopped:
		log.Info("the sandbox stopped on its own; closing the broker")
	case <-ctx.Done():
		log.Info("stopping the sandbox")
		sctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		if err := sb.Stop(sctx, 30*time.Second); err != nil {
			log.Warn("stop failed; killing", "err", err)
			_ = sb.Kill(context.Background())
		}
		cancel()
		<-stopped
	}
	jobsDone.Wait()
	log.Info("down")
}

// lockState takes the state directory for this process, the one that
// serves its broker, until unlock, and records its pid (pidOf).
func lockState(state string) (unlock func(), err error) {
	lock, err := os.OpenFile(filepath.Join(state, "run.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lock.Close()
		return nil, fmt.Errorf("another process holds %s: the sandbox's supervisor, or a broker", lock.Name())
	}
	pidFile := filepath.Join(state, "run.pid")
	_ = os.WriteFile(pidFile, []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600)
	return func() { os.Remove(pidFile); lock.Close() }, nil
}

// keep runs cmd as a root job, so the agent user can't replace it, and
// restarts it until the sandbox stops or ctx ends.
func keep(ctx context.Context, sb sandbox.Guest, log *slog.Logger, stopped <-chan struct{}, name, cmd string) {
	for {
		code, err := sb.Job(ctx, cmd)
		err = errors.Join(err, fmt.Errorf("exit %d", code))
		select {
		case <-ctx.Done():
			return
		case <-stopped:
			return
		case <-time.After(2 * time.Second):
			log.Warn("job ended; restarting", "job", name, "err", err)
		}
	}
}

// secondsSince is the time since t, in seconds to a tenth, for the log.
func secondsSince(t time.Time) float64 {
	return float64(time.Since(t).Round(100*time.Millisecond)) / float64(time.Second)
}
