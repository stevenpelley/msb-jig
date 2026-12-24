#!/bin/bash
# On the machine: a stand-in broker on a Unix socket, then a sandbox with no
# network that has only that socket, then nonet.sh inside it.
cd "$(dirname "$0")"
docker exec gvhost docker rm -f broker >/dev/null 2>&1
docker exec gvhost docker run -d --name broker --network host -v /run/broker:/run/broker -v /spike:/spike:ro python:3.13-alpine python -u /spike/broker.py >/dev/null
./sb.sh runsc-uds legacy tmpfs --network none -v /run/broker:/run/broker -e HTTPS_PROXY=http://127.0.0.1:3128 | tail -1
./in.sh bash /spike/nonet.sh
echo "-- the broker's log"; docker exec gvhost docker logs broker 2>&1 | sort | uniq -c
