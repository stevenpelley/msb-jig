package jig

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/stevenpelley/msb-jig/agent"
	"github.com/stevenpelley/msb-jig/broker/providers"
)

// agent_login (jig.yaml): who holds the agent's model credential, chosen
// per sandbox at create (user, 2026-12-10):
//
//   - broker: the broker, with the credential login stored on the Mac
//     (Claude: `<cli> login claude`, a token from claude setup-token). The
//     sandbox holds a placeholder. Such a token is inference only, so
//     Claude Code's Remote Control can't run;
//   - sandbox: the agent signs in inside the sandbox (Claude: /login), and
//     its credential lives on the sandbox's disk until rm. A full
//     claude.ai login, so Remote Control works (agent.ClaudeCode.Guest
//     leaves the traffic it needs on);
//   - unset: broker if the Mac has the credential when the sandbox starts,
//     else sandbox (as before agent_login).
//
// It's saved in <state>/agent-login, like the broker's mode, and applied
// at every start: the agent's provider (agent.BrokeredLogin) is left out
// of the sandbox's broker, so its hosts stay on the allowlist and the
// agent's settings are those for signing in itself. An agent without a
// brokered login always signs in inside.

const (
	loginBroker  = "broker"
	loginSandbox = "sandbox"
)

func agentLoginFile(state string) string { return filepath.Join(state, "agent-login") }

// agentLoginProvider is the broker provider holding the track's agent's
// credential, or "" if it has none.
func agentLoginProvider() string {
	if bl, ok := track.Agent.(agent.BrokeredLogin); ok {
		return bl.LoginProvider()
	}
	return ""
}

// checkAgentLogin refuses, at create, an agent_login the sandbox can't
// have: broker for an agent without a brokered login, or with the
// credential not on the Mac (b, the providers logged in).
func checkAgentLogin(mode string, b providers.Config) {
	if mode != loginBroker {
		return
	}
	p := agentLoginProvider()
	if p == "" {
		fail("agent_login: broker, but %s has no brokered login: it signs in inside the sandbox (remove agent_login from jig.yaml)", track.Agent.Name())
	}
	if b.Get(p) == nil {
		fail("agent_login: broker, but the broker has no %s credential: log in first (%s login shows each provider), or use agent_login: sandbox", p, cli())
	}
}

// writeAgentLogin records agent_login for a sandbox about to be created;
// unset records nothing.
func writeAgentLogin(state, mode string) {
	if mode == "" {
		return
	}
	if err := os.WriteFile(agentLoginFile(state), []byte(mode+"\n"), 0o600); err != nil {
		fail("%v", err)
	}
}

// loadAgentLogin is the sandbox's agent_login, "" if unset.
func loadAgentLogin(state string) string {
	b, err := os.ReadFile(agentLoginFile(state))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// applyAgentLogin leaves the agent's provider out of b for a sandbox
// whose agent signs in itself, and warns when one that wants the broker's
// credential finds it gone (logged out since create).
func applyAgentLogin(state string, b *providers.Config) {
	p := agentLoginProvider()
	if p == "" {
		return
	}
	switch loadAgentLogin(state) {
	case loginSandbox:
		b.Providers = slices.DeleteFunc(slices.Clone(b.Providers), func(x providers.Provider) bool { return x.Name() == p })
	case loginBroker:
		if b.Get(p) == nil {
			fmt.Fprintf(os.Stderr, "warning: agent_login is broker, but the broker has no %s credential: the agent must sign in inside the sandbox (%s login, then stop and start)\n", p, cli())
		}
	}
}
