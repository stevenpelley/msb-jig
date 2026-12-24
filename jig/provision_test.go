package jig

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stevenpelley/msb-jig/agent"
	"github.com/stevenpelley/msb-jig/broker"
)

// fakeGuest is a provisioned guest that records what's written and run.
type fakeGuest struct {
	files   map[string]string
	scripts []string
}

func (g *fakeGuest) Exists(context.Context, string) (bool, error)     { return true, nil }
func (g *fakeGuest) ReadFile(context.Context, string) (string, error) { return "", os.ErrNotExist }
func (g *fakeGuest) WriteFile(_ context.Context, p string, b []byte) error {
	g.files[p] = string(b)
	return nil
}
func (g *fakeGuest) RemoveAll(context.Context, string) error { return nil }
func (g *fakeGuest) Run(_ context.Context, s string) (string, int, error) {
	g.scripts = append(g.scripts, s)
	return "", 0, nil
}
func (g *fakeGuest) Job(context.Context, string) (int, error)  { return 0, nil }
func (g *fakeGuest) Stop(context.Context, time.Duration) error { return nil }
func (g *fakeGuest) Kill(context.Context) error                { return nil }
func (g *fakeGuest) Wait(context.Context) (string, error)      { return "", nil }
func (g *fakeGuest) Close() error                              { return nil }

// A later start gives the guest the broker's CA as it is now (replaced
// when a provider's host is new), installed before provision.sh's ca
// component rebuilds the trusted bundle.
func TestProvisionInstallsTheBrokerCA(t *testing.T) {
	defer func(t0 Track) { track = t0 }(track)
	track = Track{Name: testName, Agent: agent.KiroCLI{}}
	state := t.TempDir()
	ca, _, err := broker.LoadOrCreateCA(filepath.Join(state, "broker-ca"), "s", "github.com")
	if err != nil {
		t.Fatal(err)
	}
	g := &fakeGuest{files: map[string]string{}}
	if err := provision(context.Background(), g, config{brokerSettings: brokerSettings{name: "s", state: state, proxy: true}}, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	if g.files[guestCA] != string(ca.CertPEM()) {
		t.Errorf("%s isn't the broker's CA", guestCA)
	}
	if len(g.scripts) != 1 {
		t.Fatalf("%d scripts", len(g.scripts))
	}
	s := g.scripts[0]
	install, run := strings.Index(s, "install -m 0644 "+guestCA+" "+guestBrokerCA+"\n"), strings.Index(s, "/provision.sh\n")
	if install < 0 || run < 0 || install > run {
		t.Errorf("the CA isn't installed before provision.sh:\n%s", s)
	}
	if !strings.Contains(s, `PROVISION_COMPONENTS="ca apply"`) {
		t.Errorf("a later start doesn't run ca:\n%s", s)
	}
}

// Every start makes the user's /run/user/<uid>, which the guest has no
// systemd-logind to make, and /run loses at a restart. Kiro's command
// sandbox puts its proxy's socket there and fails without it.
func TestProvisionMakesTheRuntimeDir(t *testing.T) {
	defer func(t0 Track) { track = t0 }(track)
	track = Track{Name: testName, Agent: agent.KiroCLI{}}
	g := &fakeGuest{files: map[string]string{}}
	if err := provision(context.Background(), g, config{brokerSettings: brokerSettings{name: "s", state: t.TempDir(), proxy: true}}, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf(`install -d -m 0700 -o %s -g "$(id -gn %s)" /run/user/%d`+"\n", guestUser, guestUser, guestUID)
	if len(g.scripts) != 1 || !strings.Contains(g.scripts[0], want) {
		t.Errorf("a later start doesn't make /run/user/%d:\n%v", guestUID, g.scripts)
	}
}
