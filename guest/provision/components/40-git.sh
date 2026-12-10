# git: a provision.sh component, sourced by it (lib.sh's helpers).

# --- git, gh, glab: pointed at the broker, never asking for credentials ---
if want git; then
  log "git, gh, glab"
  apt_lists
  apt-get install -y -qq --no-install-recommends git gh glab >/dev/null
  # No credential helper and no prompts: the broker injects credentials.
  git config --system credential.helper ""
  git config --system core.askPass ""
  # GIT_TERMINAL_PROMPT=0 is in the settings apply writes.

  # gh stack (github/gh-stack): stacked pull requests, through the
  # broker's stack rules. A binary extension laid out as `gh extension
  # install` leaves it, pinned (no update checks), for the user.
  GH_STACK_VERSION=v0.3.0
  case "$(dpkg --print-architecture)" in
    amd64) asset=linux-amd64 sum=957e822cfa7e435cd84a297cd96c419b58e51e3ac58be249762c24bd9e45099b ;;
    arm64) asset=linux-arm64 sum=803ec91eeba9b2ac38827e299a79830fe75ca7284f0c28d60e6a2704bb34ed13 ;;
    *) echo "gh-stack: no build for $(dpkg --print-architecture)" >&2; exit 1 ;;
  esac
  home=$(getent passwd "$SANDBOX_USER" | cut -d: -f6)
  ext="$home/.local/share/gh/extensions/gh-stack"
  mkdir -p "$ext"
  curl -fsSL -o "$ext/gh-stack" "https://github.com/github/gh-stack/releases/download/$GH_STACK_VERSION/$asset"
  echo "$sum  $ext/gh-stack" | sha256sum -c --quiet -
  chmod 0755 "$ext/gh-stack"
  printf 'owner: github\nname: gh-stack\nhost: github.com\ntag: %s\nispinned: true\npath: %s\n' \
    "$GH_STACK_VERSION" "$ext/gh-stack" >"$ext/manifest.yml"
  chown "$SANDBOX_USER:" "$home/.local" "$home/.local/share"
  chown -R "$SANDBOX_USER:" "$home/.local/share/gh"
fi
