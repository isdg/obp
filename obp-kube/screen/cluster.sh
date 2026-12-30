#!/usr/bin/env bash
# obp-kube up, down and kubectl: run the cluster the way you run tmux.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
root="$(dirname "$here")"
# Spelled as kwokctl spells it, to know its processes by their path.
state="$(printf '%s/obp' "${XDG_STATE_HOME:-$HOME/.local/state}" | tr -s /)"
cluster="$state/kwok/clusters/obp"
kept="$state/kwok/etcd-kept"
record="$state/server"
system=obp-system

# Without these, kwokctl and kubectl use ~/.kube/config, and kwokctl switches
# its context.
export KUBECONFIG="$state/kubeconfig" KWOK_WORKDIR="$state/kwok"

usage() {
  cat <<'EOF'
usage: obp-kube up [-d] [-L server | -S socket] -s session
       obp-kube down
       obp-kube kubectl ...

  -s  the tmux session agents open in, and you land in; made when missing
  -L  the tmux server, by name; without -L or -S, the one you are in,
      else default
  -S  the tmux server, by socket path
  -d  stay where you are
EOF
}

say() { echo "obp-kube: $*"; }
die() { say "$@" >&2; exit 1; }
misuse() { say "$@" >&2; usage >&2; exit 2; }

require() {
  local tool missing=''
  for tool in "$@"; do
    command -v "$tool" >/dev/null || missing="$missing $tool"
  done
  [ -z "$missing" ] || die "not installed:$missing"
}

kc() { kubectl --context kwok-obp "$@"; }

# macOS has lockf where Linux has flock.
if command -v flock >/dev/null; then locker=flock; else locker=lockf; fi

# The kernel drops a lock on a descriptor with its last holder, however that
# ends. What outlives this script, or could, is started without it: 9>&-.
grab() {
  case "$locker" in
  flock) flock ${1:+-n} 9 ;;
  lockf) lockf -s ${1:+-t 0} 9 ;;
  esac
}

# One up or down at a time. A kwokctl can outlive its killed up: wait for it.
lock() {
  local kwokctl="kwokctl --config $state/kwokctl.yaml "
  mkdir -p "$state"
  exec 9>>"$state/lock"
  if ! grab now; then
    say "waiting for another obp-kube: $(cat "$state/lock")" >&2
    grab || die "can't lock $state/lock"
  fi
  : >"$state/lock"
  echo "$1, pid $$" >&9
  [ -z "$(processes "$kwokctl")" ] ||
    say "waiting for the kwokctl of an interrupted up" >&2
  while [ -n "$(processes "$kwokctl")" ]; do sleep 0.5; done
}
unlock() { exec 9>&-; }

# Your processes whose command line starts with exactly $1: the pid of each,
# and what follows $1 up to a space. In the C locale ps spells an accent out.
processes() {
  LC_ALL=C.UTF-8 ps -A -ww -o pid=,uid=,command= |
    START="$1" LC_ALL=C awk -v me="$(id -u)" '
    $2 == me {
      pid = $1
      sub(/^ *[0-9]+ +[0-9]+ /, "")
      if (index($0, ENVIRON["START"]) != 1) next
      rest = substr($0, length(ENVIRON["START"]) + 1)
      sub(/ .*/, "", rest)
      print pid, rest
    }'
}

# tm <socket> <tmux arguments>. A server gives the environment it is started
# with to every later pane, so it must not get this cluster's. Without -u tmux
# prints `_` for an accent in the C locale, and a path is no longer itself.
tm() {
  local at="$1"
  shift
  env -u KUBECONFIG -u KWOK_WORKDIR tmux -S "$at" -u "$@" 9>&-
}

# $1 as a lower-case DNS label, empty when it has no letter or digit.
dns_label() {
  printf '%s' "$1" | LC_ALL=C tr 'A-Z' 'a-z' | LC_ALL=C tr -c 'a-z0-9' '-' |
    sed 's/^-*//; s/-*$//'
}

# The same path whatever symbolic links lead to it: /tmp is one on macOS.
real_path() {
  local dir
  dir="$(cd -P "$(dirname "$1")" 2>/dev/null && pwd)" ||
    die "no such directory: $(dirname "$1")"
  printf '%s/%s\n' "${dir%/}" "$(basename "$1")"
}

# Where tmux keeps the servers it names with -L.
socket_dir() {
  local base
  base="$(cd -P "${1:-/tmp}" && pwd)"
  printf '%s/tmux-%s\n' "${base%/}" "$(id -u)"
}

# The tmux option that picks the server at socket $1.
server_flag() {
  if [ "$(dirname "$1")" = "$(socket_dir "${TMUX_TMPDIR:-}")" ]; then
    printf -- '-L %q' "$(basename "$1")"
  else
    printf -- '-S %q' "$1"
  fi
}

# One node per socket. Only a server in tmux's own directory whose name is a
# DNS label already is known by its name alone; any other could share it.
node_name() {
  local name label
  name="$(basename "$1")"
  label="$(dns_label "$name")"
  if [ "$1" = "$(socket_dir)/$label" ]; then
    printf 'tmux-%s\n' "$label"
  else
    printf 'tmux-%s-%s\n' "$(printf '%.40s' "$label")" \
      "$(printf '%s' "$1" | cksum | cut -d' ' -f1)"
  fi
}

# What runs in obp-system on the server at $1, as "pid program state-directory".
# Its session or window alone proves nothing: a crash leaves a dead one, and
# tmux-resurrect brings both back with plain shells in them.
services() {
  tm "$1" -N list-panes -s -t "=$system" -F \
    '#{pane_dead} #{pane_pid} #{pane_current_command} #{@obp_state}' \
    2>/dev/null | sed -n -E 's/^0 ([0-9]+ obp-(node|operator) )/\1/p' || true
}

# Whether a service on the server at $1 is this cluster's, by its state
# directory $2. Older ones have none: then it is, if this cluster is there.
is_ours() {
  if [ -n "$2" ]; then [ "$2" = "$state" ]; else [ "$(recorded)" = "$1" ]; fi
}

# The pids of this cluster's program $2 on the server at $1.
service_pids() {
  local pid program whose
  services "$1" | while read -r pid program whose; do
    if [ "$program" = "$2" ] && is_ours "$1" "$whose"; then echo "$pid"; fi
  done
}
runs() { [ -n "$(service_pids "$1" "$2")" ]; }

# The state directory of another cluster that has its services on server $1.
other_cluster() {
  local pid program whose
  services "$1" | while read -r pid program whose; do
    is_ours "$1" "$whose" || { echo "${whose:-unknown}" && break; }
  done
}
refuse_other_cluster() {
  local other
  other="$(other_cluster "$socket")"
  [ -z "$other" ] ||
    die "$system on tmux $(server_flag "$socket") serves another cluster," \
      "state directory $other. Stop that one first, or use another server."
}

recorded() { if [ -f "$record" ]; then cat "$record"; fi; }

refuse_second_server() {
  local other
  other="$(recorded)"
  if [ -z "$other" ] || [ "$other" = "$socket" ]; then return; fi
  if runs "$other" obp-node || runs "$other" obp-operator; then
    die "the cluster is up on another tmux server:" \
      "tmux $(server_flag "$other"). Use that one, or run obp-kube down first."
  fi
}

kwok() {
  local log="$state/kwokctl.log"
  if ! kwokctl --config "$state/kwokctl.yaml" "$@" >"$log" 2>&1 9>&-; then
    tail -n 5 "$log" >&2
    die "kwokctl failed; its log is $log"
  fi
}

# kwokctl gives etcd two open ports, where any program, and any page in your
# browser, could write a Pod past the API server for the node to run. Here it
# has only sockets, relative to the directory kwokctl starts the cluster in.
write_kwok_config() {
  local cache
  cache="$(printf '%s' "${XDG_CACHE_HOME:-$HOME/.cache}/obp/kwok" |
    sed "s/'/''/g")"
  cat >"$state/kwokctl.yaml" <<EOF
kind: KwokctlConfiguration
apiVersion: config.kwok.x-k8s.io/v1alpha1
options:
  bindAddress: 127.0.0.1
  cacheDir: '$cache'
componentsPatches:
- name: etcd
  extraArgs:
  - {key: listen-client-urls, value: 'unix://etcd.sock', override: true}
  - {key: listen-peer-urls, value: 'unix://etcd-peer.sock', override: true}
  - {key: enable-grpc-gateway, value: 'false'}
  - {key: cors, value: 'http://localhost:0'}
  - {key: host-whitelist, value: 'localhost'}
- name: kube-apiserver
  extraArgs:
  - {key: etcd-servers, value: 'unix://etcd.sock', override: true}
EOF
}

# Names the first thing the cluster lacks, if anything: a file, when its making
# was cut short or the download cache emptied, or one of the flags above, when
# an older obp-kube made it. kwokctl starts such a cluster half, or open.
lacks() {
  local part flag
  for part in kwok.yaml kubeconfig.yaml logs pids \
    pki/ca.crt pki/admin.crt pki/admin.key \
    bin/etcd bin/kube-apiserver bin/kube-controller-manager \
    bin/kube-scheduler; do
    [ -e "$cluster/$part" ] || { echo "$part" && return; }
  done
  while read -r flag; do
    grep -F -- "- $flag" "$cluster/kwok.yaml" >/dev/null ||
      { echo "$flag" && return; }
  done < <(sed -n "s/.*{key: \([^,]*\), value: '\([^']*\)'.*/--\1=\2/p" \
    "$state/kwokctl.yaml")
}

# kwokctl takes whatever has a recorded pid for its own process: it would not
# start the component. A reboot reuses pids, and a lost file hides a process,
# so the files are made to say what runs from this cluster's directory.
match_pids() {
  local running file name pid
  running="$(processes "$cluster/bin/")"
  for file in "$cluster"/pids/*.pid; do
    [ -f "$file" ] || continue
    grep -x "$(cat "$file") $(basename "$file" .pid)" <<<"$running" \
      >/dev/null || rm -f "$file"
  done
  while read -r pid name; do
    [ -z "$pid" ] || [ "$pid" = "$(cat "$cluster/pids/$name.pid" 2>&-)" ] ||
      end "$pid"
  done <<<"$running"
}

# Ends processes as kwokctl does, but returns once they are gone: a new etcd
# can't open its data before.
end() {
  kill -9 "$@" 2>/dev/null || true
  gone "$@" || die "can't end process $*"
}

# Whether processes are gone, or are within five seconds.
gone() {
  local pid tries=0
  for pid in "$@"; do
    while kill -0 "$pid" 2>/dev/null; do
      tries=$((tries + 1))
      [ "$tries" -lt 50 ] || return 1
      sleep 0.1
    done
  done
}

# Whatever runs from this cluster's directory, recorded or not, and nothing
# else.
stop_control_plane() {
  local pids
  pids="$(processes "$cluster/bin/" | cut -d' ' -f1)"
  # shellcheck disable=SC2086
  [ -z "$pids" ] || end $pids
  rm -f "$cluster"/pids/*.pid
}

start_control_plane() {
  local lacking
  # Yours alone: it holds etcd's sockets and the admin key.
  mkdir -p "$KWOK_WORKDIR" && chmod 700 "$KWOK_WORKDIR"
  write_kwok_config
  lacking="$(lacks)"
  if [ -n "$lacking" ] || [ -d "$kept" ]; then
    make_cluster "$lacking"
  else
    [ -f "$KUBECONFIG" ] || cp "$cluster/kubeconfig.yaml" "$KUBECONFIG"
    match_pids
    kwok start cluster --name obp --wait 2m
  fi
  # kwokctl reports a control plane that never became ready as a success.
  kc get --raw /readyz >/dev/null ||
    die "the control plane does not answer; its logs are in $cluster/logs"
}

# Makes the cluster new, around the data of the one that lacks $1. The data
# waits in $kept, where the next up finds it if this one is cut short.
make_cluster() {
  local lacking
  if [ -d "$cluster/etcd/member" ] || [ -d "$kept" ]; then
    say "repairing the cluster, which lacks ${1:-its data}; Tasks are kept"
    stop_everything >/dev/null
    [ -d "$kept" ] || mv "$cluster/etcd" "$kept"
  else
    say "creating the control plane; the first time downloads about 230 MB"
    stop_control_plane
  fi
  rm -rf "$cluster"
  kwok create cluster --name obp --kubeconfig "$KUBECONFIG" \
    --runtime binary --disable kwok-controller --wait 2m \
    --extra-args \
    "kube-apiserver=kubelet-client-certificate=$cluster/pki/admin.crt" \
    --extra-args \
    "kube-apiserver=kubelet-client-key=$cluster/pki/admin.key"
  lacking="$(lacks)"
  if [ -n "$lacking" ]; then
    stop_control_plane
    die "kwokctl made a cluster without $lacking, so it is stopped"
  fi
  if [ -d "$kept" ]; then
    stop_control_plane
    rm -rf "$cluster/etcd"
    mv "$kept" "$cluster/etcd"
    kwok start cluster --name obp --wait 2m
  fi
}

apply_crds() {
  kc apply --server-side -f "$root/config/crd/bases" >/dev/null
  kc wait --for=condition=Established --timeout=60s \
    -f "$root/config/crd/bases" >/dev/null
}

# "name session" of namespace $1, the session empty when it has the same name.
read_namespace() {
  kc get namespace "$1" --ignore-not-found \
    -o jsonpath='{.metadata.name} {.metadata.annotations.obp\.io/session}'
}

refuse_foreign_namespace() {
  local found owner
  found="$(read_namespace "$namespace")"
  [ -n "$found" ] || return 0
  owner="${found#* }"
  owner="${owner:-$namespace}"
  [ "$owner" = "$session" ] ||
    die "namespace $namespace belongs to tmux session '$owner'," \
      "so '$session' needs another name"
}

# Someone else may make the namespace or the session at the same moment, such
# as the node for a Task that waited: created first, and checked afterwards.
make_namespace() {
  local error
  if [ -z "$(read_namespace "$namespace")" ]; then
    error="$(create_namespace 2>&1 >/dev/null)" ||
      [ -n "$(read_namespace "$namespace")" ] || die "$error"
    refuse_foreign_namespace
  fi
  kc config set-context kwok-obp --namespace "$namespace" >/dev/null
  kc config use-context kwok-obp >/dev/null
}

create_namespace() {
  if [ "$namespace" = "$session" ]; then
    kc create namespace "$namespace"
  else
    kc create namespace "$namespace" --dry-run=client -o yaml |
      kc annotate --local -f - "obp.io/session=$session" -o yaml |
      kc create -f -
  fi
}

make_session() {
  local error
  error="$(tm "$socket" -N new-session -d -s "$session" 2>&1)" ||
    tm "$socket" -N has-session -t "=$session" 2>/dev/null || die "$error"
}

# A node from an earlier up on another server looks ready for minutes, and a
# Task sent there would wait forever. Deleting it would delete its agents.
schedule_here_only() {
  local each
  for each in $(kc get nodes -l type=obp-tmux -o name); do
    if [ "$each" = "node/$node" ]; then
      kc uncordon "$each" >/dev/null
    else
      kc cordon "$each" >/dev/null
    fi
  done
}

system_window() {
  tm "$socket" -N list-windows -t "=$system" \
    -F '#{window_id} #{window_name}' 2>/dev/null |
    awk -v name="$1" '$2 == name && !n++ { print $1 }'
}

# Ends this cluster's program $2 on the server at $1, if it runs there, and
# returns once it is gone: a new node could not listen before.
stop_service() {
  local pids
  pids="$(service_pids "$1" "$2")"
  [ -n "$pids" ] || return 0
  # shellcheck disable=SC2086
  { kill $pids && gone $pids; } 2>/dev/null || end $pids
}

# A service's command line and program as one number, to tell an old one by.
version_of() { { printf '%s\n' "$@" && cat "$1"; } | cksum | cut -d' ' -f1; }

# Whether the service in window $1 already runs as the rest of the arguments
# say. An update leaves the old one running until up replaces it.
is_current() {
  local window="$1"
  shift
  runs "$socket" "$(basename "$1")" &&
    [ "$(tm "$socket" -N list-windows -t "=$system" \
      -F '#{window_name} #{@obp_version}' |
      awk -v name="$window" '$1 == name { print $2 }')" = \
      "$(version_of "$@")" ]
}

# start_service <window> <command>. The options go in the same tmux call: a
# program that fails at once would close its window before a second one.
start_service() {
  local window="$1" id at
  local -a set_env mark
  shift
  refuse_other_cluster
  stop_service "$socket" "$(basename "$1")"
  set_env=(-e "PATH=$PATH" -e "OBP_TMUX_SOCKET=$socket")
  id="$(system_window "$window" || true)"
  at="${id:-=$system:$window}"
  mark=(set-option -w -t "$at" remain-on-exit failed \;
    set-option -w -t "$at" @obp_state "$state" \;
    set-option -w -t "$at" @obp_version "$(version_of "$@")")
  if [ -n "$id" ]; then
    tm "$socket" "${mark[@]}" \; \
      respawn-window -k -t "$id" "${set_env[@]}" -- "$@"
  elif tm "$socket" -N has-session -t "=$system" 2>/dev/null; then
    tm "$socket" new-window -d -t "=$system:" -n "$window" "${set_env[@]}" \
      -- "$@" \; "${mark[@]}"
  else
    tm "$socket" new-session -d -s "$system" -n "$window" "${set_env[@]}" \
      -- "$@" \; "${mark[@]}"
  fi
}

# Ends with the last lines of a service that is not running.
check_service() {
  local id
  runs "$socket" "$2" && return
  id="$(system_window "$1" || true)"
  if [ -n "$id" ]; then
    # From the scrollback: tmux scrolls a dead pane's output off its screen.
    tm "$socket" -N capture-pane -J -p -S - -t "$id" | grep . | tail -n 5 >&2
  fi
  die "$2 stopped; look at window $system:$1"
}

start_services() {
  local since='' tries=0
  local -a operator node_agent
  operator=("$root/bin/obp-operator" --kubeconfig "$KUBECONFIG")
  node_agent=("$root/bin/obp-node" --kubeconfig "$KUBECONFIG"
    --node-name "$node" --client-ca-file "$cluster/pki/ca.crt"
    --helper "$(command -v obp)"
    --listen "127.0.0.1:${OBP_KUBE_NODE_PORT:-10250}")
  (umask 077 && mkdir -p "$(dirname "$socket")")
  printf '%s\n' "$socket" >"$record"
  is_current operator "${operator[@]}" ||
    start_service operator "${operator[@]}"
  if ! is_current node "${node_agent[@]}"; then
    stop_service "$socket" obp-node
    since="$(date -u +%Y-%m-%dT%H:%M:%S)"
    start_service node "${node_agent[@]}"
  fi
  until node_beats "$since"; do
    sleep 0.5
    tries=$((tries + 1))
    [ "$tries" -lt 4 ] || check_service node obp-node
    [ "$tries" -lt 120 ] || die "node $node is not ready after a minute;" \
      "look at window $system:node"
  done
  check_service operator obp-operator
  check_service node obp-node
}

# Whether the node is ready and, when $1 is given, has said so since then: a
# stored Ready can be from before a reboot.
node_beats() {
  local ready beat
  ready="$(kc get node "$node" --ignore-not-found \
    -o jsonpath='{.status.conditions[?(@.type=="Ready")].status}')"
  [ "$ready" = True ] || return 1
  [ -n "$1" ] || return 0
  beat="$(kc get lease "$node" -n kube-node-lease --ignore-not-found \
    -o jsonpath='{.spec.renewTime}')"
  [[ ! "${beat%%.*}" < "$1" ]]
}

warn_stranded() {
  local pods elsewhere="spec.nodeName!=,spec.nodeName!=$node"
  pods="$(kc get pods -A -l obp.io/agent=true --field-selector \
    "$elsewhere,status.phase!=Succeeded,status.phase!=Failed" \
    -o go-template='{{range .items}}  {{.metadata.namespace}}/{{
      .metadata.name}} on node {{.spec.nodeName}}{{"\n"}}{{end}}')"
  [ -n "$pods" ] || return 0
  say "these unfinished agents belong to another tmux server;" \
    "obp-kube up there finds them:" >&2
  printf '%s\n' "$pods" >&2
}

land() {
  local attach
  attach="tmux $(server_flag "$socket") attach -t $(printf '%q' "$session")"
  if [ -n "$detach" ] || [ ! -t 0 ] || [ ! -t 1 ]; then
    say "up. Your session: $attach"
  elif [ -z "${TMUX:-}" ]; then
    exec env -u KUBECONFIG -u KWOK_WORKDIR \
      tmux -S "$socket" attach-session -t "=$session"
  elif [ "$(real_path "${TMUX%,*,*}")" = "$socket" ]; then
    tm "$socket" switch-client -t "=$session"
  else
    say "up, on another tmux server than this one. Your session: $attach"
  fi
}

up() {
  local opt name='' path=''
  local OPTIND=1
  session='' detach=''
  while getopts ':L:S:s:dh' opt; do
    case "$opt" in
    L | S | s)
      [ -n "$OPTARG" ] || misuse "-$opt is empty"
      case "$opt" in
      L) name="$OPTARG" ;;
      S) path="$OPTARG" ;;
      s) session="$OPTARG" ;;
      esac
      ;;
    d) detach=1 ;;
    h) usage && exit ;;
    :) misuse "-$OPTARG needs a value" ;;
    *) misuse "unknown option -$OPTARG" ;;
    esac
  done
  shift $((OPTIND - 1))
  [ $# -eq 0 ] || misuse "unexpected argument: $1"
  [ -n "$session" ] || misuse "which session? Name it with -s"
  case "$name" in */*) die "a server name has no slash: use -S $name" ;; esac

  case "$session" in
  *[.:\\\;#]* | \$* | *[[:cntrl:]]*)
    die "tmux can't address a session named $(printf '%q' "$session"):" \
      "leave out . : ; # \\ and control characters, and \$ at the start" ;;
  esac
  namespace="$(dns_label "$session")"
  [ -n "$namespace" ] ||
    die "session '$session' has no letter or digit to name a namespace"
  [ "${#namespace}" -le 63 ] ||
    die "session '$session' is over 63 characters, the most a namespace has"
  [ "$namespace" != "$system" ] || die "$system is for the services"

  require kwokctl kubectl go make obp tmux "$locker"
  if [ -n "$path" ]; then
    socket="$(real_path "$path")"
  elif [ -z "$name" ] && [ -n "${TMUX:-}" ]; then
    socket="$(real_path "${TMUX%,*,*}")"
  else
    socket="$(socket_dir "${TMUX_TMPDIR:-}")/${name:-default}"
  fi
  node="$(node_name "$socket")"

  lock "up -s $session"
  refuse_second_server
  refuse_other_cluster
  make -s -C "$root" build 9>&-
  start_control_plane
  apply_crds
  refuse_foreign_namespace
  schedule_here_only
  start_services
  make_namespace
  make_session
  warn_stranded
  unlock
  land
}

down() {
  [ $# -eq 0 ] || misuse "down takes no arguments"
  require tmux "$locker"
  lock down
  stop_everything
}

stop_everything() {
  local at agents=0
  # Closing obp-system would end this script too, were it run from there.
  trap '' HUP
  at="$(recorded)"
  if [ -n "$at" ]; then
    stop_service "$at" obp-node
    stop_service "$at" obp-operator
    [ -n "$(other_cluster "$at")" ] ||
      tm "$at" -N kill-session -t "=$system" 2>/dev/null || true
    agents="$(tm "$at" -N list-panes -a -F \
      '#{m:env OBP_POD_UID=* *,#{pane_start_command}}' 2>/dev/null |
      grep -c 1 || true)"
  fi
  stop_control_plane
  rm -f "$record"
  if [ "$agents" -gt 0 ]; then
    say "down. Agents still working: $agents, on tmux $(server_flag "$at");" \
      "the next up finds them again."
  else
    say "down"
  fi
  trap - HUP
}

[ "${BASH_SOURCE[0]}" = "$0" ] || return 0

verb="${1:-}"
[ $# -eq 0 ] || shift
case "$verb" in
up) up "$@" ;;
down) down "$@" ;;
kubectl)
  require kubectl
  [ -r "$KUBECONFIG" ] || die "no cluster yet: run obp-kube up -s <session>"
  # No flag first: kubectl would look for no plugin. KUBECONFIG, set above,
  # holds this cluster alone, and up makes it the current one.
  exec kubectl "$@" ;;
*) misuse "up, down or kubectl" ;;
esac
