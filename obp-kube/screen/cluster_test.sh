#!/usr/bin/env bash
# cluster.sh against stub commands and private tmux servers.
set -uo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=test_lib.sh
. "$here/test_lib.sh"
log="$tmp/log"
obp_kube="$tmp/kube/screen/obp-kube"

cleanup() {
  kill_servers
  pkill -9 -f "$tmp/"
  # shellcheck disable=SC2046
  kill $(jobs -p) 2>/dev/null
  rm -rf "$tmp"
}
trap cleanup EXIT
trap 'exit 1' INT TERM

mkdir -p "$tmp/home" "$tmp"/kube/{bin,screen,config/crd/bases}
cp "$here"/{cluster.sh,obp-kube,lib.sh} "$tmp/kube/screen"

# tmux names a pane by its program, so the services are real ones.
cat >"$tmp/service.go" <<'EOF'
package main

import (
	"fmt"
	"os"
	"time"
)

func main() {
	exe, _ := os.Executable()
	os.WriteFile(exe+".env", []byte(os.Getenv("OBP_TMUX_SOCKET")+"\n"), 0o600)
	if _, err := os.Stat(exe + ".crash"); err == nil {
		fmt.Println("the port is taken")
		os.Exit(1)
	}
	time.Sleep(time.Hour)
}
EOF
CGO_ENABLED=0 go build -o "$tmp/kube/bin/obp-node" "$tmp/service.go" || exit 1
cp "$tmp/kube/bin/obp-node" "$tmp/kube/bin/obp-operator"

# kwokctl is known by its command line, which a script has not: this one runs
# the script next to it.
cat >"$tmp/kwokctl.go" <<'EOF'
package main

import (
	"os"
	"os/exec"
)

func main() {
	self, _ := exec.LookPath("kwokctl")
	c := exec.Command(self+".sh", os.Args[1:]...)
	c.Stdout, c.Stderr = os.Stdout, os.Stderr
	if c.Run() != nil {
		os.Exit(1)
	}
}
EOF
CGO_ENABLED=0 go build -o "$tmp/bin/kwokctl" "$tmp/kwokctl.go" || exit 1

unset XDG_CACHE_HOME XDG_CONFIG_HOME K9S_CONFIG_DIR
state="$tmp/st/obp"
cluster="$state/kwok/clusters/obp"
export HOME="$tmp/home" STUBS="$tmp/stubs" LOG="$log" CLUSTER="$cluster"
export SERVICE="$tmp/kube/bin/obp-node"

stub make <<'EOF'
echo "make $*" >>"$LOG"
EOF
stub obp <<'EOF'
EOF
stub k9s <<'EOF'
echo "k9s $*"
EOF
# Creates and starts as the real one does: in several steps, trusting whatever
# has a recorded pid.
stub kwokctl.sh <<'EOF'
start() {
  mkdir -p "$CLUSTER/etcd/member"
  for part in etcd kube-apiserver kube-controller-manager kube-scheduler; do
    kill -0 "$(cat "$CLUSTER/pids/$part.pid" 2>&-)" 2>&- && continue
    sleep 0.05
    "$CLUSTER/bin/$part" -x >/dev/null 2>&1 &
    printf %s "$!" >"$CLUSTER/pids/$part.pid"
  done
}
echo "kwokctl $*" >>"$LOG"
echo "with KUBECONFIG=$KUBECONFIG KWOK_WORKDIR=$KWOK_WORKDIR" >>"$LOG"
[ ! -e "$STUBS/kwokctl-fails" ] || { echo "no space left"; exit 1; }
case "$*" in
*" create "*)
  mkdir -p "$CLUSTER"
  sleep "$(cat "$STUBS/slow" 2>/dev/null || echo 0)"
  mkdir "$CLUSTER/pids" "$CLUSTER/pki" "$CLUSTER/logs" "$CLUSTER/bin"
  touch "$CLUSTER"/pki/{ca,admin}.{crt,key}
  for part in etcd kube-apiserver kube-controller-manager kube-scheduler; do
    cp "$SERVICE" "$CLUSTER/bin/$part"
  done
  [ -e "$STUBS/ignores-patches" ] ||
    sed -n "s/.*{key: \(.*\), value: '\([^']*\)'.*/  - --\1=\2/p" "$2" \
      >"$CLUSTER/kwok.yaml"
  touch "$CLUSTER/kwok.yaml"
  echo made | tee "$CLUSTER/kubeconfig.yaml" >"$KUBECONFIG"
  start ;;
*" start "*) start ;;
esac
EOF
stub kubectl <<'EOF'
echo "kubectl $*" >>"$LOG"
echo "of $KUBECONFIG" >>"$LOG"
case "$*" in
*"--raw"*) [ ! -e "$STUBS/dead" ]; exit ;;
*" get nodes "*) cat "$STUBS/nodes" ;;
*" get node "*) echo True ;;
*" get lease "*)
  cat "$STUBS/lease" || date -u +%Y-%m-%dT%H:%M:%S.5Z ;;
*" get pods "*) cat "$STUBS/pods" ;;
*" get namespace "*) cat "$STUBS/namespaces/$5" ;;
*" create namespace late")
  echo "late $(cat "$STUBS/late")" >"$STUBS/namespaces/late"
  echo 'namespaces "late" already exists' >&3 && exit 1 ;;
*" --dry-run="*) echo "namespace $5" ;;
*" annotate "*) cat && echo "annotated $7" ;;
*" create -f -") sed 's/^/created: /' >>"$LOG" ;;
esac 3>&2 2>/dev/null
exit 0
EOF

reset() {
  kill_servers
  pkill -9 -f "$tmp/st/"
  rm -rf "$state" "$log" "$STUBS" "$tmp"/kube/bin/*.crash
  mkdir -p "$STUBS/namespaces"
  : >"$log"
}

logged() { grep -F -- "$1" "$log"; }
times() { grep -cF -- "$1" "$log"; }
components() {
  pgrep -f "^$cluster/bin/" | xargs -n 1 ps -o comm= -p 2>/dev/null |
    sed 's|.*/||' | sort | tr '\n' ' '
}
all_four='etcd kube-apiserver kube-controller-manager kube-scheduler '

# --- arguments: a mistake shows the usage, exits 2 and starts nothing
reset
while IFS='|' read -r args why; do
  # shellcheck disable=SC2086
  run $args
  check "$args: exit 2" is "$code" 2
  check "$args: usage" says 'usage: obp-kube up'
  check "$args: $why" says "$why"
done <<'EOF'
up|Name it with -s
up -d -L lab|Name it with -s
up -s|-s needs a value
up -x -s work|unknown option -x
up -s work extra|unexpected argument: extra
down now|takes no arguments
EOF
run up -s ''
check "an empty session" says '-s is empty'
run up -L '' -s work
check "an empty server" says '-L is empty'
run up -h
check "-h is no mistake" is "$code" 0
check "-h shows the usage" says 'usage: obp-kube up'

# --- names
for bad in a.b a:b 'a\b' 'a;b' $'a\tb' 'C#' '#S' '$1'; do
  run up -d -S "$tmp/a" -s "$bad"
  check "session $bad is refused" is "$code" 1
  check "session $bad: why" says "tmux can't address"
done
run up -d -S "$tmp/a" -s //
check "no letter or digit" says 'no letter or digit'
run up -d -S "$tmp/a" -s "$(printf 'x%.0s' {1..64})"
check "64 characters" says 'over 63 characters'
run up -d -S "$tmp/a" -s obp-system
check "obp-system" says 'obp-system is for the services'
run up -d -L a/b -s work
check "a server name with a slash" says 'use -S a/b'
run up -d -S "$tmp/none/a" -s work
check "a socket in no directory" says 'no such directory'
check "refusals change nothing" is "$(cat "$log")$(ls "$tmp/st" 2>&-)" ''
check "refusals start no server" never on a list-sessions

node_name_of() { (. "$tmp/kube/screen/cluster.sh" && node_name "$1"); }
flag_of() { (. "$tmp/kube/screen/cluster.sh" && server_flag "$1"); }
own="$(cd -P /tmp && pwd)/tmux-$(id -u)"
check "node of -L lab" is "$(node_name_of "$own/lab")" tmux-lab
check "node of another directory" is "$(node_name_of /x/lab | cut -c1-9)" \
  tmux-lab-
check "one node per socket" never \
  is "$(node_name_of /x/lab)" "$(node_name_of /y/lab)"
check "one node per spelling" never \
  is "$(node_name_of "$own/a_b")" "$(node_name_of "$own/a-b")"
check "flag of a named server" is "$(flag_of "$tmp/tmux-$(id -u)/lab")" \
  '-L lab'
check "flag of a path" is "$(flag_of /x/lab)" '-S /x/lab'

# --- a missing program
bare="$tmp/bare"
mkdir "$bare"
for tool in bash env dirname readlink id tr sed cut cksum basename; do
  ln -s "$(command -v "$tool")" "$bare/$tool"
done
out="$(PATH="$bare" "$obp_kube" up -s work 2>&1)"
check "missing programs are named" \
  says 'not installed: kwokctl kubectl go make obp tmux'
check "missing programs change nothing" \
  is "$(cat "$log")$(ls "$tmp/st" 2>&-)" ''

out="$(PATH="$bare" "$obp_kube" 2>&1)"
check "the screen names its own" says 'not installed: k9s'

# --- the first up
reset
KUBECONFIG="$tmp/mine" run up -d -S "$tmp/a" -s local/obs
check "up" is "$code" 0
check "up says how to attach" says "tmux -S $tmp/a attach -t local/obs"
check "kwokctl create" logged "kwokctl --config $state/kwokctl.yaml \
create cluster --name obp --kubeconfig $state/kubeconfig --runtime binary \
--disable kwok-controller --wait 2m \
--extra-args kube-apiserver=kubelet-client-certificate=$cluster/pki/admin.crt \
--extra-args kube-apiserver=kubelet-client-key=$cluster/pki/admin.key"
check "kwokctl never sees your kubeconfig" is \
  "$(grep '^with' "$log" | sort -u)" \
  "with KUBECONFIG=$state/kubeconfig KWOK_WORKDIR=$state/kwok"
check "loopback only" grep -x '  bindAddress: 127.0.0.1' "$state/kwokctl.yaml"
check "etcd has sockets, not ports" is "$(cat "$cluster/kwok.yaml")" \
  '  - --listen-client-urls=unix://etcd.sock
  - --listen-peer-urls=unix://etcd-peer.sock
  - --enable-grpc-gateway=false
  - --cors=http://localhost:0
  - --host-whitelist=localhost
  - --etcd-servers=unix://etcd.sock'
check "in a directory of yours alone" is \
  "$(ls -ld "$state/kwok" | cut -c1-10)" drwx------
check "downloads are cached" \
  grep -x "  cacheDir: '$HOME/.cache/obp/kwok'" "$state/kwokctl.yaml"
check "every kubectl names the context" is \
  "$(grep '^kubectl' "$log" | grep -vc '^kubectl --context kwok-obp ')" 0
check "both services run" serve a
check "the namespace remembers its session" \
  logged 'created: annotated obp.io/session=local/obs'
check "its namespace" logged 'created: namespace local-obs'
check "the default namespace" \
  logged 'config set-context kwok-obp --namespace local-obs'
check "the default cluster" logged 'config use-context kwok-obp'
check "the session" on a has-session -t '=local/obs'
check "a pane knows nothing of this cluster" is \
  "$(on a show-environment -g | grep -Ec '^(KUBECONFIG|KWOK_WORKDIR)=')" 0
check "the server is recorded" is "$(cat "$state/server")" "$tmp/a"
node_args="$(on a list-panes -s -t '=obp-system' -F '#{pane_start_command}')"
out="$node_args"
check "the node: port" says '--listen 127.0.0.1:10250'
check "the node: helper" says "--helper $tmp/bin/obp"
check "the node: client CA" says "--client-ca-file $cluster/pki/ca.crt"
check "the node: socket" \
  eventually grep -x "$tmp/a" "$tmp/kube/bin/obp-node.env"

# --- up again: nothing is started twice
: >"$log"
pids="$(on a list-panes -s -t '=obp-system' -F '#{pane_pid}')"
echo 'local-obs local/obs' >"$STUBS/namespaces/local-obs"
run up -d -S "$tmp/a" -s local/obs
check "up twice" is "$code" 0
check "the services stay" is \
  "$(on a list-panes -s -t '=obp-system' -F '#{pane_pid}')" "$pids"
check "kwokctl start" logged "start cluster --name obp --wait 2m"
check "no second namespace" never logged created
run up -d -S "$tmp/a" -s work
check "a session is added" on a has-session -t '=work'
check "a plain name needs no annotation" \
  logged 'kubectl --context kwok-obp create namespace work'

# --- an update: new programs, agents where they were
CGO_ENABLED=0 go build -ldflags=-s -o "$tmp/new" "$tmp/service.go"
mv "$tmp/new" "$tmp/kube/bin/obp-node"
run up -d -S "$tmp/a" -s work
check "after an update" serve a
now="$(on a list-panes -s -t '=obp-system' -F '#{pane_pid}')"
check "the operator, unchanged, stays" is "$(head -1 <<<"$now")" \
  "$(head -1 <<<"$pids")"
check "the node is a new one" never is "$(tail -1 <<<"$now")" \
  "$(tail -1 <<<"$pids")"
OBP_KUBE_NODE_PORT=10999 run up -d -S "$tmp/a" -s work
out="$(on a list-panes -s -t '=obp-system' -F '#{pane_start_command}')"
check "so is one on another port" says '--listen 127.0.0.1:10999'
check "which runs" serve a

# --- another cluster, with its own state, on the same tmux server
other() {
  XDG_STATE_HOME="$tmp/st2" CLUSTER="$tmp/st2/obp/kwok/clusters/obp" run "$@"
}
pids="$(on a list-panes -s -t '=obp-system' -F '#{pane_pid}')"
stays() {
  serve a &&
    [ "$(on a list-panes -s -t '=obp-system' -F '#{pane_pid}')" = "$pids" ]
}
: >"$log"
other up -d -S "$tmp/a" -s work
check "its up is refused" is "$code" 1
check "and says whose the services are" says "state directory $state."
check "and starts nothing" is "$(cat "$log")" ''
echo "$tmp/a" >"$tmp/st2/obp/server"
other down
check "its down leaves the services alone" stays
for id in $(on a list-windows -t '=obp-system' -F '#{window_id}'); do
  on a set-option -w -u -t "$id" @obp_state
done
other up -d -S "$tmp/a" -s work
check "services of an older obp-kube are not taken over" is "$code" 1
check "they stay" stays
OBP_KUBE_NODE_PORT=10999 run up -d -S "$tmp/a" -s work
check "but are known to their own cluster" stays
other up -d -S "$tmp/c" -s work
check "on another server it runs beside this one" serve c
other down
check "and stops alone" stays

in_locale() {
  local locale="$1"
  shift
  LC_ALL="$locale" XDG_STATE_HOME="$tmp/é" \
    CLUSTER="$tmp/é/obp/kwok/clusters/obp" run "$@"
}
for second in C en_US.UTF-8; do
  in_locale en_US.UTF-8 up -d -S "$tmp/e" -s work
  check "a state directory with an accent" is "$code" 0
  in_locale "$second" up -d -S "$tmp/e" -s work
  check "in $second up knows its own services" is "$code" 0
  in_locale "$second" down
  check "in $second down stops them" never on e has-session -t '=obp-system'
  check "in $second it stops the cluster" is "$(pgrep -f "^$tmp/é/")" ''
done

"$tmp/kube/bin/obp-node" "$tmp/é/etcd" &
accented=$!
disown
found() { (. "$tmp/kube/screen/cluster.sh" && export LC_ALL="$1" &&
  processes "$tmp/kube/bin/obp-node $tmp/é/"); }
for locale in C en_US.UTF-8; do
  check "a path with an accent is found in locale $locale" \
    is "$(found "$locale")" "$accented etcd"
done
kill "$accented"

# --- refusals that need the cluster
run up -d -S "$tmp/b" -s work
check "a second server is refused" is "$code" 1
check "and says where the cluster is" says "tmux -S $tmp/a"
check "and is not started" never on b list-sessions
run up -d -S "$tmp/a" -s local-obs
check "a namespace of another session" \
  says "namespace local-obs belongs to tmux session 'local/obs'"
echo 'team-x ' >"$STUBS/namespaces/team-x"
run up -d -S "$tmp/a" -s team/x
check "a namespace without a note is its namesake's" \
  says "belongs to tmux session 'team-x'"

# --- someone else is a moment faster
echo '' >"$STUBS/late"
on a new-session -d -s late
run up -d -S "$tmp/a" -s late
check "a namespace and a session made meanwhile are shared" is "$code" 0
rm "$STUBS/namespaces/late"
echo other/late >"$STUBS/late"
run up -d -S "$tmp/a" -s late
check "unless the namespace is for another session" \
  says "belongs to tmux session 'other/late'"

# --- nodes and agents of another server
printf 'node/tmux-old\nnode/%s\n' "$(node_name_of "$tmp/a")" >"$STUBS/nodes"
echo '  old/one on node tmux-old' >"$STUBS/pods"
: >"$log"
run up -d -S "$tmp/a" -s work
check "the other node is cordoned" logged ' cordon node/tmux-old'
check "this one is not" logged " uncordon node/$(node_name_of "$tmp/a")"
check "its agents are named" says 'old/one on node tmux-old'

# --- services that are not what they seem
for id in $(on a list-windows -t '=obp-system' -F '#{window_id}'); do
  on a respawn-window -k -t "$id" /bin/sh
done
check "shells took their place" never serve a
run up -d -S "$tmp/a" -s work
check "shells are replaced" serve a
on a kill-window -t '=obp-system:node'
run up -d -S "$tmp/a" -s work
check "a closed window is opened" serve a

touch "$tmp/kube/bin/obp-node.crash"
on a kill-window -t '=obp-system:node'
run up -d -S "$tmp/a" -s work
check "a crash fails up" is "$code" 1
check "a crash shows its last words" says 'the port is taken'
check "a crash stays readable" is "$(windows a | cut -c1-6)" 'node 1'
rm "$tmp/kube/bin/obp-node.crash"
run up -d -S "$tmp/a" -s work
check "a dead window is reused" serve a

on a kill-window -t '=obp-system:node'
echo 2020-01-01T00:00:00.5Z >"$STUBS/lease"
"$obp_kube" up -d -S "$tmp/a" -s work >/dev/null 2>&1 &
waiting=$!
check "the node starts" eventually serve a
sleep 1.5
check "a heartbeat from before does not count" kill -0 "$waiting"
rm "$STUBS/lease"
check "a new one does" wait "$waiting"

# --- the control plane
sleep 100 &
stranger=$!
printf %s "$stranger" >"$cluster/pids/etcd.pid"
"$cluster/bin/kube-scheduler" x &
printf %s "$!" >"$cluster/pids/kube-scheduler.pid"
disown
run up -d -S "$tmp/a" -s work
check "a pid of someone else is forgotten" \
  never grep -x "$stranger" "$cluster/pids/etcd.pid"
check "who lives" kill -0 "$stranger"
check "our own is kept" test -e "$cluster/pids/kube-scheduler.pid"

"$cluster/bin/etcd" -x &
hidden=$!
mkdir -p "$tmp/other/kwok/clusters/obp/bin"
cp "$cluster/bin/etcd" "$tmp/other/kwok/clusters/obp/bin"
"$tmp/other/kwok/clusters/obp/bin/etcd" -x &
theirs=$!
disown -a
run up -d -S "$tmp/a" -s work
check "a second etcd is ended" never kill -0 "$hidden"
check "each component runs once" is "$(components)" "$all_four"
rm "$cluster"/pids/*.pid
run down
check "down finds them without pid files" is "$(components)" ''
check "and leaves another cluster's alone" kill -0 "$theirs"
kill "$stranger" "$theirs"
run up -d -S "$tmp/a" -s work

data="$cluster/etcd/member/tasks"
echo tasks >"$data"
whole() {
  [ "$code" = 0 ] && serve a && [ "$(components)" = "$all_four" ] &&
    [ "$(cat "$data")" = tasks ] && [ ! -e "$state/kwok/etcd-kept" ]
}
for part in kwok.yaml kubeconfig.yaml pki logs bin/etcd; do
  rm -r "${cluster:?}/$part"
  run up -d -S "$tmp/a" -s work
  check "without $part the cluster is made again" says "which lacks $part"
  check "without $part: whole, with its data" whole
done
rm "$cluster/bin/etcd" && ln -s "$tmp/emptied/etcd" "$cluster/bin/etcd"
run up -d -S "$tmp/a" -s work
check "a program the cache lost is fetched again" whole
sed -i.bak '/enable-grpc-gateway/d' "$cluster/kwok.yaml"
run up -d -S "$tmp/a" -s work
check "an open etcd is closed" says 'lacks --enable-grpc-gateway=false'
check "and keeps its data" whole
mv "$cluster/etcd" "$state/kwok/etcd-kept"
rm -r "$cluster"/pki
run up -d -S "$tmp/a" -s work
check "a repair cut short is finished" whole

rm -r "$cluster/pki"
touch "$STUBS/ignores-patches"
run up -d -S "$tmp/a" -s work
check "a cluster kwokctl left open is refused" is "$code" 1
check "and says why" says 'without --listen-client-urls='
check "and stopped" is "$(components)" ''
rm "$STUBS/ignores-patches"
run up -d -S "$tmp/a" -s work
check "its data was kept all the same" whole

rm -r "$cluster/etcd" "$cluster/kubeconfig.yaml"
run up -d -S "$tmp/a" -s work
check "a creation cut short is made again" says 'creating the control plane'
check "and works" is "$code/$(components)" "0/$all_four"
rm "$state/kubeconfig"
run up -d -S "$tmp/a" -s work
check "a lost kubeconfig comes back" is "$(cat "$state/kubeconfig")" made

touch "$STUBS/kwokctl-fails"
run up -d -S "$tmp/a" -s work
check "kwokctl's reason is shown" says 'no space left'
rm "$STUBS/kwokctl-fails"
touch "$STUBS/dead"
run up -d -S "$tmp/a" -s work
check "a control plane that does not answer" says 'does not answer'
run
check "plain obp-kube on a dead cluster" says 'run obp-kube up'
check "and it fails" is "$code" 1
rm "$STUBS/dead"
run -c ag
check "plain obp-kube on a live one" \
  says "k9s --kubeconfig $state/kubeconfig -c ag"

: >"$log"
KUBECONFIG="$tmp/mine" run kubectl get tasks -A
check "obp-kube kubectl, no flag before a plugin's name" is "$(cat "$log")" \
  "kubectl get tasks -A
of $state/kubeconfig"

# --- down
on a new-window -d -t '=work:' env OBP_POD_UID=u1 sleep 100
on a new-window -d -t '=work:' sh -c 'env OBP_POD_UID=u2 sleep 100'
: >"$log"
run down
check "down" is "$code" 0
check "down stops the cluster" is "$(components)" ''
check "down closes the services" never on a has-session -t '=obp-system'
check "down leaves your sessions" on a has-session -t '=work'
check "down counts the agents" \
  says "Agents still working: 1, on tmux -S $tmp/a"
check "down forgets the server" never test -e "$state/server"
run down
check "down twice" is "$code" 0
run up -d -S "$tmp/b" -s work
check "after down another server is free" serve b
on b kill-server
run up -d -S "$tmp/a" -s work
check "so it is after its server died" serve a

# --- two at a time
reset
echo 1 >"$STUBS/slow"
both up -d -S "$tmp/a" -s one -- up -d -S "$tmp/a" -s two
check "two ups at once, on a fresh cluster" is "$code" '0 0'
check "one waits and says for what" says 'waiting for another obp-kube: up -s '
check "one cluster is made" is "$(times ' create cluster ')" 1
check "both sessions are there" on a has-session -t '=one'
check "both sessions are there" on a has-session -t '=two'
check "each component runs once" is "$(components)" "$all_four"
unlocked() { (. "$tmp/kube/screen/cluster.sh" && exec 9>>"$state/lock" &&
  grab now); }
check "what up started does not hold the lock" unlocked
run down
check "down stops them" is "$(components)" ''
both up -d -S "$tmp/a" -s one -- up -d -S "$tmp/a" -s two
check "two ups at once, on a stopped one" is "$code" '0 0'
check "each component runs once" is "$(components)" "$all_four"
both up -d -S "$tmp/a" -s one -- down
check "up against down" is "$code" '0 0'
if serve a; then
  check "up was last: all of it runs" is "$(components)" "$all_four"
else
  check "down was last: none of it runs" is "$(components)" ''
fi
run up -d -S "$tmp/a" -s one
both down -- down
check "two downs at once" is "$code/$(components)" '0 0/'

reset
echo 2 >"$STUBS/slow"
"$obp_kube" up -d -S "$tmp/a" -s one >/dev/null 2>&1 </dev/null &
eventually test -d "$cluster"
{ kill -9 "$!" && wait "$!"; } 2>/dev/null
check "a killed up leaves no lock" unlocked
run up -d -S "$tmp/a" -s one
check "the next one waits for its kwokctl" \
  says 'waiting for the kwokctl of an interrupted up'
check "and works" is "$code/$(components)" "0/$all_four"

stub flock <<'EOF'
echo "flock $*" >>"$LOG"
if [ "$1" = -n ]; then exec lockf -s -t 0 "$2"; fi
exec lockf -s "$1"
EOF
both up -d -S "$tmp/a" -s one -- up -d -S "$tmp/a" -s two
check "with Linux's flock" is "$code" '0 0'
check "which is asked first" logged 'flock -n 9'
check "and then waited for" grep -x 'flock 9' "$log"
rm "$tmp/bin/flock"

# --- which server
reset
run up -d -s work
check "outside tmux: default" is "$(cat "$state/server")" \
  "$tmp/tmux-$(id -u)/default"
check "named as tmux names it" says 'tmux -L default attach'
run down
TMUX="$tmp/tmux-$(id -u)/lab,1,0" run up -d -s work
check "inside tmux: that server" is "$(cat "$state/server")" \
  "$tmp/tmux-$(id -u)/lab"
run down
TMUX="$tmp/a,1,0" run up -d -L lab -s work
check "-L goes before it" is "$(cat "$state/server")" \
  "$tmp/tmux-$(id -u)/lab"
run down

# --- landing, in the terminals of a tmux server of its own
reset
"$real_tmux" -f /dev/null -S "$tmp/t" new-session -d -s t -x 120 -y 30 \; \
  set-option -g remain-on-exit on
client() { on a list-clients -F '#{client_session}'; }
at() { [ "$(client 2>/dev/null)" = "$1" ]; }
screen_says() { on t capture-pane -J -p -S - -t t: | grep -F -- "$1"; }
up=(env "PATH=$PATH" "$obp_kube" up -S "$tmp/a" -s)

on t respawn-pane -k -t t: -- env -u TMUX "${up[@]}" first
check "you land in your session" eventually at first
on a respawn-pane -k -t '=first:' -- "${up[@]}" second/one
check "from inside, the client switches" eventually at second/one
on a detach-client -s '=second/one'
on t respawn-pane -k -t t: -- "${up[@]}" third
check "from another server it prints" \
  eventually screen_says "tmux -S $tmp/a attach -t third"
check "and does not nest" at ''

finish cluster_test
