#!/bin/bash
# In the sandbox, no network and no proxy variables: do unaware clients get out?
env | grep -i proxy && echo "proxy variables are set: the test means nothing"
echo "routes: [$(ip route | tr '\n' ';')]"
python3 /spike/arpfix.py >/dev/null 2>&1 &
python3 /spike/shim.py >/tmp/shim.log 2>&1 & sleep 1
code() { curl -sS -m 15 -o /dev/null -w '%{http_code}' "$@" 2>&1 | tail -1; echo; }
c() { docker run --rm "$@" 2>&1 | tail -1; }
PY="import urllib.request as u;print(u.urlopen('https://proxy.golang.org/',timeout=15).status)"
echo -n "sandbox, https: "; code https://proxy.golang.org/
echo -n "sandbox, plain http: "; code http://deb.debian.org/debian/dists/stable/Release
echo -n "sandbox, denied name: "; code https://example.com/
echo -n "sandbox, a bare address: "; code --connect-timeout 4 https://1.1.1.1/
echo -n "docker pull: "; docker pull -q hello-world 2>&1 | tail -1
echo -n "container, https (default bridge): "; c spike-api python -c "$PY"
echo -n "container, raw TLS socket (no proxy support at all): "; c spike-api python -c "import socket,ssl;s=ssl.create_default_context().wrap_socket(socket.create_connection(('pypi.org',443),15),server_hostname='pypi.org');print(s.version())"
echo -n "container, denied name: "; c spike-api python -c "import urllib.request as u;u.urlopen('https://example.com/',timeout=10)"
docker network create t >/dev/null
echo -n "container, https (user network, Docker's DNS): "; c --network t spike-api python -c "$PY"
docker run -d --rm --name web --network t spike-api python -m http.server 8000 >/dev/null; sleep 2
echo -n "container to container by name, plain http: "; c --network t spike-api python -c "import urllib.request as u;print(u.urlopen('http://web:8000/',timeout=10).status)"
echo -n "container, a service that doesn't exist: "; c --network t spike-api python -c "import socket;socket.gethostbyname('nosuch')"
docker rm -f web >/dev/null
echo -n "build with pip install: "
printf 'FROM python:3.13-alpine\nRUN pip install -q --no-cache-dir six && python -c "import six;print(six.__version__)"\n' | docker build -q --no-cache - 2>&1 | tail -1
echo "-- Compose checks"; sed "/churn/d;/restart/d;/second/d;/again/d" /spike/tests.sh > /tmp/short.sh; bash /tmp/short.sh
echo "-- shim log"; tail -5 /tmp/shim.log
