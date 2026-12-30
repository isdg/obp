OBP-KUBE
========

obp-kube is the Kubernetes side of obp, the orchestrator bus plane. It runs
coding agents as pods on a tmux node and shows them on a k9s screen.

It holds four things:

  - `obp-node`: a Virtual Kubelet provider
    (https://github.com/virtual-kubelet/virtual-kubelet) that registers a tmux
    server as a Kubernetes node. `kubectl logs` reads an agent, `kubectl exec`
    acts on it, and the cluster's scheduler, RBAC and audit apply to it.
  - `obp-operator`: the controller-runtime operator that turns Tasks into
    agent pods.
  - `api/v1alpha1`: the `obp.io/v1alpha1` types both are built on.
  - `obp-kube`: the command that opens the screen, in `screen/`. It is the
    same kind of program as k9s and needs k9s installed: it starts k9s with
    its own configuration.

obp-kube calls obp, never the reverse: the node runs `obp node <verb>` for
every tmux and Claude Code operation. The interfaces between the two are
written down in `../docs/contract.md`. Run the commands below in this
directory.


-------------------------------------------------------------------------------
BUILD
-------------------------------------------------------------------------------

    > make build test

The programs land in `bin/`. `make test` runs the API tests against a real
kube-apiserver and etcd from envtest; without `KUBEBUILDER_ASSETS`, a bare
`go test` skips them.

-------------------------------------------------------------------------------
SCREEN
-------------------------------------------------------------------------------

Install k9s, then link the configuration and the command:

    > screen/install.sh
    > ln -s "$PWD/screen/obp-kube" ~/.local/bin/obp-kube

`install.sh` links the YAML files into `~/.config/obp-kube`, or
`$OBP_KUBE_CONFIG_DIR`, one by one: k9s writes its own state into the same
directory.

Open it:

    > obp-kube
    > obp-kube -c ag

The second form opens on the agents view. The views:

    :ag    agent pods, the ones labelled `obp.io/agent=true`, with their
           state, the live question and their task
    :tk    Tasks and their phase
    :ap    Approvals
    :ar    AgentRoles
    :ws    Workspaces

The STATE column is the reason of the `obp.io/Idle` pod condition: every
`obp.io/*` condition the node sets carries the raw agent state there.

`obp-kube` reads the kubeconfig at `~/.local/state/obp/kubeconfig`, or
`$OBP_KUBECONFIG`, and exports it as `KUBECONFIG`: plugins run `kubectl` as
child processes, so they reach the obp cluster and never your default context.

It wears the skin your own k9s selects, so changing your k9s theme changes
obp-kube too; `OBP_KUBE_SKIN=<name>` picks another for obp-kube alone.
`install.sh` links your k9s `skins` directory, looked up in
`$K9S_CONFIG_DIR`, then `$XDG_CONFIG_HOME/k9s`, then
`~/Library/Application Support/k9s`.

For a tmux popup, bind a free key in your `~/.tmux.conf`; obp's README
already uses o and O:

    bind-key K display-popup -E -w 100% -h 100% "obp-kube -c ag"

-------------------------------------------------------------------------------
NODE
-------------------------------------------------------------------------------

    > bin/obp-node --kubeconfig ~/.local/state/obp/kubeconfig \
        --client-ca-file <cluster-ca.crt> --helper ~/.cargo/bin/obp

  - `--kubeconfig` is required: the node never falls back to
    `~/.kube/config`.
  - `--client-ca-file` is required: the node API executes commands in agents
    and must not be open to every local process.
  - `--helper` is the obp binary. The node checks at start that it speaks the
    same contract version.

The node carries the `type=obp-tmux` label and the
`virtual-kubelet.io/provider=obp:NoSchedule` taint.

Each pod runs as one tmux pane, opened through `obp node spawn` and tagged
with the pod uid. A pod's command and args are the pane's argv; without a
command, the image names the agent runtime (`claude`) and args follow it. The
`obp.io/worktree` annotation is the working directory. A pane that closes
turns its pod `Succeeded` with reason `PaneClosed`; a deleted pod's pane is
killed and it reports `Killed`.

Every two seconds the node reads each agent's screen and sets the
`obp.io/AwaitingApproval`, `obp.io/AwaitingInput` and `obp.io/Idle` pod
conditions, with the question as the message, so you can wait on one:

    > kubectl wait --for=condition=obp.io/AwaitingApproval pod/<pod>

`kubectl logs` returns the agent's screen and scrollback (`--tail`,
`--limit-bytes`), and `--follow` streams it, printing only the lines that
appear. `--timestamps` stamps each line with the time the node read it, all a
screen capture can say. `--previous` is refused: a pane has no previous
container. Session transcripts become the log source later.

`kubectl exec <pod> -- <command>` acts on the agent:

    obp:approve [N]    answer an approval menu; fails when none is showing
    obp:cancel         send Escape to the prompt
    obp:interrupt      interrupt the running turn
    obp:send <text>    type a message and submit it
    anything else      run in the pod's worktree, returning its exit code

Interactive `exec -t`, `kubectl attach` and headless pods are not implemented
yet.

Virtual Kubelet removes a deleted pod only after its grace period, so give
agent pods a short `terminationGracePeriodSeconds`; the operator does.

Callers authenticate to the node API as they do to a kubelet: a client
certificate signed by the cluster CA, or a bearer token checked with a
TokenReview. Every request is then authorized with a SubjectAccessReview on
`nodes/<subresource>` for this node. So the API server must be started with
`--kubelet-client-certificate` and `--kubelet-client-key`.

-------------------------------------------------------------------------------
OPERATOR
-------------------------------------------------------------------------------

    > bin/obp-operator --kubeconfig ~/.local/state/obp/kubeconfig

It marks every new Task `Pending`, then creates its agent pod: labelled
`obp.io/agent=true` and `obp.io/task`, owned by the Task (deleting the Task
deletes the agent), scheduled onto the tmux node, with the AgentRole's model,
permission mode, prompt and tools as Claude Code flags and the Task's uid as
its session id. The Task moves to `Implementing` with `Scheduled=True`.

When its AgentRole or Workspace is missing, a Task stays `Pending` with
`Scheduled=False` and the reason, and is scheduled as soon as the missing
object is created. There is no worktree isolation yet: the agent works in the
Workspace's repo, and Claude Code's own permission prompts still apply.

`--leader-elect` takes a Lease so only one operator reconciles; the metrics
endpoint is off unless `--metrics-bind-address` is set. Like the node, the
operator reads only the kubeconfig it is given.

-------------------------------------------------------------------------------
API
-------------------------------------------------------------------------------

Task (`tk`), AgentRole (`ar`), Workspace (`ws`) and Approval (`ap`) are Go
types with kubebuilder markers. After changing one, or an RBAC marker:

    > make generate manifests

That writes the deep-copy code, the CRDs in `config/crd/bases` and the
operator's role in `config/rbac/role.yaml`; `make verify` fails when any is
stale. Approval's CEL rules hold for every writer: kind and subject are
immutable, a decision is final, and approving a menu needs a choice from 1
to 9.
