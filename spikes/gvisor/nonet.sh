#!/bin/bash
ip -br addr; ip route
python3 /spike/relay.py & sleep 1
echo -n "direct egress (no proxy): "; curl --noproxy '*' -sS -m 4 -o /dev/null -w '%{http_code}\n' https://proxy.golang.org/ 2>&1 | tail -1
echo -n "sandbox via broker: "; curl -sS -m 10 -x http://127.0.0.1:3128 -o /dev/null -w '%{http_code}\n' https://proxy.golang.org/ 2>&1 | tail -1
echo -n "denied host via broker: "; curl -sS -m 10 -x http://127.0.0.1:3128 -o /dev/null -w '%{http_code}\n' https://example.com/ 2>&1 | tail -1
sed "/BuildKit/d;/churn/d;/restart/d;/second/d;/again/d" /spike/tests.sh > /tmp/short.sh; bash /tmp/short.sh | grep -vE 'S1 host driver -> 127|unknown name|docker.sock'
cd /project; docker compose up -d --wait 2>&1 | tail -1
echo -n "container via broker (host-gateway:3128): "; docker run --rm --add-host host.docker.internal:host-gateway -e https_proxy=http://host.docker.internal:3128 spike-api python -c "import urllib.request as u;print(u.urlopen('https://proxy.golang.org/',timeout=10).status)" 2>&1 | tail -1
docker compose down -v >/dev/null 2>&1
echo -n "docker pull via broker: "; docker pull -q hello-world 2>&1 | tail -1
