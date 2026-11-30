package agent

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"strings"

	"github.com/stevenpelley/msb-jig/broker/providers"
	"github.com/stevenpelley/msb-jig/guest"
)

// KiroCLI is kiro-cli: installed in /usr/local/bin (a pinned release),
// reading its instructions from a global steering file
// (~/.kiro/steering/msb-jig.md), allowed every tool without prompts
// (~/.kiro/settings/permissions.yaml, and chat --trust-all-tools when
// <cli> kiro-cli <name> is given no arguments: the sandbox is the
// boundary), trusting Workspace, with its self-update off. It signs in
// inside the sandbox (kiro-cli login --use-device-flow), so its
// credential is the sandbox's; no provider holds it. It reaches MCP
// servers through the broker with mcpcli or curl, as the providers'
// instructions say, not through its own MCP configuration.
type KiroCLI struct{}

//go:embed 70-kiro.sh
var kiroComponent string

func (KiroCLI) Name() string { return "kiro-cli" }

func (KiroCLI) Command() string { return "kiro-cli" }

func (KiroCLI) Args() []string { return []string{"chat", "--trust-all-tools"} }

func (KiroCLI) Components() map[string]string {
	return map[string]string{"components/70-kiro.sh": kiroComponent}
}

// EditorExtensions: none; kiro-cli runs in the editor's terminal.
func (KiroCLI) EditorExtensions() []string { return nil }

// KiroMarker is the first line of the files the harness writes for kiro-cli.
const KiroMarker = "<!-- Written by msb-jig; edits are lost at the next start. -->"

// kiroPermissionsMarker is the permissions file's, as a YAML comment.
const kiroPermissionsMarker = "# Written by msb-jig; edits are lost at the next start."

func (KiroCLI) Guest(_ providers.Config, instructions []string) guest.Config {
	g := guest.Config{Files: []guest.File{
		{Path: "~/.kiro/settings/permissions.yaml", Owner: "user", Marker: kiroPermissionsMarker,
			Content: kiroPermissionsMarker + "\n" +
				"# The sandbox is the boundary: every capability is allowed without a\n" +
				"# prompt (Kiro still asks for its own protected paths).\n" +
				"rules:\n  - capability: all\n    effect: allow\n"},
		{Path: "~/.kiro/settings/cli.json", Owner: "user", Mode: "0600",
			Merge: map[string]any{
				"app.disableAutoupdates": true,
				// Else --trust-all-tools asks for confirmation at every launch.
				"chat.disableTrustAllConfirmation": true,
			}},
		// Workspace trusted, as kiro-cli records answering "Trust" to its
		// "Trust this workspace?" prompt: folders are named by the first
		// 16 hex digits of the SHA-256 of the path (seen in kiro-cli 3.7.1;
		// not documented). If kiro-cli changes it, the prompt comes back.
		// A record kiro-cli wrote (no marker) is left alone.
		{Path: kiroTrustFile(Workspace), Owner: "user", Marker: kiroPermissionsMarker,
			Content: kiroPermissionsMarker + "\nrules: []\nworkspaceTrusted: true\n"},
	}}
	if len(instructions) > 0 {
		// No front matter: a steering file without one is always included
		// (unverified for kiro-cli 3.7.1).
		g.Files = append(g.Files, guest.File{Path: "~/.kiro/steering/msb-jig.md", Owner: "user", Marker: KiroMarker,
			Content: KiroMarker + "\n" + strings.Join(instructions, "")})
	}
	return g
}

// kiroTrustFile is where kiro-cli records trust for the workspace dir.
func kiroTrustFile(dir string) string {
	sum := sha256.Sum256([]byte(dir))
	return "~/.kiro/workspace-roots/" + hex.EncodeToString(sum[:8]) + "/permissions.yaml"
}
