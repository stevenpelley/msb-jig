#!/bin/bash
cat > /tmp/p.py <<'P'
import os,time,subprocess,shutil
def T(n,f): s=time.time(); f(); print(f"  {n:34s}{time.time()-s:7.2f}s",flush=True)
D=os.environ["D"]+"/pf"; shutil.rmtree(D,ignore_errors=True); os.makedirs(D)
def w():
    for i in range(10000): open(f"{D}/{i}","w").write("x"*2000)
T("create 10k files",w); T("stat+read 10k files",lambda:[(os.stat(f"{D}/{i}"),open(f"{D}/{i}").read()) for i in range(10000)])
T("500 x fork+exec true",lambda:[subprocess.run(["/bin/true"]) for _ in range(500)])
T("cpu loop",lambda:sum(i*i for i in range(20_000_000))); T("delete 10k",lambda:shutil.rmtree(D))
P
for d in /tmp /bind; do echo " dir $d"; D=$d python3 /tmp/p.py; done
