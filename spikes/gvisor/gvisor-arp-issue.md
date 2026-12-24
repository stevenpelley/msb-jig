<!--
DRAFT, not filed. For https://github.com/google/gvisor/issues/new (bug report);
the headings match the form's fields. Drafted 2026-12-24 with Claude Code.
A search that day (all issues, PRs and their comments) found no existing
report. Nearest: #4550 (closed as inactive; asked for gratuitous ARP support),
#8373 (merged; gratuitous ARP *replies*) and #18655 (open; validates sender
MACs).

Before filing: check that a newer release still has it, and paste the output
of `uname -a` from your own run if you'd rather not use this one.
-->

**Title:** Docker in gVisor: a restarted container is unreachable for up to ~55s, because netstack ignores gratuitous ARP requests

## Description

With Docker running in gVisor, `docker compose restart db`, or recreating a
service and calling it, leaves that container unreachable for about 25 to 55
seconds. Connections time out from containers that had been talking to it, and
from clients in the sandbox using its published port.

A restarted or recreated container keeps its IP and gets a new MAC. dockerd
announces that with gratuitous ARP *requests* (sender IP == target IP;
[`unsol_arp_linux.go`](https://github.com/moby/moby/blob/master/daemon/libnetwork/internal/l2disco/unsol_arp_linux.go)).
netstack drops an ARP request whose target isn't a local address before it
looks at the sender, so it misses the announcement and keeps sending to the
old MAC until the neighbor entry expires.

COMPATIBILITY:NEW-APP: Docker, restarting or recreating a container on a
bridge network.

**Expected** (Linux): an existing neighbor entry takes the new MAC from the
announcement, and the next connection succeeds at once.

**Observed**: a packet capture in the peer's namespace shows dockerd's three
announcements arriving, and SYNs still going to the old MAC afterwards.

The cause appears to be this early return in
[`pkg/tcpip/network/arp/arp.go`](https://github.com/google/gvisor/blob/88a10c9fe5aaa8bb9540d28576fdeaa4ff5e7e06/pkg/tcpip/network/arp/arp.go#L190-L197),
which comes before `HandleNeighborProbe`:

```go
case header.ARPRequest:
	stats.requestsReceived.Increment()
	localAddr := netip.AddrFrom4([4]byte(h.ProtocolAddressTarget()))

	if !e.nic.CheckLocalAddress(header.IPv4ProtocolNumber, localAddr) {
		stats.requestsReceivedUnknownTargetAddress.Increment()
		return // we have no useful answer, ignore the request
	}
```

Linux's `arp_process()` (`net/ipv4/arp.c`, v6.12) goes on to "Update our ARP
tables" for requests it doesn't answer. It looks up the sender without
creating an entry (unless `arp_accept` is set). If there is one, it updates it
to `NUD_STALE`, and `arp_is_garp()` makes the new MAC override the old one
regardless of `LOCKTIME`.

A possible fix (not tried): when the sender and target addresses are equal,
update an existing entry before returning, for example with
`HandleNeighborConfirmation` and `Solicited: false, Override: true`, which
doesn't create entries.

#4550 asked for gratuitous ARP support in 2020, for DHCP clients, and was
closed as inactive. #8373 later handled gratuitous ARP *replies*; requests are
still ignored.

Possibly related, from reading the code only: gratuitous ARP *replies* are
passed on with `Override: false`, so a changed MAC moves a Reachable entry to
Stale but keeps the old address. Linux overrides it there too.

## Steps to reproduce

Without Docker, in one sandbox. Two namespaces share a bridge. `b` is replaced
by an interface with the same IP and a new MAC, which announces itself; then
`a` connects to it.

`repro.sh`:

```bash
#!/bin/bash
# No Docker: two namespaces on a bridge. "b" is replaced by an interface with
# the same IP and a new MAC, which announces itself with a gratuitous ARP
# request (what dockerd sends). Then "a" connects to it.
ip link add br0 type bridge; ip link set br0 up
add() { # name ip mac
  ip netns add $1; ip link add v$1 type veth peer name eth0 netns $1; ip link set v$1 master br0; ip link set v$1 up
  ip -n $1 link set eth0 address $3; ip -n $1 addr add $2/24 dev eth0; ip -n $1 link set lo up; ip -n $1 link set eth0 up; }
serve() { ip netns exec b python3 -m http.server 80 >/dev/null 2>&1 & S=$!; sleep 1; }
get() { ip netns exec a python3 -c "import socket;socket.create_connection(('10.9.0.2',80),2)" >/dev/null 2>&1; }
add a 10.9.0.1 02:00:00:00:00:0a; add b 10.9.0.2 02:00:00:00:00:01; serve
get && echo "before: ok" || echo "before: FAIL"
kill $S; ip link del vb; ip netns del b; add b 10.9.0.2 02:00:00:00:00:02; serve
[ "$1" = none ] || ip netns exec b python3 - "$1" <<'P'
import socket,struct,sys
m=bytes.fromhex("020000000002"); ip=socket.inet_aton; target="10.9.0.1" if sys.argv[1]=="directed" else "10.9.0.2"
s=socket.socket(socket.AF_PACKET,socket.SOCK_RAW,socket.htons(0x0806)); s.bind(("eth0",0))
for _ in range(3): s.send(b"\xff"*6+m+b"\x08\x06"+struct.pack("!HHBBH",1,0x800,6,4,1)+m+ip("10.9.0.2")+b"\0"*6+ip(target))
P
t=$(date +%s); for i in $(seq 40); do get && { echo "after ($1): ok after $(( $(date +%s)-t ))s"; exit; }; sleep .5; done; echo "after ($1): still failing after $(( $(date +%s)-t ))s"
```

The image needs `bash`, `iproute2` and `python3`:

```sh
printf 'FROM ubuntu:24.04\nRUN apt-get update && apt-get install -y iproute2 python3\n' | docker build -t garp -
for how in none gratuitous directed; do
  docker run --rm --runtime runsc --cap-add all --security-opt seccomp=unconfined \
    -v "$PWD/repro.sh:/repro.sh:ro" garp bash /repro.sh $how
done
```

The runtime has `runtimeArgs` `--net-raw` and `--allow-packet-socket-write`.
For the runc column, use `--runtime runc --privileged`.

Time until `a` can connect again, from two runs (three for runsc):

| Announcement | runc | runsc |
|---|---|---|
| `none` | 30s, 49s | 29s, 47s, 32s |
| `gratuitous` (as dockerd sends) | 0s, 0s | **47s, 49s, 35s** |
| `directed` (the same request, with `a`'s address as the target) | 0s, 0s | 0s, 0s, 0s |

With Docker, in a sandbox running dockerd (default network settings,
`iptables-legacy`):

```sh
docker network create n >/dev/null
docker run -d --name srv --network n python:3.13-alpine python -m http.server 80 >/dev/null
docker run -d --name cli --network n python:3.13-alpine sleep 1d >/dev/null
try() { docker exec cli python -c "import socket;socket.create_connection(('srv',80),2)" 2>/dev/null; }
sleep 2; try && echo "before restart: ok"
docker restart -t 0 srv >/dev/null; sleep 1
s=$(date +%s); until try; do sleep 1; done; echo "after restart: ok after $(( $(date +%s)-s ))s"
docker rm -f srv cli >/dev/null; docker network rm n >/dev/null
```

runc prints `after restart: ok after 0s`; runsc printed `after restart: ok
after 26s`.

Workarounds: a fixed `mac_address` per container, or sending an ARP request
from the restarted container to each peer.

## runsc version

```shell
runsc version release-20261224.0
spec: 1.2.1
```

## docker version (if using docker)

```shell
In the sandbox: Docker Engine 29.10.2, containerd v2.4.3, runc 1.5.3 (linux/arm64)
```

## uname

Host: `Linux 6.12.118 aarch64`, a VM with no `/dev/kvm`; systrap platform.
