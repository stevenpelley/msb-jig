package broker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"

	"github.com/stevenpelley/msb-jig/allowlist"
	"github.com/stevenpelley/msb-jig/egress"
)

func dnsPolicy(t *testing.T) egress.Policy {
	t.Helper()
	p := egress.Policy{Brokered: []string{"github.com"}}
	for _, s := range []string{"pypi.org", "mirror.example:80", "*.golang.org"} {
		e, err := allowlist.ParseEntry(s)
		if err != nil {
			t.Fatal(err)
		}
		p.Allow = append(p.Allow, e)
	}
	return p
}

func query(kind uint16, labels ...string) []byte {
	q := []byte{0xab, 0xcd, 1, 0x20, 0, 1, 0, 0, 0, 0, 0, 0}
	for _, l := range labels {
		q = append(append(q, byte(len(l))), l...)
	}
	return binary.BigEndian.AppendUint16(append(q, 0), kind) // class appended by callers
}

func in(q []byte) []byte { return append(q, 0, 1) }

func TestAnswerDNS(t *testing.T) {
	p := dnsPolicy(t)
	for _, c := range []struct {
		what    string
		q       []byte
		code    byte
		answers byte
		refused string
	}{
		{"allowed", in(query(dnsA, "pypi", "org")), 0, 1, ""},
		{"any case", in(query(dnsA, "PyPI", "ORG")), 0, 1, ""},
		{"brokered", in(query(dnsA, "github", "com")), 0, 1, ""},
		{"allowed on port 80 only", in(query(dnsA, "mirror", "example")), 0, 1, ""},
		{"wildcard", in(query(dnsA, "proxy", "golang", "org")), 0, 1, ""},
		{"IPv6: none, but the name exists", in(query(dnsAAAA, "pypi", "org")), 0, 0, ""},
		{"HTTPS record: none", in(query(65, "pypi", "org")), 0, 0, ""},
		{"not listed", in(query(dnsA, "example", "com")), dnsNXDomain, 0, "example.com"},
		{"not listed, IPv6", in(query(dnsAAAA, "example", "com")), dnsNXDomain, 0, "example.com"},
		{"not listed, another type", in(query(33, "_http", "_tcp", "pypi", "org")), dnsNXDomain, 0, ""},
		{"a service that isn't up", in(query(dnsA, "db")), dnsNXDomain, 0, ""},
		{"the root", in(query(2)), dnsNXDomain, 0, ""},
		{"a dot inside a label", in(query(dnsA, "pypi.org")), dnsNXDomain, 0, ""},
		{"a dot inside a label, two", in(query(dnsA, "proxy.golang", "org")), dnsNXDomain, 0, ""},
		{"not a hostname", in(query(dnsA, "a b", "pypi", "org")), dnsNXDomain, 0, "a b.pypi.org"},
		{"another class", append(query(dnsA, "pypi", "org"), 0, 3), dnsNXDomain, 0, ""},
		{"cut short", query(dnsA, "pypi", "org"), dnsFormErr, 0, ""},
		{"a pointer in the question", append([]byte{1, 2, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0xc0, 12}, 0, 1, 0, 1), dnsFormErr, 0, ""},
		{"no question", []byte{1, 2, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0}, dnsFormErr, 0, ""},
		{"an update", []byte{1, 2, 0x28, 0, 0, 1, 0, 0, 0, 0, 0, 0}, dnsNotImpl, 0, ""},
	} {
		r, refused := answerDNS(c.q, p)
		if len(r) < 12 || !bytes.Equal(r[:2], c.q[:2]) || r[2]&0x80 == 0 || r[3]&15 != c.code || r[7] != c.answers {
			t.Errorf("%s: % x", c.what, r)
			continue
		}
		if c.answers == 1 && !bytes.HasSuffix(r, []byte{0, 4, 198, 18, 0, 1}) {
			t.Errorf("%s: another address: % x", c.what, r)
		}
		if refused.Name != c.refused || (c.refused != "") != (refused.Reason != "") {
			t.Errorf("%s: refused %+v", c.what, refused)
		}
	}
	for _, q := range [][]byte{nil, {1, 2, 3}, {1, 2, 0x81, 0, 0, 1, 0, 0, 0, 0, 0, 0}} {
		if r, _ := answerDNS(q, p); r != nil {
			t.Errorf("answered % x", q)
		}
	}
}

func FuzzAnswerDNS(f *testing.F) {
	f.Add(in(query(dnsA, "pypi", "org")))
	f.Add([]byte{1, 2, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0, 63})
	f.Fuzz(func(t *testing.T, q []byte) {
		if r, _ := answerDNS(q, egress.Policy{}); len(r) > len(q)+16 {
			t.Errorf("%d bytes for %d", len(r), len(q))
		}
	})
}

// DNS through the front end: several queries on a connection, nothing
// dialed, the refusal reported without a port.
func TestProxyDNS(t *testing.T) {
	ca, err := NewCA("test", "github.com")
	if err != nil {
		t.Fatal(err)
	}
	p := NewProxy(http.NotFoundHandler(), ca, dnsPolicy(t), "", nil)
	defer p.Close()
	p.NoPassword = true
	p.Dial = func(context.Context, string, int) (net.Conn, error) {
		t.Error("dialed")
		return nil, errors.New("no")
	}
	denied := make(chan string, 9)
	p.Denied = func(host string, port int, _ string) {
		if port != 0 {
			t.Errorf("port %d", port)
		}
		denied <- host
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() { _ = p.Serve(l) }()
	c, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	br := bufio.NewReader(c)
	_, _ = io.WriteString(c, "CONNECT "+DNSTarget+" HTTP/1.1\r\nHost: "+DNSTarget+"\r\n\r\n")
	if resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect}); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatal(resp, err)
	}
	for name, code := range map[string]byte{"pypi.org": 0, "example.com": dnsNXDomain} {
		q := in(query(dnsA, strings.Split(name, ".")...))
		_, _ = c.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(q))), q...))
		var n [2]byte
		if _, err := io.ReadFull(br, n[:]); err != nil {
			t.Fatal(err)
		}
		r := make([]byte, binary.BigEndian.Uint16(n[:]))
		if _, err := io.ReadFull(br, r); err != nil || r[3]&15 != code {
			t.Errorf("%s: % x %v", name, r, err)
		}
	}
	if h := <-denied; h != "example.com" {
		t.Errorf("denied %s", h)
	}
}
