package jig

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stevenpelley/msb-jig/allowlist"
	"github.com/stevenpelley/msb-jig/broker"
	"github.com/stevenpelley/msb-jig/tailscale"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// withTailscale is a socket-mode track that offers Tailscale, with tokens in
// files under a temporary state directory.
func withTailscale(t *testing.T) {
	t.Helper()
	oldTrack, oldFiles, oldClient := track, tokenFiles, tailscaleClient
	t.Cleanup(func() { track, tokenFiles, tailscaleClient = oldTrack, oldFiles, oldClient })
	tokenFiles = true
	t.Setenv("JIG_STATE", t.TempDir())
	t.Setenv("JIG_LAYERS", "")
	track = testTrack().withDefaults()
	track.Providers = append(slices.Clone(track.Providers), Tailscale, TailscalePrune)
	track.Tailnet = func(c TailnetConfig) Tailnet { return &fakeTailnet{cfg: c} }
}

// fakeTailnet is a device whose Join asks for a key if needsKey, then
// answers name or err.
type fakeTailnet struct {
	broker.Sandboxes
	cfg      TailnetConfig
	needsKey bool
	name     string
	err      error
	key      string
}

func (f *fakeTailnet) Join(ctx context.Context, authKey func(context.Context) (string, error)) (string, error) {
	if f.needsKey {
		var err error
		if f.key, err = authKey(ctx); err != nil {
			return "", err
		}
	}
	return f.name, f.err
}
func (f *fakeTailnet) Close() error { return nil }

// A start says how the join went. A new device gets a key made with the
// login's secret; neither is in the guest.
func TestStartTailscale(t *testing.T) {
	withTailscale(t)
	KeychainStore(KeychainItem(tailscaleName), "x", "tskey-client-SECRET")
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"access_token":"TOKEN","key":"tskey-auth-once"}`)
	}))
	defer api.Close()
	tailscaleClient = func(secret string) tailscale.Client { return tailscale.Client{Secret: secret, BaseURL: api.URL} }
	c := config{brokerSettings: brokerSettings{name: "dev", state: t.TempDir()}, socket: true}
	for name, tc := range map[string]struct {
		tn     fakeTailnet
		noSSH  bool
		socket bool
		want   string
	}{
		"new":         {tn: fakeTailnet{needsKey: true, name: "dev-mac.x.ts.net 100.64.0.1"}, socket: true, want: "dev-mac.x.ts.net 100.64.0.1\n"},
		"known":       {tn: fakeTailnet{name: "dev-mac.x.ts.net 100.64.0.1"}, socket: true, want: "dev-mac.x.ts.net 100.64.0.1\n"},
		"fails":       {tn: fakeTailnet{err: errors.New("no answer")}, socket: true, want: "not in the tailnet: no answer\n"},
		"old sandbox": {tn: fakeTailnet{name: "x"}, noSSH: true, socket: true, want: "create it again"},
		"proxy mode":  {tn: fakeTailnet{name: "x"}, want: "JIG_BROKER_MODE=socket"},
	} {
		c.socket = tc.socket
		g := &sshGuest{fakeGuest: fakeGuest{files: map[string]string{}}, none: tc.noSSH}
		startTailscale(t.Context(), g, c, quiet, joinTailnet(t.Context(), &tc.tn, "dev", quiet))
		said, _ := os.ReadFile(tailscaleFile(c.state))
		if !strings.Contains(string(said), tc.want) {
			t.Errorf("%s: %q, want %q", name, said, tc.want)
		}
		if tc.tn.needsKey && tc.tn.key != "tskey-auth-once" {
			t.Errorf("%s: joined with %q", name, tc.tn.key)
		}
		for _, s := range append(slices.Collect(maps.Values(g.files)), g.scripts...) {
			if strings.Contains(s, "tskey-") || strings.Contains(s, "TOKEN") {
				t.Errorf("%s: a secret is in the guest", name)
			}
		}
	}
}

type sshGuest struct {
	fakeGuest
	none bool // no OpenSSH
}

func (g *sshGuest) Run(ctx context.Context, s string) (string, int, error) {
	if g.none && s == sshInScript {
		return "", 3, nil
	}
	return g.fakeGuest.Run(ctx, s)
}

// The device is tagged, named for the sandbox and the host, and keeps its
// identity out of what the sandbox sees.
func TestNewTailnet(t *testing.T) {
	withTailscale(t)
	state := filepath.Join(stateRoot(), "dev")
	cfg := newTailnet(config{brokerSettings: brokerSettings{name: "dev", state: state}}, quiet).(*fakeTailnet).cfg
	if cfg.Tag != "tag:sandbox" || !strings.HasPrefix(cfg.Hostname, "dev") || cfg.Dir != filepath.Join(state, "tailnet") {
		t.Errorf("%+v", cfg)
	}
}

// Logged in, a socket-mode sandbox's agent is told of the others. No sandbox
// gets any of Tailscale's hosts, whatever the user's list says.
func TestTailscaleSettings(t *testing.T) {
	withTailscale(t)
	settings := func(mode string) brokerSettings {
		state := filepath.Join(stateRoot(), "s-"+mode)
		if err := os.MkdirAll(state, 0o700); err != nil {
			t.Fatal(err)
		}
		writeBrokerMode(state, mode)
		return loadBrokerSettings("s", state, mode != modeServer)
	}
	allows := func(b brokerSettings, host string) bool {
		return slices.ContainsFunc(b.egress, func(e allowlist.Entry) bool { return e.Matches(host, 443) })
	}
	told := func(b brokerSettings) bool {
		f, _ := file(guestConfig(config{brokerSettings: b}), "~/.claude/CLAUDE.md")
		return strings.Contains(f.Content, "<name>.sandbox")
	}
	if b := settings(modeSocket); b.tailscale || allows(b, "controlplane.tailscale.com") || told(b) {
		t.Error("on without a login")
	}
	KeychainStore(KeychainItem(tailscaleName), "x", "tskey-client-kX-abc")
	b := settings(modeSocket)
	if !b.tailscale || allows(b, "controlplane.tailscale.com") || allows(b, "derp1.tailscale.com") {
		t.Errorf("on %v, or Tailscale's hosts are allowed", b.tailscale)
	}
	if err := os.WriteFile(userAllowlist(), []byte("hosts: [\"*.tailscale.com\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := allowed(b.broker); err == nil || !strings.Contains(err.Error(), "tailscale.com") {
		t.Errorf("a list with Tailscale's hosts: %v", err)
	}
	_ = os.Remove(userAllowlist())
	if !told(b) {
		t.Error("no instructions")
	}
	if b := settings(modeProxy); b.tailscale || allows(b, "controlplane.tailscale.com") || told(b) {
		t.Error("on in proxy mode")
	}
}

// Only a track that offers Tailscale has it in its image and its usage.
func TestTailscaleOffered(t *testing.T) {
	withTailscale(t)
	if !strings.HasSuffix(imageComponents(), " tailscale") || !strings.Contains(tailscaleUsage(), "prune --idle") {
		t.Errorf("offered: components %q, usage %q", imageComponents(), tailscaleUsage())
	}
	track.Providers, track.Tailnet = nil, nil
	if strings.Contains(imageComponents(), "tailscale") || tailscaleUsage() != "" {
		t.Errorf("not offered: components %q, usage %q", imageComponents(), tailscaleUsage())
	}
}

func TestTailscaleHostname(t *testing.T) {
	for _, tc := range [][3]string{
		{"dev", "Sams-MacBook.local", "dev-sams-macbook"},
		{"dev", "", "dev"},
		{"dev", "it's_me", "dev-it-s-me"},
		{"dev", strings.Repeat("a", 80), "dev-" + strings.Repeat("a", 59)},
	} {
		if got := tailscaleHostname(tc[0], tc[1]); got != tc[2] {
			t.Errorf("%q on %q: %q, want %q", tc[0], tc[1], got, tc[2])
		}
	}
}

func TestPruneArgs(t *testing.T) {
	for args, want := range map[string]time.Duration{"--idle 7d": 7 * 24 * time.Hour, "--idle=36h": 36 * time.Hour,
		"": 0, "--idle": 0, "--idle 0d": 0, "--idle -1h": 0, "--idle 7": 0, "--idle d": 0, "--idle=": 0, "7d": 0, "--idle 7d x": 0} {
		got, err := pruneArgs(strings.Fields(args))
		if got != want || (err == nil) != (want > 0) {
			t.Errorf("%q: %v, %v", args, got, err)
		}
	}
}

// pruneDevices deletes only idle sandboxes, only if told to, and keeps one
// that came back while it asked.
func TestPruneDevices(t *testing.T) {
	withTailscale(t)
	off, on := false, true
	device := func(id string, connected *bool, tags ...string) tailscale.Device {
		return tailscale.Device{ID: id, Name: id, Tags: tags, Connected: connected, LastSeen: "2026-01-01T00:00:00Z"}
	}
	devices := []tailscale.Device{device("old", &off, tailscale.Tag), device("back", &off, tailscale.Tag),
		device("busy", &on, tailscale.Tag), device("phone", &off), device("server", &off, "tag:server")}
	var deleted []string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v2/oauth/token":
			_, _ = io.WriteString(w, `{"access_token":"t"}`)
		case r.Method == http.MethodDelete:
			deleted = append(deleted, filepath.Base(r.URL.Path))
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"devices": devices})
		}
	}))
	defer s.Close()
	tailscaleClient = func(secret string) tailscale.Client {
		return tailscale.Client{Secret: secret, BaseURL: s.URL}
	}
	ctx, week := context.Background(), 7*24*time.Hour
	if err := pruneDevices(ctx, week, func(string) string { return "y" }); err == nil || !strings.Contains(err.Error(), "login tailscale-prune") {
		t.Errorf("without the login: %v", err)
	}
	KeychainStore(KeychainItem(tailscalePruneName), "x", "tskey-client-kX-abc")
	for _, no := range []string{"", "n"} {
		if err := pruneDevices(ctx, week, func(string) string { return no }); err != nil || len(deleted) > 0 {
			t.Errorf("answered %q: deleted %v, %v", no, deleted, err)
		}
	}
	err := pruneDevices(ctx, week, func(q string) string {
		if !strings.Contains(q, "delete 2 ") {
			t.Errorf("asked %q", q)
		}
		devices[1].Connected = &on
		return "y"
	})
	if err != nil || !slices.Equal(deleted, []string{"old"}) {
		t.Errorf("deleted %v, %v", deleted, err)
	}
}

func TestCheckScopes(t *testing.T) {
	for _, tc := range []struct {
		got []string
		ok  bool
	}{{nil, true}, {[]string{"auth_keys"}, true}, {[]string{"devices:core"}, false}, {[]string{"auth_keys", "all"}, false}} {
		if err := checkScopes(tc.got, "auth_keys"); (err == nil) != tc.ok {
			t.Errorf("%v: %v", tc.got, err)
		}
	}
}

// No mount shows a sandbox the state directory, which holds the tailnet
// devices' identities, and off macOS the tokens: not it, one above it or one
// in it, by any link; but a sandbox's exchange folder is meant to be.
func TestMountRefusesState(t *testing.T) {
	withTailscale(t)
	root := stateRoot()
	link, other := filepath.Join(t.TempDir(), "link"), t.TempDir()
	if err := errors.Join(os.Symlink(root, link), os.MkdirAll(filepath.Join(root, "dev", "share", "x"), 0o700), os.MkdirAll(tailnetDir(filepath.Join(root, "dev")), 0o700),
		os.MkdirAll(tokenDir(), 0o700), os.MkdirAll(filepath.Join(root, "repos"), 0o700), os.WriteFile(filepath.Join(root, "dev", "run.lock"), nil, 0o600)); err != nil {
		t.Fatal(err)
	}
	for _, files := range []bool{true, false} {
		tokenFiles = files
		for host, ok := range map[string]bool{root: false, filepath.Dir(root): false, link: false, "/": false, filepath.Join(root, "dev"): false,
			filepath.Join(link, "dev", "tailnet"): false, tokenDir(): false, other: true, filepath.Join(root, "repos"): true, filepath.Join(root, "dev", "share"): true, filepath.Join(root, "dev", "share", "x"): true} {
			if _, err := parseMount(host + ":/mnt/x:ro"); (err == nil) != ok {
				t.Errorf("%s: %v", host, err)
			}
		}
	}
	track.Providers, track.Tailnet = nil, nil
	if _, err := parseMount(root + ":/mnt/x:ro"); err != nil {
		t.Errorf("without Tailscale, and with a Keychain: %v", err)
	}
}
