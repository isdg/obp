#!/usr/bin/env bash
# obp — tmux plugin entry point.
#
# An agent plane listing every Claude Code session across all panes so you can
# triage and approve their prompts without tabbing between windows, served by
# the `obp` Rust binary (see crates/obp/src/).
#
# This entry point binds no keys. It resolves and self-heals the binary and
# leaves the key map to your own tmux.conf, so one file owns every binding and a
# plugin update can never move a key underneath you. README.txt carries a block
# of suggested bindings to paste.
#
# Install via TPM (~/.tmux.conf):
#     set -g @plugin 'isdg/obp'
CURRENT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
OBP="$(command -v obp || echo "$HOME/.cargo/bin/obp")"

# Self-heal build. Rebuild when the binary is MISSING (fresh clone) or STALE —
# i.e. any source file is newer than the installed binary, which is exactly what
# `prefix U` (TPM update) produces after it pulls new source. `cargo install
# --force` reinstalls to ~/.cargo/bin so the update actually takes effect. Runs
# in the background so tmux start never blocks; bindings work once it finishes.
if [ ! -x "$OBP" ] || \
   [ -n "$(find "$CURRENT_DIR/crates" "$CURRENT_DIR/Cargo.toml" -newer "$OBP" -print -quit 2>/dev/null)" ]; then
    if command -v cargo >/dev/null 2>&1; then
        tmux run-shell -b "cd '$CURRENT_DIR' && cargo install --path crates/obp --force >/dev/null 2>&1 && tmux display-message 'obp: (re)built — ready'"
    else
        tmux display-message 'obp: install rust/cargo to build the binary, then reload tmux'
    fi
fi
