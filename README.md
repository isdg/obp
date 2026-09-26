# orchbus-node

A [Virtual Kubelet](https://github.com/virtual-kubelet/virtual-kubelet) provider that registers a
tmux server as a Kubernetes node, so coding agents run as pods: `kubectl logs` reads the agent,
`kubectl exec` acts on it, and the scheduler, RBAC and audit of the cluster apply to it.

It is one of three repositories:

- [orchbus](https://github.com/isdg/orchbus): the `orchbus.io` CRDs, the operator, the CLI and
  the agent driver this node calls for every tmux and Claude Code operation.
- **orchbus-node**: this repository.
- o6s: the k9s configuration.

The interfaces between them are written down in orchbus's `docs/contract.md`.

## Status

The node registers, carries the `type=orchbus-tmux` label and the
`virtual-kubelet.io/provider=orchbus:NoSchedule` taint, and serves an authenticated node API.
It does not run pods yet.

## Build and run

```sh
make build test
bin/orchbus-node --kubeconfig ~/.local/state/orchbus/kubeconfig --client-ca-file <cluster-ca.crt>
```

`--kubeconfig` is required: the node never falls back to `~/.kube/config`. `--client-ca-file` is
required too, because the node API executes commands in agents and must not be open to every local
process.

## Node API authentication

Callers authenticate like they do to a kubelet: a client certificate signed by the cluster CA, or a
bearer token checked with a TokenReview. Every request is then authorized with a
SubjectAccessReview on `nodes/<subresource>` for this node. The API server must therefore be
started with `--kubelet-client-certificate` and `--kubelet-client-key`, which `orchbus up` sets.
