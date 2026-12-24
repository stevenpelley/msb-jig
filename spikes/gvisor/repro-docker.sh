#!/bin/sh
# dockerd running, in the sandbox
docker network create n >/dev/null
docker run -d --name srv --network n python:3.13-alpine python -m http.server 80 >/dev/null
docker run -d --name cli --network n python:3.13-alpine sleep 1d >/dev/null
try() { docker exec cli python -c "import socket;socket.create_connection(('srv',80),2)" 2>/dev/null; }
sleep 2; try && echo "before restart: ok"
docker restart -t 0 srv >/dev/null; sleep 1
s=$(date +%s); until try; do sleep 1; done; echo "after restart: ok after $(( $(date +%s)-s ))s"
docker rm -f srv cli >/dev/null; docker network rm n >/dev/null
