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
