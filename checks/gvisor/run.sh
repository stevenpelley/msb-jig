#!/bin/bash
# run.sh [runtime]: a gVisor sandbox with no network, whose only way out is
# the real broker's socket (`<cli> broker`), with the real helper
# (guest/helper.py) and Docker inside it. docs/broker-split.md, step 4.
# runtime: runsc-uds (default), or runc as the control.
#
# Needs Docker and Go on an arm64 Linux machine; the gVisor side is
# spikes/gvisor/'s (setup.sh, daemon.json, the sandbox's image). It uses no
# credentials and writes to no provider. KEEP=1 leaves everything running.
set -uo pipefail
cd "$(dirname "$0")/../.." || exit 1
SPIKE=spikes/gvisor TMP=$(mktemp -d /tmp/gvisor-check.XXXX)
export JIG_STATE=$TMP/state JIG_LAYERS= JIG_GITHUB_USER=nobody JIG_GITHUB_TOKEN_COMMAND="echo none"
SOCKETS=$JIG_STATE/box/socket FAILED=0 BROKER=
finish() {
  [ -n "$BROKER" ] && [ -z "${KEEP:-}" ] && kill "$BROKER" 2>/dev/null
  [ -n "${KEEP:-}" ] && { echo "kept: gvhost, $TMP"; return; }
  docker rm -f gvhost >/dev/null 2>&1; rm -rf "$TMP"
}
trap finish EXIT
IN="docker exec gvhost docker exec sb"
broker() { "$TMP/cli" broker box >"$TMP/out" 2>>"$TMP/log" & BROKER=$!; for _ in $(seq 50); do [ -S "$SOCKETS/broker.sock" ] && return; sleep .1; done; cat "$TMP/out" "$TMP/log"; exit 1; }
# check <what> <pattern> <command...>: its output's last line must match.
check() {
  local what=$1 want=$2 out; shift 2
  out=$(timeout 180 "$@" 2>&1 | tail -1 | cut -c1-150)
  if [[ $out =~ $want ]]; then printf 'PASS  %-52s %s\n' "$what" "$out"; else printf 'FAIL  %-52s %s\n' "$what" "$out"; FAILED=$((FAILED+1)); fi
}

go build -o "$TMP/cli" ./checks/gvisor/broker || exit 1
broker
echo "-- setting up gVisor (a few minutes the first time)"
GVHOST_ARGS="-v $SOCKETS:/run/broker -v $PWD/guest:/guest:ro -v $JIG_STATE/box/broker-ca/ca.pem:/ca.pem:ro -v $PWD/checks/gvisor:/check:ro" \
  $SPIKE/setup.sh >"$TMP/setup.log" 2>&1 || { tail -20 "$TMP/setup.log"; exit 1; }
$SPIKE/sb.sh "${1:-runsc-uds}" legacy tmpfs --network none -v /run/broker:/run/broker -v /guest:/guest:ro -v /check:/check:ro \
  -v /ca.pem:/usr/local/share/ca-certificates/broker.crt:ro >"$TMP/sb.log" 2>&1 || { cat "$TMP/sb.log"; exit 1; }
$IN update-ca-certificates >/dev/null 2>&1
echo "kernel: $($IN dmesg 2>/dev/null | head -1)"
docker exec -d gvhost docker exec sb sh -c 'python3 /guest/helper.py unix:/run/broker/broker.sock >/tmp/helper.log 2>&1'
docker exec -d gvhost docker exec sb python3 /spike/arpfix.py
sleep 3

PY='import urllib.request as u,sys;print(u.urlopen(sys.argv[1],timeout=15).status)'
CODE=(curl -sS -m 15 -o /dev/null -w '%{http_code}')
echo "-- the sandbox"
check "the helper is up" "helper ready" $IN cat /tmp/helper.log
check "no route out, no proxy variables" '^none$' $IN sh -c 'env | grep -i proxy || ip route | grep default || echo none'
check "HTTPS" '^200$' $IN "${CODE[@]}" https://pypi.org/simple/six/
check "a brokered host: the broker's certificate and rules" 'msb-jig broker: merging is never' $IN curl -sS -m 15 -X PUT https://api.github.com/repos/o/r/pulls/1/merge
check "a brokered host over plain HTTP: refused" 'use https' $IN curl -sS -m 15 http://api.github.com/
check "a host that isn't allowed: no such name" 'Could not resolve' $IN curl -sS -m 15 https://example.com/
check "the same, skipping DNS: refused" 'curl: \((35|56)\)' $IN curl -sS -m 15 --resolve example.com:443:198.18.0.1 https://example.com/
check "a bare address: unreachable" 'curl: \(7\)' $IN curl -sS -m 5 https://1.1.1.1/
echo "-- containers in it"
check "docker pull" 'hello-world' $IN docker pull -q hello-world
check "HTTPS, default bridge" '^200$' $IN docker run --rm spike-api python -c "$PY" https://pypi.org/simple/six/
$IN docker network create t >/dev/null
check "HTTPS, a network of its own (Docker's DNS)" '^200$' $IN docker run --rm --network t spike-api python -c "$PY" https://pypi.org/simple/six/
check "a host that isn't allowed" 'Name (does|or)' $IN docker run --rm --network t spike-api python -c "$PY" https://example.com/
$IN docker network create --internal shut >/dev/null
check "an --internal network: nothing out" 'Try again|unreachable' $IN docker run --rm --network shut spike-api python -c "$PY" https://pypi.org/simple/six/
check "a container published on port 80" '^200$' $IN sh -c 'docker run -d --rm --name web -p 80:8000 spike-api python -m http.server 8000 >/dev/null; sleep 3; curl -sS -m 10 -o /dev/null -w "%{http_code}\n" http://127.0.0.1/'
check "  and HTTP out still reaches the broker" 'use https' $IN curl -sS -m 15 http://api.github.com/
check "  and by name from another container" '^200$' $IN sh -c 'docker network connect t web; sleep 1; docker run --rm --network t spike-api python -c "$0" http://web:8000/' "$PY"
$IN docker rm -f web >/dev/null
check "pip install in an image build" '^sha256:' $IN sh -c 'printf "FROM python:3.13-alpine\nRUN pip install -q --no-cache-dir six && python -c \"import six\"\n" | docker build -q --no-cache -'
echo "-- while it runs"
check "a host before it's allowed" 'Could not resolve' $IN curl -sS -m 15 https://www.iana.org/
echo 'hosts: [www.iana.org]' >"$JIG_STATE/allowlist.yaml"; sleep 3
check "  its name after: the helper's address" '^198\.18\.0\.1' $IN getent ahostsv4 www.iana.org
kill "$BROKER"; wait "$BROKER" 2>/dev/null; sleep 1
check "the broker stopped: fails at once" 'curl: \(6\)' $IN curl -sS -m 5 https://pypi.org/simple/six/
broker
check "  and after it restarts, HTTPS again" '^200$' $IN "${CODE[@]}" https://pypi.org/simple/six/
$IN pkill -f helper.py; sleep 1
docker exec -d gvhost docker exec sb sh -c 'python3 /guest/helper.py unix:/run/broker/broker.sock >/tmp/helper2.log 2>&1'; sleep 3
check "the helper restarted: HTTPS" '^200$' $IN "${CODE[@]}" https://pypi.org/simple/six/
check "  and from a container" '^200$' $IN docker run --rm spike-api python -c "$PY" https://pypi.org/simple/six/
check "refusals recorded" 'example.com' sh -c "'$TMP/cli' denied box | grep example.com | tail -1"
echo "-- Compose (spikes/gvisor/tests.sh)"
$IN /tests.sh | tee "$TMP/compose"
FAILED=$((FAILED + $(grep -c '^FAIL' "$TMP/compose")))
echo; echo "helper's log:"; $IN sh -c 'cat /tmp/helper.log /tmp/helper2.log | sort | uniq -c | tail -8'
grep '"dial failed"' "$TMP/log" | tail -3
[ "$FAILED" = 0 ] && echo "all passed" || { echo "$FAILED failed"; exit 1; }
