package jig

import (
	"os"
	"slices"
	"testing"

	"github.com/stevenpelley/msb-jig/allowlist"
)

// agent_login: sandbox leaves the agent's provider out of the sandbox's
// broker, so the agent gets the settings for signing in itself and its
// API host stays on the allowlist; broker, or unset, keeps it.
func TestApplyAgentLogin(t *testing.T) {
	state := t.TempDir()
	for _, mode := range []string{"", loginBroker} {
		os.Remove(agentLoginFile(state))
		writeAgentLogin(state, mode)
		c := allOn(true)
		applyAgentLogin(state, &c.broker)
		if c.broker.Get("anthropic") == nil || len(c.broker.Providers) != 4 {
			t.Errorf("%q: %v", mode, c.broker.Providers)
		}
		if g := guestConfig(c); g.Env["CLAUDE_CODE_OAUTH_TOKEN"] != "placeholder" || g.Env["CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC"] != "1" {
			t.Errorf("%q: %v", mode, g.Env)
		}
	}

	writeAgentLogin(state, loginSandbox)
	if loadAgentLogin(state) != loginSandbox {
		t.Fatal("not recorded")
	}
	c := allOn(true)
	applyAgentLogin(state, &c.broker)
	if c.broker.Get("anthropic") != nil || c.broker.Get("github") == nil || len(c.broker.Providers) != 3 {
		t.Errorf("sandbox: %v", c.broker.Providers)
	}
	g := guestConfig(c)
	for _, k := range []string{"CLAUDE_CODE_OAUTH_TOKEN", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC", "ANTHROPIC_BASE_URL"} {
		if _, ok := g.Env[k]; ok {
			t.Errorf("sandbox: %s set", k)
		}
	}
	if g.Env["DISABLE_AUTOUPDATER"] != "1" || g.Env["DISABLE_ERROR_REPORTING"] != "1" {
		t.Errorf("sandbox: %v", g.Env)
	}
	if _, ok := file(g, "~/.claude.json"); ok {
		t.Error("sandbox: onboarding skipped, but the agent signs in itself")
	}
	// In server mode, a brokered provider's hosts leave the allowlist
	// (in proxy mode they stay, the broker deciding).
	server := allOn(false)
	if allowedHost(t, server, "api.anthropic.com") {
		t.Error("broker (server mode): api.anthropic.com allowed")
	}
	applyAgentLogin(state, &server.broker)
	if !allowedHost(t, server, "api.anthropic.com") {
		t.Error("sandbox (server mode): api.anthropic.com not allowed")
	}
}

func allowedHost(t *testing.T, c config, host string) bool {
	t.Helper()
	es, err := allowed(c.broker)
	if err != nil {
		t.Fatal(err)
	}
	return slices.ContainsFunc(es, func(e allowlist.Entry) bool { return e.Matches(host, 443) })
}

// create refuses agent_login: broker without the credential on the Mac.
func TestCheckAgentLogin(t *testing.T) {
	failPanics = true
	defer func() { failPanics = false }()
	refused := func(mode string, c config) (r bool) {
		defer func() { r = recover() != nil }()
		checkAgentLogin(mode, c.broker)
		return false
	}
	if refused("", config{}) || refused(loginSandbox, config{}) || refused(loginBroker, allOn(true)) {
		t.Error("refused a possible agent_login")
	}
	if !refused(loginBroker, config{}) {
		t.Error("broker without the credential")
	}
}

// agent_login in jig.yaml: broker or sandbox, the local file's winning.
func TestJigConfigAgentLogin(t *testing.T) {
	global, local := configDirs(t)
	writeFile(t, global, "agent_login: broker\n")
	if c, err := readJigConfig(); err != nil || c.AgentLogin != loginBroker {
		t.Errorf("%+v %v", c, err)
	}
	writeFile(t, local, "agent_login: sandbox\n")
	if c, err := readJigConfig(); err != nil || c.AgentLogin != loginSandbox {
		t.Errorf("%+v %v", c, err)
	}
	writeFile(t, local, "agent_login: yes\n")
	if _, err := readJigConfig(); err == nil {
		t.Error("agent_login: yes accepted")
	}
}
