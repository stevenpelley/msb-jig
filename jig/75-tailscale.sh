# tailscale: a provision.sh component, sourced by it (lib.sh's helpers).

# --- tailscale: OpenSSH, to reach the user's other sandboxes and be reached ---
# Nothing of Tailscale's: that runs on the host. The supervisor sets both
# ends up at every start (jig/tailscale.go).
if want tailscale; then
  if ! dpkg -s openssh-server openssh-client >/dev/null 2>&1; then
    log "openssh"
    apt_lists
    ts_keys=$(compgen -G '/etc/ssh/ssh_host_*_key' || true)
    apt-get install -y -qq --no-install-recommends openssh-server openssh-client >/dev/null
    # The package makes host keys, which every sandbox from this image would
    # share (30-sshd.sh). One's own, from an earlier start, stays.
    [ -n "$ts_keys" ] || rm -f /etc/ssh/ssh_host_*_key /etc/ssh/ssh_host_*_key.pub
  fi
fi
