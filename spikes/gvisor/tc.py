import subprocess,sys; subprocess.check_call([sys.executable,"-m","pip","install","-q","--root-user-action=ignore","testcontainers[postgres]","psycopg[binary]"])
import time,psycopg; from testcontainers.postgres import PostgresContainer
for i in range(3):
    t=time.time()
    with PostgresContainer("postgres:17-alpine",driver=None) as p:
        print("testcontainers", p.get_connection_url().split("@")[1], psycopg.connect(p.get_connection_url()).execute("select 1").fetchone(), f"{time.time()-t:.1f}s",flush=True)
