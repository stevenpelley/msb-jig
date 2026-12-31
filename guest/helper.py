#!/usr/bin/env python3
"""helper.py unix:<path> | vsock:<cid>:<port> [sshd <config> | connect <host> <port>]

Gives a sandbox with no network DNS, HTTP and HTTPS through the broker's
socket, for programs that know nothing of a proxy (docs/broker-split.md).
Run it as root at every start, for as long as the sandbox runs; it prints
"helper ready". Python 3.12 or later, and nothing else.

ADDR is the sandbox's only resolver, and the address of every name the broker
allows. Connections to ADDR go to the broker, which finds the name in the TLS
server name or the Host header.

ADDR isn't on the sandbox's own interfaces, where listening on ports 53, 80
and 443 would keep anything else from using them (a container published on
port 80, say). It's in a network namespace of its own, joined to the sandbox
by a veth pair. Only the listeners are in there: this process stays outside,
where the socket is.

With sshd <config>, it also takes the connections from the user's other
sandboxes, which the broker hands over one at a time, and runs an sshd with
that config on each (docs/tailscale.md). Nothing listens for them.

With connect <host> <port>, it does none of this: it connects its own input and
output to the host through the broker, as ssh's ProxyCommand. Any user can.

This is no security boundary: the socket is the only way out with it or
without it, and the broker decides.
"""
import os
import resource
import socket
import struct
import subprocess
import sys
import threading
import time

ADDR = "198.18.0.1"  # the broker's DNS answers say the same (broker/dns.go)
OURS = "198.18.0.2"  # the sandbox's end
LINK = "broker0"
DNS = "dns.broker.internal:53"
BUFFER = 256 << 10


# --- the broker


def connect(target):
    """A connection to target, through the broker."""
    kind, _, where = sys.argv[1].partition(":")
    if kind == "vsock":
        s = socket.socket(socket.AF_VSOCK, socket.SOCK_STREAM)
        to = tuple(map(int, where.split(":")))
    else:
        s, to = socket.socket(socket.AF_UNIX), where
    try:
        s.connect(to)
        s.sendall(f"CONNECT {target} HTTP/1.1\r\nHost: {target}\r\n\r\n".encode())
        head = b""
        while b"\r\n\r\n" not in head:  # a byte at a time: what follows isn't ours
            b = s.recv(1)
            if not b:
                raise OSError("the broker closed the connection")
            head += b
        if head.split(None, 2)[1] != b"200":
            why = s.recv(4096).decode(errors="replace").strip()
            raise OSError(why or f"the broker answered {head.splitlines()[0]!r}")
    except BaseException:
        s.close()
        raise
    return s


def log(*a):
    print(*a, file=sys.stderr, flush=True)


# --- relaying


def pipe(a, b):
    try:
        while d := a.recv(BUFFER):
            b.sendall(d)
        b.shutdown(socket.SHUT_WR)  # a is done sending; b may not be
    except OSError:
        for s in (a, b):
            try:
                s.shutdown(socket.SHUT_RDWR)
            except OSError:
                pass


def relay(client, target):
    with client:
        try:
            up = connect(target)
        except OSError as e:
            log("relay:", target, e)
            return
        with up:
            client.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, 1)
            back = threading.Thread(target=pipe, args=(up, client), daemon=True)
            back.start()
            pipe(client, up)
            back.join()


def accept(listener, target):
    while True:
        try:
            client, _ = listener.accept()
        except OSError as e:  # the client gave up, or too many open files
            log("accept:", e)
            threading.Event().wait(0.05)
            continue
        threading.Thread(target=relay, args=(client, target), daemon=True).start()


# --- SSH from the other sandboxes, and to them


SSH_IN = "ssh-in.broker.internal:22"  # the broker's name for it (broker/sandboxes.go)


def ssh_in(config):
    while True:
        try:
            if not os.path.exists(config):  # not set up yet
                raise OSError
            s = connect(SSH_IN)  # returns when a sandbox connects
        except OSError as e:
            if e.args:
                log("ssh-in:", e)
            time.sleep(2)
            continue
        with s:
            try:
                p = subprocess.Popen(["/usr/sbin/sshd", "-i", "-e", "-f", config], stdin=s, stdout=s)
                threading.Thread(target=p.wait, daemon=True).start()
            except OSError as e:
                log("sshd:", e)
                time.sleep(2)


def stdio(target):
    try:
        s = connect(target)
    except OSError as e:
        sys.exit(f"{target}: {e}")

    def send():
        try:
            while d := os.read(0, BUFFER):
                s.sendall(d)
            s.shutdown(socket.SHUT_WR)
        except OSError:
            pass

    threading.Thread(target=send, daemon=True).start()
    try:
        while d := s.recv(BUFFER):
            while d:
                d = d[os.write(1, d):]
    except OSError:
        pass
    os._exit(0)  # send may still wait for input


# --- DNS: over TCP the broker's own framing, so relayed; over UDP framed here


def exactly(s, n):
    b = b""
    while len(b) < n:
        d = s.recv(n - len(b))
        if not d:
            raise OSError("the broker closed the connection")
        b += d
    return b


def answer(listener, query, client):
    try:
        with connect(DNS) as s:
            s.settimeout(10)
            s.sendall(struct.pack(">H", len(query)) + query)
            reply = exactly(s, struct.unpack(">H", exactly(s, 2))[0])
    except OSError as e:
        log("dns:", e)
        if len(query) < 12:
            return
        # SERVFAIL, so that the client fails now and not after a timeout. With
        # the question: glibc ignores an answer without it.
        reply = query[:2] + bytes([0x80 | query[2], 0x82]) + query[4:]
    listener.sendto(reply, client)


def dns(listener):
    while True:
        query, client = listener.recvfrom(4096)
        threading.Thread(target=answer, args=(listener, query, client), daemon=True).start()


# --- the network: netlink, since a small image has no iproute2

NEWLINK, DELLINK, NEWADDR = 16, 17, 20
CREATE = 0x400 | 0x200  # NLM_F_CREATE | NLM_F_EXCL
UP = 1


def attr(kind, data):
    return struct.pack("=HH", 4 + len(data), kind) + data + bytes(-len(data) % 4)


def netlink(kind, body, flags=0):
    """One request in the current namespace, and its result."""
    with socket.socket(socket.AF_NETLINK, socket.SOCK_RAW, 0) as s:
        s.bind((0, 0))
        s.send(struct.pack("=IHHII", 16 + len(body), kind, 1 | 4 | flags, 1, 0) + body)
        err = struct.unpack_from("=i", s.recv(65536), 16)[0]
    if err:
        raise OSError(-err, os.strerror(-err))


def link(index=0, flags=0):
    return struct.pack("=BxHiII", 0, 0, index, flags, flags)


def mac(last):
    # Fixed: after a restart gVisor would go on using an old one (docs/gvisor.md).
    return attr(1, bytes([2, 0x6A, 0x69, 0x67, 0, last]))


def up(name, addr):
    i = socket.if_nametoindex(name)
    a = socket.inet_aton(addr)
    netlink(NEWADDR, struct.pack("=BBBBi", socket.AF_INET, 30, 0, 0, i) + attr(2, a) + attr(1, a), CREATE)
    netlink(NEWLINK, link(i, UP))


def listeners():
    """The sockets on ADDR: UDP for DNS, and TCP by port."""
    try:  # an earlier helper's, whose namespace may take a moment to go
        netlink(DELLINK, link(socket.if_nametoindex(LINK)))
    except OSError:
        pass
    here = os.open("/proc/self/ns/net", os.O_RDONLY)
    os.unshare(os.CLONE_NEWNET)  # before any thread starts
    there = os.open("/proc/self/ns/net", os.O_RDONLY)
    os.setns(here, os.CLONE_NEWNET)
    peer = LINK + "p"
    veth = attr(1, b"veth\0") + attr(2, attr(1, link() + attr(3, peer.encode() + b"\0") + mac(1)))
    netlink(NEWLINK, link() + attr(3, LINK.encode() + b"\0") + mac(2) + attr(18, veth), CREATE)
    netlink(NEWLINK, link(socket.if_nametoindex(peer)) + attr(28, struct.pack("=I", there)))
    up(LINK, OURS)
    os.setns(there, os.CLONE_NEWNET)
    try:
        up(peer, ADDR)
        udp = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        udp.bind((ADDR, 53))
        tcp = {}
        for port in (53, 80, 443):
            tcp[port] = socket.socket()
            tcp[port].bind((ADDR, port))
            tcp[port].listen(1024)
    finally:
        os.setns(here, os.CLONE_NEWNET)
    return udp, tcp


def main():
    if sys.argv[2:3] == ["connect"]:
        return stdio(f"{sys.argv[3]}:{sys.argv[4]}")
    # Each connection takes two files; the usual limit is 1,024.
    most = resource.getrlimit(resource.RLIMIT_NOFILE)[1]
    resource.setrlimit(resource.RLIMIT_NOFILE, (most, most))
    udp, tcp = listeners()
    for port, s in tcp.items():
        target = DNS if port == 53 else f"{ADDR}:{port}"
        threading.Thread(target=accept, args=(s, target), daemon=True).start()
    if sys.argv[2:3] == ["sshd"]:
        threading.Thread(target=ssh_in, args=(sys.argv[3],), daemon=True).start()
    # Written in place: it may be a mounted file.
    with open("/etc/resolv.conf", "w") as f:
        f.write(f"nameserver {ADDR}\n")
    print("helper ready", flush=True)
    dns(udp)


if __name__ == "__main__":
    main()
