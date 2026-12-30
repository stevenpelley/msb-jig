package jig

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stevenpelley/msb-jig/broker/providers"
)

// The Keychain functions with files: stored, replaced, read back by the
// token command, deleted, and readable by the user only.
func TestTokenFiles(t *testing.T) {
	defer func(old bool) { tokenFiles = old }(tokenFiles)
	tokenFiles = true
	root := filepath.Join(t.TempDir(), "it's a state") // the command quotes it
	t.Setenv("JIG_STATE", root)
	svc := KeychainItem("claude")

	if KeychainHas(svc) || claudeBroker(Settings{}) != nil {
		t.Fatal("a token before login")
	}
	KeychainDelete(svc) // nothing there: not an error
	KeychainStore(svc, "a", "sk-ant-first")
	if err := keychainUpdate(svc, "sk-ant-second"); err != nil {
		t.Fatal(err)
	}
	if got, err := keychainRead(svc); err != nil || got != "sk-ant-second" {
		t.Errorf("read %q, %v", got, err)
	}
	p, ok := claudeBroker(Settings{}).(providers.Anthropic)
	if !ok {
		t.Fatal("logged in, but no provider")
	}
	out, err := exec.Command("/bin/sh", "-c", p.TokenCmd).Output()
	if err != nil || strings.TrimSpace(string(out)) != "sk-ant-second" {
		t.Errorf("%s: %q, %v", p.TokenCmd, out, err)
	}

	dir := filepath.Join(root, "_tokens")
	for path, want := range map[string]os.FileMode{dir: 0o700, filepath.Join(dir, svc): 0o600} {
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := fi.Mode().Perm(); got != want {
			t.Errorf("%s: mode %o, want %o", path, got, want)
		}
	}
	if es, _ := os.ReadDir(dir); len(es) != 1 {
		t.Errorf("files left behind: %v", es)
	}
	if ns := sandboxNames(root); len(ns) != 0 {
		t.Errorf("taken for sandboxes: %v", ns)
	}

	KeychainDelete(svc)
	if KeychainHas(svc) {
		t.Error("still there after delete")
	}
}
