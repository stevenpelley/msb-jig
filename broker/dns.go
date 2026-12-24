package broker

import (
	"bufio"
	"encoding/binary"
	"io"
	"net"
	"strings"
	"time"

	"github.com/stevenpelley/msb-jig/egress"
)

// DNS for a sandbox with no network (docs/broker-split.md, "In a sandbox
// with no network"). Its helper (guest.Helper) passes queries here. The
// answer says only whether the policy lets the name be reached: the
// helper's own address if so, "no such name" if not. No query leaves the
// broker, so one can't carry data out.

const (
	// DNSTarget is the CONNECT target that answers DNS, framed as over TCP.
	DNSTarget = "dns.broker.internal:53"
	// HelperAddr is where the helper listens, in every sandbox.
	HelperAddr = "198.18.0.1"
)

const (
	dnsFormErr  = 1
	dnsNXDomain = 3
	dnsNotImpl  = 4

	dnsA    = 1
	dnsAAAA = 28
)

// serveDNS answers queries on c until the client is done.
func (p *Proxy) serveDNS(c net.Conn, br *bufio.Reader) {
	defer c.Close()
	for {
		_ = c.SetDeadline(time.Now().Add(30 * time.Second))
		var n [2]byte
		if _, err := io.ReadFull(br, n[:]); err != nil {
			return
		}
		q := make([]byte, binary.BigEndian.Uint16(n[:]))
		if _, err := io.ReadFull(br, q); err != nil {
			return
		}
		r, refused := answerDNS(q, *p.policy.Load())
		if r == nil {
			return
		}
		if refused.Reason != "" {
			p.denied("", "dns", refused.Name, refused.Reason)
		}
		if _, err := c.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(r))), r...)); err != nil {
			return
		}
	}
}

// answerDNS is the response to the query q; nil if q can't be answered at
// all. refused is the policy's refusal to record, if any: of a name with a
// dot, looked up for an address. Single names (a Compose service that isn't
// up) and other record types are noise.
func answerDNS(q []byte, policy egress.Policy) (r []byte, refused egress.Decision) {
	if len(q) < 12 || q[2]&0x80 != 0 { // no header, or a response
		return nil, refused
	}
	respond := func(code byte, question []byte, answer []byte) []byte {
		r := append([]byte{}, q[:2]...)
		// A response, with the query's opcode and "recursion desired";
		// recursion is available.
		r = append(r, 0x80|q[2]&0x79, 0x80|code, 0, 0, 0, 0, 0, 0, 0, 0)
		if question != nil {
			r[5] = 1
		}
		if answer != nil {
			r[7] = 1
		}
		return append(append(r, question...), answer...)
	}
	if q[2]&0x78 != 0 {
		return respond(dnsNotImpl, nil, nil), refused
	}
	if binary.BigEndian.Uint16(q[4:]) != 1 {
		return respond(dnsFormErr, nil, nil), refused
	}
	var labels []string
	i := 12
	for {
		if i >= len(q) || q[i] > 63 || i+1+int(q[i]) > len(q) {
			return respond(dnsFormErr, nil, nil), refused
		}
		n := int(q[i])
		i++
		if n == 0 {
			break
		}
		labels = append(labels, string(q[i:i+n]))
		i += n
	}
	if i+4 > len(q) {
		return respond(dnsFormErr, nil, nil), refused
	}
	kind, class := binary.BigEndian.Uint16(q[i:]), binary.BigEndian.Uint16(q[i+2:])
	question := q[12 : i+4]

	name := strings.Join(labels, ".")
	// A dot inside a label would read as another name.
	plain := len(labels) == strings.Count(name, ".")+1 && class == 1
	d := policy.Reach(name)
	if len(labels) < 2 || !plain || d.Action == egress.Deny {
		if len(labels) >= 2 && plain && (kind == dnsA || kind == dnsAAAA) {
			refused = d
			if refused.Name == "" {
				refused.Name = name
			}
		}
		return respond(dnsNXDomain, question, nil), refused
	}
	if kind != dnsA {
		return respond(0, question, nil), refused // the name exists, without this
	}
	// A pointer to the name, A, IN, 5 s (the allowlist can change), 4 bytes.
	a := []byte{0xc0, 12, 0, dnsA, 0, 1, 0, 0, 0, 5, 0, 4}
	return respond(0, question, append(a, net.ParseIP(HelperAddr).To4()...)), refused
}
