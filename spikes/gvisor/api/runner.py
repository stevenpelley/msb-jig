# in-network integration tests: uses service names only
import urllib.request, psycopg, socket
print("dns db ->",socket.gethostbyname("db"),"api ->",socket.gethostbyname("api"))
for i in range(20): r=urllib.request.urlopen("http://api:8080/x",timeout=10).read()
print("api:",r); print("db:",psycopg.connect("host=db user=postgres password=pw").execute("select count(*) from hits").fetchone())
