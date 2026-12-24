#!/usr/bin/env python3
"""Workaround for gVisor ignoring gratuitous ARP. On each network connect, the
container sends a directed ARP request to the gateway and every peer, which
makes gVisor's neighbour cache learn its new MAC."""
import fcntl, json, os, socket, struct, subprocess, sys
def ipof(name):
    u = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    try: return socket.inet_ntoa(fcntl.ioctl(u, 0x8915, struct.pack("256s", name.encode()))[20:24])  # SIOCGIFADDR
    except OSError: return None
def announce(pid, ifs):
    if os.fork(): return
    try:
        os.setns(os.open(f"/proc/{pid}/ns/net", os.O_RDONLY), 0x40000000)
        for mac, ip, targets in ifs:
            m = bytes.fromhex(mac.replace(":", ""))
            for name in [n for _, n in socket.if_nameindex() if n != "lo"]:
                s = socket.socket(socket.AF_PACKET, socket.SOCK_RAW, 0x0806)
                s.bind((name, 0))
                if ipof(name) != ip: continue
                for t in targets:
                    s.send(b"\xff"*6 + m + b"\x08\x06" + struct.pack("!HHBBH", 1, 0x800, 6, 4, 1)
                           + m + socket.inet_aton(ip) + b"\0"*6 + socket.inet_aton(t))
    except Exception as e: print("arpfix:", repr(e), file=sys.stderr, flush=True)
    finally: os._exit(0)
def d(*a): return json.loads(subprocess.check_output(["docker", *a]) or "[]")
import signal; signal.signal(signal.SIGCHLD, signal.SIG_IGN)
ev = subprocess.Popen(["docker","events","--filter","type=container","--filter","event=start","--format","{{.Actor.ID}}"], stdout=subprocess.PIPE, text=True)
print("arpfix: watching", flush=True)
for line in ev.stdout:
    try:
        signal.signal(signal.SIGCHLD, signal.SIG_DFL)
        c = d("inspect", line.strip())[0]; ifs = []
        for n in c["NetworkSettings"]["Networks"].values():
            if not n["IPAddress"]: continue
            peers = [x["IPv4Address"].split("/")[0] for x in d("network","inspect",n["NetworkID"])[0]["Containers"].values()]
            ifs.append((n["MacAddress"], n["IPAddress"], [n["Gateway"]] + [p for p in peers if p != n["IPAddress"]]))
        signal.signal(signal.SIGCHLD, signal.SIG_IGN)
        if ifs: announce(c["State"]["Pid"], ifs)
    except Exception as e: print("arpfix:", repr(e), file=sys.stderr, flush=True)
