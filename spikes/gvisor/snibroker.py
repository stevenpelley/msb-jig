# Stand-in for the broker with shim.py: ignores the CONNECT's address, takes the
# name from the SNI or Host, checks it, resolves it here and dials it.
import socket,threading,os
P="/run/broker/b.sock"; os.makedirs("/run/broker",exist_ok=True)
if os.path.exists(P): os.unlink(P)
ALLOW={"proxy.golang.org","pypi.org","files.pythonhosted.org","registry-1.docker.io","auth.docker.io","production.cloudflare.docker.com","production.cloudfront.docker.com","deb.debian.org","registry.npmjs.org"}
s=socket.socket(socket.AF_UNIX); s.bind(P); os.chmod(P,0o777); s.listen(128)
def sni(b):
    try:
        p=5+4+2+32; p+=1+b[p]; p+=2+int.from_bytes(b[p:p+2],"big"); p+=1+b[p]; end=p+2+int.from_bytes(b[p:p+2],"big"); p+=2
        while p<end:
            t,n=int.from_bytes(b[p:p+2],"big"),int.from_bytes(b[p+2:p+4],"big")
            if t==0: return b[p+9:p+4+n].decode()
            p+=4+n
    except IndexError: pass
def pipe(a,b):
    try:
        while d:=a.recv(65536): b.sendall(d)
        b.shutdown(socket.SHUT_WR)
    except OSError:
        for x in (a,b):
            try: x.shutdown(2)
            except OSError: pass
def h(c):
    r=b""
    while b"\r\n\r\n" not in r: r+=c.recv(1)
    port=int(r.split()[1].rpartition(b":")[2]); c.sendall(b"HTTP/1.1 200 OK\r\n\r\n")
    b=c.recv(5)
    if b[:1]==b"\x16":
        n=5+int.from_bytes(b[3:5],"big")
        while len(b)<n: b+=c.recv(n-len(b))
        host=sni(b)
    else:
        while b"\r\n\r\n" not in b: b+=c.recv(4096)
        host=next((l.split(b":")[1].strip().decode() for l in b.split(b"\r\n") if l.lower().startswith(b"host:")),None)
    ok=host in ALLOW; print("ALLOW" if ok else "DENY",host,port,flush=True)
    if not ok: c.close(); return
    u=socket.create_connection((host,port),10); u.sendall(b)
    t=threading.Thread(target=pipe,args=(u,c),daemon=True); t.start(); pipe(c,u); t.join(); c.close(); u.close()
while True: threading.Thread(target=h,args=(s.accept()[0],),daemon=True).start()
