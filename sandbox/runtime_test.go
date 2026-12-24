package sandbox

import (
	"os"
	"path/filepath"
	"testing"
)

// A Homebrew install: bin/msb links into the Cellar, whose libexec holds
// the real binary and the library.
func TestFindRuntimeHomebrew(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	keg := filepath.Join(root, "Cellar", "microsandbox", "0.8.5")
	for _, f := range []string{"bin/msb", "libexec/msb", "libexec/libkrunfw.5.dylib"} {
		p := filepath.Join(keg, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	bin := filepath.Join(root, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(keg, "bin", "msb"), filepath.Join(bin, "msb")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", bin)
	t.Setenv("MSB_PATH", "")
	t.Setenv("MSB_LIBKRUNFW_PATH", "")
	FindRuntime()
	if got, want := os.Getenv("MSB_PATH"), filepath.Join(keg, "libexec", "msb"); got != want {
		t.Errorf("MSB_PATH = %q, want %q", got, want)
	}
	if got, want := os.Getenv("MSB_LIBKRUNFW_PATH"), filepath.Join(keg, "libexec", "libkrunfw.5.dylib"); got != want {
		t.Errorf("MSB_LIBKRUNFW_PATH = %q, want %q", got, want)
	}

	// One set already is kept.
	t.Setenv("MSB_PATH", "/mine/msb")
	FindRuntime()
	if got := os.Getenv("MSB_PATH"); got != "/mine/msb" {
		t.Errorf("MSB_PATH = %q, want it kept", got)
	}
}
