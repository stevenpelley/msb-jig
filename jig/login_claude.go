package jig

import (
	"fmt"
	"os"
	"strings"

	"github.com/stevenpelley/msb-jig/broker/providers"
)

// Claude's command-line side (ProviderCLI): the Anthropic provider, for
// Claude Code. Its token is in the Keychain only.

func keychainClaude() string { return KeychainItem("claude") }

var Claude = ProviderCLI{
	Name:  "claude",
	Usage: "login claude            store a token from claude setup-token\n", Keychain: "claude", Login: loginClaude,
	Status: func(Settings) string {
		if KeychainHas(keychainClaude()) {
			return "token in " + keychainName() + " (" + keychainClaude() + "); a sandbox made with agent_login: sandbox in jig.yaml signs in inside instead (/login; Remote Control needs it)"
		}
		return "not logged in (" + cli() + " login claude): the agent signs in inside the sandbox (/login; Remote Control works)"
	},
	Forgotten: func(Settings) string {
		return "token removed from " + keychainName() + "; revoke it at claude.ai, Settings, Claude Code, if you're done with it"
	},
	Broker: claudeBroker,
	Tools:  []Tool{{"claude", "claude setup-token makes the Claude token", "https://claude.com/claude-code"}},
}

// claudeBroker: on while the Keychain item exists.
// JIG_CLAUDE_TOKEN_COMMAND overrides (empty: off).
func claudeBroker(Settings) providers.Provider {
	cmd, set := os.LookupEnv("JIG_CLAUDE_TOKEN_COMMAND")
	if !set && KeychainHas(keychainClaude()) {
		cmd = KeychainCommand(keychainClaude())
	}
	if cmd == "" {
		return nil
	}
	return providers.Anthropic{TokenCmd: cmd}
}

// loginClaude stores a long-lived Claude token, from claude setup-token
// run on the Mac, in the Keychain. The broker sends it for the sandbox.
func loginClaude(args []string) {
	if len(args) != 0 {
		usage()
	}
	fmt.Println("Run `claude setup-token` in another terminal on this machine and sign in; it prints a token.")
	tok := ReadSecret("paste the token (input hidden): ")
	if !strings.HasPrefix(tok, "sk-ant-") {
		fail("that isn't a Claude token (sk-ant-…)")
	}
	KeychainStore(keychainClaude(), cli(), tok)
	fmt.Println("claude: token stored in", keychainName(), "as", keychainClaude())
}
