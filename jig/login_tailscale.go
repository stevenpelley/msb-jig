package jig

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/stevenpelley/msb-jig/broker/providers"
	"github.com/stevenpelley/msb-jig/tailscale"
)

// Tailscale's command-line side (ProviderCLI): two OAuth clients' secrets,
// made in Tailscale's admin console and kept in the Keychain. Neither is a
// broker provider: the sandbox never reaches Tailscale, this command and
// the supervisor do (tailscale.go).
//
//   - Tailscale's makes auth keys (scope auth_keys): each start of a
//     sandbox that isn't in the tailnet uses it. One client per machine, so
//     that one can be revoked alone.
//   - TailscalePrune's deletes devices (scope devices:core), a stronger
//     credential, for `tailscale prune` only: log in to it on one machine.

const (
	tailscaleName      = "tailscale"
	tailscalePruneName = "tailscale-prune"
)

// Tailscale is the login that puts the track's new sandboxes in the user's
// tailnet. A track that offers it sets Track.Tailnet too.
var Tailscale = tailscaleLogin(tailscaleName, tailscale.ScopeAuthKeys,
	"login tailscale         store a Tailscale OAuth client's secret, for sandboxes to\n"+
		"                        join your tailnet and SSH to each other\n",
	"sandboxes stay out of your tailnet")

// TailscalePrune is the login for `tailscale prune`.
var TailscalePrune = tailscaleLogin(tailscalePruneName, tailscale.ScopeDevices,
	"login tailscale-prune   store the OAuth client's secret tailscale prune deletes\n"+
		"                        devices with; needed on one machine only\n",
	"only `tailscale prune` uses it, on one machine")

func tailscaleLogin(name, scope, usageLines, optional string) ProviderCLI {
	return ProviderCLI{
		Name:     name,
		Usage:    usageLines,
		Keychain: name,
		Optional: optional,
		Login: func(args []string) {
			if len(args) != 0 {
				usage()
			}
			loginTailscale(name, scope)
		},
		Status: func(Settings) string {
			if KeychainHas(KeychainItem(name)) {
				return "OAuth client secret in " + keychainName() + " (" + KeychainItem(name) + "), for " + scope
			}
			return ""
		},
		Forgotten: func(Settings) string {
			return "OAuth client secret removed from " + keychainName() + "; revoke the client in Tailscale's admin console if you're done with it"
		},
		Broker: func(Settings) providers.Provider { return nil },
	}
}

// tailscaleClient is the API client for a stored secret. Tests replace it.
var tailscaleClient = func(secret string) tailscale.Client { return tailscale.Client{Secret: secret} }

func loginTailscale(name, scope string) {
	fmt.Println("In Tailscale's admin console (https://login.tailscale.com/admin/settings/oauth), create an")
	fmt.Printf("OAuth client with only the %s scope (write) and the tag %s.\n", scope, tailscale.Tag)
	secret := ReadSecret("paste its client secret (input hidden): ")
	if !strings.HasPrefix(secret, "tskey-client-") {
		fail("that isn't an OAuth client secret (tskey-client-…)")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	t, err := tailscaleClient(secret).Token(ctx)
	if err != nil {
		fail("the secret doesn't work: %v", err)
	}
	if err := checkScopes(t.Scopes, scope); err != nil {
		fail("%v", err)
	}
	KeychainStore(KeychainItem(name), cli(), secret)
	fmt.Printf("%s: OAuth client secret stored in %s as %s\n", name, keychainName(), KeychainItem(name))
}

// checkScopes refuses a client whose scopes, if Tailscale named them, aren't
// just the one wanted: the wrong client's secret, or one that can do more
// than it's for.
func checkScopes(got []string, want string) error {
	if len(got) == 0 || slices.Equal(got, []string{want}) {
		return nil
	}
	return fmt.Errorf("that client's scopes are %s; create one with only %s", strings.Join(got, ", "), want)
}
