package egress

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestPublic(t *testing.T) {
	for s, want := range map[string]bool{
		"140.82.112.3": true, "1.1.1.1": true, "223.255.255.254": true,
		"2606:4700:4700::1111": true, "2a00:1450:4001:80b::200e": true,
		"::ffff:140.82.112.3": true,
		"64:ff9b::8c52:7003":  true, // 140.82.112.3 through NAT64

		"127.0.0.1": false, "127.8.8.8": false, "::1": false, "0.0.0.0": false, "0.1.2.3": false, "::": false,
		"10.1.2.3": false, "172.16.0.1": false, "172.31.255.255": false, "192.168.1.1": false,
		"fc00::1": false, "fd00:ec2::254": false, // AWS's metadata service over IPv6
		"169.254.169.254": false, "fe80::1": false, "fe80::1%eth0": false, "fec0::1": false,
		"100.64.0.1": false, "100.127.255.255": false,
		"224.0.0.1": false, "239.255.255.250": false, "ff02::1": false,
		"240.0.0.1": false, "255.255.255.255": false,
		"192.0.0.1": false, "192.0.2.1": false, "192.88.99.1": false, "198.18.0.1": false, "198.19.255.255": false,
		"198.51.100.1": false, "203.0.113.1": false,
		"2001:db8::1": false, "2001::1": false, "3fff::1": false, "4000::1": false,

		// A private address inside another.
		"::ffff:127.0.0.1": false, "::ffff:169.254.169.254": false, "::ffff:10.0.0.1": false, "::127.0.0.1": false,
		"64:ff9b::7f00:1": false, "64:ff9b::a9fe:a9fe": false, "64:ff9b:1::a00:1": false,
		"2002:7f00:1::": false, "2002:a00:1::": false,
	} {
		if got := public(netip.MustParseAddr(s)); got != want {
			t.Errorf("public(%s) = %v, want %v", s, got, want)
		}
	}
	if public(netip.Addr{}) {
		t.Error("the zero Addr is public")
	}
}

// fakeDNS answers A queries from names (absolute, "x.test."), NXDOMAIN
// for the rest, and records what was asked.
type fakeDNS struct {
	mu    sync.Mutex
	names map[string][]string
	asked []string
}

func (f *fakeDNS) resolver(t *testing.T) *net.Resolver {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	go func() {
		b := make([]byte, 1500)
		for {
			n, from, err := pc.ReadFrom(b)
			if err != nil {
				return
			}
			_, _ = pc.WriteTo(f.answer(b[:n]), from)
		}
	}()
	return &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "udp", pc.LocalAddr().String())
	}}
}

func (f *fakeDNS) answer(q []byte) []byte {
	var name strings.Builder
	i := 12
	for q[i] != 0 {
		name.Write(q[i+1 : i+1+int(q[i])])
		name.WriteByte('.')
		i += 1 + int(q[i])
	}
	qtype, end := binary.BigEndian.Uint16(q[i+1:]), i+5
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, name.String())
	ips, ok := f.names[name.String()]
	flags := uint16(0x8180)
	if !ok {
		flags |= 3 // NXDOMAIN
	}
	if qtype != 1 {
		ips = nil
	}
	r := slices.Clone(q[:2])
	for _, v := range []uint16{flags, 1, uint16(len(ips)), 0, 0} {
		r = binary.BigEndian.AppendUint16(r, v)
	}
	r = append(r, q[12:end]...)
	for _, ip := range ips {
		r = append(r, 0xc0, 12, 0, 1, 0, 1, 0, 0, 0, 5, 0, 4)
		a := netip.MustParseAddr(ip).As4()
		r = append(r, a[:]...)
	}
	return r
}

// listener accepts and counts connections on loopback.
func listener(t *testing.T) (port int, accepted func() int) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	var mu sync.Mutex
	n := 0
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			n++
			mu.Unlock()
			c.Close()
		}
	}()
	return l.Addr().(*net.TCPAddr).Port, func() int { mu.Lock(); defer mu.Unlock(); return n }
}

func TestDialConnects(t *testing.T) {
	port, _ := listener(t)
	f := &fakeDNS{names: map[string][]string{"ok.test.": {"127.0.0.1"}}}
	d := Dialer{Resolver: f.resolver(t), permit: func(a netip.Addr) bool { return a.IsLoopback() }}
	c, err := d.Dial(t.Context(), "OK.test.", port)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
}

func TestDialRefusesPrivateAddresses(t *testing.T) {
	port, accepted := listener(t)
	f := &fakeDNS{names: map[string][]string{
		"loop.test.": {"127.0.0.1"}, "meta.test.": {"169.254.169.254"}, "both.test.": {"10.0.0.1", "127.0.0.1"},
	}}
	d := Dialer{Resolver: f.resolver(t)}
	for _, n := range []string{"loop.test", "meta.test", "both.test"} {
		if c, err := d.Dial(t.Context(), n, port); !errors.Is(err, ErrNotPublic) {
			if err == nil {
				c.Close()
			}
			t.Errorf("%s: err %v, want ErrNotPublic", n, err)
		}
	}
	time.Sleep(50 * time.Millisecond)
	if n := accepted(); n != 0 {
		t.Errorf("%d connections reached loopback", n)
	}
}

func TestDialTakesOnlyNames(t *testing.T) {
	port, accepted := listener(t)
	// Even with every address permitted.
	d := Dialer{permit: func(netip.Addr) bool { return true }}
	for _, n := range []string{"127.0.0.1", "::1", "0x7f.1", "2130706433", "", "localhost:80"} {
		if c, err := d.Dial(t.Context(), n, port); err == nil {
			c.Close()
			t.Errorf("%q connected", n)
		}
	}
	if n := accepted(); n != 0 {
		t.Errorf("%d connections", n)
	}
}

// A name that doesn't exist is looked up as it is, never with the host's
// search domains added.
func TestDialNoSearchList(t *testing.T) {
	f := &fakeDNS{}
	d := Dialer{Resolver: f.resolver(t)}
	if _, err := d.Dial(t.Context(), "nosuch.test", 443); err == nil {
		t.Fatal("connected")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.asked) == 0 {
		t.Fatal("no query seen")
	}
	for _, q := range f.asked {
		if q != "nosuch.test." {
			t.Errorf("asked for %s", q)
		}
	}
}
