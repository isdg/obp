# shellcheck shell=bash disable=SC2154
# Shared by cluster_test.sh and e2e.sh: checks, and tmux servers of their own
# under $tmp.

real_tmux="$(command -v tmux)" || {
  echo "$(basename "$0"): skipped, tmux is not installed"
  exit 0
}
# Short, since a socket's path can't be over about 100 bytes.
# In two steps, or a failed mktemp would leave the current directory to rm -rf.
tmp="$(mktemp -d /tmp/obp-XXXXXX)" || exit 1
tmp="$(cd -P "$tmp" && pwd)" || exit 1
failed=0
unset TMUX TMUX_PANE KUBECONFIG KWOK_WORKDIR
unset OBP_KUBECONFIG OBP_KUBE_NODE_PORT OBP_KUBE_SKIN OBP_KUBE_CONFIG_DIR
export XDG_STATE_HOME="$tmp/st" TMUX_TMPDIR="$tmp" SHELL=/bin/sh
export PATH="$tmp/bin:$PATH"
mkdir "$tmp/bin"
# The usual one, so that what must be private is made so.
umask 022

stub() {
  { echo '#!/usr/bin/env bash' && cat; } >"$tmp/bin/$1"
  chmod +x "$tmp/bin/$1"
}

# Reaches only servers under $tmp, and never your tmux.conf.
stub tmux <<EOF
case "\$1 \$2" in
"-S $tmp/"*) exec "$real_tmux" -f /dev/null "\$@" ;;
esac
echo "tmux \$*" >>"$tmp/outside"
exit 99
EOF

kill_servers() {
  local socket
  for socket in "$tmp"/[a-z] "$tmp"/tmux-*/*; do
    [ -S "$socket" ] && "$real_tmux" -S "$socket" -N kill-server 2>/dev/null
  done
}

# on <server> <tmux arguments>
on() {
  local at="$1"
  shift
  "$tmp/bin/tmux" -S "$tmp/$at" -N "$@"
}

# run <obp-kube arguments>: sets out and code.
run() { out="$("$obp_kube" "$@" 2>&1 </dev/null)"; code=$?; }

# both <arguments of one> -- <arguments of the other>: at the same moment.
both() {
  local -a one=()
  while [ "$1" != -- ]; do one+=("$1") && shift; done
  shift
  "$obp_kube" "${one[@]}" >"$tmp/one" 2>&1 </dev/null &
  "$obp_kube" "$@" >"$tmp/two" 2>&1 </dev/null
  code_two=$?
  wait "$!"
  code_one=$?
  out="$(cat "$tmp/one" "$tmp/two")" code="$code_one $code_two"
}

# check <what> <command>: the command must succeed.
check() {
  local what="$1"
  shift
  if "$@" >/dev/null 2>&1; then return; fi
  failed=$((failed + 1))
  printf 'FAIL %s\n  %s\n  exit %s: %s\n' "$what" "$*" "${code:-}" \
    "${out:-}" >&2
}
says() { grep -F -- "$1" <<<"$out"; }
never() { ! "$@"; }
is() { [ "$1" = "$2" ]; }
eventually() {
  local tries=0
  until "$@"; do
    tries=$((tries + 1))
    [ "$tries" -lt 100 ] || return 1
    sleep 0.1
  done
}

# Whether both services, and nothing else, run in obp-system on server $1.
serve() {
  [ "$(windows "$1")" = 'node 0 obp-node,operator 0 obp-operator,' ]
}
windows() {
  on "$1" list-panes -s -t '=obp-system' \
    -F '#{window_name} #{pane_dead} #{pane_current_command}' | sort | tr '\n' ,
}

finish() {
  check "no tmux outside the test" never test -e "$tmp/outside"
  [ "$failed" -eq 0 ] || { echo "$1: $failed failed" >&2; exit 1; }
  echo "$1: ok"
}
