# In the sandbox, as root: lets clients that know nothing of a proxy reach the
# broker. Every name resolves to one address, ADDR, on loopback; what connects
# to ADDR:80 and :443 goes to the broker's socket as CONNECT ADDR:port, and the
# broker reads the name from the TLS SNI or the Host header (snibroker.py).
import socket,struct,subprocess,threading
ADDR="198.18.0.1"; SOCK="/run/broker/b.sock"
subprocess.run(["ip","addr","add",ADDR+"/32","dev","lo"])
open("/etc/resolv.conf","w").write("nameserver "+ADDR+"\n")
def answer(q):
    i,labels=12,0
    while q[i]: i+=q[i]+1; labels+=1
    qtype=struct.unpack(">H",q[i+1:i+3])[0]; end=i+5
    nx=labels<2                                  # "db" with no container: not found
    a=not nx and qtype==1                        # A only; AAAA and the rest: empty
    r=q[:2]+struct.pack(">HHHHH",0x8180|(3 if nx else 0),1,int(a),0,0)+q[12:end]
    return r+(b"\xc0\x0c"+struct.pack(">HHIH",1,1,5,4)+socket.inet_aton(ADDR) if a else b"")
def dns():
    s=socket.socket(socket.AF_INET,socket.SOCK_DGRAM); s.bind((ADDR,53))
    while True:
        q,p=s.recvfrom(4096)
        try: s.sendto(answer(q),p)
        except Exception as e: print("dns",e,flush=True)
def pipe(a,b):
    try:
        while d:=a.recv(65536): b.sendall(d)
        b.shutdown(socket.SHUT_WR)
    except OSError:
        for x in (a,b):
            try: x.shutdown(2)
            except OSError: pass
def one(c,port):
    u=socket.socket(socket.AF_UNIX)
    try:
        u.connect(SOCK); u.sendall(f"CONNECT {ADDR}:{port} HTTP/1.1\r\nHost: {ADDR}:{port}\r\n\r\n".encode()); r=b""
        while b"\r\n\r\n" not in r:
            d=u.recv(1)
            if not d: raise OSError("closed")
            r+=d
        if b" 200 " not in r: raise OSError(r)
    except OSError as e: print("relay",e,flush=True); c.close(); return
    t=threading.Thread(target=pipe,args=(u,c),daemon=True); t.start(); pipe(c,u); t.join(); c.close(); u.close()
def relay(port):
    s=socket.socket(); s.setsockopt(socket.SOL_SOCKET,socket.SO_REUSEADDR,1); s.bind((ADDR,port)); s.listen(128)
    while True: threading.Thread(target=one,args=(s.accept()[0],port),daemon=True).start()
threading.Thread(target=dns,daemon=True).start(); threading.Thread(target=relay,args=(80,),daemon=True).start(); relay(443)
