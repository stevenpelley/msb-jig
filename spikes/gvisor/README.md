# gVisor spike

Does Docker, and Compose with it, work inside a gVisor sandbox? The answer
and the results are in `docs/gvisor.md`. This is throwaway code, kept so the
checks can be repeated on a new gVisor release or another host.

Needs Docker and an arm64 Linux machine (for x86_64, change `ARCH` and `SHA`
in `setup.sh`). gVisor runs in a privileged container, `gvhost`, so the
machine's Docker config isn't changed. Downloads go to `$SPIKE_CACHE`
(default `/tmp/gvisor-spike`).

```sh
./setup.sh
./sb.sh runc default plain && ./in.sh /tests.sh       # the control
./sb.sh runsc legacy tmpfs && ./in.sh /tests.sh       # gVisor: the restart check fails
./sb.sh runsc legacy tmpfs && ./in.sh bash /spike/fixtest.sh   # with the ARP watcher
./nonet-run.sh                                        # no network, broker on a socket
./transparent-run.sh                                  # the same, for clients with no proxy settings
docker exec gvhost sh /spike/outside.sh               # Docker outside: the DNS failure
./teardown.sh
```

In `nonet-run.sh`, the two checks of direct DNS and HTTPS from a container
are meant to fail.

| File | What it is |
|---|---|
| `setup.sh`, `teardown.sh` | Fetch runsc (pinned, checked by SHA-256), build the images, start or remove `gvhost` |
| `sb.sh`, `in.sh` | Start the sandbox; run a command in it. The runtimes and their flags are in `daemon.json` |
| `sandbox.Dockerfile`, `inner.sh` | The sandbox's image, and its entrypoint: dockerd with each firewall setting |
| `tests.sh`, `project/`, `api/` | The 19 checks and their Compose project |
| `arpfix.py`, `fixtest.sh` | The ARP watcher, and a test of it plus the full suite |
| `restart.sh`, `arp.sh` | How long each path takes to recover after a restart; a fixed `mac_address` |
| `repro-netns.sh`, `repro-docker.sh` | The ARP bug, without and with Docker |
| `gvisor-arp-issue.md` | **Draft** report of it for gVisor, not filed |
| `broker.py`, `relay.py`, `nonet.sh`, `nonet-run.sh` | The stand-in broker and the sandbox with no network |
| `snibroker.py`, `shim.py`, `transparent.sh`, `transparent-run.sh` | The same with no proxy variables: a helper in the sandbox answers DNS and relays to the socket (`docs/broker-split.md`) |
| `load.sh`, `churn.py`, `perf.sh` | Connection churn, `pgbench`, files and processes |
| `store.sh`, `tc.py` | Which storage Docker is using; Testcontainers |
