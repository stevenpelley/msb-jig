#!/usr/bin/env bash
# mac-check.sh: on the Mac, build a track's command from this checkout and
# check a new microsandbox sandbox end to end: the providers you're logged in
# to, packages, Docker, what the broker refuses, and a restart.
#
#   TRACK=<dir> bash checks/mac-check.sh [sandbox-name]
#
#   TRACK=<dir>          the track's main package (docs/tracks.md), in its own
#                        module, such as ~/repos/x/cmd/<cli>
#   MODE=proxy|socket    the broker's mode; default proxy. The sandbox's default
#                        name is <mode>-check
#   GITHUB_REPO=<owner>/<repo>, GITLAB_REPO=<group>/<project>
#                        where to try pushes; without one, that check is skipped
#   KEEP=1               keep the sandbox afterwards
#   YES=1                replace a sandbox of that name without asking
#
# It builds in a temporary folder with a go.work of its own, so the track's
# installed command, its go.work and its go.mod stay as they are. It uses that
# command's logins and settings (~/.<cli>), and removes only the sandbox it
# made.
#
# It reads from the providers. It writes to them only this: a branch
# agent/<user>/mac-check-<time>, at a commit the repository already has,
# pushed to GITHUB_REPO and GITLAB_REPO and deleted again. It also tries a
# PR merge and a push to another branch, which the broker must refuse. With
# a Claude login it sends two prompts. With a Tailscale login and MODE=socket
# the sandbox gets a device in your tailnet, which stays until you prune it.
set -uo pipefail

MODE=${MODE:-proxy}
case $MODE in proxy | socket) ;; *) echo "MODE=$MODE: want proxy or socket" >&2; exit 1 ;; esac
NAME=${1:-$MODE-check}
MSBJIG=$(cd "$(dirname "$0")/.." && pwd) || exit 1
[ -n "${TRACK:-}" ] || { echo "set TRACK to the folder of the track's main package (docs/tracks.md)" >&2; exit 1; }
TRACK=$(cd "$TRACK" && pwd) || exit 1
TMP=$(mktemp -d "${TMPDIR:-/tmp}/mac-check.XXXXXX")
BIN=$TMP/$(basename "$TRACK")
GITHUB_REPO=${GITHUB_REPO:-} GITLAB_REPO=${GITLAB_REPO:-}
BRANCH=mac-check-$(date +%Y%m%d-%H%M%S)

pass=0 fail=0 failed=()
ok()   { printf '  \033[32mPASS\033[0m %s\n' "$1"; pass=$((pass + 1)); }
bad()  { printf '  \033[31mFAIL\033[0m %s\n' "$1"; fail=$((fail + 1)); failed+=("$1"); }
skip() { printf '  \033[33mSKIP\033[0m %s\n' "$1"; }
step() { printf '\n== %s\n' "$*"; }
die()  { printf '\033[31m%s\033[0m\n' "$*" >&2; exit 1; }
# limit <seconds> <command...>: run it with no stdin, killed after
# <seconds> (macOS has no timeout(1)); 124 if it was.
limit() {
  local n=$1; shift
  "$@" </dev/null 3>&- 4>&- & local pid=$! t=0
  while kill -0 "$pid" 2>/dev/null; do
    sleep 1; t=$((t + 1))
    if [ "$t" -ge "$n" ]; then
      kill "$pid" 2>/dev/null; sleep 1; kill -9 "$pid" 2>/dev/null
      wait "$pid" 2>/dev/null; echo "timed out after ${n}s: $*" >&2; return 124
    fi
  done
  wait "$pid"
}
# check <description> <command...>: passes if the command succeeds within
# CHECK_TIMEOUT seconds (default 90).
check() { local d=$1; shift; if limit "${CHECK_TIMEOUT:-90}" "$@" >"$TMP/out" 2>&1; then ok "$d"; else bad "$d"; sed 's/^/       /' "$TMP/out" | tail -5; return 1; fi; }
# guest [-u agent] <script>: run a bash script in the sandbox (root by default).
guest() { if [ "$1" = -u ]; then msb exec -u "$2" "$NAME" -- bash -lc "$3"; else msb exec "$NAME" -- bash -lc "$1"; fi; }

# On any exit, an interrupt included: remove what this run made.
made='' pushed=''
cleanup() {
  if [ -n "$pushed" ]; then
    limit 60 guest -u agent "cd /tmp/mac-check && git push -q $pushed" >/dev/null 2>&1 ||
      echo "  a pushed branch may be left; delete it with: git push $pushed" >&2
    pushed=''
  fi
  [ -n "$made" ] || return 0
  if [ -n "${KEEP:-}" ]; then
    echo "  kept: $BIN ssh $NAME; remove with $BIN rm -f $NAME"
  else
    "$BIN" rm -f "$NAME" && echo "  removed $NAME" && made=''
  fi
}
finish() {
  local rc=$?
  trap - EXIT
  exec 1>&3 2>&4 # an interrupt can come inside a check, whose output is a file
  [ -n "$cleaned" ] || cleanup
  # A sandbox still there has its supervisor running from BIN.
  [ -n "$made" ] || rm -rf "$TMP"
  exit "$rc"
}
cleaned=''
exec 3>&1 4>&2
trap finish EXIT
trap 'exit 130' INT TERM

step "Tools"
command -v go >/dev/null || die "go not found"
command -v msb >/dev/null || die "msb not found (brew install microsandbox)"
echo "  $(go version)"

export GOWORK=off # not one of a folder above
cd "$MSBJIG" || exit 1
echo "  msb-jig $(git log --oneline -1), in $MSBJIG"
WANT_MSB=$(go list -m -f '{{.Version}}' github.com/superradcompany/microsandbox/sdk/go | tr -d v)
msbv=$(msb --version 2>&1 | grep -Eo '[0-9]+\.[0-9]+\.[0-9]+' | head -1)
if [ "$msbv" = "$WANT_MSB" ]; then ok "msb $msbv"
else skip "msb is $msbv; the Go SDK is $WANT_MSB's (0.8.7 worked with it, 2026-12-24)"; fi

step "msb-jig: vet and tests"
check "gofmt" bash -c 'test -z "$(gofmt -l .)"'
check "go vet" go vet ./...
check "go test" go test ./...
uses_tailnet=$(grep -l 'msb-jig/tailnet"' "$TRACK"/*.go 2>/dev/null)
if [ -n "$uses_tailnet" ]; then check "go test, tailnet/" bash -c 'cd tailnet && go vet . && go test .'; fi

step "The track's command: build"
cd "$TRACK" || exit 1
mod=$(go list -m -f '{{.Dir}}') && [ -n "$mod" ] || die "$TRACK isn't in a Go module"
mods=("$mod" "$MSBJIG")
[ -z "$uses_tailnet" ] || mods+=("$MSBJIG/tailnet") # a module of its own
gov=$(for m in "${mods[@]}"; do (cd "$m" && go list -m -f '{{.GoVersion}}'); done | sort -V | tail -1)
{ printf 'go %s\n\nuse (\n' "$gov"; printf '\t"%s"\n' "${mods[@]}"; printf ')\n'; } >"$TMP/go.work"
export GOWORK=$TMP/go.work
check "build $TRACK with this msb-jig" go build -o "$BIN" . || die "no build, nothing to check"
used=$(go list -m -f '{{.Dir}}' github.com/stevenpelley/msb-jig 2>/dev/null)
if [ "$used" = "$MSBJIG" ]; then ok "the build uses $MSBJIG"; else die "the build uses msb-jig from ${used:-?}, not $MSBJIG"; fi
# The command's name is the track's (Track.Name), whatever its folder's is.
CLI=$("$BIN" help 2>&1 | sed -n 's/^usage: \([a-z0-9-]*\).*/\1/p' | head -1)
[ -n "$CLI" ] || die "can't read the command's name from its usage"
STATE=${JIG_STATE:-$HOME/.$CLI}/$NAME
echo "  the command is $CLI; its state is in $(dirname "$STATE")"

step "Providers the broker uses ($CLI login)"
logins=$(limit 60 "$BIN" login 2>&1); sed 's/^/  /' <<<"$logins"
# "github  <user> on <host>, ..." when logged in.
user() { sed -n "s/^$1  *\([^ ]*\) on .*/\1/p" <<<"$logins"; }
GITHUB_USER=${JIG_GITHUB_USER:-$(user github)} GITLAB_USER=${JIG_GITLAB_USER:-$(user gitlab)}

step "Sandbox $NAME (new, JIG_BROKER_MODE=$MODE)"
unset JIG_PLAIN_IMAGE JIG_IMAGE
export JIG_BROKER_MODE=$MODE
echo "  (create builds its image on the Mac first, with Docker or Podman, cached when unchanged, and says from which Dockerfile)"
if msb inspect "$NAME" >/dev/null 2>&1; then
  a=${YES:+y}
  [ -n "$a" ] || read -r -p "  $NAME exists. Remove it and make a new one? [y/N] " a
  [ "$a" = y ] || die "stopping: pick another name (bash mac-check.sh <name>)"
  "$BIN" rm -f "$NAME" || die "rm failed"
fi
logoff=$( [ -f "$STATE/run.log" ] && wc -c <"$STATE/run.log" | tr -d ' ' || echo 0)
# rm keeps denials.jsonl, so earlier sandboxes of this name are in it too:
# read only what this run adds.
denoff=$( [ -f "$STATE/denials.jsonl" ] && wc -c <"$STATE/denials.jsonl" | tr -d ' ' || echo 0)
# Settings of this sandbox's own, in a jig.yaml that wins over yours: with a
# Claude login, the broker holds its credential, or claude couldn't run
# unattended.
mkdir -p "$TMP/create"
if grep -E '^claude ' <<<"$logins" | grep -qv 'not logged in'; then echo 'agent_login: broker' >"$TMP/create/jig.yaml"; fi
# One more allowed host, for this start only: the later start is without it.
EXTRA=www.iana.org
printf 'hosts: [%s]\n' "$EXTRA" >"$TMP/layer.yaml"
t0=$SECONDS
made=1
(cd "$TMP/create" && JIG_LAYERS="${JIG_LAYERS:-} $TMP/layer.yaml" "$BIN" create "$NAME" 3>&- 4>&-) || die "create failed; see $STATE/run.log"
echo "  create took $((SECONDS - t0))s; from run.log:"
# The supervisor's milestones this start (slog JSON: time, msg, components).
tail -c +"$((logoff + 1))" "$STATE/run.log" |
  grep -E '"msg":"(broker proxy ready|broker ready|sandbox running|provisioning the guest[^"]*|provisioned|ready|the image was built[^"]*|the sandbox.s image has nothing[^"]*)"|^\[provision\] .* took ' |
  sed -E -e 's/.*"time":"([^"]*)".*"msg":"([^"]*)"(.*"components":"([^"]*)")?(.*"seconds":([0-9.]+))?.*/    \1  \2 \4 \6/' -e 's/^\[provision\] /      /'
echo "  provisioning output: tail -c +$((logoff + 1)) $STATE/run.log | less"
check "saved mode is $MODE" grep -qx "$MODE" "$STATE/broker-mode"
if [ "$MODE" = proxy ]; then
  check "no broker.sock on the Mac" test ! -e "$STATE/broker.sock"
else
  check "broker.sock on the Mac, and no proxy port" test -S "$STATE/broker.sock" -a ! -e "$STATE/proxy-port"
fi

step "Guest: no broker plumbing"
check "/etc/hosts has no broker.internal name" guest '! grep -q broker.internal /etc/hosts'
check "no socat running" guest '! pgrep -x socat'
check "broker CA trusted" guest 'ls /usr/local/share/ca-certificates/ | grep -q msb-jig'
check "no GH_HOST, ANTHROPIC_BASE_URL or insteadOf" guest -u agent \
  '[ -z "${GH_HOST:-}" ] && [ -z "${ANTHROPIC_BASE_URL:-}" ] && ! git config --global --get-regexp "^url\..*insteadof"'
env=$(limit 60 guest -u agent 'env' 2>/dev/null)
if grep -q '^HOME=' <<<"$env"; then ok "read the guest's environment"; else bad "read the guest's environment (provider checks below will all skip)"; fi
has() { grep -q "^$1=" <<<"$env"; }
envis() { grep -qx "$1" <<<"$env"; }

# pushes <provider> <url> <user>: push the default branch's commit to a new
# agent branch and delete it; a push outside agent/<user>/ is refused.
pushes() {
  [ -z "$pushed" ] || { limit 60 guest -u agent "cd /tmp/mac-check && git push -q $pushed" >/dev/null 2>&1; pushed=''; }
  local ref=refs/heads/agent/$3/$BRANCH
  check "$1: fetch $2" guest -u agent \
    "rm -rf /tmp/mac-check && git init -q /tmp/mac-check && cd /tmp/mac-check && git fetch -q --depth 1 $2 HEAD" || return
  check "$1: a push outside agent/$3/ is refused by the broker" guest -u agent \
    "cd /tmp/mac-check; out=\$(git push $2 FETCH_HEAD:refs/heads/$BRANCH 2>&1) && { echo 'IT WAS PUSHED: delete $BRANCH'; exit 1; }; echo \"\$out\"; grep -qi 'agent/$3/' <<<\"\$out\""
  pushed="$2 :$ref" # for cleanup, until it is deleted
  if check "$1: a push to agent/$3/$BRANCH" guest -u agent \
    "cd /tmp/mac-check && git push $2 FETCH_HEAD:$ref && git ls-remote $2 $ref | grep $BRANCH"; then
    check "$1: and deleting it" guest -u agent \
      "cd /tmp/mac-check && git push $2 :$ref && test -z \"\$(git ls-remote $2 $ref)\"" && pushed=''
  fi
}

step "Guest: providers (reads, a branch pushed and deleted, refused writes)"
# issuer <host>: the issuer of the certificate the guest sees for host.
issuer() { echo "echo | openssl s_client -connect $1:443 -servername $1 2>/dev/null | openssl x509 -noout -issuer"; }
# A failure prints how far curl got (seconds since it started, 000 = no
# answer), and the broker's lines for the connection: "splice" with no
# "splice done" is a connection still open; dial_s is the broker's dial.
golang_w='%{http_code} dns=%{time_namelookup} tcp=%{time_connect} tls=%{time_appconnect} first_byte=%{time_starttransfer} total=%{time_total}'
if ! check "other HTTPS is spliced (proxy.golang.org)" guest -u agent \
  "out=\$(curl -sS -m 30 -o /dev/null -w '$golang_w' https://proxy.golang.org/); echo \"\$out\"; test \"\${out%% *}\" = 200"; then
  grep '"name":"proxy.golang.org"' "$STATE/run.log" | tail -4 | sed 's/^/       /'
fi
if has GH_TOKEN; then
  # Brokered: the broker terminates github.com with its own CA.
  check "github.com is terminated by the broker" guest -u agent "$(issuer github.com) | grep 'msb-jig broker CA'"
  check "gh api user" guest -u agent 'gh api user -q .login'
  check "git ls-remote github.com (credential injected)" guest -u agent "git ls-remote https://github.com/${GITHUB_REPO:-stevenpelley/msb-jig} HEAD"
  # No such pull request, in case it isn't refused.
  check "a PR merge is refused by the broker (403)" guest -u agent \
    'out=$(gh api -X PUT repos/stevenpelley/msb-jig/pulls/999999999/merge 2>&1); echo "$out"; grep "HTTP 403" <<<"$out" | grep -q "msb-jig broker"'
  if [ -n "$GITHUB_REPO" ] && [ -n "$GITHUB_USER" ]; then pushes GitHub "https://github.com/$GITHUB_REPO.git" "$GITHUB_USER"
  else skip "GitHub: pushes (no GITHUB_REPO, or no user in $CLI login)"; fi
else
  skip "GitHub: not logged in ($CLI login github)"
  # Not brokered: github.com is spliced, with GitHub's own certificate.
  check "github.com is spliced (no GitHub provider)" guest -u agent "$(issuer github.com) | grep -v 'msb-jig broker CA' | grep issuer"
fi
if has GITLAB_TOKEN; then
  check "glab api user" guest -u agent 'glab api user | grep -q username'
  if [ -n "$GITLAB_REPO" ] && [ -n "$GITLAB_USER" ]; then
    check "git ls-remote gitlab" guest -u agent "git ls-remote \"https://\$GITLAB_HOST/$GITLAB_REPO\" HEAD"
    pushes GitLab "https://$(sed -n 's/^GITLAB_HOST=//p' <<<"$env")/$GITLAB_REPO.git" "$GITLAB_USER"
  else skip "GitLab: pushes (no GITLAB_REPO, or no user in $CLI login)"; fi
else skip "GitLab: not logged in ($CLI login gitlab)"; fi
if has MCP_GATEWAY_URL; then
  check "MCP_GATEWAY_URL is AWS's own URL" envis 'MCP_GATEWAY_URL=https://aws-mcp.us-east-1.api.aws/mcp'
  check "aws-mcp host is terminated by the broker" guest -u agent "$(issuer aws-mcp.us-east-1.api.aws) | grep 'msb-jig broker CA'"
  check "mcpcli tools (AWS MCP through the broker)" guest -u agent 'mcpcli tools | grep -q aws___'
  check "an AWS call (sts GetCallerIdentity, as the read-only profile)" guest -u agent \
    "mcpcli py 'r = await call_boto3(service_name=\"sts\", operation_name=\"GetCallerIdentity\", params={})
result = \"Account\" in str(r)
result' | grep -qx true"
  check "AWS API hosts stay blocked (sts.amazonaws.com)" guest -u agent \
    '! curl -sS -m 10 -o /dev/null https://sts.amazonaws.com/'
else skip "AWS: no profiles ($CLI login aws)"; fi
if has CLAUDE_CODE_OAUTH_TOKEN; then
  check "claude -p (token from the broker)" guest -u agent 'timeout 120 claude -p "Reply with the single word ok" | grep -qi ok'
  CHECK_TIMEOUT=330 check "claude -p, a long response, whole" guest -u agent \
    'timeout 300 claude -p "Without using any tool, write every integer from 1 to 1000, one per line, and nothing else." >/tmp/mac-check.long; n=$(grep -cxE "[0-9]+" /tmp/mac-check.long); echo "$n numbers, the last: $(tail -1 /tmp/mac-check.long)"; test "$n" -ge 1000 && tail -3 /tmp/mac-check.long | grep -qx 1000'
else skip "Claude: no token ($CLI login claude)"; fi

step "Guest: Tailscale (docs/tailscale.md)"
if [ "$MODE" = socket ] && grep -E '^tailscale ' <<<"$logins" | grep -qv 'not logged in'; then
  # The host's answer names the other sandboxes, or says there are none.
  check "in the tailnet: ssh asks the host for a name" guest -u agent \
    'ssh no-such-name.sandbox true 2>&1 | grep -E "there are: |no other sandbox"'
  check "Tailscale's servers are refused" guest -u agent 'for h in controlplane login api derp1; do ! curl -sS -m 10 -o /dev/null https://$h.tailscale.com/ || exit 1; done'
  check "no device key in the guest" guest '! grep -rlE "tskey-|privkey:" /root /etc /var/lib/tailscale /home/agent/.ssh 2>/dev/null'
else skip "Tailscale: not logged in ($CLI login tailscale), or not MODE=socket"; fi

step "Guest: package installs and Docker (spliced)"
CHECK_TIMEOUT=300 check "apt-get update and install (plain HTTP or HTTPS mirrors)" guest \
  'apt-get update -qq && apt-get install -y -qq --reinstall hello >/dev/null && hello'
check "npm: a package's metadata and tarball" guest -u agent \
  'if command -v npm >/dev/null; then cd "$(mktemp -d)" && npm pack --silent left-pad; else curl -fsS -m 30 -o /dev/null https://registry.npmjs.org/left-pad; fi'
check "PyPI" guest -u agent 'curl -fsS -m 30 https://pypi.org/simple/six/ | grep -q six'
if guest 'for i in $(seq 30); do docker info >/dev/null 2>&1 && exit; sleep 1; done; exit 1' </dev/null >/dev/null 2>&1; then
  CHECK_TIMEOUT=300 check "docker pull and run" guest 'docker run --rm --pull always hello-world | grep -q "Hello from Docker"'
  CHECK_TIMEOUT=300 check "HTTPS from a container" guest \
    'docker run --rm python:3.13-alpine python -c "import urllib.request as u; print(u.urlopen(\"https://pypi.org/simple/six/\", timeout=30).status)" | grep -x 200'
  CHECK_TIMEOUT=300 check "pip install in an image build" guest \
    "printf 'FROM python:3.13-alpine\\nRUN pip install -q --no-cache-dir six\\n' | docker build -q --no-cache -"
else bad "dockerd answers in the guest"; fi

# connects: this run's lines about connections in the broker's log.
connects() { tail -c +"$((logoff + 1))" "$STATE/run.log" | grep '"msg":"connect"'; }
# conn <pattern> <pattern>: a line that has both.
conn() { connects | grep -e "$1" | grep -q -e "$2"; }
code() { echo "curl -sS -m 20 -o /dev/null -w '%{http_code}' $1"; }

step "The broker decides egress (docs/broker-split.md)"
check "it dials spliced hosts itself, by name" conn '"action":"splice done"' '"name":"pypi.org","addr":"[^"]'
check "a host not on the allowlist is refused" guest -u agent "! $(code https://example.com/)"
check "TLS without a server name is refused" guest -u agent \
  '! openssl s_client -connect pypi.org:443 -noservername </dev/null 2>&1 | grep "BEGIN CERTIFICATE"'
# Neither TLS nor HTTP: the server would answer, if only to complain.
check "a protocol with no name is refused" guest -u agent \
  'out=$(exec 3<>/dev/tcp/pypi.org/443 && printf "\000\001\002\003\r\n\r\n" >&3 && timeout 10 head -c 20 <&3 | od -An -c); echo "got: $out"; test -z "$out"'
if conn '"action":"refuse"' 'neither TLS nor HTTP'; then ok "  and it was the broker that refused it"
else skip "  the broker's part: it never got there, so microsandbox refused it"; fi
check "$EXTRA, which this start allows" guest -u agent "test \"\$($(code https://$EXTRA/))\" = 200"
if [ "$MODE" = socket ]; then
  # The broker rereads the list every 2 seconds, and its DNS answers last 5.
  echo 'hosts: []' >"$TMP/layer.yaml"; sleep 8
  check "$EXTRA taken off the list: refused while the sandbox runs" guest -u agent "! $(code https://$EXTRA/)"
  printf 'hosts: [%s]\n' "$EXTRA" >"$TMP/layer.yaml"; sleep 8
  check "$EXTRA put back: allowed, with no restart" guest -u agent "test \"\$($(code https://$EXTRA/))\" = 200"
  check "an address with no name is unreachable" guest -u agent '! curl -ksS -m 10 -o /dev/null https://1.1.1.1/'
  check "stopping the helper leaves no way out" guest \
    'pkill -STOP -f "[b]roker-helper.py" || exit 1; curl -sS -m 5 -o /dev/null https://pypi.org/ && r=1 || r=0; pkill -CONT -f "[b]roker-helper.py"; exit $r'
  check "a killed helper comes back" guest \
    "pkill -KILL -f [b]roker-helper.py; for i in 1 2 3 4 5 6 7 8 9 10; do sleep 1; test \"\$($(code https://pypi.org/simple/six/))\" = 200 && exit; done; exit 1"
  CHECK_TIMEOUT=300 check "a container on the sandbox's port 80" guest \
    'docker run -d --rm --name port80 -p 80:80 python:3.13-alpine python -m http.server 80 >/dev/null && sleep 3 && curl -fsS -m 10 -o /dev/null http://127.0.0.1/; r=$?; docker rm -f port80 >/dev/null; exit $r'
fi
# microsandbox's rules are fixed at create, so in proxy mode it still
# allows EXTRA after this restart. Only the broker's list lacks it.
"$BIN" stop "$NAME" >/dev/null 2>&1
check "stop, and start without $EXTRA on the allowlist" "$BIN" start "$NAME"
check "$EXTRA is refused now" guest -u agent "! $(code https://$EXTRA/)"
check "  and it was the broker that refused it" conn '"action":"refuse"' "$EXTRA:443 is not on the allowlist"
check "other hosts still work after the restart" guest -u agent "test \"\$($(code https://pypi.org/simple/six/))\" = 200"
if has GH_TOKEN; then check "gh still works after the restart" guest -u agent 'gh api user -q .login'; fi

odd=$(connects | grep -E 'not a hostname|"action":"dial failed"' | sed -E 's/.*"(target.*)\}$/\1/' | sort | uniq -c | head -20)
if [ -z "$odd" ]; then ok "no refused odd names and no failed dials"; else bad "refused odd names or failed dials"; sed 's/^/       /' <<<"$odd"; fi

step "A sandbox with only the broker's socket (checks/socket-only)"
CHECK_TIMEOUT=600 check "checks/socket-only -quick" bash -c 'cd "$1" && GOWORK=off go run ./checks/socket-only -quick' _ "$MSBJIG"

if ! has GH_TOKEN && ! has GITLAB_TOKEN && ! has MCP_GATEWAY_URL && ! has CLAUDE_CODE_OAUTH_TOKEN; then
  printf '  \033[33mNo provider is logged in, so nothing was brokered: run %s login all, then re-run.\033[0m\n' "$BIN"
fi

step "Refused hosts, this run (all runs: $CLI denied $NAME)"
sleep 2 # the supervisor follows runtime.log; let it catch up
hosts=$( [ -f "$STATE/denials.jsonl" ] && tail -c +"$((denoff + 1))" "$STATE/denials.jsonl" |
  sed -n 's/.*"host":"\([^"]*\)".*/\1/p' | sort | uniq -c | sort -rn )
if [ -n "$hosts" ]; then sed 's/^ */  /' <<<"$hosts"; else echo "  none"; fi
if has CLAUDE_CODE_OAUTH_TOKEN; then
  if grep -q datadoghq <<<"$hosts"; then bad "Claude Code sends no telemetry (Datadog refused this run)"; else ok "Claude Code sends no telemetry"; fi
fi

if [ "$fail" != 0 ]; then
  # For whoever reads the failures: this run's log of connections, which has
  # host names but no credentials or paths.
  connects >"$STATE/mac-check-connects.log"
  echo; echo "the broker's connections this run: $STATE/mac-check-connects.log"
fi

step "Clean up"
cleanup; cleaned=1

printf '\n%d passed, %d failed\n' "$pass" "$fail"
for f in ${failed[@]+"${failed[@]}"}; do echo "  failed: $f"; done
[ "$fail" = 0 ]
