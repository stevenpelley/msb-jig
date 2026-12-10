// Package agent is the coding agent in the sandbox: the provision
// component that installs it, its settings and where its instructions go
// (guest.Config), and the editor extensions it brings. ClaudeCode is the
// personal track's; a track picks one (docs/library-split.md).
package agent

import (
	_ "embed"
	"strings"

	"github.com/stevenpelley/msb-jig/broker/providers"
	"github.com/stevenpelley/msb-jig/guest"
)

// Workspace is the folder <cli> <Command> <name> runs the agent in, made
// at every start, owned by the guest user (agent). Not the home itself:
// kiro-cli reads ~/.kiro as the user's configuration, and started in the
// home it asks at every launch whether to trust it as a workspace (it
// doesn't save trust for the home; kiro-cli 3.7.1).
const Workspace = "/home/agent/workspace"

// Agent is a coding agent.
type Agent interface {
	Name() string
	// Command is its CLI, on the guest user's login PATH: <cli>
	// <Command> <name> runs it in the sandbox from Workspace. It
	// must not be one of the CLI's own commands or the editor's name.
	Command() string
	// Args are what <cli> <Command> <name> runs it with when given no
	// arguments; arguments given replace them.
	Args() []string
	// Components are the provision files it adds, by path
	// (components/NN-<name>.sh, as guest.Provision): run at the image
	// build and a sandbox's first start, to install it.
	Components() map[string]string
	// Guest is its settings for the providers that are on, with the
	// instructions (the providers' sections) in its own file.
	Guest(b providers.Config, instructions []string) guest.Config
	// EditorExtensions are extensions the editor installs on the remote
	// for it (marketplace IDs).
	EditorExtensions() []string
}

// BrokeredLogin is an Agent whose model credential the broker can hold:
// LoginProvider names the broker provider that serves it. A sandbox's
// agent_login (jig.yaml) chooses between that and the agent signing in
// inside the sandbox; an agent without it always signs in there.
type BrokeredLogin interface {
	LoginProvider() string
}

// ClaudeCode is Claude Code: installed for the sandbox's user, calling the
// broker for Anthropic with a placeholder token (the credential stays on
// the Mac), reading its instructions from ~/.claude/CLAUDE.md.
type ClaudeCode struct{}

//go:embed 70-claude.sh
var claudeComponent string

func (ClaudeCode) Name() string { return "claude-code" }

func (ClaudeCode) Command() string { return "claude" }

// Args: none; its permissions are in its settings.
func (ClaudeCode) Args() []string { return nil }

func (ClaudeCode) Components() map[string]string {
	return map[string]string{"components/70-claude.sh": claudeComponent}
}

func (ClaudeCode) EditorExtensions() []string { return []string{"anthropic.claude-code"} }

// LoginProvider: the broker's Anthropic provider, with the token from
// claude setup-token.
func (ClaudeCode) LoginProvider() string { return "anthropic" }

// ClaudeMarker is the first line of the agent's instructions, as
// provision.sh wrote it before guest.Config.
const ClaudeMarker = "<!-- Written by msb-jig provision.sh; edits are lost on reprovisioning. -->"

func (ClaudeCode) Guest(b providers.Config, instructions []string) guest.Config {
	// The full-screen renderer, which on the Mac comes from feature flags
	// (tengu_flickering_*, cached in ~/.claude.json) that the guest may
	// not get: without it claude scrolls in the terminal (2026-11-27).
	g := guest.Config{Env: map[string]string{"CLAUDE_CODE_NO_FLICKER": "1"}}
	if b.Get("anthropic") == nil {
		// Claude Code signs in inside the sandbox (/login): a full
		// claude.ai login, which Remote Control needs (2026-12-10, Claude
		// Code 2.1.341: "Remote Control requires a full-scope login
		// token"; it also "requires feature-flag evaluation", which
		// CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC turns off, along with
		// /remote-control itself). So only the parts of nonessential
		// traffic that the sandbox has no use for are off: auto-updates
		// (Claude Code's version is the image's) and error reports (their
		// host isn't allowed). Telemetry stays on: whether DISABLE_TELEMETRY
		// also turns off the feature flags is *unverified*; its hosts the
		// allowlist lacks show in denied.
		g.Env["DISABLE_AUTOUPDATER"] = "1"
		g.Env["DISABLE_ERROR_REPORTING"] = "1"
	} else {
		// The broker holds a token from claude setup-token, which is
		// inference only: no Remote Control, so no nonessential traffic
		// at all (telemetry, error reports, auto-updates): the sandbox
		// allows none of their hosts (Datadog showed in denied,
		// 2026-11-27).
		g.Env["CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC"] = "1"
		g.Env["CLAUDE_CODE_OAUTH_TOKEN"] = "placeholder"
		if !b.Proxy {
			g.Env["ANTHROPIC_BASE_URL"] = "https://" + providers.AnthropicHost
		}
		// Until onboarding is done, interactive claude checks
		// api.anthropic.com directly, ignoring ANTHROPIC_BASE_URL, and the
		// sandbox can't resolve it ("Unable to connect to Anthropic
		// services"; -p skips the check).
		g.Files = append(g.Files, guest.File{Path: "~/.claude.json", Owner: "user", Mode: "0600",
			Merge: map[string]any{"hasCompletedOnboarding": true}})
	}
	if len(instructions) > 0 {
		g.Files = append(g.Files, guest.File{Path: "~/.claude/CLAUDE.md", Owner: "user", Marker: ClaudeMarker,
			Content: ClaudeMarker + "\n" + strings.Join(instructions, "")})
	}
	return g
}
