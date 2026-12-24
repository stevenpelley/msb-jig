#!/bin/bash
cd /project; export PGPASSWORD=pw
wait_ok(){ local t0=$(date +%s.%N); for n in $(seq 45); do if timeout 3 "$@" >/dev/null 2>&1; then echo "$(date +%s.%N) $t0" | awk '{printf "ok after %.1fs\n",$1-$2}'; return; fi; sleep .3; done; echo "NOT ok after $(( $(date +%s)-${t0%.*} ))s"; }
A(){ docker compose exec -T api python -c "import socket;socket.create_connection(('db',5432),2)"; }; export -f A
sed 's/^  api:$/  api:\n    mac_address: "02:42:ac:00:00:03"/; s/^  db:$/  db:\n    mac_address: "02:42:ac:00:00:02"/' compose.yaml > /tmp/mac.yaml
docker compose up -d --wait 2>&1|tail -1
echo "-- A. recreate api, host driver -> 127.0.0.1:8080 (the 'compose up --build api' loop)"
curl -s http://127.0.0.1:8080/x; echo
for i in 1 2; do docker compose up -d --force-recreate --no-deps api >/dev/null 2>&1; echo -n "  driver->api: "; wait_ok curl -sf -m 2 http://127.0.0.1:8080/healthz; echo -n "  api->db: "; wait_ok bash -c A; done
echo "-- B. restart db, flush neighbour cache in api's netns"
docker compose exec -T api true; docker compose restart db >/dev/null 2>&1
pid=$(docker inspect project-api-1 -f '{{.State.Pid}}'); nsenter -t $pid -n ip neigh show 2>&1 | sed 's/^/  neigh: /'; nsenter -t $pid -n ip neigh flush all 2>&1 | sed 's/^/  flush: /'; echo -n "  api->db: "; wait_ok bash -c A
echo "-- C. repeated 'compose run --rm tests' (IP reused, new MAC)"
for i in 1 2 3; do s=$(date +%s); timeout 60 docker compose --profile tests run --rm tests >/tmp/o 2>&1; echo "  rc=$? $(( $(date +%s)-s ))s $(tail -1 /tmp/o|cut -c1-100)"; done
echo "-- D. exec-only control: db postgres restarted in place (docker restart)"
docker compose down -v >/dev/null 2>&1
echo "-- E. pinned mac_address"; docker compose --project-directory /project -f /tmp/mac.yaml up -d --wait 2>&1|tail -1
for i in 1 2; do docker compose restart db >/dev/null 2>&1; echo -n "  restart db, api->db: "; wait_ok bash -c A; docker compose --project-directory /project -f /tmp/mac.yaml up -d --force-recreate --no-deps api >/dev/null 2>&1; echo -n "  recreate api, driver->api: "; wait_ok curl -sf -m 2 http://127.0.0.1:8080/healthz; done
docker compose down -v >/dev/null 2>&1
