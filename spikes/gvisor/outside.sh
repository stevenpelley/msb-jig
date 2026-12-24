#!/bin/bash
cp -r /spike/project /tmp/pA 2>/dev/null; cd /tmp/pA
for rt in runc runsc runsc-hostnet; do echo "== runtime $rt"
 sed "s/^    image:/    runtime: $rt\n    image:/" compose.yaml > c.yaml
 docker compose -f c.yaml up -d --wait 2>&1 | tail -1
 echo -n "db by name from api: "; docker compose -f c.yaml exec -T api python -c "import socket;print(socket.gethostbyname('db'))" 2>&1 | tail -1
 echo -n "external name: "; docker compose -f c.yaml exec -T api python -c "import socket;print(socket.gethostbyname('proxy.golang.org'))" 2>&1 | tail -1
 echo -n "host->api->db: "; wget -qO- -T 10 http://127.0.0.1:8080/x 2>&1 | tail -1; echo
 docker compose -f c.yaml down -v >/dev/null 2>&1
done
