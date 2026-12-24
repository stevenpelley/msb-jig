package sandbox

import (
	"os"
	"os/exec"
	"path/filepath"
)

// FindRuntime points the microsandbox SDK at a Homebrew install, which it
// doesn't find on its own (it looks in ~/.microsandbox). Call it before
// using Microsandbox. It sets MSB_PATH and MSB_LIBKRUNFW_PATH, unless
// MSB_PATH is set already.
func FindRuntime() {
	if os.Getenv("MSB_PATH") != "" {
		return
	}
	home, _ := os.UserHomeDir()
	if _, err := os.Stat(filepath.Join(home, ".microsandbox", "bin", "msb")); err == nil {
		return
	}
	p, err := exec.LookPath("msb")
	if err != nil {
		return
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r
	}
	libexec := filepath.Join(filepath.Dir(filepath.Dir(p)), "libexec")
	if _, err := os.Stat(filepath.Join(libexec, "msb")); err == nil {
		os.Setenv("MSB_PATH", filepath.Join(libexec, "msb"))
		if libs, _ := filepath.Glob(filepath.Join(libexec, "libkrunfw.*.dylib")); len(libs) > 0 {
			os.Setenv("MSB_LIBKRUNFW_PATH", libs[0])
		}
	}
}
