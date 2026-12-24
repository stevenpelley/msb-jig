#!/bin/bash
cd /project; python3 /spike/arpfix.py >/tmp/arpfix.log 2>&1 & sleep 1; cd /project; docker compose up -d --wait 2>&1|tail -1
for i in 1 2 3 4 5; do docker compose restart db >/dev/null 2>&1; s=$(date +%s.%N); until docker compose exec -T api python -c "import socket;socket.create_connection(('db',5432),2)" 2>/dev/null; do sleep .2; done; echo -n "restart db: api->db $(echo $(date +%s.%N) $s|awk '{printf "%.1fs",$1-$2}')   "
docker compose up -d --force-recreate --no-deps api >/dev/null 2>&1;  s=$(date +%s.%N); until curl -sf -m 2 http://127.0.0.1:8080/healthz >/dev/null; do sleep .2; done; echo "recreate api: driver->api $(echo $(date +%s.%N) $s|awk '{printf "%.1fs",$1-$2}')"; done
cat /tmp/arpfix.log; docker compose down -v >/dev/null 2>&1
echo "== full suite with the watcher"; /tests.sh
