
## Other sandboxes

- `ssh <name>.sandbox <command>` runs a command in another of the user's
  sandboxes, on this or another machine; no key or password is needed. A
  name is the sandbox's and its machine's (`web-laptop.sandbox`). A wrong
  one (`ssh x.sandbox`) lists those there are.
- Use `bash -lc '<command>'` as the command for the same PATH and
  environment as a login shell. `scp`, `rsync` and `git` over ssh work too.
- Only port 22 is open between sandboxes. For another port, forward it:
  `ssh -N -L 8080:localhost:8080 <name>.sandbox`.
- It's the host that is in the user's tailnet, not this sandbox: Tailscale
  isn't installed here, its servers can't be reached, and neither can the
  user's own machines, by design. If ssh says this sandbox isn't in the
  tailnet, tell the user.
