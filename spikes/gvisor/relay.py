# in the sandbox: TCP :3128 on all addresses -> broker unix socket
import socket,threading
s=socket.socket(); s.setsockopt(socket.SOL_SOCKET,socket.SO_REUSEADDR,1); s.bind(("0.0.0.0",3128)); s.listen(64)
def pipe(a,b):
    try:
        while d:=a.recv(65536): b.sendall(d)
    except OSError: pass
    for x in (a,b):
        try: x.shutdown(2)
        except OSError: pass
def h(c):
    u=socket.socket(socket.AF_UNIX); u.connect("/run/broker/b.sock")
    threading.Thread(target=pipe,args=(u,c),daemon=True).start(); pipe(c,u)
while True: threading.Thread(target=h,args=(s.accept()[0],),daemon=True).start()
