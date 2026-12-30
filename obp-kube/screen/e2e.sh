#!/usr/bin/env bash
# The whole cluster, for real, with a claude that costs nothing. Everything it
# starts has its own state, ports and tmux servers, so yours can stay up.
set -uo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=test_lib.sh
. "$here/test_lib.sh"
obp_kube="$here/obp-kube"
cluster="$tmp/st/obp/kwok/clusters/obp"

# Every program of this cluster has $tmp in its arguments.
ours() { pgrep -f "$tmp/"; }

cleanup() {
  local pid
  run down
  kill_servers
  for pid in $(ours); do kill -9 "$pid" 2>/dev/null; done
  rm -rf "$tmp"
}
trap cleanup EXIT
trap 'exit 1' INT TERM

# The obp of this checkout, never the one you have installed.
cargo install --quiet --debug --locked --path "$here/../../crates/obp" \
  --root "$tmp" 2>"$tmp/cargo" || { cat "$tmp/cargo" >&2 && exit 1; }
[ "$(command -v obp)" = "$tmp/bin/obp" ] || exit 1
stub claude <<'EOF'
printf '%s\n' "● stub $1" '❯ '
exec sleep 3600
EOF

free_ports() {
  local port
  while :; do
    port=$((20000 + RANDOM % 9000))
    for _ in 1 2 3 4; do
      (: <>"/dev/tcp/127.0.0.1/$port") 2>/dev/null && continue 2
      echo "$port"
      port=$((port + 1))
    done
    return
  done
}
# shellcheck disable=SC2046
set -- $(free_ports)
export OBP_KUBE_NODE_PORT="$1" KWOK_KUBE_APISERVER_PORT="$2" \
  KWOK_KUBE_CONTROLLER_MANAGER_PORT="$3" KWOK_KUBE_SCHEDULER_PORT="$4" \
  KUBECACHEDIR="$tmp/kubecache"

step() { printf '%3ds  %s\n' "$SECONDS" "$*"; }
kc() { "$obp_kube" kubectl "$@"; }
your_kubeconfig() { cksum "$HOME/.kube/config" 2>/dev/null; }

# task <name> <namespace>
task() {
  kc apply -n "$2" -f - >/dev/null <<EOF
apiVersion: obp.io/v1alpha1
kind: AgentRole
metadata: {name: stub}
spec: {runtime: claude}
---
apiVersion: obp.io/v1alpha1
kind: Task
metadata: {name: $1}
spec: {role: stub, prompt: "do $1"}
EOF
}
# pod <task> <namespace> <jsonpath>
pod() { kc get pod "$1-agent" -n "$2" -o jsonpath="$3" 2>/dev/null; }
waiting='{.status.containerStatuses[0].state.waiting.message}'
idle='{.status.conditions[?(@.type=="obp.io/Idle")].reason}'
ended='{.status.containerStatuses[0].state.terminated.reason}'

# "session uid" of each agent on a server; agents <server>
agents() {
  on "$1" list-panes -a -F '#{session_name} #{pane_start_command}' |
    sed -n -E 's/^([^ ]+) env OBP_POD_UID=([^ ]+) .*/\1 \2/p' | sort
}
panes() {
  on "$1" list-panes -a -F '#{pane_id} #{pane_pid} #{pane_start_command}' |
    sed -n -E 's/^([^ ]+ [^ ]+) env OBP_POD_UID=([^ ]+) .*/\1 \2/p' | sort
}
# opened <task> <namespace> <server> <session>
opened() {
  local uid
  uid="$(pod "$1" "$2" '{.metadata.uid}')"
  [ -n "$uid" ] && agents "$3" | grep -Fx "$4 $uid"
}
running() { [ "$(pod "$1" "$2" '{.status.phase}')" = Running ]; }
components() { pgrep -f "^$cluster/bin/" | wc -l | tr -d ' '; }
# Every address the cluster listens on, one per line.
listening() {
  lsof -nP -a -p "$(ours | paste -sd , -)" -iTCP -sTCP:LISTEN -Fn |
    sed -n 's/^n//p'
}

# stranger <curl arguments> <url>: the status a caller without credentials
# gets, asking as a page in your browser would.
stranger() {
  curl -sk -m 5 -o /dev/null -w '%{http_code}' \
    -H 'Origin: https://stranger.example' \
    -H 'Content-Type: application/json' "$@"
}
# Whether the etcd protocol, plain or over TLS, is refused at address $1.
refuses_etcd() {
  local scheme call
  for scheme in http https; do
    for call in kv/put kv/range maintenance/snapshot; do
      [ "$(stranger --data '{"key":"YQ==","value":"YQ=="}' \
        "$scheme://$1/v3/$call")" != 200 ] || return 1
    done
  done
}

# etcd runs, and listens on nothing a network could reach.
no_etcd_port() {
  local pid
  pid="$(cat "$cluster/pids/etcd.pid")"
  kill -0 "$pid" && ! lsof -nP -a -p "$pid" -i
}

before="$(your_kubeconfig)"
KUBECONFIG=/nonexistent/config
export KUBECONFIG

step "1. up needs a session, and stays on this machine"
run up
check "up without -s" is "$code" 2
check "starts nothing" never test -e "$tmp/st"
both up -d -S "$tmp/a" -s local/demo -- up -d -S "$tmp/a" -s other
check "two ups at once make one cluster" is "$code" '0 0'
[ "$code" = '0 0' ] || finish e2e
check "the second waits" says 'waiting for another obp-kube'
check "each component runs once" is "$(components)" 4
check "both services run" serve a
check "four programs listen" is "$(listening | wc -l | tr -d ' ')" 4
check "on loopback only" is "$(listening | grep -vc '^127\.0\.0\.1:')" 0
check "your kubeconfig is as it was" is "$(your_kubeconfig)" "$before"
check "obp-kube kubectl reaches the cluster" kc get namespace local-demo

api="https://127.0.0.1:$KWOK_KUBE_APISERVER_PORT"
pods="$api/api/v1/namespaces/default/pods"
node="https://127.0.0.1:$OBP_KUBE_NODE_PORT"
for address in $(listening); do
  check "no way into etcd at $address" refuses_etcd "$address"
done
check "etcd has no port" no_etcd_port
check "only you reach its sockets" is \
  "$(ls -ld "$tmp/st/obp/kwok" | cut -c1-10)" drwx------
check "a stranger reaches the API server" is "$(stranger "$api/readyz")" 200
check "but reads nothing" is "$(stranger "$pods")" 403
check "and writes nothing" is "$(stranger --data \
  '{"apiVersion":"v1","kind":"Pod","metadata":{"name":"p"}}' "$pods")" 403
check "nor reaches an agent" is "$(stranger "$node/pods")" 401
check "nor runs anything" is "$(stranger -X POST \
  "$node/exec/local-demo/one-agent/agent?command=id&output=1")" 401

step "2. a namespace is a session"
kc create namespace team >/dev/null
task one local-demo
task two team
check "a Task opens in its session" \
  eventually opened one local-demo a local/demo
check "another namespace in its own" eventually opened two team a team
check "both run" eventually running one local-demo
check "both run" eventually running two team

kc create namespace obp-system >/dev/null
task hidden obp-system
refused() { pod hidden obp-system "$waiting" | grep 'obp.io/session'; }
check "no agent among the services" eventually refused
check "nothing opened there" serve a
kc delete namespace obp-system --wait=false >/dev/null

# Sixteen Tasks in four namespaces without a session, in one file.
burst() {
  local i j
  for i in 1 2 3 4; do
    printf -- '---\n{apiVersion: v1, kind: Namespace, metadata: {name: %s}}\n' \
      "r$1-$i"
    printf -- '---\n{apiVersion: obp.io/v1alpha1, kind: AgentRole, metadata: {
      name: stub, namespace: %s}, spec: {runtime: claude}}\n' "r$1-$i"
    for j in 1 2 3 4; do
      printf -- '---\n{apiVersion: obp.io/v1alpha1, kind: Task, metadata: {
        name: t%s, namespace: %s}, spec: {role: stub, prompt: go}}\n' \
        "$j" "r$1-$i"
    done
  done | kc apply -f - >/dev/null
}
# Whether each Task of round $1 has one agent, in its session, and no window
# there is without a uid.
settled() {
  local pods panes
  pods="$(kc get pods -A -l obp.io/agent --no-headers -o custom-columns=\
'A:.metadata.namespace,B:.metadata.uid,C:.status.phase' |
    awk -v r="^r$1-" '$1 ~ r { print $1, $2, $3 }' | sort)"
  panes="$(on a list-panes -a -F '#{session_name} #{pane_start_command}' |
    sed -n -E "s/^(r$1-[^ ]+) (env OBP_POD_UID=([^ ]+) )?.*/\1 \3 Running/p" |
    sort)"
  [ "$(wc -l <<<"$pods" | tr -d ' ')" = 16 ] && [ "$pods" = "$panes" ]
}
for round in 1 2; do
  burst "$round"
  check "round $round: every Task gets its agent" eventually settled "$round"
done
kc delete namespace r1-{1,2,3,4} r2-{1,2,3,4} --wait=false >/dev/null
burst 3
eventually on a has-session -t '=r3-1'
kill -9 "$(on a list-panes -t '=obp-system:node' -F '#{pane_pid}')"
run up -d -S "$tmp/a" -s local/demo
check "a node killed while it opens agents loses none, doubles none" \
  eventually settled 3
kc delete namespace r3-{1,2,3,4} --wait=false >/dev/null
gone() { [ "$(agents a | wc -l | tr -d ' ')" = 2 ]; }
check "deleted Tasks close their windows" eventually gone

step "3. one server, many sessions"
run up -d -S "$tmp/b" -s work
check "a second server is refused" is "$code" 1
check "and says where the cluster is" says "tmux -S $tmp/a"
run up -d -S "$tmp/a" -s more
check "a session is added" on a has-session -t '=more'

step "4. agents outlive down and up"
kept="$(panes a)"
run down
check "down counts them" says 'Agents still working: 2'
check "down stops the cluster" never kc get --raw /readyz
check "down leaves the agents" is "$(panes a)" "$kept"
both up -d -S "$tmp/a" -s local/demo -- up -d -S "$tmp/a" -s more
check "up again, twice at once" is "$code" '0 0'
check "each component runs once" is "$(components)" 4
sleep 5
check "the same panes, none new" is "$(panes a)" "$kept"
check "etcd still has no port" no_etcd_port
check "they run" is "$(running one local-demo && running two team && echo y)" y

step "5. an agent lost meanwhile is ended"
run down
lost="$(panes a | grep "$(agents a | sed -n 's/^team //p')")"
on a kill-pane -t "${lost%% *}"
kept="$(panes a)"
run up -d -S "$tmp/a" -s local/demo
reads_ended() { [ "$(pod two team "$idle")" = Ended ]; }
check "its pod reads Ended" eventually reads_ended
check "because its pane was lost" is "$(pod two team "$ended")" PaneLost
sleep 3
check "no window opened" is "$(panes a)" "$kept"
check "the other one runs" running one local-demo

step "6. up brings the real services back"
kill -9 "$(on a list-panes -t '=obp-system:node' -F '#{pane_pid}')"
check "the node is gone" eventually never serve a
run up -d -S "$tmp/a" -s local/demo
check "the node is back" serve a
for id in $(on a list-windows -t '=obp-system' -F '#{window_id}'); do
  on a respawn-window -k -t "$id" /bin/sh
done
check "shells took their place" never serve a
run up -d -S "$tmp/a" -s local/demo
check "both are back" serve a
check "the agent never noticed" is "$(panes a)" "$kept"

step "7. another server takes over"
run down
run up -d -S "$tmp/b" -s local/demo
check "up on a second server" is "$code" 0
check "the agent left behind is named" says 'local-demo/one-agent on node'
task three local-demo
check "a new Task opens there" eventually opened three local-demo b local/demo
check "and not here" is "$(panes a)" "$kept"
on b new-window -d -t '=local/demo:' "env >'$tmp/env.part' &&
  mv '$tmp/env.part' '$tmp/env'"
check "a pane there" eventually test -e "$tmp/env"
check "knows nothing of the cluster" never \
  grep -E '^(KUBECONFIG|KWOK_WORKDIR)=' "$tmp/env"
run down
run up -d -S "$tmp/a" -s local/demo
sleep 3
check "back on the first, its agent is found" is "$(panes a)" "$kept"
check "and runs" running one local-demo

step "8. nothing is left"
both up -d -S "$tmp/a" -s local/demo -- down
check "up against down" is "$code" '0 0'
if serve a; then left=4; else left=0; fi
check "all of it runs, or nothing" is "$(components)" "$left"
run down
kill_servers
check "no program" eventually never ours
run
check "plain obp-kube says what to do" says 'run obp-kube up'
check "your kubeconfig is as it was" is "$(your_kubeconfig)" "$before"
step "done"
finish e2e
