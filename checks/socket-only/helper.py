# The sandbox's helper, for this check (docs/broker-split.md, "In a sandbox
# with no network"). As root: every dotted name resolves to ADDR, on loopback;
# connections to ADDR:80 and :443 go to the broker as CONNECT ADDR:port.
#   helper.py vsock:<cid>:<port> | unix:<path>
import socket,struct,subprocess,sys,threading
ADDR="198.18.0.1"; kind,_,where=sys.argv[1].partition(":")
def broker():
    if kind=="vsock":
        s=socket.socket(socket.AF_VSOCK,socket.SOCK_STREAM); s.connect(tuple(map(int,where.split(":"))))
    else:
        s=socket.socket(socket.AF_UNIX); s.connect(where)
    return s
def connect(port):
    u=broker(); u.sendall(f"CONNECT {ADDR}:{port} HTTP/1.1\r\nHost: {ADDR}:{port}\r\n\r\n".encode()); r=b""
    while b"\r\n\r\n" not in r:
        d=u.recv(1)
        if not d: raise OSError("the broker closed")
        r+=d
    if b" 200 " not in r: raise OSError(r)
    return u
def answer(q):
    i,labels=12,0
    while q[i]: i+=q[i]+1; labels+=1
    qtype=struct.unpack(">H",q[i+1:i+3])[0]; end=i+5; nx=labels<2; a=not nx and qtype==1
    r=q[:2]+struct.pack(">HHHHH",0x8180|(3 if nx else 0),1,int(a),0,0)+q[12:end]
    return r+(b"\xc0\x0c"+struct.pack(">HHIH",1,1,5,4)+socket.inet_aton(ADDR) if a else b"")
def dns(s):
    while True:
        q,p=s.recvfrom(4096)
        try: s.sendto(answer(q),p)
        except Exception as e: print("dns",e,flush=True)
def pipe(a,b):
    try:
        while d:=a.recv(262144): b.sendall(d)
        b.shutdown(socket.SHUT_WR)
    except OSError:
        for x in (a,b):
            try: x.shutdown(socket.SHUT_RDWR)
            except OSError: pass
def one(c,port):
    try: u=connect(port)
    except OSError as e: print("relay",e,flush=True); c.close(); return
    t=threading.Thread(target=pipe,args=(u,c),daemon=True); t.start(); pipe(c,u); t.join(); c.close(); u.close()
def relay(s,port):
    while True: threading.Thread(target=one,args=(s.accept()[0],port),daemon=True).start()
if __name__=="__main__":
    subprocess.run(["ip","addr","add",ADDR+"/32","dev","lo"])
    d=socket.socket(socket.AF_INET,socket.SOCK_DGRAM); d.bind((ADDR,53))
    for port in (80,443):
        s=socket.socket(); s.setsockopt(socket.SOL_SOCKET,socket.SO_REUSEADDR,1); s.bind((ADDR,port)); s.listen(512)
        threading.Thread(target=relay,args=(s,port),daemon=True).start()
    open("/etc/resolv.conf","w").write("nameserver "+ADDR+"\n")
    print("helper ready",flush=True); dns(d)
