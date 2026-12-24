#!/bin/bash
# transparent-run.sh [runtime]: snibroker.py on a socket, then a sandbox with no
# network and only that socket, then transparent.sh inside it.
cd "$(dirname "$0")"
docker exec gvhost docker rm -f broker >/dev/null 2>&1
docker exec gvhost docker run -d --name broker --network host -v /run/broker:/run/broker -v /spike:/spike:ro python:3.13-alpine python -u /spike/snibroker.py >/dev/null
./sb.sh "${1:-runsc-uds}" legacy "${2:-tmpfs}" --network none -v /run/broker:/run/broker | tail -1
./in.sh bash /spike/transparent.sh
echo "-- the broker's log"; docker exec gvhost docker logs broker 2>&1 | sort | uniq -c
