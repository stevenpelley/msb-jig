import socket,sys,collections,time,threading
if sys.argv[1]=="--serve":
    s=socket.socket(); s.setsockopt(socket.SOL_SOCKET,socket.SO_REUSEADDR,1); s.bind(("0.0.0.0",9000)); s.listen(512)
    def h(c):
        try:
            c.recv(1); c.sendall(b"x")
            while c.recv(16): pass
        except OSError: pass
        c.close()
    while True: threading.Thread(target=h,args=(s.accept()[0],),daemon=True).start()
h,p,n=sys.argv[1],int(sys.argv[2]),int(sys.argv[3]); e=collections.Counter(); first=None; t=time.time()
for i in range(n):
    try:
        c=socket.create_connection((h,p),3); c.sendall(b"a"); assert c.recv(1)==b"x"; c.close()
    except Exception as x: e[type(x).__name__]+=1; first=i if first is None else first
print(f"{h}:{p} n={n} {n/(time.time()-t):.0f}/s errors={sum(e.values())} {dict(e)} first={first}")
