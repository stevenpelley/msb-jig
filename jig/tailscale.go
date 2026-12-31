package jig

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/stevenpelley/msb-jig/broker"
	"github.com/stevenpelley/msb-jig/guest"
	"github.com/stevenpelley/msb-jig/sandbox"
	"github.com/stevenpelley/msb-jig/tailscale"
)

// Tailscale (docs/tailscale.md): sandboxes on the user's machines SSH to
// each other over the user's tailnet. The sandbox has no part of Tailscale
// and can't reach its servers (allowlist.Never), so it can't be put in
// another tailnet. Its device runs here, in its supervisor (Tailnet): the
// broker connects the guest to the other sandboxes' port 22, and hands the
// guest the connections that come in for its own (broker/sandboxes.go).
//
// After `login tailscale`, every start of a socket-mode sandbox runs its
// device, and joins it with a one-use auth key if it's new or was pruned.
// Socket mode only: in the others the guest has no way to ask the broker.

// Tailnet is a sandbox's device in the user's tailnet, on the host
// (msb-jig/tailnet's Node). Its connections are to and from other sandboxes'
// SSH only.
type Tailnet interface {
	broker.Sandboxes
	// Join brings the device into the tailnet and returns its name and
	// address. It calls authKey only if the device needs one. Dial and
	// Accept work from when the device is in, which may be after Join gave
	// up waiting.
	Join(ctx context.Context, authKey func(context.Context) (string, error)) (string, error)
	Close() error
}

// TailnetConfig is what a Tailnet is made for.
type TailnetConfig struct {
	Dir      string // for the device's identity: the sandbox never sees it
	Hostname string // the device's name
	Tag      string // the device's tag, and its peers'
	Logf     func(format string, args ...any)
}

const (
	// sshInConfig is the config of the sshd for the other sandboxes.
	sshInConfig = "/etc/ssh/msb-jig-sandboxes.conf"
	// sshConnect is the helper again, where any user can run it, as ssh's
	// ProxyCommand.
	sshConnect = "/usr/local/libexec/msb-jig-connect"
)

//go:embed 75-tailscale.sh
var tailscaleComponent string

// tailscaleWait is how long a start waits for the device to be in the
// tailnet.
var tailscaleWait = 45 * time.Second

// offersTailscale is whether the track has the Tailscale login.
func offersTailscale() bool {
	_, ok := providerNamed(allProviders(), tailscaleName)
	return ok && track.Tailnet != nil
}

// tailscaleOn is whether sandboxes join the tailnet: offered, and logged in.
func tailscaleOn() bool {
	_, ok := cliProviderNamed(tailscaleName)
	return ok && track.Tailnet != nil && KeychainHas(KeychainItem(tailscaleName))
}

// tailscaleGuest is the agent's instructions for the tailnet.
func tailscaleGuest() guest.Config {
	return guest.Config{Instructions: []string{guest.Instructions("tailscale", nil)}}
}

// tailscaleFile says how the last start's join went, for the command that
// started the sandbox to show.
func tailscaleFile(state string) string { return filepath.Join(state, "tailscale") }

// tailnetDir has the device's identity. It stays when the sandbox is
// removed: the next one of its name is the same device.
func tailnetDir(state string) string { return filepath.Join(state, "tailnet") }

// newTailnet makes the sandbox's device, not yet in the tailnet.
func newTailnet(c config, log *slog.Logger) Tailnet {
	host, _ := os.Hostname()
	return track.Tailnet(TailnetConfig{Dir: tailnetDir(c.state), Hostname: tailscaleHostname(c.name, host), Tag: tailscale.Tag,
		Logf: func(format string, args ...any) {
			log.Debug("tailnet", "msg", strings.TrimSpace(fmt.Sprintf(format, args...)))
		}})
}

// startTailscale joins the sandbox's device to the tailnet, sets up SSH in
// the guest, and records the outcome. A failure doesn't stop the sandbox,
// which works without it. joined is joinTailnet's, started earlier.
func startTailscale(ctx context.Context, sb sandbox.Guest, c config, log *slog.Logger, joined <-chan string) {
	say := func(msg string) {
		if err := os.WriteFile(tailscaleFile(c.state), []byte(msg+"\n"), 0o600); err != nil {
			log.Warn("tailscale", "err", err)
		}
	}
	if !c.socket {
		say("not in the tailnet: that needs a sandbox made with JIG_BROKER_MODE=" + modeSocket)
		return
	}
	if err := sshInSetup(ctx, sb); err != nil {
		log.Warn("SSH between sandboxes isn't set up", "err", err)
		say("no SSH to or from other sandboxes: " + err.Error())
		return
	}
	select {
	case msg := <-joined:
		say(msg)
	case <-ctx.Done():
	}
}

// joinTailnet joins tn in the background, while the sandbox starts, and
// sends what came of it: the device's name and address, or why it isn't in.
func joinTailnet(ctx context.Context, tn Tailnet, name string, log *slog.Logger) <-chan string {
	joined := make(chan string, 1)
	go func() {
		ctx, cancel := context.WithTimeout(ctx, tailscaleWait)
		defer cancel()
		got, err := tn.Join(ctx, func(ctx context.Context) (string, error) {
			log.Info("joining the tailnet as a new device")
			return makeAuthKey(ctx, "sandbox "+name)
		})
		if err != nil {
			log.Warn("the sandbox isn't in the tailnet", "err", err)
			joined <- "not in the tailnet: " + err.Error()
			return
		}
		log.Info("in the tailnet", "name", got)
		joined <- got
	}()
	return joined
}

// makeAuthKey makes a one-use key with the stored secret.
func makeAuthKey(ctx context.Context, description string) (string, error) {
	secret, err := keychainRead(KeychainItem(tailscaleName))
	if err != nil {
		return "", fmt.Errorf("reading the OAuth client secret from %s: %w", keychainName(), err)
	}
	cl := tailscaleClient(secret)
	t, err := cl.Token(ctx)
	if err != nil {
		return "", err
	}
	return cl.CreateAuthKey(ctx, t, description)
}

// sshInScript sets up the guest's side, every start: an sshd for the
// connections the helper gets from the broker, and ssh's settings for
// <name>.sandbox. It exits 3 if the guest has no OpenSSH.
//
// Neither end checks a key. The hosts already know both: the broker takes
// connections only from the tailnet's devices tagged as sandboxes, and
// connects a name only to the device that has it, over WireGuard. So this
// sshd, which no socket reaches but that one, takes any key for the agent's
// user, and ssh takes any host key.
var sshInScript = fmt.Sprintf(`set -eu
{ command -v ssh && [ -x /usr/sbin/sshd ]; } >/dev/null || exit 3
install -d -m 0755 /etc/ssh/ssh_config.d /run/sshd /usr/local/libexec
chmod 0755 %[1]s
key=/etc/ssh/msb-jig-sandboxes_host_key
[ -s $key ] || ssh-keygen -q -t ed25519 -N '' -C '' -f $key
printf '#!/bin/sh\necho "$1 $2"\n' >/usr/local/libexec/msb-jig-any-key
chmod 0755 /usr/local/libexec/msb-jig-any-key
cat >%[2]s.new <<EOF
# Written by msb-jig's supervisor (jig/tailscale.go).
HostKey $key
PidFile none
AllowUsers %[3]s
PermitRootLogin no
AuthenticationMethods publickey
AuthorizedKeysFile none
AuthorizedKeysCommand /usr/local/libexec/msb-jig-any-key %%t %%k
AuthorizedKeysCommandUser nobody
PasswordAuthentication no
KbdInteractiveAuthentication no
UsePAM yes
PrintMotd no
AllowAgentForwarding no
X11Forwarding no
PermitTunnel no
AllowStreamLocalForwarding no
AllowTcpForwarding local
PermitUserEnvironment no
PermitUserRC no
ClientAliveInterval 60
AcceptEnv LANG LC_*
Subsystem sftp internal-sftp
EOF
cat >/etc/ssh/ssh_config.d/50-msb-jig.conf <<'EOF'
# Written by msb-jig's supervisor (jig/tailscale.go).
Host *%[4]s
  User %[3]s
  ProxyCommand python3 %[1]s vsock:2:%[5]d connect %%h %%p
  IdentityFile ~/.ssh/msb-jig-sandbox
  IdentitiesOnly yes
  StrictHostKeyChecking no
  UserKnownHostsFile /dev/null
  LogLevel ERROR
  ServerAliveInterval 60
EOF
home=$(getent passwd %[3]s | cut -d: -f6)
install -d -m 0700 -o %[3]s -g %[3]s "$home/.ssh"
own=$home/.ssh/msb-jig-sandbox
[ -s "$own" ] || ssh-keygen -q -t ed25519 -N '' -C '' -f "$own"
chown %[3]s:%[3]s "$own" "$own.pub"
/usr/sbin/sshd -t -f %[2]s.new
mv %[2]s.new %[2]s
`, sshConnect, sshInConfig, guestUser, broker.SandboxDomain, brokerPort)

func sshInSetup(ctx context.Context, sb sandbox.Guest) error {
	if _, _, err := sb.Run(ctx, "install -d -m 0755 "+filepath.Dir(sshConnect)); err != nil {
		return err
	}
	if err := sb.WriteFile(ctx, sshConnect, guest.Helper); err != nil {
		return err
	}
	out, code, err := sb.Run(ctx, sshInScript)
	switch {
	case err != nil:
		return err
	case code == 3:
		return errors.New("the sandbox was made without OpenSSH; " + cli() + " rm and create it again")
	case code != 0:
		return fmt.Errorf("setting up sshd (exit %d): %s", code, strings.TrimSpace(out))
	}
	return nil
}

// tailscaleHostname is the device's name: the sandbox's and the host's, as
// sandboxes on two hosts may share a name. A DNS label.
func tailscaleHostname(name, host string) string {
	host, _, _ = strings.Cut(strings.ToLower(host), ".")
	host = strings.Trim(regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(host, "-"), "-")
	if host != "" {
		name += "-" + host
	}
	return strings.TrimRight(name[:min(len(name), 63)], "-")
}

// --- tailscale prune ---

// tailscaleCmd runs `tailscale prune --idle <time>`.
func tailscaleCmd(args []string) {
	if len(args) == 0 || args[0] != "prune" {
		usage()
	}
	idle, err := pruneArgs(args[1:])
	if err != nil {
		fail("tailscale prune: %v", err)
	}
	if err := pruneDevices(context.Background(), idle, Ask); err != nil {
		fail("tailscale prune: %v", err)
	}
}

// pruneArgs reads --idle <time>, which has no default.
func pruneArgs(args []string) (time.Duration, error) {
	const want = "want --idle <time>, such as --idle 7d: sandboxes offline for longer are deleted"
	v := ""
	switch {
	case len(args) == 2 && (args[0] == "--idle" || args[0] == "-idle"):
		v = args[1]
	case len(args) == 1 && strings.HasPrefix(args[0], "--idle="):
		v = strings.TrimPrefix(args[0], "--idle=")
	default:
		return 0, errors.New(want)
	}
	d, err := parseIdle(v)
	if err != nil {
		return 0, fmt.Errorf("--idle %s: %w", v, err)
	}
	return d, nil
}

// parseIdle reads whole days (7d) or what time.ParseDuration does (36h).
func parseIdle(v string) (time.Duration, error) {
	var d time.Duration
	if n, ok := strings.CutSuffix(v, "d"); ok {
		days, err := strconv.ParseUint(n, 10, 16)
		if err != nil {
			return 0, errors.New("want days (7d) or hours (36h)")
		}
		d = time.Duration(days) * 24 * time.Hour
	} else {
		var err error
		if d, err = time.ParseDuration(v); err != nil {
			return 0, errors.New("want days (7d) or hours (36h)")
		}
	}
	if d <= 0 {
		return 0, errors.New("want more than 0")
	}
	return d, nil
}

// pruneDevices lists the sandboxes' devices offline for longer than idle,
// those of every host, and deletes them if the user says so.
func pruneDevices(ctx context.Context, idle time.Duration, ask func(string) string) error {
	item := KeychainItem(tailscalePruneName)
	if !KeychainHas(item) {
		return fmt.Errorf("not logged in: %s login %s", cli(), tailscalePruneName)
	}
	secret, err := keychainRead(item)
	if err != nil {
		return fmt.Errorf("reading the OAuth client secret from %s: %w", keychainName(), err)
	}
	cl := tailscaleClient(secret)
	t, err := cl.Token(ctx)
	if err != nil {
		return err
	}
	ds, err := cl.Devices(ctx, t)
	if err != nil {
		return err
	}
	var old []tailscale.Device
	for _, d := range ds {
		if since, ok := d.Idle(time.Now(), idle); ok {
			if len(old) == 0 {
				fmt.Printf("sandboxes (%s) offline for longer than %s:\n", tailscale.Tag, idle)
			}
			fmt.Printf("  %-50s last seen %s\n", d.Name, since.Local().Format("2006-01-02 15:04"))
			old = append(old, d)
		}
	}
	if len(old) == 0 {
		fmt.Printf("no sandbox (%s) has been offline for longer than %s\n", tailscale.Tag, idle)
		return nil
	}
	if !strings.EqualFold(ask(fmt.Sprintf("delete %d from the tailnet? One still in use joins again at its next start. [y/N] ", len(old))), "y") {
		fmt.Println("nothing deleted")
		return nil
	}
	// Again, for one that came back while the question waited.
	if ds, err = cl.Devices(ctx, t); err != nil {
		return err
	}
	var errs []error
	for _, d := range old {
		if !slices.ContainsFunc(ds, func(n tailscale.Device) bool {
			_, still := n.Idle(time.Now(), idle)
			return still && n.ID == d.ID
		}) {
			fmt.Println("kept   ", d.Name, "(no longer idle)")
			continue
		}
		if err := cl.DeleteDevice(ctx, t, d.ID); err != nil {
			errs = append(errs, fmt.Errorf("deleting %s: %w", d.Name, err))
			continue
		}
		fmt.Println("deleted", d.Name)
	}
	return errors.Join(errs...)
}
