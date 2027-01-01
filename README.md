# msb-jig

A sandbox for coding agents on a Mac, with a credential broker that keeps
your tokens out of the sandbox and enforces rules finer than GitHub's or
GitLab's own.

The agent (Claude Code today) runs without permission prompts inside a
[microsandbox](https://github.com/superradcompany/microsandbox) VM. Your
editor connects to it over SSH. The VM reaches the network only through an
allowlist, and reaches GitLab, GitHub, the Claude API and the AWS MCP
Server only through a broker on the Mac. The broker holds your credentials
and checks every request. For example, the agent may push only to
`agent/<user>/…` branches, edit only its own pull requests, and never merge
or approve.

**Status: a working prototype, used on one personal Mac.** It is not a
product: expect rough edges, and read `docs/` before relying on it. It
makes the safe path the easy one; it doesn't stop a user who deliberately
hands the agent a token, and the allowlist limits where the agent can reach
with credentials, not what it can send.

## How it works

```
 Mac                                         microsandbox VM
┌───────────────────────────────┐           ┌──────────────────────────┐
│ the CLI's supervisor (one per │  vsock    │ agent (Claude Code)      │
│ sandbox)                      │◄──────────┤ git, gh, glab, mcpcli    │
│  • broker: your tokens, the   │           │   → *.broker.internal    │
│    providers' rules           │           │ Docker, your tools       │
│  • owns the VM: if it dies,   │  egress   │                          │
│    the VM stops               │  policy   │ everything else: only    │
│                               │◄──────────┤ allowlisted hosts        │
│ editor (VS Code) ── SSH ──────┼──────────►│ sshd                     │
└───────────────────────────────┘           └──────────────────────────┘
```

- **The broker** (`broker/`) serves each provider under a name the guest
  reaches over vsock (`gitlab.broker.internal`, …). In *proxy mode* it is
  instead the VM's outbound proxy, terminating the providers' real host
  names (the AWS MCP Server's included), with no vsock route, bridge or
  `/etc/hosts` names in the guest. Each provider's route table lists every request it allows and the
  check run on it; anything else is denied.
- **The allowlist** (`allowlist/`) comes in layers: a base, organisation
  layers, then your own. The hosts of brokered providers leave it.
- **Provisioning** (`guest/`) is a set of shell components, built into a
  base image once and applied at every start from settings the supervisor
  computes: environment, git rewrites, tool configs, the agent's
  instructions, extra CA certificates.

## A library with tracks

The code is a Go library, `github.com/stevenpelley/msb-jig`. A *track* is
one command that picks its providers, agent, editor, VM runtime and base
image (`jig.Track`) and runs `jig.Main`:

```go
package main

import "github.com/stevenpelley/msb-jig/jig"

func main() {
	t := jig.Personal()
	t.Name = "my-jig" // the command's name: usage, ~/.my-jig, Keychain items, images
	jig.Main(t)
}
```

`jig.Personal()` is GitLab, GitHub, Claude and AWS; Claude Code; VS Code;
microsandbox; Ubuntu. Another track replaces any of those with its own
implementations of `providers.Provider`, `agent.Agent`, `editor.Editor` and
`sandbox.Backend`, and adds its own allowlist layer, provisioning and guest
settings (`docs/tracks.md`).

## Using it

Requirements: macOS, Go 1.26, [microsandbox](https://github.com/superradcompany/microsandbox)
(`msb` 0.8.7, the Go SDK's version: an SDK can refuse a runtime it wasn't tested with), and
Docker or Podman: every new sandbox starts from an image built on the Mac,
from the engine's cache when nothing changed (`JIG_PLAIN_IMAGE=1 <cli>
create` instead installs everything in the guest, which takes minutes). Optional: `glab`,
`gh`, `claude`, the AWS CLI and `uv` for the providers you log in to, and
VS Code's `code` command for `<cli> vscode` (a headless machine doesn't
need it; if you add it later, run `<cli> setup` again).

Build your track's command (above); `<cli>` below is its name
(`Track.Name`). Then:

```sh
<cli> setup                 # check the Mac, the editor profile (if the editor is installed), the base image
<cli> login all             # choose providers; tokens stay in your logins or the Keychain (Linux: ~/.<cli>/_tokens)
<cli> create <name>         # build its image, create the sandbox and start it
<cli> vscode <name> [dir]   # VS Code on it (or claude <name>, ssh <name>), starting it if stopped
<cli> stop <name>
<cli>                       # no arguments: every command (build, rm, denied, ca, …)
```

What stays the same from one sandbox to the next goes in `jig.yaml`:
`~/.<cli>/jig.yaml` for your defaults, and `./jig.yaml` in the folder you
run `create` from, whose settings win. Relative paths are the file's, and a path may start with
`~` or `$HOME`, so the file can be shared between people and machines.

```yaml
volumes:                  # as msb create -v: <host>:<guest>:ro|rw, guest under /mnt
  - ~/repos:/mnt/repos:rw
engine: podman            # docker or podman; default: the first that answers
image:                    # your Dockerfile on the base image (ARG JIG_BASE, FROM ${JIG_BASE})
  dockerfile: image/Dockerfile
agent_login: sandbox      # the agent signs in inside (Claude: /login, for Remote Control);
                          # broker: the credential from `<cli> login`
```

The CLI supplements microsandbox's `msb` rather than wrapping it. Where
`msb` has a command of the same name (`create`, `start`, `stop`, `rm`,
`ssh`), the CLI's does the same and also runs the sandbox's broker. For
everything else, such as listing or inspecting sandboxes, use `msb`
(`msb ls`, `msb inspect <name>`).

State lives in `~/.<cli>`: settings, your allowlist layer
(`allowlist.yaml`) and one directory per sandbox. On Linux, which has no
Keychain, also the tokens you paste at `login`: unencrypted files in
`_tokens`, readable by your user only, as `gh` and `glab` keep theirs on a
machine without a keyring. Don't mount that folder, or your home folder,
into a sandbox. Linux is new (2026-12-30): `create` and Docker in the
sandbox work on one x86-64 server; `checks/mac-check.sh` hasn't been run
there. An x86-64 CPU without AVX2 and BMI can't boot microsandbox's
guest kernel, and `create` times out after 180 seconds
(`docs/microsandbox.md`, "Older x86-64 CPUs", has a workaround).

## Documentation

| | |
|---|---|
| `AGENTS.md` | The project's purpose, trust model, current state and a map of the code |
| `docs/design.md` | The design |
| `docs/microsandbox.md` | microsandbox as the VM layer, and the checks behind it |
| `docs/transparent-broker.md` | Proxy mode: the broker as the VM's outbound proxy |
| `docs/tracks.md` | Writing a track: what you can customize, and how |
| `docs/library-split.md` | How the library and its seams were made |
| `docs/enforcement.md` | What could make a harness like this required |

## License

Apache License 2.0; see `LICENSE` and `NOTICE`.
