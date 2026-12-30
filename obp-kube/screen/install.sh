#!/usr/bin/env bash
# Link the k9s configuration into $OBP_KUBE_CONFIG_DIR (default
# ~/.config/obp-kube). k9s writes its own state there as well, so the files are
# linked rather than the directory, keeping the repo clean.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
. "$here/lib.sh"

dst="${OBP_KUBE_CONFIG_DIR:-${XDG_CONFIG_HOME:-$HOME/.config}/obp-kube}"
mkdir -p "$dst"
for f in "$here"/*.yaml; do
  ln -sfn "$f" "$dst/$(basename "$f")"
done
echo "obp-kube: configuration linked into $dst"

# Share the user's k9s skins, so obp-kube wears the same theme and follows it
# when it changes.
skins="$(k9s_dir)/skins"
if [ -d "$skins" ]; then
  # k9s creates an empty skins directory on first run; only that placeholder is replaced.
  if [ -d "$dst/skins" ] && [ ! -L "$dst/skins" ]; then
    rmdir "$dst/skins" 2>/dev/null || true
  fi
  if [ -e "$dst/skins" ] && [ ! -L "$dst/skins" ]; then
    echo "obp-kube: $dst/skins holds files; leaving it alone" >&2
  else
    ln -sfn "$skins" "$dst/skins"
    echo "obp-kube: skins linked from $skins"
  fi
fi
