# client closes first; many short connections (gvisor #16908)
import sys, time, collections, psycopg
dsn,n=sys.argv[1],int(sys.argv[2]); err=collections.Counter(); first=None; t=time.time()
for i in range(n):
    try:
        with psycopg.connect(dsn,connect_timeout=5) as c: c.execute("select 1").fetchone()
    except Exception as e:
        err[str(e).strip().splitlines()[-1][:90]]+=1; first=i if first is None else first
dt=time.time()-t
print(f"churn n={n} {dt:.1f}s {n/dt:.0f}/s errors={sum(err.values())} first={first} {dict(err)}")
