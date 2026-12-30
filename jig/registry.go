package jig

import (
	"fmt"
	"slices"
	"strings"

	"github.com/stevenpelley/msb-jig/broker/providers"
)

// ProviderCLI is a provider's command-line side: <cli> login and
// logout, its line in login's status, its settings
// (settings.json, under Name; ProviderSettings, SetProvider) and the
// broker provider they turn on. The personal track's are GitLab, GitHub,
// Claude and AWS (login_<name>.go); Track.Providers lists a track's, in
// the order login all asks.
type ProviderCLI struct {
	Name string // <cli> login <name>; its key in settings.json
	// Keychain names its Keychain item, if any, KeychainItem(Keychain):
	// logout and uninstall delete it.
	Keychain string
	Login    func(args []string)
	// Usage is its lines in the usage message: "login <name> [args]",
	// then what it does, the next lines indented by 24 spaces. Empty: "login
	// <name>".
	Usage string
	// Optional, if set, says what happens without this login, when that's
	// fine: it's shown while not logged in, and login all defaults to skip.
	Optional string
	// Status says how it's logged in, or "" if it isn't.
	Status func(s Settings) string
	// Forgotten is what logout says, before the settings and the Keychain
	// item go.
	Forgotten func(s Settings) string
	// Broker is the provider the settings turn on, under the JIG_*
	// variables; nil if it's off.
	Broker func(s Settings) providers.Provider
	// Tools are the programs on the Mac its login uses, which setup
	// checks for.
	Tools []Tool
}

// Tool is a program on the Mac a provider's login uses.
type Tool struct {
	Bin string // its command, looked up on PATH
	Why string // what the login uses it for
	Fix string // how to install it, or do without
}

// cliProviders are the providers on offer: the track's, and those of the
// options given (Track.Options).
func cliProviders() []ProviderCLI {
	ps := slices.Clone(track.Providers)
	for _, o := range track.Options {
		if optionsGiven[o.Name] {
			ps = append(ps, o.Providers...)
		}
	}
	return ps
}

// allProviders are every provider the track has, with or without its
// option: logout and self uninstall forget them all, and setup checks
// their tools.
func allProviders() []ProviderCLI {
	ps := slices.Clone(track.Providers)
	for _, o := range track.Options {
		ps = append(ps, o.Providers...)
	}
	return ps
}

// providerOption is the option that offers the provider named, or "" if
// none does.
func providerOption(name string) string {
	for _, o := range track.Options {
		if _, ok := providerNamed(o.Providers, name); ok {
			return o.Name
		}
	}
	return ""
}

func cliProviderNamed(name string) (ProviderCLI, bool) {
	return providerNamed(cliProviders(), name)
}

func providerNamed(ps []ProviderCLI, name string) (ProviderCLI, bool) {
	i := slices.IndexFunc(ps, func(p ProviderCLI) bool { return p.Name == name })
	if i < 0 {
		return ProviderCLI{}, false
	}
	return ps[i], true
}

func cliProviderNames() string {
	var names []string
	for _, p := range cliProviders() {
		names = append(names, p.Name)
	}
	return strings.Join(names, ", ")
}

// brokerConfig is the providers login recorded, under the JIG_*
// variables.
func brokerConfig() providers.Config {
	b := providers.Config{Login: cli() + " login"}
	s := LoadSettings()
	for _, p := range cliProviders() {
		if bp := p.Broker(s); bp != nil {
			b.Providers = append(b.Providers, bp)
		}
	}
	return b
}

// login logs in to one provider, or all, or shows the status.
func login(args []string) {
	if len(args) == 0 {
		loginStatus()
		return
	}
	switch args[0] {
	case "all", "--all":
		if len(args) != 1 {
			usage()
		}
		if !loginAll(cliProviders(), Ask) {
			fmt.Println("sandboxes pick up the rest when they next start (" + cli() + " stop, then start)")
			fail("login all: some logins failed (above); run %s login <provider> for each again", cli())
		}
	default:
		p, ok := cliProviderNamed(args[0])
		if !ok {
			if o := providerOption(args[0]); o != "" {
				fail("%s is offered only with --%s: %s --%s login %s", args[0], o, cli(), o, strings.Join(args, " "))
			}
			usage()
		}
		p.Login(args[1:])
	}
	fmt.Println("sandboxes pick this up when they next start (" + cli() + " stop, then start)")
}

// loginAll asks about each provider in turn and logs in to those you
// choose, with each login's defaults. A provider that isn't logged in
// defaults to yes, or to skip if its login is optional
// (ProviderCLI.Optional); one that is shows its status, marked, and
// defaults to skip. A failed login (fail) is reported and the next provider asked
// about. It prints what it did and reports whether every login it ran
// worked.
func loginAll(ps []ProviderCLI, ask func(string) string) bool {
	type outcome struct{ name, what string }
	var done []outcome
	ok := true
	for _, p := range ps {
		// Each login may change the settings the next status reads.
		st := p.Status(LoadSettings())
		var yes bool
		if st != "" {
			fmt.Printf("\n✓ %s: logged in: %s\n", p.Name, st)
			yes = strings.EqualFold(ask("  log in to "+p.Name+" again? [y/N] "), "y")
		} else if p.Optional != "" {
			fmt.Printf("\n○ %s: not logged in, which is fine: %s\n", p.Name, p.Optional)
			yes = strings.EqualFold(ask("  log in to "+p.Name+" anyway? [y/N] "), "y")
		} else {
			fmt.Printf("\n○ %s: not logged in\n", p.Name)
			a := ask("  log in to " + p.Name + "? [Y/n] ")
			yes = a == "" || strings.EqualFold(a, "y")
		}
		if !yes {
			why := "skipped"
			if st != "" {
				why = "skipped (already logged in)"
			}
			done = append(done, outcome{p.Name, why})
			continue
		}
		if msg, failed := runLogin(p); failed {
			ok = false
			done = append(done, outcome{p.Name, "failed: " + msg})
		} else {
			done = append(done, outcome{p.Name, "logged in"})
		}
	}
	fmt.Println("\nlogin all:")
	for _, o := range done {
		fmt.Printf("  %-7s %s\n", o.name, o.what)
	}
	return ok
}

// runLogin runs p's login with its defaults, catching a fail in it.
// Other panics are bugs, and go on up.
func runLogin(p ProviderCLI) (msg string, failed bool) {
	failPanics = true
	defer func() {
		failPanics = false
		if r := recover(); r != nil {
			f, isFail := r.(loginFailure)
			if !isFail {
				panic(r)
			}
			msg, failed = string(f), true
		}
	}()
	p.Login(nil)
	return "", false
}

func loginStatus() {
	s := LoadSettings()
	for _, p := range cliProviders() {
		st := p.Status(s)
		if st == "" {
			st = "not logged in (" + cli() + " login " + p.Name + ")"
			if p.Optional != "" {
				st += ": " + p.Optional
			}
		}
		fmt.Printf("%-7s %s\n", p.Name, st)
	}
}

// logout forgets a provider: the settings, and its Keychain item. It
// leaves the user's own logins alone (glab's, AWS's SSO session). It
// takes every provider, whatever the options: they gate the use of a
// credential, not its removal.
func logout(args []string) {
	ps := allProviders()
	if len(args) > 0 {
		ps = nil
		for _, a := range args {
			p, ok := providerNamed(allProviders(), a)
			if !ok {
				usage()
			}
			ps = append(ps, p)
		}
	}
	s := LoadSettings()
	for _, p := range ps {
		fmt.Printf("%s: %s\n", p.Name, p.Forgotten(s))
		s.SetProvider(p.Name, nil)
		if p.Keychain != "" {
			KeychainDelete(KeychainItem(p.Keychain))
		}
	}
	SaveSettings(s)
	fmt.Println("running sandboxes keep the old setting until they stop")
}

// keychainItems are every provider's Keychain items, whatever the
// options.
func keychainItems() []string {
	var out []string
	for _, p := range allProviders() {
		if p.Keychain != "" {
			out = append(out, KeychainItem(p.Keychain))
		}
	}
	return out
}
