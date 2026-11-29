# smolvm and Gondolin, compared with microsandbox

*Researched 2026-11-29 from each project's docs and repository, and repository
statistics from the GitHub API. Nothing was run: this sandbox has no KVM,
and nothing was tried on the Mac. Versions: smolvm v1.37.7 (2026-11-26),
Gondolin v0.14.0 (npm; `main` holds a large unreleased rewrite),
microsandbox v0.8.3 (2026-11-26; we run 0.8.2). smolvm's CLI reference
(`docs/cli.md`) returned 404, so its command list comes from the README and
other docs.*

**Recommendation (2026-11-29, not yet a decision): stay on microsandbox.**
smolvm is the one alternative worth a prototype: it changes its allowlist
on a running machine, it has a per-connection hook that suits our Go
broker, and it has a Go SDK. Check first: dockerd inside a guest, a way
for VS Code to connect over SSH, and the risk of a single maintainer.
Gondolin has the best hook API, but its VMs don't outlive a session, it
says nothing about Docker in the guest, and its SDK is Node only.

The three questions were:

1. Can the allowlist (hosts, paths) change while the sandbox runs?
2. How easily does our broker fit in as the network hook?
3. What tooling is there for managing sandboxes?

There was also a fourth: which is easier to pass a work security review,
and what supply-chain risk does each carry?

## Changing the allowlist while a sandbox runs

| | Live change | How |
|---|---|---|
| microsandbox | **No** | Rules are set at create time; `msb modify` can't change them. #1538 is open; on 2026-11-06 the maintainer said a PR was "nearly done". msb's own policy filters before traffic reaches the broker, so a new host still means a new sandbox. |
| smolvm | **Yes, documented** | `smolvm machine update --allow-host / --allow-host-pattern / --allow-cidr` (and `--allow-udp`) on a running machine applies from the next connection or lookup. The HTTP API has the same thing: `POST /api/v1/machines/{name}/egress`. Credential bindings changed while it runs apply from the next request. Private-range settings (`--allow-private`…) change only while it's stopped. |
| Gondolin | **In practice, not documented** | `allowedHosts` is fixed at create and there is no setter. But `isRequestAllowed` and `isIpAllowed` run in our process for every request and may be async, so their own rules can change any time (our inference). Secrets change live: `secretManager.updateSecret` / `deleteSecret`. |

With smolvm's mediated egress (below), our broker decides every connection,
so its rules are live by construction.

## The broker as the network hook

### microsandbox (what we have)

msb applies its own policy, then sends what it allows to the outbound proxy
as a CONNECT for the destination IP. The broker terminates TLS itself
(`microsandbox.md`, "The broker as the sandbox's proxy").

### smolvm: mediated egress, one connection at a time

`docs/mediated-egress.md`:

- For each TCP flow from the guest, smolvm opens a loopback connection to
  our "decider". It writes a header first: `SMOLMEG2`, a 32-byte token the
  host holds, the machine and parent IDs, the address family, and the
  destination port and IP. Then it writes up to 8 KiB of the flow's first
  bytes, collected for up to 100 ms. Those bytes include a whole TLS record,
  so the SNI is there.
- The decider answers with one byte: allow direct, deny, or redirect. On
  redirect, "the same TCP connection becomes the data stream; the initial
  bytes are not replayed". From then on we own the stream.
- "smolvm does not terminate TLS or inspect HTTP": the broker terminates
  TLS with its own CA, and we install that CA in the guest ourselves.
- It fails closed: "Broker connection and decision failures deny the
  flow". A mediated machine also refuses a later start without a binding.
- The binding is set at start, per machine: `machine start
  --mediated-egress --egress-interceptor 127.0.0.1:PORT`, with the token in
  `SMOLVM_INTERCEPTOR_TOKEN`, or in the API's start body. Ordered
  `egressRules` (transport, CIDR, ports → allow, deny or redirect) come at
  create.
- Mediated egress needs the virtio-net backend. It rules out TSI, named or
  pod networks, built-in credential substitution, and Windows.

This is close to what the broker already is: a Go service receiving raw
connections. Our listener would speak a small framing in place of CONNECT.
Hiding the key in a header the broker reads first carries over directly.

smolvm's **built-in credential substitution** can't replace the broker. For
credential-bound hosts on 443 it terminates TLS with a machine CA, which is
name-constrained to those hosts. It then substitutes placeholders in
headers (or form bodies), and it can restrict methods
(`methods = ["GET", "HEAD"]`). There are no path or ref checks, bodies are
buffered up to 8 MiB, and WebSocket and CONNECT are refused on those hosts.

### Gondolin: HTTP-level hooks in a Node process

From `hooks`, `network-access`, `secrets` and `ssh`:

- The host runs a userspace network stack (smoltcp) and terminates TLS for
  every allowed flow (a MITM). Guest init installs the CA, and a merged
  bundle goes to `/run/gondolin/ca-certificates.crt`.
- There are four hooks: `isRequestAllowed`, `isIpAllowed`, `onRequest`,
  `onResponse`. "All four hooks may be synchronous or return a promise", so
  a hook could fetch a PR from GitHub before allowing a push.
- `onRequest` can change `request.headers` in place, so it could set
  `Authorization` itself. It can return a new `Request`, which is checked
  against the allowlist again. Or it can return a `Response` that answers
  the guest directly, skipping `onResponse`.
- Bodies are streamed straight through unless a hook reads them
  (`request.clone()`). `maxHttpBodyBytes` defaults to 64 MiB (413), and so
  does `maxHttpResponseBodyBytes` (502). The docs disagree on whether the
  first applies to bodies that no hook reads, so a large push needs it
  raised explicitly.
- A hook that throws denies the request. A hook's own `fetch()` is outside
  Gondolin's egress policy.
- Secrets are placeholders substituted in headers for the hosts each secret
  names. `Authorization: Basic` is decoded first. Query strings are opt-in;
  bodies and paths are never substituted. Cross-origin redirects drop
  `Authorization` and `Cookie`.
- **Git over SSH is checked per command.** `ssh.allowedHosts`, with a host
  agent or key, is exec-only (no shell or sftp). An `execPolicy` gets
  `{ service, repo }`, and the docs' example denies `git-receive-pack`. We
  can't do that on msb today.
- Protocols:
  - HTTP/1.x only; no HTTP/2 or HTTP/3.
  - WebSocket is on by default; after `101` it's an opaque tunnel.
  - CONNECT is denied.
  - The only UDP is DNS; DNS is synthetic by default.
  - Other TCP is dropped. `tcp.hosts` is raw forwarding that bypasses both
    the allowlist and the hooks.
- Tier-2 hooks (`createDjsHooks`) run inside the daemon with time and
  memory budgets. They're compiled once, when the VM is configured.

This is the nicest API of the three to write a broker against. But the SDK
"is ESM and requires Node.js": the broker would be rewritten in TypeScript,
or sit behind a TypeScript hook. No other SDK and no documented daemon API
turned up.

## Tooling for managing sandboxes

| | microsandbox | smolvm | Gondolin |
|---|---|---|---|
| Named sandboxes that persist | Yes | Yes ("Machines persist across restarts") | **No.** "A closed VM cannot be restarted"; `sessionLabel` only labels `gondolin list` |
| Commands | create, run, start, stop, rm, exec, cp, ssh, ls, ps, inspect, logs, metrics | `machine` run, create, start, stop, exec, update, branch, checkpoint, ls, status, sync, delete; `pack`; `serve` (HTTP API) | `bash` (`--resume`, `--listen`, `--ssh`), exec, list, attach, snapshot (stops the session), image, build, daemon; no stop or start |
| Disk across runs | The sandbox's own | The machine's own; `branch` and `checkpoint` | Copy-on-write overlay deleted on close, unless `sandbox.rootDiskPath`; `checkpoint` stops the VM and keeps only the disk |
| Images | OCI | OCI from any registry, or `docker save` piped in | Alpine by default; `gondolin build` from a config, optionally on an OCI base pinned by digest |
| Host directories | Volumes (`-v`) | virtiofs `-v HOST:GUEST[:ro]`, directories only; S3 buckets | Its own VFS (`RealFSProvider`, wrapped read-only) |
| Ports | Yes | `--auto-ports` publishes every listening TCP port | Ingress and SSH to guest loopback |
| VS Code over SSH | `msb ssh serve --stdio` as a ProxyCommand | Not found | Not found (SSH into the guest exists, `vm.enableSsh()`) |
| Docker in the guest | dockerd works with its own ext4 disk (`microsandbox.md`) | A docker-in-VM example exists (not read). `smolvm engine` is different: a Docker API in which every container is its own VM, with no dockerd | Not mentioned anywhere; kernel is Alpine `linux-virt` |
| Resources | Per sandbox | Defaults 4 vCPUs and half the RAM up to 8 GiB; `--cpus`, `--mem`; balloon | Defaults 1 GB and 2 CPUs; tmpfs in RAM for `/tmp`, `/var/log`… (`tmpfs: {}` moves them to disk); "no full resource governance" |
| SDKs | Go, others | Go, Rust, Python, Node, plus a local HTTP API | Node only; the `gondolin` and `gondolind` binaries need no Node |
| Mac backend | libkrun | libkrun (its own fork) | libkrun on Apple silicon; QEMU otherwise |

`smolvm engine` points Docker clients (CLI, Compose, Testcontainers, Dev
Containers) at a socket, and it creates a machine per container. It has no
builder (use Buildx with `docker-container`). That's an option for tier 2
of `no-docker-in-sandbox.md`, not Docker inside the agent's sandbox.

## Security review and supply chain

| | microsandbox | smolvm | Gondolin |
|---|---|---|---|
| License | Apache-2.0 | Apache-2.0 | Apache-2.0 |
| Repo created | 2024-10 | 2025-12 | 2026-02 |
| Stars | 9.3k | 7.3k | 2.5k |
| Who writes it | Two main authors (575 and 415 commits) | One author has 2,245 commits; next is 72 | Armin Ronacher has 403; next is 32 (Earendil) |
| Version, cadence | v0.8.x, about weekly | v1.37.7; seven releases 24–26 Nov | v0.14.0 (22 Oct); a breaking rewrite unreleased on `main` |
| Self-description | — | — | "Experimental"; "built with the support of coding agents" |
| VMM and kernel | libkrun, libkrunfw | Its own forks, `smol-machines/libkrun` and `smol-machines/libkrunfw`, pinned and rebuilt each release | krun with libkrunfw v5.2.1 fetched by version; Alpine kernel in its images |
| Release integrity | Not checked | SHA-256 checksums. Releases are unsigned, with no provenance. The install script continues when the checksum file can't be downloaded. Brew tap. | npm with provenance and one runtime dependency, but Node and npm come along. Images: import checks checksum, architecture and build ID; no signatures. The default image is resolved through a JSON file on `main`; pin by version, build ID or digest. |
| Security docs | Not checked | SECURITY.md (private reporting, latest release only); a threat model; on Linux the VMM runs under seccomp and Landlock | A threat model: the guest is hostile; a malicious host, VM escape and DoS are out of scope |
| Audit | Not found | Not found | Not found |

None has an audit or a large vendor behind it, so none is the easy sell
OpenShell's governance might be (`openshell.md`):

- **Gondolin** would be the hardest: it calls itself experimental, adds a
  Node runtime, and `main` is mid-rewrite.
- **smolvm** is the busiest project, but it has a bus factor of one,
  unsigned releases and forked kernel sources to review.
- **msb** is the oldest, with the most contributors, but still at 0.x.

## When to look again

- **smolvm:** for a prototype, if #1538 stalls. Check:
  - dockerd in a guest with its own disk;
  - a ProxyCommand or sshd for VS Code;
  - mediated egress with the broker, and the guest CA;
  - who else maintains it.
- **Gondolin:** if we build the tier-2 job runner (`no-docker-in-sandbox.md`):
  disposable VMs with HTTP-level hooks; or if it gains named VMs and Docker
  in the guest.
- **microsandbox:** when #1538 lands, allowing a host stops needing a new
  sandbox.

## Sources

- smolvm:
  - [the repository](https://github.com/smol-machines/smolvm), its
    [README](https://raw.githubusercontent.com/smol-machines/smolvm/main/README.md)
    and [releases](https://github.com/smol-machines/smolvm/releases);
  - in `docs/`: `mediated-egress.md`, `credential-substitution.md`,
    `security-model.md`, `docker-engine.md`, `volumes.md`,
    `limitations.md`; and `SECURITY.md`;
  - the SDK and CLI repository, [smol-machines/smol](https://github.com/smol-machines/smol).
- Gondolin:
  - [the docs](https://earendil-works.github.io/gondolin/): `hooks`,
    `network-access`, `sdk`, `cli`, `ssh`, `secrets`, `snapshots`,
    `images`, `custom-images`, `vfs`, `limitations`, `security`,
    `backends`, `qemu`;
  - [the repository](https://github.com/earendil-works/gondolin): its
    CHANGELOG and `host/package.json`.
  - Not read: `install`, `architecture` (the daemon protocol), `exec`,
    `workloads`, `remote`.
- microsandbox: [#1538](https://github.com/superradcompany/microsandbox/issues/1538);
  releases from `gh release list`.
- Stars, creation dates and contributors from the GitHub API, 2026-11-29.
