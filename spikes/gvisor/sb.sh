#!/bin/bash
# sb.sh <runtime> <MODE> <STORE> [docker run args]: (re)start the sandbox "sb"
# in gvhost, with dockerd inside it, and load the test images.
# runtime: runc (control) or a name in daemon.json. MODE, STORE: see inner.sh.
rt=$1 mode=$2 store=$3; shift 3
docker exec gvhost docker rm -f sb >/dev/null 2>&1
P="--cap-add all --security-opt seccomp=unconfined"; [ "$rt" = runc ] && P="--privileged -v /var/lib/docker"
docker exec gvhost docker run -d --name sb --runtime "$rt" $P -e MODE="$mode" -e STORE="$store" -v /spike:/spike:ro \
  -v /spike/project:/project -v /spike/api:/api:ro -v /cache/images.tar:/images.tar:ro "$@" spike-sandbox >/dev/null
for i in $(seq 40); do docker exec gvhost docker exec sb docker info >/dev/null 2>&1 && break; sleep 1; done
docker exec gvhost docker exec sb docker info >/dev/null 2>&1 || { echo "dockerd didn't start:"; docker exec gvhost docker logs sb 2>&1 | tail -3; exit 1; }
docker exec gvhost docker exec sb docker load -qi /images.tar
