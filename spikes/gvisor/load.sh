#!/bin/bash
# In the sandbox: connection churn and pgbench. "fix" starts the ARP watcher.
[ "$1" = fix ] && { python3 /spike/arpfix.py >/tmp/arpfix.log 2>&1 & sleep 1; }
cd /project; docker compose up -d --wait 2>&1|tail -1
R="docker run --rm --network project_default -v /spike:/spike:ro python:3.13-alpine python /spike/churn.py"
docker run -d --rm --name churnsrv --network project_default -p 9000:9000 -v /spike:/spike:ro python:3.13-alpine python /spike/churn.py --serve >/dev/null; sleep 2
echo "-- raw TCP, client closes first"; $R churnsrv 9000 15000; $R churnsrv 9000 15000; python3 /spike/churn.py 127.0.0.1 9000 15000
echo "-- pgbench"; docker compose exec -T db pgbench -q -i -s 5 -U postgres postgres >/dev/null 2>&1
P="docker run --rm --network project_default -e PGPASSWORD=pw postgres:17-alpine pgbench -h db -U postgres -n -c 8 -T"
echo "select:";    $P 15 -S postgres 2>&1 | grep -E 'tps|failed|abort|error'
echo "reconnect:"; $P 90 -S -C postgres 2>&1 | grep -E 'processed|tps|failed|abort|error'
docker rm -f churnsrv >/dev/null; docker compose down -v >/dev/null 2>&1
