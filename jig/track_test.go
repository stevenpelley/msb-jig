package jig

import (
	"slices"
	"strings"
	"testing"

	"github.com/stevenpelley/msb-jig/agent"
)

func TestCheckToolCommands(t *testing.T) {
	for _, c := range []struct {
		agent, editor string
		ok            bool
	}{
		{"claude", "vscode", true},
		{"kiro-cli", "kiro", true},
		{"", "vscode", false},
		{"claude", "", false},
		{"kiro", "kiro", false},
		{"ssh", "vscode", false},
		{"claude", "build", false},
		{"claude", "self", false},
		{"agent", "vscode", false},
	} {
		if err := checkToolCommands(c.agent, c.editor); (err == nil) != c.ok {
			t.Errorf("checkToolCommands(%q, %q) = %v, want ok %v", c.agent, c.editor, err, c.ok)
		}
	}
}

func TestAgentArgv(t *testing.T) {
	defer func(t0 Track) { track = t0 }(track)
	track = Track{Name: testName, Agent: agent.ClaudeCode{}}
	got := agentArgv("box", []string{"--resume", "a b"})
	want := []string{"msb", "exec", "-t", "-u", "agent", "box", "--", "bash", "-lc", `cd /home/agent/workspace && exec "$0" "$@"`, "claude", "--resume", "a b"}
	if !slices.Equal(got, want) {
		t.Errorf("agentArgv = %q, want %q", got, want)
	}
	if !strings.HasPrefix(agent.Workspace, "/home/"+guestUser+"/") {
		t.Errorf("agent.Workspace %s isn't in the guest user's home", agent.Workspace)
	}
	// No arguments: the agent's own.
	track = Track{Name: testName, Agent: agent.KiroCLI{}}
	got = agentArgv("box", nil)
	if want := []string{"kiro-cli", "chat", "--trust-all-tools"}; !slices.Equal(got[len(got)-3:], want) {
		t.Errorf("agentArgv without args = %q", got)
	}
	got = agentArgv("box", []string{"login"})
	if got[len(got)-2] != "kiro-cli" || got[len(got)-1] != "login" {
		t.Errorf("agentArgv login = %q", got)
	}
}

func TestSSHArgv(t *testing.T) {
	if got, want := sshArgv("box", nil, false), []string{"msb", "exec", "-t", "-u", "agent", "box", "--", "bash", "-l"}; !slices.Equal(got, want) {
		t.Errorf("shell = %q, want %q", got, want)
	}
	cmd := []string{"ls", "-l"}
	if got, want := sshArgv("box", cmd, false), []string{"msb", "exec", "-u", "agent", "box", "--", "bash", "-lc", `cd && exec "$0" "$@"`, "ls", "-l"}; !slices.Equal(got, want) {
		t.Errorf("no tty = %q, want %q", got, want)
	}
	if got := sshArgv("box", cmd, true); got[2] != "-t" {
		t.Errorf("tty = %q", got)
	}
}

func TestTrackNameRE(t *testing.T) {
	for name, ok := range map[string]bool{"mono": true, "work-jig2": true, "": false, "Jig": false, "2jig": false, "-jig": false, "a b": false, "a/b": false} {
		if trackNameRE.MatchString(name) != ok {
			t.Errorf("trackNameRE.MatchString(%q) = %v, want %v", name, !ok, ok)
		}
	}
}
