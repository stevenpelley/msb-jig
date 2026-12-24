# gVisor as a sandbox engine, with Docker inside

*Spike, 2026-12-24, run in an arm64 microsandbox VM (kernel 6.12.118, no
`/dev/kvm`): runsc release-20261224.0 (systrap platform), Docker 29.10.2,
Compose 5.8.1 in the sandbox. Everything in the results was run unless
marked. The scripts are in `spikes/gvisor/`.*

**It works.** With `dockerd` inside a gVisor sandbox, our three uses of
Compose pass: a test driver using Postgres in a container; a test
container, an API and Postgres finding each other by name; and a driver
outside calling the API in a container. The sandbox image needs two fixes:

1. **`iptables-legacy`** as the `iptables` that dockerd runs.
2. **A watcher for a gVisor ARP bug.** Without it, a restarted or recreated
   container can't be reached for 25 to 55 seconds.

The DNS failure in gVisor's FAQ is a different setup, with Docker outside
the sandbox.

**Recommendation (not yet a decision):** split the broker out, with a Unix
socket as its main interface; it suits gVisor and commits us to nothing.
Before adopting gVisor, run one real project's test suite in it, then repeat
this on an AWS Lambda MicroVM.

## Why look at it

- A sandbox is mostly its network layer and its image, plus files mounted
  from the host. A broker that also enforces the domain allowlist and
  resolves DNS could serve engines other than microsandbox.
- gVisor needs no KVM, so it could run where a VM can't be nested.

## Two setups, one DNS problem

| | Docker outside, runsc as each container's runtime | dockerd inside one gVisor sandbox |
|---|---|---|
| What gVisor isolates | Each container | The agent, dockerd and all its containers together |
| Compose names and external DNS | **Fail** (gvisor#7469). Docker's resolver at 127.0.0.11 depends on iptables rules in the container's namespace, which gVisor's own network stack doesn't see | **Work** |
| Workaround | runsc `--network=host` resolves names (checked), but uses the host kernel's network stack | None needed |

The second is the one we want: the agent has its own Docker.

## Results

`spikes/gvisor/tests.sh`, 19 checks. The control is the same image and
script under runc.

| Check | runc | gVisor | gVisor with the watcher |
|---|---|---|---|
| Driver to Postgres: `localhost`, `127.0.0.1`, container IP | Pass | Pass | Pass |
| Test container to API to Postgres, by service name | Pass | Pass | Pass |
| Driver to API (published on 127.0.0.1) to Postgres | Pass | Pass | Pass |
| External DNS and HTTPS from a container | Pass | Pass | Pass |
| `depends_on: service_healthy`, named volumes, bind mounts | Pass | Pass | Pass |
| Random published port; `host-gateway`; mounted Docker socket | Pass | Pass | Pass |
| BuildKit build with network | Pass | Pass | Pass |
| Two Compose projects at once; `down -v`, then `up` | Pass | Pass | Pass |
| **`compose restart db`, then a request** | Pass | **Fail** | Pass |
| 3,000 Postgres connections, right after that restart | Pass | 3–7 timeouts | Pass |

Testcontainers (Python) also passes, three containers in a row.

### Which firewall settings work

| dockerd's settings | Result |
|---|---|
| Defaults, with Ubuntu's `iptables` (the nft variant) | dockerd doesn't start: "Failed to initialize nft: Protocol not supported" |
| **Defaults, with `iptables-legacy`** | **Works. Use this** |
| `--iptables=false` plus SNAT rules, as gVisor's tutorial says | Starts, and published ports work, but container DNS fails |
| The same, with `iptables-legacy` on the `PATH` | Works |
| nft `iptables`, or `--firewall-backend=nftables`, with runsc `--TESTONLY-nftables` | Works, but the flag is for gVisor's own tests |

The spike puts the legacy binaries first on dockerd's `PATH`. In an image,
`update-alternatives --set iptables /usr/sbin/iptables-legacy` (and
`ip6tables`) should do the same (*unverified*). gvisor#18955, open, moves
gVisor's own Docker image to the default iptables settings.

runsc also needs `--net-raw` and `--allow-packet-socket-write`.

## The ARP bug

A restarted container keeps its IP and gets a new MAC address. Docker
announces it with three gratuitous ARP requests. gVisor drops any ARP
request that isn't for one of its own addresses, so peers go on sending to
the old MAC until their cache entry expires. It affects containers calling
each other and the driver calling a published port, so it hits the everyday
"rebuild the API, then curl it" loop. A new container that takes a removed
one's IP has the same problem: starting six in a row on random published
ports, as Testcontainers does, 3 or 4 of the 6 failed all four tries of up to
3 s each (two runs). With the watcher, all answered on the first try.

Shown without Docker, by `repro-netns.sh`: an interface is replaced by one
with the same IP and a new MAC, then a peer connects.

| Announcement | Linux (runc) | gVisor |
|---|---|---|
| None | 30–49 s | 29–47 s |
| Gratuitous request, as Docker sends | 0 s | **35–49 s** |
| Request addressed to the peer | 0 s | 0 s |

- **Workaround for every project:** `arpfix.py` watches `docker events`. When
  a container starts, it sends an ARP request from that container to its
  gateway and each peer. Recovery took about 1 s. It's spike code: a product
  version needs supervision, and it handles only IPv4. It acts on container
  starts, not on `docker network connect` to a running container.
- **Workaround for one project:** a fixed `mac_address` per service in the
  Compose file.
- **The report** to send to gVisor: `spikes/gvisor/gvisor-arp-issue.md`.

## The broker and a sandbox with no network

Tested with a stand-in broker (`broker.py`): a CONNECT proxy on a Unix
socket that resolves names itself and has an allowlist. The sandbox ran with
`--network none`, runsc `--host-uds=open` and only that socket mounted
(`nonet-run.sh`).

| Check | Result |
|---|---|
| Interfaces in the sandbox | Loopback, and the bridges its own Docker makes |
| Direct connections, from the sandbox and from a container | No DNS, no route |
| The three Compose uses | Pass |
| HTTPS from the sandbox and from a nested container, through the broker | Works; a host not on the list is refused |
| `docker pull` through the broker | Works |

What this buys: names are resolved only by the broker, so DNS isn't a
channel out; the allowlist can change while the sandbox runs; and there's
no engine-specific network policy to compile. It's the idea in
`transparent-broker.md`, "Egress decided by the broker", without that
design's main worry: the engine here allows nothing by default, so a bug in
our code can expose what the broker reaches, but not a direct route.

**Clients don't need proxy settings** (`transparent-run.sh`). A helper in the
sandbox (`shim.py`) resolves every name to one loopback address and relays
ports 80 and 443 to the socket; the broker reads the name from the SNI or
`Host`. The sandbox, nested containers, `docker pull` and image builds all
got out with no proxy variables set, and the Compose checks passed. The design
is in `broker-split.md`.

What it costs:
- Only ports 80 and 443 get out, which is all the allowlist accepts anyway.
- `--host-uds=open` lets the sandbox connect to any Unix socket mounted into
  it. Mount only the broker's.

*Not tested:* runsc's experimental `--network-proxy-path`, which attaches the
sandbox's network interface to an external Unix socket. The helper makes it
unnecessary for HTTP and HTTPS.

## Limits

**Speed.** One run of each, on 4 cores; read them as rough ratios.

| | runc | gVisor | Slowdown |
|---|---|---|---|
| CPU loop | 1.0 s | 0.9 s | none |
| `pgbench -S`, 8 clients | 76,131 tps | 7,423–9,540 tps | 8–10x |
| `pgbench -S -C` (a connection per transaction) | 316 tps | 56–75 tps | 4–6x |
| New TCP connections, one client | 3,430/s | 1,040–1,250/s | about 3x |
| 500 process starts | 0.09 s | 0.45–0.52 s | 5–6x |
| Create 10,000 files on a bind mount | 0.18 s | 0.63 s | 3.5x |
| Read them back | 0.10 s | 0.41 s | 4x |

`pgbench` write speed isn't compared: the control's data was on disk, and
gVisor's in memory.

**Connection resets.** gvisor#16908, open, reports sporadic resets between
containers when the client closes first; it failed about 13% of someone's
Postgres integration tests. We saw none: 90,000 TCP connections and more
than 20,000 Postgres connections. Their report is on GKE with an older gVisor.
A real suite is still the test that counts.

**Storage.** gVisor's docs ask for a tmpfs at `/var/lib/docker` with Docker
29, which uses memory and is lost on restart. On a volume it also worked, with
either image store (`--feature containerd-snapshotter=false`, or the
default), and images and database rows survived a sandbox restart.

**Privileges.** runsc ran as root in a privileged container. The least it
needs wasn't tested, nor rootless runsc. x86_64 wasn't tested.

**Not a VM.** The boundary is gVisor's user-space kernel plus the host's
kernel, not a hypervisor.

## AWS Lambda MicroVMs

*From AWS's docs, 2026-12-24; nothing run.*

- Images can opt in to all OS capabilities (`additionalOsCapabilities:
  ["ALL"]`), described as enabling mounts and network namespaces.
- arm64 is the default architecture, with x86_64 also supported. Release
  notes name kernel 6.1. The longest lifetime is 8 hours.
- Egress is public internet by default, or a VPC with its security groups.
  No domain allowlist is mentioned, so ours would be needed.
- Docker, root and `/dev/kvm` aren't mentioned.

With all capabilities, dockerd may run there directly, without gVisor
(*unverified*). gVisor's job would then be to hold the broker and its
credentials away from an agent that is root in the same VM, and to make the
broker the agent's only way out.

## Next

1. Review and file the ARP report.
2. Run a real project's integration suite in the sandbox.
3. Repeat the spike in a Lambda MicroVM.

## Sources

- gVisor: [Docker in gVisor](https://gvisor.dev/docs/tutorials/docker-in-gvisor/),
  [FAQ](https://gvisor.dev/docs/user_guide/faq/), and issues and pull requests
  [#7469](https://github.com/google/gvisor/issues/7469) (Compose DNS),
  [#16908](https://github.com/google/gvisor/issues/16908) (resets),
  [#18955](https://github.com/google/gvisor/pull/18955) (default iptables)
- AWS: [Lambda MicroVMs guide](https://docs.aws.amazon.com/lambda/latest/dg/lambda-microvms-guide.html),
  [images](https://docs.aws.amazon.com/lambda/latest/dg/microvms-images.md),
  [networking](https://docs.aws.amazon.com/lambda/latest/dg/microvms-networking.md)
