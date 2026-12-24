package egress

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"syscall"
	"time"
)

// ErrNotPublic is Dial's error when a name resolves to an address outside
// the public internet: the host itself, its network, a cloud's metadata
// service.
var ErrNotPublic = errors.New("not a public address")

// Dialer connects to hosts by name. The zero value is ready to use, with
// the host's own resolver.
type Dialer struct {
	Resolver *net.Resolver
	// Timeout is for a whole Dial, the lookup included; 0 means 10 s.
	Timeout time.Duration
	// permit replaces public in tests.
	permit func(netip.Addr) bool
}

// Dial resolves name and connects to it on port (TCP). It takes only
// hostnames, and refuses an address that isn't public (ErrNotPublic). The
// check runs on each address just before the connection to it, so an
// answer can't change in between. Dial doesn't consult a Policy: call
// Policy.Decide first, and pass its Name.
func (d *Dialer) Dial(ctx context.Context, name string, port int) (net.Conn, error) {
	n, ok := NormalName(name)
	if !ok {
		return nil, fmt.Errorf("dial %q: not a hostname", name)
	}
	timeout := d.Timeout
	if timeout == 0 {
		timeout = 10 * time.Second
	}
	permit := d.permit
	if permit == nil {
		permit = public
	}
	nd := net.Dialer{Timeout: timeout, Resolver: d.Resolver,
		ControlContext: func(_ context.Context, _, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil {
				return err
			}
			if !permit(ap.Addr()) {
				return ErrNotPublic
			}
			return nil
		}}
	// The final dot makes the name absolute: the host's DNS search list
	// would otherwise turn a name that doesn't exist into another one.
	return nd.DialContext(ctx, "tcp", net.JoinHostPort(n+".", strconv.Itoa(port)))
}

var (
	// nat64 addresses hold an IPv4 one in their last four bytes (RFC
	// 6052). On an IPv6-only network every IPv4 host resolves to one.
	nat64 = netip.MustParsePrefix("64:ff9b::/96")
	// globalV6 is all the public IPv6 space allocated so far.
	globalV6 = netip.MustParsePrefix("2000::/3")
	// special are ranges IsGlobalUnicast accepts that aren't public hosts
	// (the IANA special-purpose registries), IsPrivate's aside.
	special = []netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"),       // this network
		netip.MustParsePrefix("100.64.0.0/10"),   // carrier-grade NAT, and some VPNs
		netip.MustParsePrefix("192.0.0.0/24"),    // protocol assignments
		netip.MustParsePrefix("192.0.2.0/24"),    // documentation
		netip.MustParsePrefix("192.88.99.0/24"),  // 6to4 relays, retired
		netip.MustParsePrefix("198.18.0.0/15"),   // benchmarks; the sandbox helper's own address
		netip.MustParsePrefix("198.51.100.0/24"), // documentation
		netip.MustParsePrefix("203.0.113.0/24"),  // documentation
		netip.MustParsePrefix("240.0.0.0/4"),     // reserved
		netip.MustParsePrefix("2001::/23"),       // protocol assignments, Teredo among them
		netip.MustParsePrefix("2001:db8::/32"),   // documentation
		netip.MustParsePrefix("2002::/16"),       // 6to4, which holds an IPv4 address
		netip.MustParsePrefix("3fff::/20"),       // documentation
	}
)

// public reports whether a is an ordinary address on the public internet.
func public(a netip.Addr) bool {
	a = a.WithZone("").Unmap()
	if nat64.Contains(a) {
		b := a.As16()
		a = netip.AddrFrom4([4]byte(b[12:]))
	}
	if !a.IsGlobalUnicast() || a.IsPrivate() || (a.Is6() && !globalV6.Contains(a)) {
		return false
	}
	for _, p := range special {
		if p.Contains(a) {
			return false
		}
	}
	return true
}
