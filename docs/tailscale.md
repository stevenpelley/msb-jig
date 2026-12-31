# Tailscale: sandboxes that SSH to each other

*2026-12-31, tailscale 1.106.8 (its Go library, tsnet), msb 0.8.7. Checked
in Docker with Tailscale's own test control server ("What was checked");
not yet run against Tailscale's service, or on microsandbox:* unverified
*marks what that leaves.*

Sandboxes on the user's machines (a laptop, a home server) reach each other
over SSH through the user's tailnet, and nothing else in it. The sandbox has
no part of Tailscale: its device runs on the host, and it can't reach
Tailscale's servers. A track turns it on:

```go
t.Providers = append(t.Providers, jig.Tailscale, jig.TailscalePrune)
t.Tailnet = func(c jig.TailnetConfig) jig.Tailnet {
	return tailnet.New(tailnet.Config{Dir: c.Dir, Hostname: c.Hostname, Tag: c.Tag, Logf: c.Logf})
}
```

`tailnet` is a Go module of its own in this repository
(`github.com/stevenpelley/msb-jig/tailnet`): Tailscale's library needs Go
1.27.4 and some 350 packages, and adds about 28 MB to the command, which a
track that doesn't offer it shouldn't carry. It imports nothing of the
rest, so the two need no matching versions.

## Using it

Once, in Tailscale's admin console (none of it is in the library):

1. Put this in the policy file, and remove the default rule that allows
   everything: with it, the sandboxes' limits rest on this code alone.

   ```json
   {
     "tagOwners": { "tag:sandbox": ["autogroup:admin"] },
     "hosts": { "laptop": "100.x.y.z", "homeserver": "100.x.y.z" },
     "grants": [
       { "src": ["autogroup:member"], "dst": ["autogroup:self"], "ip": ["*"] },
       { "src": ["tag:sandbox"], "dst": ["tag:sandbox"], "ip": ["tcp:22"] }
     ],
     "tests": [
       { "src": "tag:sandbox", "accept": ["tag:sandbox:22"], "deny": ["laptop:22", "homeserver:22"] }
     ]
   }
   ```

   The first grant keeps the user's own devices connected; a tagged server
   needs a grant of its own.
2. Turn on device approval. A device signed in by hand, without a key of
   ours, then gets nothing until it's approved.
3. Make an OAuth client per machine with only the `auth_keys` scope and
   `tag:sandbox`; and one with only `devices:core` and `tag:sandbox`, for
   prune.

Then:

```sh
<cli> login tailscale          # each machine: its auth_keys client's secret
<cli> login tailscale-prune    # one machine: the devices:core client's
<cli> create <name>            # joins; prints the device's name and address
<cli> tailscale prune --idle 7d
```

In a sandbox: `ssh <name>.sandbox <command>`, where the name is the
device's, `<sandbox>-<machine>`. A wrong one (`ssh x.sandbox`) lists those
there are. `scp`, `rsync`, `git` and `ssh -L` work the same way.

A sandbox made before the track offered Tailscale has no OpenSSH in its
image: `rm` and `create` it. `start` says when a sandbox couldn't join, and
why; it works without the tailnet.

## How it works

- **The device is the host's** (`tailnet/tailnet.go`): one tsnet node per
  sandbox, in its supervisor's process, with a network stack of its own; the
  host's own Tailscale, if any, has nothing to do with it. Its identity is
  in `~/.<cli>/<sandbox>/tailnet` (0700). The guest never has the OAuth
  secret, an auth key or a device key.
- **Why not in the sandbox.** The first design ran `tailscaled` in the
  guest, with Tailscale's servers on its allowlist. An agent that is root
  there (the `docker` group is enough) could then sign it in to another
  tailnet, and the broker, which copies those connections unread, couldn't
  tell. That is unacceptable (user, 2026-12-31).
- **Tailscale's servers are never allowed**: `allowlist.Never` refuses
  every name under `tailscale.com`, in a layer file (an error) and in the
  broker's policy, whatever else would allow it.
- **Joining** (`jig/tailscale.go`), at every start, while the VM boots. A
  device Tailscale knows needs no key. A new one, or one that was pruned:
  the supervisor exchanges the OAuth client's secret for an access token and
  makes an auth key (one use, 10 minutes, pre-approved, tagged
  `tag:sandbox`, not ephemeral). A key made by an OAuth client must carry a
  tag that client may use, and a device without the tag is taken offline.
- **Outgoing** (`broker/sandboxes.go`). The guest's ssh runs
  `guest/helper.py` as its ProxyCommand, which asks the broker to CONNECT to
  `<name>.sandbox:22`. The host looks the name up among the tailnet's
  devices with the tag and connects to that one. No other port, and no
  address or other name, gets anywhere.
- **Incoming.** The guest's helper keeps one CONNECT to
  `ssh-in.broker.internal:22` waiting. The host takes connections to the
  device's port 22 from devices with the tag only, and answers the waiting
  one; the helper runs `sshd -i` on it and asks again. Nothing listens in
  the guest.
- **No SSH keys to manage.** The tailnet has authenticated both devices, so
  this sshd takes any key for the `agent` user, and ssh any host key for
  `*.sandbox`. That is safe only because no other way leads to that sshd:
  don't give it a listener.
- **The policy above is a second fence**: the same limits hold here without
  it, on both hosts.
- **Socket mode only.** In the other modes the guest has no such route to
  the broker.
- **Prune** deletes a device only if it is tagged `tag:sandbox`, the API
  says it isn't connected, and it was last seen longer ago than `--idle`;
  anything unclear counts as in use. It lists the devices, asks, and looks
  again before deleting.
- **Storage**: the secrets are in the Keychain, or off macOS in files in
  `~/.<cli>/_tokens` (0600). `create` refuses to mount the state folder, one
  above it, or a sandbox's in it (its `share` excepted).
- **`rm`** keeps the device, for the next sandbox of that name.

## What was checked

2026-12-31. `tailnet/tailnet_test.go` runs real tsnet devices against
Tailscale's `testcontrol` server and relay. By hand, two containers without
a network, on a microsandbox guest's kernel, each with the real `helper.py`,
broker, join code, image component and OpenSSH; and `testcontrol`, changed
to take one-use keys, delete devices and allow port 22 only:

| Question | Answer |
|---|---|
| SSH both ways, `scp`, `rsync`, a terminal, `ssh -L`, 8 at once? | Yes; a start takes about 3 s to join |
| Can a sandbox reach a device without the tag, or be reached by one? | No, with a policy that allows it |
| Another port, an address, `root`? | Refused |
| Tailscale's servers, from the guest as root, by DNS, 443 and 80? | Refused, each |
| Does anything listen in the guest? | No |
| A restart? | Same device, no new key |
| Pruned while stopped? | Joins as a new device at the next start |
| A secret, token, auth key or device key in the guest, or in the log? | No |
| Can any user in the guest use the vsock route, as ssh needs? | Yes, in a real microsandbox guest |

*Unverified*, for the first run on real machines: Tailscale's API and the
policy above; device approval; tsnet on macOS beside the Tailscale app, and
whether macOS's firewall asks about it; `sshd` on a vsock connection (it
was a Unix socket here); whether the `devices:core` client's tag limits what
it can delete (if not, prune's own filter is the only guard).
`checks/mac-check.sh` in socket mode covers a sandbox's join.

## Limits

- **Only Tailscale's own servers are blocked.** Its client also works with
  a control server and relays anyone can run (Headscale), so an agent that is
  root could join a tailnet run by someone who has a server at a name the
  allowlist has. The stock one has such names: `*.googleusercontent.com`
  (Google Cloud's VMs are under `bc.googleusercontent.com`) and, without an
  AWS login, `*.amazonaws.com` (EC2, load balancers). This isn't
  Tailscale's alone: any tunnel to a cloud host does it (docs/design.md,
  "Egress filtering"). A tailnet makes it harder to see: the log has a
  name, a time and byte counts, and WireGuard hides who is at the other
  end and what they do, inwards too. Accepted and left open for now (user,
  2026-12-31).
- A sandbox can use another's internet access by logging in to it: a
  broker doesn't see inside SSH. Each is still behind an allowlist.
- Any process in the guest may take the waiting connection in the helper's
  place, and pose as this sandbox's sshd to the user's other sandboxes. It
  could as well as root, which the agent can be.
- A supervisor's crash or `stop` ends the sandbox's SSH sessions.
- Revoking an OAuth client or key doesn't remove devices: prune does, or the
  admin console.

## Sources

Tailscale's source at v1.106.8 (`tsnet/tsnet.go`: `start`, the auth key
from the environment, which `Join` clears, and `getTCPHandlerForFlow`, which
drops what has no listener; `ipn/ipnlocal/local.go`: the cached network map;
`feature/oauthkey/oauthkey.go`: the OAuth client's ID is ignored, the secret
names it) and `tailscale.com/client/tailscale/v2` v2.13.0 for the API.
