# A standalone broker that decides egress

*Design, 2026-12-24, read from the code at `5546e8d`. Built so far: steps 1
to 3 (`egress/`, the proxy front end using it, and `<cli> broker`). The
sandbox-side helper was tested in gVisor the same day (runsc 20261224.0; `spikes/gvisor/transparent-run.sh`).*

**The broker becomes the one place that decides where a sandbox can go.** It
gets a Unix socket, checks each connection's name against the allowlist,
resolves the name itself and dials it. An engine then has one job: leave the
sandbox no other way out.

- **It grows out of proxy mode** (`broker/connect.go`), which already reads
  names, terminates brokered hosts and splices the rest. New: the allowlist
  check, dialing by name, and an address guard.
- **Every engine ends up the same way** (user, 2026-12-24): no egress at all
  except the broker's socket. microsandbox gets there last, with a deny-all
  policy and its vsock route; until then its own allowlist stays in front of the
  broker.
- **It runs without a VM** as `<cli> broker <name>`, with the track's
  providers and logins. The supervisor runs the same code in its own process,
  as now.
- **Programs in the sandbox need no proxy settings.** A small helper sends
  their connections to the socket. This works in gVisor, nested containers and
  image builds included.

## What changes, and what doesn't

| | Today, proxy mode | After |
|---|---|---|
| Who checks the allowlist | microsandbox | The broker. microsandbox too, until it moves to the socket |
| Who resolves names | microsandbox, for the guest | The broker, for every connection it makes |
| What the broker dials | The IP in the CONNECT | The name, never an address the sandbox gave |
| Listener | Loopback TCP with a password | A Unix socket. microsandbox keeps the TCP one until it moves |
| Runs without a VM | Only `msb-jig-sbx`, server mode | `<cli> broker <name>` |
| Denials | Parsed from microsandbox's debug log | Written by the broker, same file and format. The parser goes when microsandbox moves |

Unchanged: the providers and their rules, the CA, the allowlist's format, and
server mode. New engines get proxy mode only.

**Ports stay 80 and 443.** `allowlist.ParseEntry` accepts no others, so SSH
and raw TCP to outside hosts don't work today and won't after. That isn't a
cost of a sandbox with no network.

## How a connection is decided

The broker first learns a name, then applies one function to it.

| What arrives | The name | Refused when |
|---|---|---|
| `CONNECT <name>:<port>`, then TLS | The CONNECT's | The SNI is missing or differs |
| `CONNECT <name>:<port>`, then HTTP | The CONNECT's | `Host` is missing or differs |
| `CONNECT <name>:<port>`, then anything else | The CONNECT's | The name is brokered |
| `CONNECT <ip>:<port>`, then TLS or HTTP | The SNI or `Host` | There is none |
| `CONNECT <ip>:<port>`, then anything else | None | Always |

The IP form is what microsandbox sends and what the helper sends. The IP is
logged and otherwise ignored.

Then, for a name and port, first match wins:

1. Not a valid hostname (`allowlist.ValidHostname`, lowercased, one trailing
   dot removed): **deny**.
2. A brokered host: on 443 **terminate** and hand it to the provider; on any
   other port **deny**.
3. An allowlist entry matches the name and port: **splice**.
4. Otherwise: **deny**.

Brokered comes before the allowlist, so a wildcard such as `*.amazonaws.com`
can't carry a brokered host around its provider.

With the name form, a name that isn't allowed gets a 403 that says why. With
the IP form the 200 has already been sent, so the connection just closes, as
now.

### The address guard

An allowed name can resolve to `127.0.0.1` or to the cloud metadata address.
The guard runs in `net.Dialer.Control`, which sees the actual address of each
attempt just before it connects, so there's no gap between check and use.

It permits global unicast addresses only. It refuses loopback, private,
link-local (including `169.254.169.254`), carrier-grade NAT, multicast,
unspecified, documentation and reserved ranges, IPv4-mapped forms of all of
these, and 6to4 and Teredo, which can embed them. A NAT64 address
(`64:ff9b::/96`) is judged by the IPv4 address in it, since on an IPv6-only
network every IPv4 host resolves to one.

- **Spliced connections only.** Providers use their own HTTP client: their
  hosts come from the user's configuration, and a self-hosted GitLab may well
  have a private address.
- **An allowlisted host on a private address is refused.** That matches
  microsandbox, which drops private addresses from DNS answers. If a track needs
  one, add a marker to its allowlist entry then.

### DNS

Only a name that passed the check is resolved, with the host's resolver, so
VPN and split DNS work as they do for the user. The sandbox never sees a real
answer. A wildcard entry still lets a sandbox put data in the names it asks
for, as it does today.

## In the code

A new package, `egress/`, holds the whole decision. It imports only
`allowlist`:

```go
// Policy is what a sandbox may reach. The zero value denies everything.
type Policy struct {
    Brokered []string          // terminated, 443 only
    Allow    []allowlist.Entry // spliced
}

type Action int // Deny (the zero value), Terminate, Splice

// Decision is an Action, the normalized name to dial, and the reason.
func (p Policy) Decide(name string, port int) Decision

// Dialer resolves and dials names, refusing addresses that aren't public.
type Dialer struct{ /* resolver and guard, replaceable in tests */ }
func (d *Dialer) Dial(ctx context.Context, name string, port int) (net.Conn, error)
```

| Where | Change |
|---|---|
| `broker/connect.go` | Takes a policy and a dialer in place of the brokered list and `Dial`. Reads both CONNECT forms. The password becomes optional: required on TCP, not on a Unix socket |
| `jig/supervisor.go` | `config` splits into the broker's part (providers, mode, allowlist) and the VM's (image, sizes, mounts), so the broker loads without an image |
| `jig/brokerhost.go` | `startBroker` takes only the broker's part, and a listener |
| `jig/main.go` | `<cli> broker <name>` |
| `jig/denials.go` | The broker appends its denials. One that both layers see is recorded once |
| `sandbox.Spec` | Nothing yet. A gVisor backend will need the socket's path |

The policy sits behind an atomic pointer, so the list can be replaced while
connections are open.

## Running it standalone

`<cli> broker <name>` serves one sandbox's broker in the foreground, on
`<state>/socket/broker.sock` (mode 0600), and prints what the
sandbox needs: the socket, the CA, and `guest.json` (its `guest.Config`). It
takes the same per-sandbox lock as the supervisor, and `<cli> stop <name>` stops
it too. It refuses the name of a sandbox `<cli>` made.

- **A track's command, not a separate program.** Providers, logins and the
  built-in allowlist are Go values in `Track`. A generic binary would need its
  own configuration format for all three. Without a Keychain, the existing
  `JIG_*_TOKEN_COMMAND` variables supply credentials.
- **The socket has a folder of its own,** for an engine to mount. A mounted socket
  file is dead once the broker restarts, and the state directory holds the CA's
  private key.
- **One broker per sandbox.** The socket identifies the sandbox, so there's no
  token to pass and none to steal.
- **Changing the allowlist:** the broker looks at its files every 2 seconds,
  rereads them when they change, and keeps the old list if the new one doesn't
  parse. Open connections stay. The supervisor's broker does the same. This takes
  effect at once where the broker is the only filter. On microsandbox it can only narrow,
  until step 5.

What the sandbox needs besides the socket is what provisioning installs now:
the CA and `guest.Config`. An engine with a `sandbox.Backend` gets both
unchanged.

## In a sandbox with no network

The sandbox has a loopback interface and the socket. A helper, running as root
inside, does two things:

1. **DNS.** It answers for one address, `198.18.0.1`, which it adds to
   loopback.
2. **Relay.** A connection to that address on port 80 or 443 goes to the
   socket as `CONNECT 198.18.0.1:<port>`. The broker reads the name from the SNI
   or `Host`.

It isn't a security boundary. An agent that is root can stop or replace it and
is left with the same socket and the same rules.

Tested in gVisor, with `--network none` and no proxy variables:

| Check | Result |
|---|---|
| HTTPS from the sandbox, from a container, and from a container on its own network | Works |
| A plain TLS socket in a container, with no proxy support | Works |
| `docker pull`; `pip install` in an image build | Works |
| A name that isn't allowed; a bare address | Refused |
| Containers reaching each other by name; a service name that doesn't exist | Works; not found |
| The Compose checks (15; the restart and churn checks left out) | Pass, with the ARP watcher |
| Plain HTTP | Reached the broker by name and was allowed; the test machine's own filter then refused the host |

This replaces two earlier ideas: proxy variables, which some clients ignore
and which also catch calls between containers (`http://api:8080`) unless every
service is in `NO_PROXY`; and runsc's experimental `--network-proxy-path`.

**Denied names should fail as "not found".** In the spike the helper resolved
every dotted name, so a denied one failed later, as a dropped TLS connection.
Instead, the helper should pass DNS queries to the broker, over
`CONNECT dns.broker.internal:53`. The broker answers `198.18.0.1` or NXDOMAIN
from the same policy and logs the denial. It never resolves anything for a query.

## microsandbox on the same path

microsandbox's proxy hook can't be combined with a deny-all policy: its policy
runs first, on the guest's real destination, and only what it allows is sent to
the proxy. So the hook needs either a copy of the allowlist (today) or
allow-by-default (`transparent-broker.md`, "Egress decided by the broker"),
where a bug in our code or a change in microsandbox's opens egress.

The helper avoids both. The guest gets:
- a policy that denies all egress, with no rules;
- the vsock route to `<state>/broker.sock`, which server mode already uses;
- the helper, connecting over vsock in place of the mounted socket.

A guest that skips the helper then reaches nothing. What it buys:
- **A host can be allowed on a running sandbox,** without waiting for #1538.
- **Code goes away:** `EgressRules`, the proxy hook with its port and password,
  and the debug-log follower in `jig/denials.go`.

**Checked on the user's Mac, 2026-12-24** (Go SDK v0.8.5, `go run
./checks/socket-only`, a `python:3.13-alpine` sandbox): it works.

| Check | Result |
|---|---|
| HTTPS to an allowed host, over vsock with everything denied | 200 |
| A host that isn't listed | Refused by the broker |
| TCP to outside addresses; to the Mac's loopback by the gateway and the host alias | Connection refused; the Mac's listener saw nothing |
| DNS to a public resolver and to microsandbox's own | No answers |
| 1 GB down, 200 MB up | 166 and 186 MB/s. Without the helper's relay, 163 MB/s down: vsock is the limit, not Python |
| 2,000 connections, one and 100 at a time | 980 and 1,167 a second, none failed |
| A stream of 100 ms ticks; one after 45 s of silence | No gap over 104 ms |
| `/etc/resolv.conf` | Ours stayed for the run. **A restart puts microsandbox's back,** so the helper must run at every start |
| `msb ssh serve --stdio` | Answers |

*Not checked:* logging in over SSH or opening an editor this way; Docker inside
the guest using the helper; IPv6 (the sandbox had no IPv6 route); how the
throughput compares with today's proxy hook. Run it again on every microsandbox
upgrade.

## Limits

- **Names with an underscore are refused.** `ValidHostname` takes letters,
  digits and hyphens. microsandbox may let such a name through a wildcard
  entry (*unverified*); the broker now doesn't. Its log says "not a hostname".
- **Only names are checked, inside TLS nothing is.** A client can send an
  allowed SNI and another `Host` to a CDN that serves both. True today too.
- **No UDP,** so no QUIC. Clients fall back to TCP.
- **Encrypted ClientHello** shows only the outer name, which is what gets
  checked.
- **A shared address** may let an HTTP/2 client reuse one host's connection
  for another, if the first's certificate covers both (*unverified*; browsers
  are the likely case).
- **A proxy the host itself needs:** providers use the host's proxy settings,
  and spliced connections don't, now or after this.
- **gVisor runs on Linux only.** On a Mac, microsandbox stays the engine.

## Order of work

Each step is a pull request that leaves microsandbox sandboxes working.

1. **`egress/`:** the policy and the guarded dialer, with table tests for names
   and every refused range. Built 2026-12-24.
2. **The front end uses it.** Both CONNECT forms; microsandbox gets the double
   check. Built 2026-12-24, and checked on the Mac the same day (msb 0.8.7, SDK
   v0.8.5) with GitHub, GitLab, AWS and Claude: reads, a branch pushed and
   deleted, refused writes, a long model response, apt, npm, PyPI and Docker.
   A host taken off the list was refused by the broker after a restart, while
   microsandbox still allowed it. The password stays required on the TCP
   listener.
3. **`<cli> broker <name>`:** the config split, the Unix socket, the broker's
   own denials, rereading the allowlist. Built 2026-12-24. Tested in Linux with a
   container that has no network, only the socket and `checks/socket-only`'s
   helper: a spliced host, GitHub reads, a refused merge, and a host allowed
   while it ran. Not yet run on the Mac.
4. **The helper and DNS answers,** then the real broker in place of the
   stand-in in the gVisor spike, as a script in `checks/`.
5. **microsandbox moves to the socket,** as a third way to create a sandbox at
   first. Once it has held up in daily use, it becomes the default and the proxy
   hook is removed. Existing sandboxes keep what they were created with.

A gVisor `sandbox.Backend` comes after, with its own design: the image, the
ARP watcher, mounts, SSH for the editor, and least privileges.

## Decided and open

- **Decided (user, 2026-12-24):** the standalone broker is the track's command,
  `<cli> broker`. All engines move to the broker as their only way out;
  microsandbox's own allowlist stays only until step 5.
- **Open: what the helper is written in.** Python, like the spike's, is
  simplest to ship; a Go binary has to be built for the guest. Speed probably
  doesn't decide it: Python relayed about 2 GB/s over a mounted socket in
  Docker, and over vsock it was as fast as no relay at all.

## Sources

- This repository: `broker/connect.go`, `broker/upstream.go`,
  `allowlist/entry.go`, `jig/supervisor.go`, `jig/brokerhost.go`;
  `transparent-broker.md`, "Egress decided by the broker"; `gvisor.md`
- [microsandbox#1538](https://github.com/superradcompany/microsandbox/issues/1538)
  (changing a running sandbox's rules)
