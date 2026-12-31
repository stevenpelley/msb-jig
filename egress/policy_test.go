package egress

import (
	"testing"

	"github.com/stevenpelley/msb-jig/allowlist"
)

func entries(t *testing.T, specs ...string) []allowlist.Entry {
	t.Helper()
	var out []allowlist.Entry
	for _, s := range specs {
		e, err := allowlist.ParseEntry(s)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, e)
	}
	return out
}

func TestDecide(t *testing.T) {
	p := Policy{
		Brokered: []string{"GitHub.com", "aws-mcp.us-east-1.api.aws"},
		Allow:    entries(t, "pypi.org", "deb.debian.org:80", "*.example.org", "*.api.aws", "github.com", "github.com:80"),
	}
	for _, c := range []struct {
		name string
		port int
		want Action
		as   string // the normal name
	}{
		{"pypi.org", 443, Splice, "pypi.org"},
		{"PyPI.org.", 443, Splice, "pypi.org"},
		{"pypi.org", 80, Deny, "pypi.org"},
		{"pypi.org", 8443, Deny, "pypi.org"},
		{"pypi.org", 0, Deny, "pypi.org"},
		{"deb.debian.org", 80, Splice, "deb.debian.org"},
		{"deb.debian.org", 443, Deny, "deb.debian.org"},
		// A wildcard: any depth, not the suffix, not a lookalike.
		{"a.example.org", 443, Splice, "a.example.org"},
		{"a.b.example.org", 443, Splice, "a.b.example.org"},
		{"example.org", 443, Deny, "example.org"},
		{"notexample.org", 443, Deny, "notexample.org"},
		{"pypi.org.evil.test", 443, Deny, "pypi.org.evil.test"},
		// Brokered: before the allowlist, exact or under a wildcard.
		{"github.com", 443, Terminate, "github.com"},
		{"GITHUB.COM.", 443, Terminate, "github.com"},
		{"github.com", 80, Deny, "github.com"},
		{"github.com", 22, Deny, "github.com"},
		{"aws-mcp.us-east-1.api.aws", 443, Terminate, "aws-mcp.us-east-1.api.aws"},
		{"other.api.aws", 443, Splice, "other.api.aws"},
		{"api.github.com", 443, Deny, "api.github.com"},
		// Not hostnames.
		{"", 443, Deny, ""},
		{".", 443, Deny, ""},
		{"pypi.org..", 443, Deny, ""},
		{"140.82.112.3", 443, Deny, ""},
		{"0x7f.1", 443, Deny, ""},
		{"2130706433", 443, Deny, ""},
		{"::1", 443, Deny, ""},
		{"[::1]", 443, Deny, ""},
		{"pypi.org:443", 443, Deny, ""},
		{"*.example.org", 443, Deny, ""},
		{"a b.example.org", 443, Deny, ""},
		{"a\x00.example.org", 443, Deny, ""},
		{"evil.test/.example.org", 443, Deny, ""},
		{"evil@a.example.org", 443, Deny, ""},
		// U+212A, the Kelvin sign, lowercases to "k".
		{"\u212a.example.org", 443, Deny, ""},
	} {
		d := p.Decide(c.name, c.port)
		if d.Action != c.want || d.Name != c.as {
			t.Errorf("Decide(%q, %d) = %v %q, want %v %q", c.name, c.port, d.Action, d.Name, c.want, c.as)
		}
		if d.Reason == "" {
			t.Errorf("Decide(%q, %d): no reason", c.name, c.port)
		}
	}
}

func TestZeroPolicyDenies(t *testing.T) {
	for _, port := range []int{80, 443} {
		if d := (Policy{}).Decide("pypi.org", port); d.Action != Deny {
			t.Errorf("port %d: %v", port, d.Action)
		}
	}
	if (Decision{}).Action != Deny {
		t.Error("the zero Decision isn't Deny")
	}
}

// The built-in allowlist compiles into a policy that allows its hosts.
func TestBaseAllowlist(t *testing.T) {
	es, err := allowlist.Compile([]allowlist.Layer{allowlist.Base()})
	if err != nil {
		t.Fatal(err)
	}
	p := Policy{Allow: es}
	if d := p.Decide("proxy.golang.org", 443); d.Action != Splice {
		t.Errorf("proxy.golang.org: %v (%s)", d.Action, d.Reason)
	}
	if d := p.Decide("example.com", 443); d.Action != Deny {
		t.Errorf("example.com: %v (%s)", d.Action, d.Reason)
	}
}

// Tailscale's servers are refused even with an entry for them, which no
// layer can have (ParseEntry).
func TestNeverTailscale(t *testing.T) {
	p := Policy{Brokered: []string{"login.tailscale.com"}, Allow: []allowlist.Entry{{Pattern: "*.tailscale.com", Port: 443}, {Pattern: "nottailscale.com", Port: 443}}}
	for _, h := range []string{"controlplane.tailscale.com", "LOGIN.tailscale.com.", "derp1.tailscale.com", "tailscale.com"} {
		if d := p.Decide(h, 443); d.Action != Deny {
			t.Errorf("%s: %+v", h, d)
		}
		if d := p.Reach(h); d.Action != Deny {
			t.Errorf("%s resolves: %+v", h, d)
		}
	}
	if d := p.Decide("nottailscale.com", 443); d.Action != Splice {
		t.Errorf("%+v", d)
	}
	for _, s := range []string{"tailscale.com", "*.tailscale.com", "derp1.tailscale.com:80"} {
		if _, err := allowlist.ParseEntry(s); err == nil {
			t.Errorf("%s parses", s)
		}
	}
}
