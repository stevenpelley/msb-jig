# AGENTS.md — msb-jig

**msb-jig: a jig for coding agents on microsandbox.** A packaged sandbox
for coding agents, built for its users' projects and their environment
rather than a sandbox product plus settings (what sets it apart from sbx and
OpenShell). It serves one-shot investigations and vulnerability
remediation, and everyday development. It limits what the agent can
reach, mainly over the network, with finer rules than the providers' own
roles and tokens allow. Design notes plus the code (Go module `github.com/stevenpelley/msb-jig`,
`docs/prototype-plan.md`).

**This repository is the library** (since 2026-11-24, split from the
user's personal monorepo with its history; `docs/library-split.md`). The
personal track's command (`jig.Main` with `jig.Personal()`) stays in
that monorepo and imports this module. A work track is its own command
in its own repository. Each track names its command (`Track.Name`),
which also names its state directory, Keychain items, images and SSH
hosts. **To write or change a track, start with
`docs/tracks.md`**: the `Track` fields, each seam, what's fixed, and a
checklist. Work names (hosts, services, accounts, tools) never go in this
repository; library changes a work track needs use placeholders
(`example.org`).

**Nothing here names a track** (user, 2026-11-30): this repository is
the library, and no track's name belongs in it. The docs write `<cli>`
for the implementing CLI binary, the track's command (`Track.Name`):
`<cli> create <name>`, `~/.<cli>`, the Keychain item `<cli>-gitlab`,
`localhost/<cli>-base`. Notes on history before the split use it too,
for the personal track's command (`cmd/<cli>/` was its directory). What
the library names itself, in the guest (`/opt/msb-jig`, `/etc/msb-jig`,
`/var/lib/msb-jig`), in the broker's refusals ("msb-jig broker: …") and
in the files it marks as written, is `msb-jig`.

**Named on 2026-11-23** (user): before that the project was
`mcp-restrict` (directory and branch) and had another CLI name, state
directory and Keychain prefix. The docs call the components that are
gone `jig-net` (the Lima-era network daemon), `jig-msb` (the first
microsandbox CLI), `lima/<cli>.yaml.in`, `JIG_*` variables and a
`LIMA_HOME` of `~/.jig`. Commit messages before 2026-11-27 use the old
names, and those before 2026-11-30 the personal track's.

## Purpose

1. **A packaged harness for coworkers.** One
   command starts a sandboxed agent that runs without permission prompts
   and reaches GitHub, AWS, Datadog and Wiz in restricted ways, using the
   developer's own credentials. A developer hands it a Datadog alert or a
   Wiz issue and it investigates. Interactive use is an editor on the Mac
   connected over SSH into the VM sandbox (microsandbox), where the agent, terminals and Docker run. **VS Code first**, prototyped on a
   personal Mac with personal accounts (also for personal use); then Kiro
   IDE, which gained remote SSH in 1.5 (2026-11-20). Dev containers only
   ever run inside that VM, never on the Mac: our tests need Docker, and
   the VM is the isolation boundary. Everything (sandbox, broker, SSH and
   editor configuration) is packaged so the user configures nothing.
   Later the same pieces should serve headless, automated agents.

   **Configurable into a general dev sandbox** (2026-11-22): the egress
   allowlist comes in layers: the base (sbx's balanced list plus our
   own groups, without the hosts of providers the broker serves), org
   layers (`JIG_LAYERS`) and the user's `~/.<cli>/allowlist.yaml`
   (2026-11-23; the narrow and `dev` profiles are gone). Domain
   filtering is a separate policy from the broker's: the runtime's own.
   **The broker's policy covers only the managed providers.**

   **One process per sandbox** (2026-11-22): everything that runs
   continuously on the Mac is packaged with the VM. The CLI's
   supervisor owns the microsandbox VM and serves the broker; the VM's
   egress policy is microsandbox's own. They start and stop together. No
   `launchd` jobs, no containers on the Mac.

   **Not air-tight, on purpose** (2026-11-22): the harness makes the safe
   path the easy one; it doesn't stop deliberate acts. A user who pastes
   a token into the sandbox can use it, and we don't try to prevent that.
   Nor does the allowlist stop data leaving: some allowed hosts take
   uploads to storage anyone can own, given a signed URL
   (`*.blob.core.windows.net`, `*.googleapis.com`, and `*.amazonaws.com`
   when AWS isn't brokered). Nor does it stop a tunnel: two of its
   wildcards cover machines anyone can rent (docs/design.md, "Egress
   filtering"; known and left open, user, 2026-12-31). It limits where the agent reaches with
   credentials, not what it can send.

   **No dependency on sbx** (2026-11-22): assume work won't allow Docker
   accounts. Prototyped on sbx, then Lima; it now runs on microsandbox
   (`docs/microsandbox.md`).

   **Two tracks (2026-11-22): personal first, then work.**
   - *Personal* (build first): GitLab, with my own GitLab user's
     credentials through the broker (not the `<user>-agent` user), and
     AWS; the agent is Claude Code; it runs directly in the sandbox or
     from VS Code over SSH into it.
   - *Work* (adapt it): GitHub, AWS, Datadog and Wiz; the agent is Kiro;
     it runs directly in the sandbox or from Kiro IDE over SSH into it.
2. **Restrictions finer than the providers offer.** The main case is
   GitHub: push only to `agent/<user>/...` branches, open and edit only
   PRs from those branches, never merge. Fine-grained tokens and
   rulesets can't say "this user, but only when it is the agent", so a
   proxy we own enforces it (policy written in Go over git, API and MCP
   requests; Cedar dropped for now, 2026-11-22).
3. **Elective use, and what enforcement is possible.** The harness uses
   the developer's normal credentials, and the developer keeps using
   them elsewhere. Nothing today forces an agent through the harness.
   The second track asks what *could* force it, and what each enforcement
   point requires us to trust.

## The trust question

Keep these parties separate when reasoning about enforcement:

| Party | Stance |
|---|---|
| The user | Not malicious, but not relied on to configure anything correctly or to resist convenience. A deliberate insider (mints a PAT, writes a script) is out of scope; existing controls cover that. |
| Agent software (Kiro, Claude Code, …) | Vendor code and replaceable by any other client. Useful for UX, not an enforcement point on its own. |
| The IDE connection (VS Code, then Kiro, over SSH) | A second path between sandbox and Mac. Relied on, through settings we ship, not to pass the Mac's credentials (SSH agent, git credential helper) into the sandbox. |
| Sandbox runtime (microsandbox, run by our supervisor) | Trusted to confine the agent: no host credentials, egress only through the domain filter and the broker. |
| Broker / MCP proxy (ours) | Trusted: holds credentials, enforces policy. Its integrity on a Mac rests on the OS (code signing, MDM). |
| Model provider / model gateway | The org controls access to it; the strongest candidate chokepoint, since every agent needs a model and users don't bring their own corporate one. |
| Provider (GitHub, AWS, Datadog, Wiz) | Goal: rely on nothing it doesn't already ship. Secondary goal: find small, standard features it would happily add (e.g. per-credential network binding, delegation markers in audit logs). |

## Current state

As of 2026-11-22. **microsandbox is the VM layer** (user's decision;
`docs/microsandbox.md`, `docs/prototype-plan.md` step 6b). `<cli> start <name>`
(or `create`) starts one supervisor process per sandbox. It owns the VM through
microsandbox's Go SDK and serves the broker on a Unix socket, which the
guest reaches over vsock. If the process dies, so does the VM. The egress
policy is microsandbox's, compiled from the allowlist's layers.

On the user's Mac, against `<user>/test`, these pass:
- git push rules and glab, through the broker, with the user's own
  credentials;
- Claude Code, with its credential in the broker;
- egress and DNS limited to the allowlist;
- the lifecycle: down and up, SIGKILL fails closed;
- SSH;
- Docker in the guest, on its own ext4 disk;
- AWS: the agent calls the AWS MCP Server with `mcpcli` or `curl` at
  `aws.broker.internal/mcp`; the broker runs AWS's stdio proxy on the Mac
  (`docs/prototype-plan.md` step 7). In proxy mode, since 2026-11-25, at
  the server's own URL (`aws-mcp.us-east-1.api.aws/mcp`), which the
  broker answers itself; proxy mode has no vsock route (checked on the
  Mac 2026-11-27 with every provider logged in:
  `docs/transparent-broker.md`, "End to end with every provider").

The Lima backend was removed the same day (in git at `695143a`), with its
netstack and gvisor.

Still open:
- VS Code: the bridges check runs unattended (`checks/vscode-e2e/`, step 2); the git extension's socket and the remote `code` CLI stay open; Claude Code's extension installs and works on the remote; a repo's `.vscode/settings.json` overrides our settings (no new bridge, but ports and askpass come back); `<cli> code <name> [dir]` (now `<cli> vscode`) checked by the user;
- allowing a host without `rm`: waiting for microsandbox#1538;
- sandbox creation speed. Done: per-component timings in `run.log` (`[provision] <name> took Ns`, `sandbox running`, `provisioned`), and every new sandbox starts from an image built on the Mac with Docker or Podman (cached when unchanged), so a first start runs only `ca broker apply`. Checked on the Mac 2026-11-27: the first creation, which builds the image, spent most of its time installing Claude Code; a second creation from the cached image was much faster. Then, both done (nothing left open here):
  1. one image layer per component, done 2026-11-27: `guest.ImageDockerfile` writes a layer per baked component, in provision.sh's order, each copying only its own file and removing its apt lists, with `PROVISION_HASH` in the last layer. Built in this sandbox's Docker: from scratch 454s (base 82s, git 31s, docker 163s, claude 163s); after a change to a component the image doesn't run (`apply`), 1s (it used to rebuild everything); after a change to `70-claude.sh`, 174s (only Claude's layer). Claude's install still takes minutes whenever its layer or one before it changes; since 2026-12-20 the version is pinned (`agent/70-claude.sh`), so images built on different days get the same Claude Code, and a new pin rebuilds only its layer. *Unverified* with Podman and on the Mac;
  2. the Docker build at every create, done 2026-11-29, measured on the Mac (`[image]` lines; `[create]` stages in `run.log`): a create from a cached image went from 8–15 minutes to 4.6s (image 1.5s, microsandbox's create 0.8s, provisioning 1.5s). Two causes: the base's manifest digest changed on every build (Docker Desktop's provenance attestation), so `-f`'s Dockerfile missed the cache from its first layer and was loaded into microsandbox again, fixed with `--provenance=false --sbom=false`; and a `# syntax=docker/dockerfile:1.7` line in the personal track's Dockerfile, whose frontend spent 90s resolving `localhost/<cli>-base` (0.9s without it), removed there (the built-in frontend has `ADD --keep-git-dir`), and `build` warns about one. `ubuntu:26.04`'s metadata took 14.9s once and 0.2s the next time: Docker Hub, not ours;
- the work track: built in its own repository (2026-11-24) with GitHub limited to some owners (`github.Config.Owners`), npm (`providers.NPM`, `jig.NPM`), kiro-cli (`agent.KiroCLI`) and `Track.BrokerMode`; not yet run in a sandbox;
- the pitch (user, 2026-11-23): a full-featured sandbox (own image, host
  folders, brokered providers, an editor over SSH). Sell it first for
  one-shot investigations; with Kiro IDE's remote SSH, people may use it
  as their everyday dev sandbox.

The agent runs on the Mac itself and asks before running commands.

## Files

| File | What it is |
|---|---|
| `README.md`, `LICENSE`, `NOTICE` | The public overview; Apache 2.0 (2026-11-24), copyright Steven Pelley; NOTICE credits the host names taken from sbx's balanced policy |
| `docs/design.md` | The harness design (2026-11-21; editor over SSH added 2026-11-22): the two tracks, VS Code then Kiro over SSH into the sandbox, egress filtering, packaging as one process per sandbox, leaving sbx (for Lima, since removed, then libraries that boot VMs), dev containers, the broker, the sandbox backend interface, whether OpenShell is easier behind an IDE, packaging, open questions |
| `docs/prototype-plan.md` | The personal track, step by step, ending on microsandbox (6b): who tests what (this sandbox vs the user's Mac) |
| `docs/microsandbox.md` | microsandbox as the VM layer (2026-11-22, msb 0.7.16): checks on the Mac, the broker over vsock, the supervisor, Docker, the environment |
| `docs/transparent-broker.md` | A broker the guest doesn't name (2026-11-23, msb 0.7.16, sbx v0.54.0): the broker as microsandbox's outbound CONNECT proxy, terminating brokered SNI and splicing the rest; sbx's upstream proxy; declarative rules (Go decoders, lookups, CEL) and the broker as a library; the hook tested with a toy proxy and through the Go SDK (2026-11-24); proxy mode as built, `--broker proxy` at create, and its end-to-end checks; egress decided by the broker, with DNS through a resolver on the Mac (investigated and tested 2026-11-24, not built) |
| `docs/no-docker-in-sandbox.md` | Keeping Docker out of the agent's sandbox (2026-11-27; decision: not now, our workflows depend on Docker in the guest): services in the sandbox for unit tests, a narrow job runner in a throwaway VM for image integration tests, GitHub Actions as the final check and its secrets risk; when to look again |
| `docs/openshell.md` | OpenShell revisited (2026-11-27, v0.1.10; decision: stay on microsandbox): our broker on its middleware, upstream proxy and providers; why Docker can't run in its sandboxes on any driver, the libkrun VM included (its runtime, kernel and PID 1); Sysbox; container vs VM sandboxes on a Mac; bubblewrap and Seatbelt |
| `docs/rule-library.md` | A shared library of service rules, prior art (2026-12-04; nothing like it exists yet): projects that filter agents' requests (airlock-cred-proxy, the closest and archived; OpenShell's provider profiles and Cedar; Leash, agentcage, keycard's egress-proxy, Zentinel), what our GitHub provider does that they don't, and what a library of rule sets would need |
| `docs/cedar-plugins.md` | Request plugins that feed Cedar (2026-12-04, a design, not built): a plugin per service turns a request into Cedar actions, entities and context, with facts looked up through the broker's credential (a push's branches, a PR's real head, the agent's login); OpenShell's Cedar schema for comparison, and its Cedar plans (checked 2026-12-04: nothing like these plugins; Dogwood's information providers, cedar#2511 and a pre-policy hook come close); Dogwood (checked 2026-12-04: the closest design, Cedar with computed context fields, not one to adopt); what Cedar can't express (quantifiers, string building) and how the plugin covers it; cedar-go's state |
| `docs/smolvm-gondolin.md` | smolvm and Gondolin compared with microsandbox (2026-11-29, smolvm v1.37.7, Gondolin v0.14.0, msb 0.8.3; recommendation, not a decision: stay on microsandbox, smolvm the one worth a prototype): changing the allowlist on a running sandbox, fitting our broker in as the network hook, tooling, security review and supply-chain risk; researched only, nothing run |
| `docs/gvisor.md` | gVisor as an engine, with dockerd inside the sandbox (spike, 2026-12-24, runsc 20261224.0, Docker 29.10.2; recommendation, not a decision: split the broker out behind a Unix socket, and try a real test suite before adopting gVisor): Compose and its DNS work, given `iptables-legacy` and a workaround for a gVisor ARP bug; a sandbox with no network, reaching only a broker on a socket; speed, storage, AWS Lambda MicroVMs from the docs |
| `docs/broker-split.md` | The broker on its own (2026-12-24, a design; steps 1 to 4 are built: the policy, the proxy front end using it, `<cli> broker`, and the sandbox's helper; step 5 as an option, `JIG_BROKER_MODE=socket`): it enforces the allowlist, resolves names and dials them itself, on a Unix socket for any engine (`<cli> broker <name>`), and microsandbox moved to the same path last, with a deny-all policy and its vsock route; the helper that gives a sandbox with no network ordinary HTTP and HTTPS (tested in gVisor); the order of work |
| `docs/tailscale.md` | Sandboxes in the user's tailnet, SSHing to each other (2026-12-31): the device runs on the host, not in the sandbox, which can't reach Tailscale's servers; the admin console's setup, how it joins, prune, what was checked and what only a real run can |
| `docs/tracks.md` | Writing a track (2026-11-24): `jig.Track`'s fields; providers (broker and login halves), agent, editor, VM runtime, provisioning components, guest settings, allowlist layers, the CA; what a track can't change yet; a checklist for a new one |
| `docs/library-split.md` | Splitting the harness into a common library and per-track modules (reviewed 2026-11-24, not built): where providers, base image, corporate CA, agent, editor and VM runtime are hardwired; proposed `Track`, `Provider`, `Agent`, `Editor`, `Backend` seams and the order to build them; the PR marker (branch vs title tag vs label) |
| `docs/enforcement.md` | Making the harness required (2026-11-22): threats, model-gated chain of trust, network and provider-side options, small provider asks |
| `broker/providers/` | **Start reviewing here.** The provider registry: `Provider` (name, hosts per mode, handlers, guest settings), one file per provider (`gitlab.go`, `github.go`, `anthropic.go`, `aws.go`, `npm.go`, `mcpserver.go`, `jira.go`) naming the `Routes` function that holds its policy; `Config.Providers` holds those that are on. In proxy mode (`Config.Proxy`) they're served under their real hostnames (`Hosts`); GitHub builds only the active mode's tables (`github.ServerRoutes`, or `ProxyRoutes` for its web and API hosts, github.com and api.github.com by default) |
| `broker/<provider>/routes.go` | `Routes` (`gitlab`; `github` has `ServerRoutes` and `ProxyRoutes`, one set of tables per mode, from shared route lists; in `anthropic.go` and `aws.go` for the two without per-request rules): the provider's upstreams with their credentials, then its route table (every request it serves, the check it runs, where it goes); anything unmatched is denied, except in proxy mode, where GitHub and GitLab forward unmatched reads without the credential (their last route, `anonymous.read`). The checks are beside it (`checks.go`, `mcp.go`, `graphql.go`); tests run through `providers.Build` |
| `broker/` | The core: `broker.go` (routes, matching, decision log), `policy.go` (the shared rules: agent branches; no title tag since 2026-11-24), `upstream.go` (credential injection, header rewriting), `request.go` (reading requests as the provider does: no dot segments, no case-variant JSON keys, no URL parameters beside a checked body), `server.go` (routing by host, SNI check), `listen.go` (TLS, Unix socket, token commands), `connect.go` (proxy mode's front end: microsandbox's CONNECT proxy; terminates brokered names, resolves and splices those on the allowlist, refuses the rest), `ca.go` (the name-constrained CA). `gitproto/` parses pushes, `mcp/` JSON-RPC, `brokertest/` the shared test fixtures. `dns.go` (2026-12-24): the helper's DNS, answered from the policy, never resolved |
| `allowlist/` | The egress allowlist: groups (`lists/sbx-balanced.yaml`, copied from sbx's balanced policy, and `lists/groups.yaml`, ours and the providers'), the base layer, user and org layers; a provider's hosts drop out when the broker serves it |
| `egress/` | Where a sandbox may connect (2026-12-24, `docs/broker-split.md`; used by `broker/connect.go`): `Policy.Decide` (a name and port: terminate, splice or deny) and `Dialer`, which resolves the name itself and refuses addresses that aren't public |
| `jig/` | The CLI, as a library (`Track`: the command's name, providers, agent, editor, backend, base image, global options that offer more providers (`Track.Options`, passed to the supervisor in `JIG_OPTIONS`); `Main`; `Personal`). `main.go`: the commands and the usage, which lists every one (2026-11-28: `create`, `start`, the agent's and the editor's commands, `ssh`, `stop`, `rm`; `setup`, `login`, `logout`, `build`; `denied`, `allowlist`; `broker`; `ca`, `ssh-config`, `self uninstall`; then what's left to msb). `setup` (its login checks are the providers' `ProviderCLI.Tools`), `login`, `logout`, `self uninstall` in `login.go` (each provider's login, status, settings and broker provider in `login_<name>.go`, listed in `registry.go`; settings in `~/.<cli>/settings.json`, by provider, tokens in the Keychain, or off macOS in files (`tokenfile.go`, 2026-12-30), extra hosts in `~/.<cli>/allowlist.yaml`); the sandbox commands in `lifecycle.go` (`supervisor.go`: broker plus VM, this executable again with `JIG_SUPERVISOR=<name>`; `brokerhost.go` the broker, which also runs without a sandbox (`<cli> broker <name>`, on a Unix socket, 2026-12-24) and follows the allowlist's files, `spec.go` the sandbox from the config, `provision.go` the guest, through `sandbox.Backend`; `guestconfig.go`: the guest's settings, from the providers and the agent; `track.go`: the agent and editor in use; `remote.go`: SSH and the editor; `sshd.go`: the guest's OpenSSH sshd, for an editor that needs it (Kiro)); `ca.go`: `ca`, extra CA certificates (a TLS-inspecting proxy's root) for the image build and every start; `image.go`: every new sandbox's image, built on the Mac first (Docker or Podman, from their cache when unchanged, then `msb load` unless cached; `JIG_PLAIN_IMAGE=1` skips it), `build` ahead of time and your own Dockerfile on the base (jig.yaml's image, or `build -f` once; tagged by image ID); `config.go`: `jig.yaml`, what create and build use (volumes, engine, image, agent_login), read from the working folder then `~/.<cli>/jig.yaml`, the local file's settings winning (user, 2026-12-10; it replaced the Dockerfile `build -f` recorded in settings.json, which it moves there); `agentlogin.go`: `agent_login`, per sandbox: the agent's credential in the broker or a sign-in inside the sandbox (Claude Code's Remote Control needs the second); `mounts.go`: the exchange folder, jig.yaml's volumes and `create -v <host>:<guest>:ro\|rw` (msb's syntax, all three parts required); `brokermode.go`: the mode at create (`Track.BrokerMode`, `JIG_BROKER_MODE`: server, proxy or socket), the proxy's port and password; `helper.go`: socket mode's helper in the guest (2026-12-24); `allowlist` prints the compiled list |
| `tailscale/` | The client of Tailscale's API, on the host only (2026-12-31, `docs/tailscale.md`): one-use auth keys, listing and deleting devices. `jig/tailscale.go` joins a sandbox's device at start, sets up SSH in the guest and has `tailscale prune`; `jig/login_tailscale.go` its two logins; `jig/75-tailscale.sh` the image's component (OpenSSH), there only if the track offers `jig.Tailscale`; `broker/sandboxes.go` the broker's CONNECTs to and from other sandboxes |
| `tailnet/` | A sandbox's device in the tailnet, on the host, with Tailscale's library (2026-12-31, `docs/tailscale.md`): `Track.Tailnet`. A Go module of its own, so that the rest needs neither its Go version nor its dependencies: `./...` here leaves it out |
| `cmd/msb-jig-sbx/` | The broker for an sbx sandbox: on the Mac's loopback, plain HTTP, behind a session token |
| `sandbox/` | The VM runtime (`Backend`: open from a `Spec`, exists, remove; `Guest`: files, run, jobs, stop) and `Microsandbox`, the only place the CLI's sandboxes touch the microsandbox SDK |
| `agent/` | The coding agent (`Agent`): its provision component, its guest settings and instructions file, its editor extensions. `ClaudeCode` (`70-claude.sh`, a pinned Claude Code, checked by SHA-256 like kiro-cli's; 2026-12-20); `KiroCLI` (`70-kiro.sh`, a pinned kiro-cli; steering, permissions and settings files; 2026-11-24) |
| `broker/npm/` | The npm provider (2026-11-24): read-only registry routes (no publish, dist-tags, access, login or tokens), tarball URLs rewritten to the broker in server mode |
| `broker/hostedmcp/` | A vendor's hosted MCP server (2026-11-24): its endpoint only, `tools/call` allowed for a list of tools, `tools/list` filtered to it; `providers.MCPServer` wraps it, one per server, with mcpcli in the guest |
| `broker/jira/` | Jira Cloud's REST API, read-only (2026-11-24): GETs and the POSTs that read, sent to Atlassian's gateway for the site's cloud ID with a scoped token; `providers.Jira`, `jig.Jira` (`login jira`, Keychain item `<cli>-jira`) |
| `oauth/` | The harness as an OAuth client of a hosted MCP server (2026-11-24): discovery (RFC 9728, RFC 8414), registration of a public client (RFC 7591), sign-in with PKCE and a loopback redirect, and `Source`, the broker's refreshing access token; `jig.OAuthMCP` (`jig/login_oauth.go`) is its login, `jig/mcplist.go` lists a server's tools at login |
| `editor/` | The editor on the Mac (`Editor`: find, configure, install, open) and how it reaches a sandbox: per-sandbox SSH keys and config; `VSCode`, with the harness's VS Code settings; `Kiro` (Kiro IDE 1.5's Remote SSH, 2026-11-25) |
| `guest/` | What goes into the VM: `provision/` (`provision.sh`, one script for the image and the microsandbox guest, sources `lib.sh` and `components/NN-<name>.sh` in order; the `apply` component writes `guest.Config`, `ca` trusts the extra CAs), `config.go` (`guest.Config`: the environment, git settings, files and packages the supervisor builds per sandbox), `instructions/` (the agent's instructions, a section per provider), `install-keys.sh`, the image's `Dockerfile`, `mcpcli/` (the agent's MCP client, copied from the `sbx-mcp-client` skill). `helper.py` (2026-12-24): DNS, HTTP and HTTPS for a sandbox with no network, through the broker's socket (`docs/broker-split.md`); the supervisor runs it in socket mode (`jig/helper.go`) |
| `checks/` | `mac-check.sh` (2026-12-25; run on the Mac, `TRACK=<the track's main package>`): builds the track's command from this checkout in a temporary folder and checks a new sandbox end to end, in proxy or socket mode: each logged-in provider's reads and refused writes, a branch pushed and deleted (`GITHUB_REPO`, `GITLAB_REPO`), apt, npm, PyPI, Docker, what the broker refuses, a restart, and `socket-only/`. The others: `bridges.sh` (run in the editor's terminal), `vscode-e2e/` (VS Code over Remote-SSH, unattended, running `bridges.sh` through a probe extension), `step1-docker.sh` (step 1 against a container, with `ssh-setup/` writing the keys and config), `socket-only/` (run on the Mac: a sandbox that denies all egress and has only the broker's socket; `-engine docker` is its control), `gvisor/run.sh` (Linux, arm64: a gVisor sandbox with Docker inside and only the real broker's socket; uses `spikes/gvisor/`; `runc` as its argument is the control) |
| `spikes/gvisor/` | The scripts behind `docs/gvisor.md`, to repeat its checks (`README.md`), and `gvisor-arp-issue.md`, a draft bug report for gVisor, not filed |

## Working rules

- Verify: `test -z "$(gofmt -l .)" && go vet ./... && go test ./...`,
  and in `tailnet/`, a module of its own, `go vet . && go test .`
  (`go vet` doesn't check formatting; `gofmt -l` lists unformatted
  files without failing, hence the `test -z`), and `checks/step1-docker.sh`
  (needs Docker; builds `msb-jig-sandbox:dev`). On the Mac, with a
  track: `checks/mac-check.sh`.
- A check reads a request the way the provider will, or the request means
  one thing to the broker and another upstream. Read bodies with
  `ReadJSONBody` or `DecodeJSON` (`broker/request.go`), never plain
  `json.Unmarshal` into a struct (Go matches keys ignoring case); don't
  read a body while the URL's parameters could stand in for it; on
  GitLab, refuse text that holds quick actions (`/merge`, `/approve`).
- The CLI supplements msb, it doesn't wrap it (user, 2026-11-28). A
  command named like one of msb's means what msb's means, plus the
  broker: `create` makes and starts a sandbox, `start` starts one that
  exists, `ssh` is a shell, `rm` refuses a started sandbox without
  `-f`, `create -v` takes msb's `<host>:<guest>:<mode>` with no defaults.
  What stays the same from one create to the next goes in `jig.yaml`
  (`jig/config.go`), not in more flags or in settings.json.
  Don't add a command or flag msb already has under another name or
  meaning, or one that only repeats msb (listing, inspecting, logs,
  `exec`, `cp`): point to msb in the usage instead. Every command is in
  the usage; nothing is hidden (the supervisor is started through
  `JIG_SUPERVISOR`, not a command). Choices that belong to the track
  aren't flags (`Track.BrokerMode`; `JIG_BROKER_MODE` and
  `JIG_PLAIN_IMAGE` for experiments, listed in the usage).
- Research notes carry the date and tool versions they were checked
  against. Mark anything not tested or not confirmed in a source as
  *unverified*, and list sources at the end.
- Write plainly, in the style of `docs/design.md`: short
  sections, direct answers first, then detail.
- Never put real credentials, tokens or work-internal names, hosts or
  account IDs in this directory. Work details (Kiro as the work editor,
  Podman on work Macs, Okta for AWS) are fine at that level of
  generality.
- A provision component that downloads a tool pins its version and
  checks the download's SHA-256 (`agent/70-kiro.sh`); it doesn't pipe an
  installer into a shell.
- Experiments that need a sandbox tool or a provider account run on
  the user's machine or a throwaway account; ask before creating
  anything in a real provider.
- Changes come in as pull requests on GitHub
  (`stevenpelley/msb-jig`); a track pins this module at a commit and
  updates the pin once the change is merged.
