package jig

import (
	"slices"
	"strings"
	"testing"
)

// optionTrack is the test track with an option that offers Jira.
func optionTrack() Track {
	t := testTrack()
	t.Options = []Option{{Name: "extra", Usage: "also offer Jira", Providers: []ProviderCLI{Jira}}}
	return t
}

func providerNames(ps []ProviderCLI) []string {
	var names []string
	for _, p := range ps {
		names = append(names, p.Name)
	}
	return names
}

// An option's providers are offered only with it; logout, uninstall and
// setup see them either way.
func TestOptionProviders(t *testing.T) {
	defer func(old Track, given map[string]bool) { track, optionsGiven = old, given }(track, optionsGiven)
	track = optionTrack()
	optionsGiven = map[string]bool{}
	if got := providerNames(cliProviders()); !slices.Equal(got, []string{"gitlab", "github", "claude", "aws"}) {
		t.Errorf("without the option: %v", got)
	}
	if _, ok := cliProviderNamed("jira"); ok {
		t.Error("jira offered without the option")
	}
	if got := providerNames(allProviders()); !slices.Equal(got, []string{"gitlab", "github", "claude", "aws", "jira"}) {
		t.Errorf("all: %v", got)
	}
	if o := providerOption("jira"); o != "extra" {
		t.Errorf("jira's option %q", o)
	}
	if o := providerOption("github"); o != "" {
		t.Errorf("github's option %q", o)
	}
	optionsGiven = map[string]bool{"extra": true}
	if got := providerNames(cliProviders()); !slices.Equal(got, []string{"gitlab", "github", "claude", "aws", "jira"}) {
		t.Errorf("with the option: %v", got)
	}
}

// Options come before the command; anything else ends them.
func TestParseOptions(t *testing.T) {
	defer func(old Track) { track = old }(track)
	track = optionTrack()
	for _, c := range []struct {
		args, want []string
		given      bool
	}{
		{nil, nil, false},
		{[]string{"--extra"}, []string{}, true},
		{[]string{"--extra", "--extra", "login", "jira"}, []string{"login", "jira"}, true},
		{[]string{"login", "--extra"}, []string{"login", "--extra"}, false},
		{[]string{"--other", "login"}, []string{"--other", "login"}, false},
		{[]string{"--help"}, []string{"--help"}, false},
		{[]string{"-extra", "login"}, []string{"-extra", "login"}, false},
	} {
		given, rest := parseOptions(c.args)
		if given["extra"] != c.given || len(given) > 1 || !slices.Equal(rest, c.want) {
			t.Errorf("parseOptions(%q) = %v, %q", c.args, given, rest)
		}
	}
}

// The supervisor gets the options start was given, and only the track's.
func TestOptionsEnv(t *testing.T) {
	defer func(old Track, given map[string]bool) { track, optionsGiven = old, given }(track, optionsGiven)
	track = optionTrack()
	optionsGiven = map[string]bool{}
	if v := optionsEnvValue(); v != "" {
		t.Errorf("none given: %q", v)
	}
	optionsGiven = map[string]bool{"extra": true}
	if v := optionsEnvValue(); v != "extra" {
		t.Errorf("given: %q", v)
	}
	if got := parseOptionsEnv("other,extra,"); len(got) != 1 || !got["extra"] {
		t.Errorf("parseOptionsEnv: %v", got)
	}
	if got := parseOptionsEnv(""); len(got) != 0 {
		t.Errorf("parseOptionsEnv(\"\"): %v", got)
	}
}

// The usage lists the options, and every provider, an option's marked.
func TestOptionUsage(t *testing.T) {
	defer func(old Track) { track = old }(track)
	track = optionTrack()
	syn, sec := optionUsage()
	if syn != " [--<option>...]" || !strings.Contains(sec, "  --extra                 also offer Jira\n                          (offers jira)\n") {
		t.Errorf("%q\n%s", syn, sec)
	}
	if u := providerUsage(); !strings.Contains(u, "  login jira") || !strings.Contains(u, "                          only with --extra\n") {
		t.Errorf("provider usage:\n%s", u)
	}
	track = testTrack()
	if syn, sec := optionUsage(); syn != "" || sec != "" {
		t.Errorf("no options: %q %q", syn, sec)
	}
}

func TestCheckOptions(t *testing.T) {
	for _, c := range []struct {
		opts []Option
		ok   bool
	}{
		{nil, true},
		{[]Option{{Name: "extra", Providers: []ProviderCLI{Jira}}}, true},
		{[]Option{{Name: "Extra"}}, false},
		{[]Option{{Name: "--extra"}}, false},
		{[]Option{{Name: "a"}, {Name: "a"}}, false},
		{[]Option{{Name: "a", Providers: []ProviderCLI{GitHub}}}, false},
		{[]Option{{Name: "a", Providers: []ProviderCLI{Jira}}, {Name: "b", Providers: []ProviderCLI{Jira}}}, false},
	} {
		tr := testTrack()
		tr.Options = c.opts
		if err := checkOptions(tr); (err == nil) != c.ok {
			t.Errorf("%+v: %v", c.opts, err)
		}
	}
}

// setup checks the tools of the personal track's logins, in their order.
func TestProviderTools(t *testing.T) {
	var bins []string
	for _, p := range Personal().Providers {
		for _, tl := range p.Tools {
			bins = append(bins, tl.Bin)
		}
	}
	if !slices.Equal(bins, []string{"glab", "gh", "claude", "aws", "uv"}) {
		t.Errorf("%v", bins)
	}
}
