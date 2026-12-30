# o6s

k9s for coding agents. o6s is not a program: it is a k9s configuration over an
[orchbus](https://github.com/isdg/orchbus) cluster, where agents are pods on a tmux node and
Tasks, Approvals, AgentRoles and Workspaces are custom resources. Stock k9s then lists, filters,
describes and follows them.

## Install

```sh
./install.sh            # links config/*.yaml into ~/.config/o6s (or $O6S_CONFIG_DIR)
ln -s "$PWD/bin/o6s" ~/.local/bin/o6s
```

Files are linked one by one because k9s writes its own state into the same directory.
`install.sh` also links your own k9s `skins` directory, found like k9s finds it
(`$K9S_CONFIG_DIR`, then `$XDG_CONFIG_HOME/k9s`, then `~/Library/Application Support/k9s`), and
`o6s` wears the skin your k9s `config.yaml` selects. Changing your k9s theme changes o6s too;
`O6S_SKIN=<name>` picks another skin for o6s alone.

## Run

```sh
o6s              # k9s over the orchbus cluster
o6s -c ag        # open on the agents view
```

`o6s` reads the cluster's kubeconfig from `~/.local/state/orchbus/kubeconfig`, or
`$ORCHBUS_KUBECONFIG`, and exports it as `KUBECONFIG`. Plugins run `kubectl` as child processes,
so they reach the orchbus cluster and never your default context.

For a tmux popup, bind it in your own `~/.tmux.conf`:

```tmux
bind-key o display-popup -E -w 100% -h 100% "o6s -c ag"
```

## Views

| Command | Shows |
|---|---|
| `:ag` | agent pods, the ones labelled `orchbus.io/agent=true`, with their state, the live question and their task |
| `:tk` | Tasks and their phase |
| `:ap` | Approvals |
| `:ar` | AgentRoles |
| `:ws` | Workspaces |

The agent state comes from the `orchbus.io/*` pod conditions the node sets; every one carries the
raw state as its reason, so the STATE column reads it from `orchbus.io/Idle`.
