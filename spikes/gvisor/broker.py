# stand-in for the broker: HTTP CONNECT proxy on a unix socket, resolves DNS itself, enforces an allowlist
import socket,threading,os
P="/run/broker/b.sock"; os.makedirs("/run/broker",exist_ok=True)
if os.path.exists(P): os.unlink(P)
ALLOW={"proxy.golang.org","pypi.org","files.pythonhosted.org","registry-1.docker.io","auth.docker.io","production.cloudflare.docker.com","production.cloudfront.docker.com"}
s=socket.socket(socket.AF_UNIX); s.bind(P); os.chmod(P,0o777); s.listen(64)
def pipe(a,b):
    try:
        while d:=a.recv(65536): b.sendall(d)
    except OSError: pass
    for x in (a,b):
        try: x.shutdown(2)
        except OSError: pass
def h(c):
    r=b""
    while b"\r\n\r\n" not in r:
        d=c.recv(4096)
        if not d: return
        r+=d
    m,t,_=r.split(b"\r\n")[0].decode().split(); host,_,port=t.rpartition(":")
    ok=m=="CONNECT" and host in ALLOW; print("ALLOW" if ok else "DENY",m,t,flush=True)
    if not ok: c.sendall(b"HTTP/1.1 403 Forbidden\r\n\r\n"); c.close(); return
    u=socket.create_connection((host,int(port)),10); c.sendall(b"HTTP/1.1 200 OK\r\n\r\n")
    threading.Thread(target=pipe,args=(u,c),daemon=True).start(); pipe(c,u)
while True: threading.Thread(target=h,args=(s.accept()[0],),daemon=True).start()
