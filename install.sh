#!/usr/bin/env bash
# Link the o6s configuration into $O6S_CONFIG_DIR (default ~/.config/o6s). k9s writes its own
# state there as well, so the files are linked rather than the directory, keeping the repo clean.
set -euo pipefail

src="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/config"
dst="${O6S_CONFIG_DIR:-${XDG_CONFIG_HOME:-$HOME/.config}/o6s}"
mkdir -p "$dst"
for f in "$src"/*.yaml; do
  ln -sfn "$f" "$dst/$(basename "$f")"
done
echo "o6s: configuration linked into $dst"
