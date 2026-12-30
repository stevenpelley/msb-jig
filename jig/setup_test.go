package jig

import (
	"errors"
	"testing"

	"github.com/stevenpelley/msb-jig/editor"
)

// stubEditor is an Editor that is missing, or whose Install fails.
type stubEditor struct {
	editor.VSCode
	find, install error
	installed     *bool
}

func (e stubEditor) Find() (string, error)                  { return "/bin/stub", e.find }
func (e stubEditor) Configure(string, editor.Profile) error { return nil }
func (e stubEditor) Install(string) error                   { *e.installed = true; return e.install }

// A missing editor doesn't fail setup; one that can't be set up does.
func TestSetupEditor(t *testing.T) {
	old := track
	defer func() { track = old }()
	for _, tc := range []struct {
		name          string
		find, install error
		ok, installed bool
	}{
		{"missing", errors.New("not on PATH"), nil, true, false},
		{"found", nil, nil, true, true},
		{"install fails", nil, errors.New("exit 1"), false, true},
	} {
		installed := false
		track.Editor = stubEditor{find: tc.find, install: tc.install, installed: &installed}
		if ok := setupEditor(t.TempDir()); ok != tc.ok || installed != tc.installed {
			t.Errorf("%s: ok %v, installed %v; want %v, %v", tc.name, ok, installed, tc.ok, tc.installed)
		}
	}
}
