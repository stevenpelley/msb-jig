#!/bin/bash
# after restarting db, when does each path recover?
cd /project; export PGPASSWORD=pw; docker compose up -d --wait 2>&1 | tail -1
ip(){ docker inspect project-db-1 -f '{{range .NetworkSettings.Networks}}{{.IPAddress}} {{.MacAddress}}{{end}}'; }
probe(){ docker compose exec -T api python - <<'P' 2>&1 | tail -1
import socket,time
t=time.time(); o=[]
for label,f in (("dns",lambda:socket.gethostbyname("db")),("tcp",lambda:socket.create_connection(("db",5432),3).close() or "ok")):
    s=time.time()
    try: o.append(f"{label}={f()} {time.time()-s:.2f}s")
    except Exception as e: o.append(f"{label}={e!r} {time.time()-s:.2f}s")
print(" | ".join(o))
P
}
for how in "restart" "stop/start" "force-recreate"; do for k in 1 2 3; do
 echo "== $how #$k   before: $(ip)"; probe
 case $how in restart) docker compose restart db;; stop/start) docker compose stop db; docker compose start db;; *) docker compose up -d --force-recreate --no-deps db;; esac >/dev/null 2>&1
 t0=$(date +%s); echo "   after: $(ip)"
 for n in $(seq 15); do r=$(probe); echo "   +$(( $(date +%s)-t0 ))s $r"; [[ $r == *tcp=ok* ]] && break; docker compose exec -T api cat /proc/net/arp 2>/dev/null | tail -n +2 | sed 's/^/      arp: /'; sleep 1; done
done; done
docker compose down -v >/dev/null 2>&1
