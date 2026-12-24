#!/bin/bash
# Fetch runsc, build the images, and start "gvhost": a privileged container
# with its own dockerd that has runsc registered. Everything runs in there, so
# the machine's own Docker config isn't touched. Remove it with teardown.sh.
set -euo pipefail
cd "$(dirname "$0")"; HERE=$PWD; CACHE=${SPIKE_CACHE:-/tmp/gvisor-spike}; mkdir -p "$CACHE"
VER=20261224.0; ARCH=arm64; SHA=3cd4bdc69211aa6e7cf37b216f38fef88d23a29ba9a1296db3dab90d3dcd1fd9
if [ ! -x "$CACHE/runsc/runsc" ]; then
  curl -fsS -o "$CACHE/runsc.deb" "https://storage.googleapis.com/gvisor/releases/pool/$VER/binary-$ARCH/runsc.deb"
  echo "$SHA  $CACHE/runsc.deb" | sha256sum -c -
  rm -rf "$CACHE/x"; dpkg-deb -x "$CACHE/runsc.deb" "$CACHE/x"; mv "$CACHE/x/usr/bin" "$CACHE/runsc"
fi
docker build -q -t spike-api api
docker build -q -t spike-sandbox -f sandbox.Dockerfile .
docker pull -q postgres:17-alpine; docker pull -q python:3.13-alpine
docker save spike-api postgres:17-alpine python:3.13-alpine -o "$CACHE/images.tar"
docker rm -f gvhost >/dev/null 2>&1 || true
docker run -d --privileged --name gvhost -v gvhost:/var/lib/docker -v "$HERE:/spike:ro" -v "$CACHE:/cache:ro" \
  -v "$CACHE/runsc:/opt/runsc:ro" -v "$HERE/daemon.json:/etc/docker/daemon.json:ro" \
  ${GVHOST_ARGS:-} --entrypoint dind docker:29-dind dockerd -H unix:///var/run/docker.sock >/dev/null
until docker exec gvhost docker info >/dev/null 2>&1; do sleep 1; done
docker save spike-sandbox | docker exec -i gvhost docker load
docker exec gvhost docker load -qi /cache/images.tar
