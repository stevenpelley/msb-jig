package jig

import (
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/stevenpelley/msb-jig/agent"
	"github.com/stevenpelley/msb-jig/allowlist"
	"github.com/stevenpelley/msb-jig/editor"
	"github.com/stevenpelley/msb-jig/guest"
	"github.com/stevenpelley/msb-jig/sandbox"
)

// Track is what differs between the personal and the work harness
// (docs/tracks.md): the providers the broker can serve, the agent in the
// sandbox, the editor on the Mac, the VM runtime, the image the base image
// builds on, the built-in allowlist, and the track's own provisioning and
// guest settings. The rest (the broker, the allowlist's format,
// provisioning, the commands) is shared. A track's own command calls Main
// with it.
type Track struct {
	// Name is the track's command: the name its users type, in the usage
	// and messages. It also names what the command keeps on the Mac, so
	// two tracks' commands don't share them: the state directory
	// (~/.<Name>), the Keychain items (<Name>-<provider>), the images
	// (localhost/<Name>-base, localhost/<Name>) and the sandboxes' SSH
	// hosts (<Name>-<sandbox>). Required: lowercase letters, digits and
	// dashes, starting with a letter.
	Name string
	// Providers are the providers <Name> login offers, in the order
	// login all asks (ProviderCLI: GitLab, GitHub, Claude, AWS, or a
	// track's own).
	Providers []ProviderCLI
	Agent     agent.Agent     // required
	Editor    editor.Editor   // required
	Backend   sandbox.Backend // required
	// BaseImage is what the base image builds on, and the plain image
	// without one; JIG_BASE_IMAGE overrides. Its packages must suit the
	// provision components (Debian or Ubuntu, unless Components replaces
	// base). Empty: ubuntu:26.04.
	BaseImage string
	// Allowlist is the built-in allowlist layers, before JIG_LAYERS and
	// the user's (allowlist.Base, an org's from allowlist.MustParseLayer).
	// Empty: allowlist.Base() alone.
	Allowlist []allowlist.Layer
	// Components are provision files the track adds or replaces, by path
	// (components/NN-<name>.sh; guest.Provision lists the library's). A
	// new component runs at the image build and a sandbox's first start,
	// like the agent's; a replaced one runs when the library's would.
	Components map[string]string
	// Guest is the track's own guest settings, applied at every start
	// after the providers': environment (package mirrors, say), packages,
	// files, and a section of the agent's instructions.
	Guest guest.Config
	// BrokerMode is the broker's mode for a new sandbox, unless
	// JIG_BROKER_MODE says otherwise: "server", "proxy" or "socket"
	// (jig/brokermode.go). Empty: server.
	BrokerMode string
	// Tailnet runs a sandbox's device in the user's tailnet, on the host
	// (msb-jig/tailnet, a module of its own: docs/tailscale.md). The logins
	// Tailscale and TailscalePrune need it, and it them.
	Tailnet func(TailnetConfig) Tailnet
	// Options are the command's global options, each offering more
	// providers (Option).
	Options []Option
}

// Option is a global option of the track's command, --<Name> before the
// command (<Name> --<option> login, say), that offers more providers: ones
// a user should turn on knowingly, each time. Without it login, the
// usage's provider list and the broker leave them out; logout and self
// uninstall forget them either way. A command that starts a sandbox passes it
// to the sandbox's supervisor, so a sandbox has them while it runs, until it's
// started again without it. Their hosts in the allowlist are the track's
// choice: a provider's group there is dropped only once it's logged in
// and offered.
type Option struct {
	// Name is the option without its dashes: lowercase letters, digits
	// and dashes, starting with a letter.
	Name string
	// Usage is what it does, for the usage: one line, or more indented by
	// 24 spaces.
	Usage string
	// Providers are offered only with it, after the track's own
	// (Track.Providers) in login all.
	Providers []ProviderCLI
}

// cli is the track's command name (Track.Name), for messages.
func cli() string { return track.Name }

// msgPrefix starts an error or a warning: the command's name, or the
// library's while the track has none (withDefaults refuses it).
func msgPrefix() string {
	if track.Name == "" {
		return "msb-jig: "
	}
	return track.Name + ": "
}

// Personal is the personal track, less its Name (the track's command
// sets it): GitLab, GitHub, Claude and AWS; Claude
// Code; VS Code; microsandbox; Ubuntu; the base allowlist.
func Personal() Track {
	return Track{
		Providers: []ProviderCLI{GitLab, GitHub, Claude, AWS},
		Agent:     agent.ClaudeCode{},
		Editor:    editor.VSCode{},
		Backend:   sandbox.Microsandbox{},
		BaseImage: "ubuntu:26.04",
		Allowlist: []allowlist.Layer{allowlist.Base()},
	}
}

// withDefaults fills t's empty optional fields, and fails on a missing
// required one.
func (t Track) withDefaults() Track {
	if !trackNameRE.MatchString(t.Name) {
		fail("the track's Name %q: want lowercase letters, digits and dashes, starting with a letter (jig.Track)", t.Name)
	}
	if t.Agent == nil || t.Editor == nil || t.Backend == nil {
		fail("the track needs an Agent, an Editor and a Backend (jig.Track)")
	}
	if err := checkToolCommands(t.Agent.Command(), t.Editor.Name()); err != nil {
		fail("the track's %v", err)
	}
	if t.BaseImage == "" {
		t.BaseImage = "ubuntu:26.04"
	}
	if len(t.Allowlist) == 0 {
		t.Allowlist = []allowlist.Layer{allowlist.Base()}
	}
	if t.BrokerMode == "" {
		t.BrokerMode = modeServer
	}
	if !validBrokerMode(t.BrokerMode) {
		fail("the track's BrokerMode %q: want server, proxy or socket", t.BrokerMode)
	}
	if _, ok := providerNamed(t.Providers, tailscaleName); ok != (t.Tailnet != nil) {
		fail("the track needs both the Tailscale login and a Tailnet, or neither (jig.Track)")
	}
	if err := t.Guest.Validate(); err != nil {
		fail("the track's guest settings: %v", err)
	}
	if err := checkOptions(t); err != nil {
		fail("the track's %v (jig.Track)", err)
	}
	return t
}

// checkOptions checks the track's options: valid, distinct names, and no
// provider twice among them and the track's own.
func checkOptions(t Track) error {
	names := map[string]bool{}
	for _, p := range t.Providers {
		names[p.Name] = true
	}
	opts := map[string]bool{}
	for _, o := range t.Options {
		if !trackNameRE.MatchString(o.Name) {
			return fmt.Errorf("option %q: want lowercase letters, digits and dashes, starting with a letter", o.Name)
		}
		if opts[o.Name] {
			return fmt.Errorf("option %q is there twice", o.Name)
		}
		opts[o.Name] = true
		for _, p := range o.Providers {
			if names[p.Name] {
				return fmt.Errorf("provider %q is there twice (option --%s)", p.Name, o.Name)
			}
			names[p.Name] = true
		}
	}
	return nil
}

// trackNameRE is what Track.Name takes: it goes into file names, image
// tags and SSH host names.
var trackNameRE = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// checkToolCommands checks the agent's and the editor's commands
// (<cli> <agent> <name>, <cli> <editor> <name>): set, different, and none
// of the CLI's own.
func checkToolCommands(agentCmd, editorCmd string) error {
	switch {
	case agentCmd == "":
		return fmt.Errorf("agent has no Command")
	case editorCmd == "":
		return fmt.Errorf("editor has no Name")
	case agentCmd == editorCmd:
		return fmt.Errorf("agent's Command and editor's Name are both %q", agentCmd)
	case slices.Contains(commands, agentCmd):
		return fmt.Errorf("agent's Command %q is one of the CLI's own commands", agentCmd)
	case slices.Contains(commands, editorCmd):
		return fmt.Errorf("editor's Name %q is one of the CLI's own commands", editorCmd)
	}
	return nil
}

// track is the one Main runs.
var track Track

// editorProfile is what the editor's Settings need: every sandbox under
// root, and the agent's extensions.
func editorProfile(root string) editor.Profile {
	return editor.Profile{SSHConfig: filepath.Join(root, "ssh_config"), Hosts: sshHosts(root), Extensions: track.Agent.EditorExtensions()}
}

// provisionFiles are provision/'s files with the agent's, OpenSSH if the
// track offers Tailscale, and the track's.
func provisionFiles() map[string]string {
	f := guest.Provision()
	maps.Copy(f, track.Agent.Components())
	if offersTailscale() {
		f["components/75-tailscale.sh"] = tailscaleComponent
	}
	maps.Copy(f, track.Components)
	return f
}

// addedComponents are the components the agent and the track add (not
// those they replace), in run order, space-separated.
func addedComponents() string {
	lib := guest.Provision()
	var names []string
	for _, p := range slices.Sorted(maps.Keys(provisionFiles())) {
		if _, replaced := lib[p]; !replaced {
			if n := guest.ComponentName(p); n != "" {
				names = append(names, n)
			}
		}
	}
	return strings.Join(names, " ")
}
