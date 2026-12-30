# o5srm

The obp resource model: the Kubernetes half of obp, in Go. It holds

- **obp-node**: a [Virtual Kubelet](https://github.com/virtual-kubelet/virtual-kubelet)
  provider that registers a tmux server as a Kubernetes node, so coding agents run as pods:
  `kubectl logs` reads the agent, `kubectl exec` acts on it, and the scheduler, RBAC and audit of
  the cluster apply to it;
- the `obp.io/v1alpha1` API types in `api/v1alpha1`;
- **obp-operator**: the controller-runtime operator that reconciles them.

It is one of three repositories:

- [obp](https://github.com/isdg/obp): the CLI and the agent driver the node calls for
  every tmux and Claude Code operation.
- **o5srm**: this repository.
- [o6s](https://github.com/isdg/o6s): the k9s configuration.

The interfaces between them are written down in obp's `docs/contract.md`.

## API

Task (`tk`), AgentRole (`ar`), Workspace (`ws`) and Approval (`ap`) are Go types with kubebuilder
markers. `make generate manifests` writes their deep-copy code and the CRDs in `config/crd/bases`;
`make verify` fails when either is stale. Approval's CEL rules hold for every writer: kind and
subject are immutable, a decision is final, and approving a menu needs a choice from 1 to 9.

`make test` runs the API tests against a real kube-apiserver and etcd from envtest; without
`KUBEBUILDER_ASSETS`, `go test` skips them.

## obp-operator

```sh
make build
bin/obp-operator --kubeconfig ~/.local/state/obp/kubeconfig
```

It marks every new Task `Pending`, then creates its agent pod: labelled `obp.io/agent=true`
and `obp.io/task`, owned by the Task (deleting the Task deletes the agent), scheduled onto the
tmux node, with the AgentRole's model, permission mode, prompt and tools as Claude Code flags and
the Task's uid as its session id. The Task moves to `Implementing` with `Scheduled=True`. When its
AgentRole or Workspace is missing it stays `Pending` with `Scheduled=False` and the reason, and is
scheduled as soon as the missing object is created. There is no worktree isolation yet: the agent
works in the Workspace's repo, and Claude Code's own permission prompts still apply. Its permissions are
generated from kubebuilder markers into `config/rbac/role.yaml`. `--leader-elect` takes a Lease so
only one operator reconciles; the metrics endpoint is off unless `--metrics-bind-address` is set.
Like the node, it reads only the kubeconfig it is given, never `~/.kube/config`.

## obp-node

The node registers, carries the `type=obp-tmux` label and the
`virtual-kubelet.io/provider=obp:NoSchedule` taint, and serves an authenticated node API.

Each pod runs as one tmux pane, opened through `obp node spawn` and tagged with the pod uid.
A pod's command and args are the pane's argv; without a command, the image names the agent runtime
(`claude`) and args follow it. The `obp.io/worktree` annotation is the working directory.
A pane that closes turns its pod `Succeeded` with reason `PaneClosed`; a deleted pod's pane is
killed and it reports `Killed`. Every two seconds the node also reads each agent's screen and sets
the `obp.io/AwaitingApproval`, `obp.io/AwaitingInput` and `obp.io/Idle` pod conditions,
with the question as the message, so `kubectl wait --for=condition=obp.io/AwaitingApproval`
works.

`kubectl logs` returns the agent's screen and scrollback (`--tail`, `--limit-bytes`), and
`--follow` streams it, printing only the lines that appear. `--previous` and `--timestamps` are
refused, since a screen capture has neither. Session transcripts become the log source later.

`kubectl exec <pod> -- obp:approve [N]` answers an approval menu and fails when none is
showing; `obp:cancel`, `obp:interrupt` and `obp:send <text>` act on the agent. Any
other command runs in the pod's worktree and returns its exit code. Interactive `exec -t`,
`kubectl attach` and headless pods are not implemented yet.

Virtual Kubelet removes a deleted pod only after its grace period, so agent pods should set a short
`terminationGracePeriodSeconds`; the obp operator does.

## Build and run

```sh
make build test
bin/obp-node --kubeconfig ~/.local/state/obp/kubeconfig --client-ca-file <cluster-ca.crt> \
  --helper ~/.cargo/bin/obp
```

The node checks at start that the helper speaks the same contract version.

`--kubeconfig` is required: the node never falls back to `~/.kube/config`. `--client-ca-file` is
required too, because the node API executes commands in agents and must not be open to every local
process.

## Node API authentication

Callers authenticate like they do to a kubelet: a client certificate signed by the cluster CA, or a
bearer token checked with a TokenReview. Every request is then authorized with a
SubjectAccessReview on `nodes/<subresource>` for this node. The API server must therefore be
started with `--kubelet-client-certificate` and `--kubelet-client-key`, which `obp up` sets.
