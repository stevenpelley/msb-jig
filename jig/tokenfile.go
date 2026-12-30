package jig

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Off macOS there is no Keychain, and a headless Linux machine has no
// unlocked keyring to use in its place. There a token is a file of its
// own, <root>/_tokens/<service>, readable by the user only (0600, in a
// 0700 folder) and not encrypted. The leading _ keeps the folder from
// being taken for a sandbox (nameRE).

// tokenFiles: the Keychain functions (login.go) use files. A variable for
// the tests.
var tokenFiles = runtime.GOOS != "darwin"

// keychainName is where the tokens are, for messages.
func keychainName() string {
	if tokenFiles {
		return tokenDir()
	}
	return "the Keychain"
}

// tokenDir is absolute: a token command may run in another folder.
func tokenDir() string {
	d := filepath.Join(stateRoot(), "_tokens")
	if a, err := filepath.Abs(d); err == nil {
		return a
	}
	return d
}

func tokenFile(service string) string { return filepath.Join(tokenDir(), service) }

func tokenFileHas(service string) bool {
	fi, err := os.Stat(tokenFile(service))
	return err == nil && fi.Mode().IsRegular()
}

// tokenFileWrite replaces service's file in one step, so a broker that
// reads it meanwhile gets the old token or the new one. The temporary
// file is 0600 from the start (os.CreateTemp).
func tokenFileWrite(service, secret string) error {
	dir := tokenDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0o700); err != nil { // one that was there already
		return err
	}
	f, err := os.CreateTemp(dir, ".new-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) // gone already once renamed
	_, err = f.WriteString(secret + "\n")
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), tokenFile(service))
}

func tokenFileRead(service string) (string, error) {
	b, err := os.ReadFile(tokenFile(service))
	return strings.TrimSpace(string(b)), err
}

func tokenFileDelete(service string) error {
	if err := os.Remove(tokenFile(service)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// tokenFileCommand is the token command that prints service's token, for
// /bin/sh (broker/listen.go).
func tokenFileCommand(service string) string {
	return "cat '" + strings.ReplaceAll(tokenFile(service), "'", `'\''`) + "'"
}
