#!/bin/bash
# usage: tests.sh ; runs in the sandbox, next to dockerd
export PGPASSWORD=pw; cd /project
t(){ local n="$1"; shift; local s=$(date +%s.%N); local o; if o=$(timeout ${T:-60} "$@" 2>&1); then r=PASS; else r="FAIL($?)"; fi; printf '%-9s %-44s %5.1fs  %s\n' "$r" "$n" "$(echo "$(date +%s.%N) $s"|awk '{print $1-$2}')" "$(echo "$o"|tail -1|cut -c1-150)"; }
T=120 t "compose up --wait (depends_on healthy)" docker compose up -d --wait
t "S1 host driver -> localhost:5432"   psql -h localhost -U postgres -tAc 'select x from seeded'
t "S1 host driver -> 127.0.0.1:5432"   psql -h 127.0.0.1 -U postgres -tAc 'select x from seeded'
IP=$(docker inspect project-db-1 -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}')
t "S1 host driver -> container IP"     psql -h $IP -U postgres -tAc 'select x from seeded'
t "S2 test container -> api -> db by name" docker compose --profile tests run --rm tests
t "S3 host driver -> 127.0.0.1:8080 api -> db" curl -sSf -m 10 http://127.0.0.1:8080/s3
t "S3 host driver -> localhost:8080"   curl -sSf -m 10 http://localhost:8080/s3
t "container DNS: external name"       docker compose exec -T api python -c "import socket;print(socket.gethostbyname('proxy.golang.org'))"
t "container egress HTTPS"             docker compose exec -T api python -c "import urllib.request as u;print(u.urlopen('https://proxy.golang.org/',timeout=10).status)"
t "container DNS: unknown name -> NXDOMAIN" docker compose exec -T api sh -c '! python -c "import socket;socket.gethostbyname(\"nope\")"'
t "random published port (testcontainers)" bash -c 'docker run -d --rm --name rnd -p 0:8080 -e DSN=x spike-api >/dev/null; sleep 2; p=$(docker port rnd 8080|head -1|sed s/.*://); curl -sSf -m 5 http://localhost:$p/healthz; r=$?; docker rm -f rnd >/dev/null; exit $r'
t "container -> published port via host gateway" docker run --rm --add-host host.docker.internal:host-gateway spike-api python -c "import urllib.request as u,psycopg;print(psycopg.connect('host=host.docker.internal user=postgres password=pw connect_timeout=5').execute('select 1').fetchone())"
t "docker.sock mounted in a container" docker run --rm -v /var/run/docker.sock:/s spike-api python -c "import socket;s=socket.socket(socket.AF_UNIX);s.connect('/s');s.send(b'GET /_ping HTTP/1.0\r\n\r\n');print(s.recv(99)[:15])"
t "db restart keeps data + DNS"        bash -c 'docker compose restart db && docker compose up -d --wait && curl -sSf -m 10 http://127.0.0.1:8080/after'
t "docker build (BuildKit, RUN w/ network)" docker build --no-cache -t inner-build /api
T=200 t "churn: container -> db by name, 3000" docker compose exec -T api python /app/churn.py "host=db user=postgres password=pw" 3000
t "second compose project in parallel" bash -c 'sed "s/5432:5432/5433:5432/;s/8080:8080/8081:8080/" compose.yaml >/tmp/c2.yaml; docker compose --project-directory /project -p two -f /tmp/c2.yaml up -d --wait && curl -sSf -m 10 http://127.0.0.1:8081/two && docker compose -p two -f /tmp/c2.yaml down -v'
t "compose down -v"                    docker compose down -v
t "up again after down (stale rules?)" bash -c 'docker compose up -d --wait && curl -sSf -m 10 http://127.0.0.1:8080/again && psql -h 127.0.0.1 -U postgres -tAc "select x from seeded"'
docker compose down -v >/dev/null 2>&1
