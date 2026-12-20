# claude: a provision.sh component, sourced by it (lib.sh's helpers).

# --- Claude Code: the personal track's agent, installed for the user ---
# A pinned release, checked against its SHA-256 (from the release's
# manifest.json); no installer script is piped into a shell. The binary
# goes where Claude Code's native install keeps its versions, and
# `claude install <version>` then only sets up the launcher
# (~/.local/bin/claude) and ~/.claude.json: with the version already in
# place it downloads nothing (checked offline, 2.1.353). Auto-updates are
# off in the guest (agent.go), so a new pin rebuilds the image's layer.
# Its settings and instructions are in apply's settings.
if want claude; then
  claude_version=2.1.353
  case "$(uname -m)" in
    aarch64) claude_platform=linux-arm64 claude_sum=c0a351036fc325af165946ea617f801764388bfa24adf211f778fcbcefb5b75c ;;
    x86_64) claude_platform=linux-x64 claude_sum=6c8bbf41f69362e84ab62bfc261cd6d191de8c8c004fe4c4a93774e4c08df399 ;;
    *) echo "claude: no build for $(uname -m)" >&2; exit 1 ;;
  esac
  claude_home=$(getent passwd "$SANDBOX_USER" | cut -d: -f6)
  if [ "$(su - "$SANDBOX_USER" -c '~/.local/bin/claude --version' 2>/dev/null)" != "$claude_version (Claude Code)" ]; then
    log "claude code $claude_version"
    claude_bin="$claude_home/.local/share/claude/versions/$claude_version"
    su - "$SANDBOX_USER" -c "mkdir -p ~/.local/share/claude/versions"
    su - "$SANDBOX_USER" -c "curl -fsSL -o '$claude_bin.part' \
      'https://downloads.claude.ai/claude-code-releases/$claude_version/$claude_platform/claude'"
    echo "$claude_sum  $claude_bin.part" | sha256sum -c --quiet -
    chmod 0755 "$claude_bin.part"
    mv "$claude_bin.part" "$claude_bin"
    su - "$SANDBOX_USER" -c "cd ~ && '$claude_bin' install $claude_version </dev/null" >/dev/null
  fi
  su - "$SANDBOX_USER" -c '~/.local/bin/claude --version'
  # On PATH without a login shell too (ssh host cmd, VS Code's server). The
  # install's own link in ~/.local/bin points at the current version.
  ln -sfn "$claude_home/.local/bin/claude" /usr/local/bin/claude
fi
