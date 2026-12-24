#!/bin/bash
# start dockerd in the sandbox; MODE: default | legacy | nft | noipt ; STORE: tmpfs | plain
set -x
if [ "$STORE" = tmpfs ]; then mkdir -p /var/lib/docker; mount -t tmpfs -o size=3G tmpfs /var/lib/docker; F=""; else F="--feature containerd-snapshotter=false"; fi
echo 1 > /proc/sys/net/ipv4/ip_forward
case "$MODE" in
 legacy) mkdir -p /lg; for i in iptables ip6tables iptables-save iptables-restore ip6tables-save ip6tables-restore; do ln -sf $(command -v ${i/tables/tables-legacy}) /lg/$i; done; export PATH=/lg:$PATH;;
 nft) F="$F --firewall-backend=nftables";;
 noipt-legacy) mkdir -p /lg; for i in iptables ip6tables; do ln -sf $(command -v $i-legacy) /lg/$i; done; export PATH=/lg:$PATH; MODE=noipt; . /inner.sh;;
 noipt) dev=$(ip route show default | sed 's/.*\sdev\s\(\S*\).*$/\1/'); addr=$(ip -4 -o addr show dev $dev | awk '{print $4}' | cut -d/ -f1)
   for p in tcp udp; do iptables-legacy -t nat -A POSTROUTING -o $dev -j SNAT --to-source $addr -p $p; done; F="$F --iptables=false --ip6tables=false";;
esac
iptables --version
exec dockerd -H unix:///var/run/docker.sock $F $EXTRA
