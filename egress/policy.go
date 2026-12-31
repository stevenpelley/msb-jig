// Package egress decides where a sandbox may connect, and makes the
// connection (docs/broker-split.md). It is the whole decision: Policy
// says whether a name and port are allowed, and Dialer resolves the name
// and refuses addresses that aren't public. Nothing here takes an address
// from the sandbox. What isn't clearly allowed is denied.
package egress

import (
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/stevenpelley/msb-jig/allowlist"
)

// Action is what to do with a connection.
type Action int

const (
	// Deny refuses it. It's the zero value.
	Deny Action = iota
	// Terminate ends its TLS at the broker, whose provider for the host
	// decides each request.
	Terminate
	// Splice copies its bytes to the host, unread.
	Splice
)

func (a Action) String() string {
	switch a {
	case Terminate:
		return "terminate"
	case Splice:
		return "splice"
	}
	return "deny"
}

// Policy is what a sandbox may reach. The zero value denies everything.
type Policy struct {
	// Brokered are the hosts the broker's providers serve, on 443 only.
	// They come before Allow: a wildcard there that covers one doesn't
	// open a way around its provider.
	Brokered []string
	// Allow is the allowlist for everything else.
	Allow []allowlist.Entry
}

// Decision is Policy's answer for one connection.
type Decision struct {
	Action Action
	// Name is the host in its normal form (NormalName), the one to dial;
	// empty if it isn't a hostname.
	Name string
	// Reason says why, for the log and for a refusal's message.
	Reason string
}

// Decide decides a connection to name, as the client gave it (a CONNECT
// target, a TLS server name, a Host header without its port), on port.
func (p Policy) Decide(name string, port int) Decision {
	n, ok := NormalName(name)
	if !ok {
		return Decision{Reason: fmt.Sprintf("%q is not a hostname", name)}
	}
	if allowlist.Never(n) {
		return Decision{Name: n, Reason: n + " is never allowed: a sandbox could join someone's tailnet"}
	}
	if slices.ContainsFunc(p.Brokered, func(b string) bool { return strings.EqualFold(b, n) }) {
		if port != 443 {
			return Decision{Name: n, Reason: fmt.Sprintf("%s is brokered; use https on port 443, not port %d", n, port)}
		}
		return Decision{Action: Terminate, Name: n, Reason: "brokered"}
	}
	for _, e := range p.Allow {
		if e.Matches(n, port) {
			return Decision{Action: Splice, Name: n, Reason: "allowed by " + e.String()}
		}
	}
	return Decision{Name: n, Reason: fmt.Sprintf("%s:%d is not on the allowlist", n, port)}
}

// Reach decides whether name can be reached at all, on 443 or 80, for a
// DNS answer: the connection itself is decided when it comes.
func (p Policy) Reach(name string) Decision {
	d := p.Decide(name, 443)
	if d.Action == Deny {
		if h := p.Decide(name, 80); h.Action != Deny {
			return h
		}
	}
	return d
}

// NormalName is a hostname in the form the policy compares and the dialer
// resolves: lowercase, without the final dot of an absolute name. It
// reports false for anything but a DNS name: an IP address in any
// spelling, a name with a port, an empty one.
func NormalName(s string) (string, bool) {
	// ASCII first: some other letters lowercase to ASCII ones (U+212A, the
	// Kelvin sign, to k).
	if strings.ContainsFunc(s, func(r rune) bool { return r > unicode.MaxASCII }) {
		return "", false
	}
	n := strings.ToLower(strings.TrimSuffix(s, "."))
	if !allowlist.ValidHostname(n) {
		return "", false
	}
	return n, true
}
