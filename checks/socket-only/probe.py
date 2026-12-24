# In the sandbox: probe.py <what> [args]. Prints a result; exits 1 on failure.
import socket,ssl,struct,sys,threading,time,urllib.request
def get(url,timeout=20): return urllib.request.urlopen(url,timeout=timeout)
def question(name): return b"\x12\x34\x01\x00\x00\x01"+b"\0"*6+b"".join(bytes([len(l)])+l.encode() for l in name.split("."))+b"\0\0\1\0\1"
def query(server,name,timeout=4):
    q=question(name)
    s=socket.socket(socket.AF_INET,socket.SOCK_DGRAM); s.settimeout(timeout); s.sendto(q,(server,53)); r=s.recv(4096)
    return struct.unpack(">H",r[6:8])[0]
def rate(n,t): return f"{n/1e6/t:.0f} MB/s"
what,*a=sys.argv[1:]
try:
    if what=="resolve": print(socket.gethostbyname(a[0]))
    elif what=="https": print(get("https://"+a[0]+"/").status)
    elif what=="tcp":   # reached only if something answers: a runtime may accept, then reset
        s=socket.create_connection((a[0],int(a[1])),4); s.settimeout(4); s.sendall(b"GET / HTTP/1.0\r\n\r\n"); d=s.recv(99)
        print("answered" if d else "connected, then closed with no data",d[:20]); sys.exit(not d)
    elif what=="dns":   # answers from a server other than ours
        n=query(a[0],a[1]); print(n,"answers"); sys.exit(0 if n else 1)
    elif what=="sni":   # TLS for a[1] at the address a[0], without DNS
        s=ssl.create_default_context().wrap_socket(socket.create_connection((a[0],443),10),server_hostname=a[1]); print(s.version())
    elif what=="dnstcp":
        s=socket.create_connection((a[0],53),4); q=question(a[1]); s.sendall(struct.pack(">H",len(q))+q); r=s.recv(4096); n=struct.unpack(">H",r[8:10])[0]
        print(n,"answers"); sys.exit(n<1)
    elif what=="listen":
        for p in map(int,a): s=socket.socket(); s.bind(("0.0.0.0",p)); s.listen()
        print("yes")
    elif what=="download":
        t=time.time(); n=0; r=get("http://speed.test/zeros?n="+a[0],300)
        while d:=r.read(1<<20): n+=len(d)
        print(rate(n,time.time()-t)); sys.exit(n!=int(a[0]))
    elif what=="raw":   # the same without the helper's relay
        sys.argv[1]=a[1]; sys.path.insert(0,"/tmp"); import helper
        u=helper.connect("198.18.0.1:80"); u.sendall(f"GET /zeros?n={a[0]} HTTP/1.0\r\nHost: speed.test\r\n\r\n".encode()); t=time.time(); n=0
        while d:=u.recv(262144): n+=len(d)
        print(rate(n,time.time()-t)); sys.exit(n<int(a[0]))
    elif what=="upload":
        n=int(a[0]); t=time.time(); got=urllib.request.urlopen("http://speed.test/sink",data=bytes(n),timeout=300).read()
        print(rate(n,time.time()-t)); sys.exit(int(got)!=n)
    elif what=="many":  # a[0] requests, a[1] at a time
        total,par=map(int,a); left=iter(range(total)); lock=threading.Lock(); bad=[]
        def w():
            while True:
                with lock:
                    if next(left,None) is None: return
                try: assert get("http://speed.test/zeros?n=1000",30).read()==bytes(1000)
                except Exception as e: bad.append(repr(e))
        t=time.time(); ts=[threading.Thread(target=w) for _ in range(par)]; [x.start() for x in ts]; [x.join() for x in ts]
        print(f"{total/(time.time()-t):.0f}/s, {len(bad)} failed {bad[:1] or ''}"); sys.exit(bool(bad))
    elif what=="stream": # a[0] ticks 100 ms apart, after a[1] s of silence
        r=get(f"http://speed.test/ticks?n={a[0]}&quiet={a[1]}",120); last=None; gap=0; n=0
        while r.readline():
            now=time.time(); gap=max(gap,now-last) if last else 0; last=now; n+=1
        print(f"{n} ticks, longest gap {gap*1000:.0f} ms"); sys.exit(n!=int(a[0]) or gap>1)
except SystemExit: raise
except Exception as e: print(repr(e)); sys.exit(1)
