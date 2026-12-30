# Shared by obp-kube and install.sh: where the user's own k9s keeps its
# configuration, found the way k9s finds it (K9S_CONFIG_DIR, then XDG, then the
# macOS default).
k9s_dir() {
  if [ -n "${K9S_CONFIG_DIR:-}" ]; then
    printf '%s\n' "$K9S_CONFIG_DIR"
  elif [ -d "${XDG_CONFIG_HOME:-$HOME/.config}/k9s" ]; then
    printf '%s\n' "${XDG_CONFIG_HOME:-$HOME/.config}/k9s"
  else
    printf '%s\n' "$HOME/Library/Application Support/k9s"
  fi
}

# The skin the user's k9s config selects under k9s.ui.skin, if any.
k9s_skin() {
  local cfg
  cfg="$(k9s_dir)/config.yaml"
  [ -r "$cfg" ] || return 0
  sed -n 's/^[[:space:]]*skin:[[:space:]]*\([^[:space:]#]*\).*/\1/p' "$cfg" | head -n 1
}
