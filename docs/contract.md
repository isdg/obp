# obp contract v0

The interfaces between the two halves of this repository: **obp** (`crates/`,
Rust: the CLI, the `obp node` helper, the agent driver) and **obp-kube**
(`obp-kube/`, Go: the `obp.io` API types, the operator `obp-operator`,
`obp-node`, the Virtual Kubelet provider run once per tmux server, and the
`obp-kube` screen, which runs k9s with its own configuration). obp-kube calls
obp, never the reverse: obp builds and works without Go or Kubernetes.
Anything not written here is private to one half. v0 is a draft and changes in
place; the version is bumped from v1 on, when a change would break a released
side.

## 1. Cluster access

- The system uses its own kubeconfig at `~/.local/state/obp/kubeconfig`,
  context `kwok-obp`, as kwokctl names it. No component reads or writes
  `~/.kube/config`.
- API group `obp.io`, version `v1alpha1`, category `obp` (`kubectl get obp`).

## 2. Agent pod

Kubernetes maps to tmux:

| Kubernetes | tmux |
|---|---|
| Node | server |
| Namespace | session: the one its annotation `obp.io/session` names, else the one named like the namespace |
| Pod | window |

A namespace can't hold a slash, so session `local/obs` is namespace
`local-obs` with `obp.io/session: local/obs`. The value is a session name that
tmux keeps and finds again: without `.`, `:`, `;`, `#`, `\` and control
characters, and without `$` at the start. `obp-kube up` and `obp node spawn`
refuse any other. The node reads it when it opens an agent
and waits until it can: an agent never opens in the wrong session. Session
`obp-system` belongs to obp-kube's services, and `obp-kube down` closes it: an
agent that would open there waits until its namespace names another.

Written by the operator, read by the node.

| Field | Value |
|---|---|
| `spec.nodeSelector` | `type: obp-tmux` |
| `spec.tolerations` | `virtual-kubelet.io/provider=obp:NoSchedule`; `node.kubernetes.io/not-ready` and `node.kubernetes.io/unreachable`, `NoExecute`, with no time limit: a silent node keeps its agents |
| `spec.containers[0].image` | runtime token, not an image: `claude`, later `codex` |
| `spec.containers[0].args` | the agent's full argv after the binary |
| `obp.io/workspace` | Workspace name |
| `obp.io/worktree` | absolute worktree path; the node creates and pre-trusts it |
| `obp.io/branch`, `obp.io/base` | branch name and base commit |
| `obp.io/session-id` | session to pin or resume |
| `obp.io/resume` | `"true"` to resume `session-id` instead of starting it |
| `obp.io/mode` | `interactive` (tmux pane) or `headless` (background process, for Jobs) |
| label `obp.io/agent` | `"true"` on every agent pod; what `:ag` in obp-kube selects |
| label `obp.io/task` | owning Task |
| `spec.terminationGracePeriodSeconds` | short, e.g. `2`: the node removes a deleted pod only after it |

Written back by the node:

| Field | Meaning |
|---|---|
| condition `obp.io/AwaitingApproval` | `True` while an approval menu shows; message is the question |
| condition `obp.io/AwaitingInput` | `True` while the agent waits for a written reply; message is the question |
| annotations `obp.io/cost-usd`, `obp.io/ctx-pct` | spend and context-window fill |
| annotation `obp.io/pane` | tmux pane id, display only |
| condition `obp.io/Idle` | `True` at the prompt with the turn finished |
| container state | `waiting`, reason `PaneNotOpen`, while the pane can't be opened; the message says why and the node tries again every two seconds |
| container state | `terminated` once the pane or process is gone, including after delete; reason `PaneClosed`, `PaneLost` (it went while no node ran) or `Killed` (the pod was deleted) |

Every `obp.io/*` condition carries the raw agent state as its reason: `Approve`, `Input`,
`Running`, `Idle`, `Rating`, `Unknown`. Once the agent is gone all three are
`False` with reason `Ended`. State lives in pod status, which the node owns, rather than in
annotations, which would give the node a second writer on pod metadata.

A node that restarts finds its agents again by uid. A pod already `Running`
whose pane is gone ends as `PaneLost`: an agent is started once, never again.

A pane is identified by the command it was opened with, never by its window
name or place: `env OBP_POD_UID=<pod uid> <argv...>`. tmux stores that command
when it creates the pane, as `#{pane_start_command}`, so no hook, move or
rename can give the uid to another pane. A uid is 1 to 64 letters, digits and
dashes.

## 3. Exec verbs

Anything that acts on an agent goes through `pods/exec`, so RBAC and audit apply.

| Command | Effect |
|---|---|
| `obp:approve [N]` | select menu option N (default: the highlighted one), only if the menu is still showing |
| `obp:cancel` | send Escape to the prompt |
| `obp:interrupt` | interrupt the running turn |
| `obp:send <text>` | type a single-line message and submit it |
| anything else | runs as a process in the worktree |

`kubectl attach -it` attaches to the pane.

## 4. Node helper

The Go node calls the Rust binary; each verb reads one JSON object on stdin and writes one on stdout.
Non-zero exit means failure, with `{"error": "..."}` on stdout.

`obp node version | spawn | kill | list-panes | state | send | approve | capture |
transcript | cost | worktree-ensure | worktree-remove`

`obp node version` returns `{"contract": "v0"}`; the node refuses to start on a mismatch.
Requests may carry fields a verb does not know; they are ignored.

| Verb | Request | Response |
|---|---|---|
| `version` | `{}` | `{"contract": "v0"}` |
| `spawn` | `{"uid", "session", "name", "cwd", "argv": [..], "env": {..}}` | `{"pane": "%12"}`; the existing pane when `uid` already runs |
| `kill` | `{"uid"}` | `{"killed": true}`, or `false` when no pane had `uid` |
| `list-panes` | `{}` | `[{"uid", "pane", "pid", "command"}]`, only panes opened by `spawn`; an error, never `[]`, when no tmux server answers |
| `state` | `{"uid"}` | `{"pane", "state", "question", "tool_use_id", "source"}`; `state` as in §2, `question` empty unless the agent is asking, `tool_use_id` the pending call when the probe names one, `source` `probe` or `screen` (§5) |
| `approve` | `{"uid", "choice"?, "tool_use_id"?}` | `{"sent": true}`, or `false` when no approval menu is on screen, the probe says the agent is not asking for approval, or `tool_use_id` is not the call it is asking about; `choice` 1-9, default the highlighted option |
| `cancel`, `interrupt` | `{"uid"}` | `{"sent": true}` |
| `send` | `{"uid", "text"}` | `{"sent": true}`; `text` must be one non-empty line |
| `capture` | `{"uid", "lines"?}` | `{"text"}`: the screen, plus `lines` of scrollback before it |

The helper talks to the default tmux server. `OBP_TMUX_SOCKET` names an exact socket
instead, passed to tmux as `-S`; `obp-kube up` and the tests always set it, because `-S` never falls back to the
user's own server the way a missing `TMUX_TMPDIR` does.

No verb starts a tmux server. One too busy to take another client looks like a
missing one, and a new server would replace it: all its sessions would be out
of reach.

`approve` re-reads the screen immediately before sending, so a menu that closed since the caller
looked never receives a keystroke. `spawn` opens a detached window in
`session`, creating the session with the agent as its first window when it
does not exist. It asks for the uid and the session and opens the pane in one
tmux call, which no other client can interrupt, and the pane carries its uid
from birth (§2): any number of spawns may run at once, and a helper may be
killed at any moment. `argv` runs through `env`, so its first word can't hold a
`=`. `env` of the request is set in the pane's environment, where the probe
(§5) reads `OBP_POD_UID` too. A pane whose
process exits disappears from `list-panes`; the node reports that pod as terminated.

## 5. Probe

The screen is a fallback. The authority is the probe: the `obp-probe`
Claude Code plugin, enabled for every session, writes the agent's state from
inside the agent to one file per tmux pane.

- Path: `${XDG_STATE_HOME:-~/.local/state}/obp/panes/<sock>/<n>.json`.
  `<sock>` is the tmux socket path with every non-alphanumeric character
  replaced by `-`; `<n>` is the pane id without its `%`. The probe reads both
  from `$TMUX` and `$TMUX_PANE`, and writes nothing outside tmux.
- Content, one JSON object:

  | Field | Meaning |
  |---|---|
  | `v` | format version, `1` |
  | `state` | `running`, `idle`, `approve`, `input` or `ended` |
  | `question` | one line, no tabs; empty unless `approve` or `input` |
  | `tool`, `tool_use_id` | the call awaiting the person, else empty |
  | `session_id` | the Claude Code session |
  | `server_pid` | the tmux server's pid, from `$TMUX` |
  | `pane` | the pane id, `%12` |
  | `pod_uid` | `$OBP_POD_UID`, when set |
  | `since`, `updated` | ms since the epoch: the state's start, the write |

- A reader ignores the file when `server_pid` is not the live server's
  `#{pid}` (pane ids restart with the server), when it does not parse, when
  `v` is unknown, and when `state` is `ended`; it then reads the screen.
- A usable probe decides the state. The screen still adds `Rating` over an
  `idle` probe, reads an `approve` probe with no menu left on screen as
  `Running` (answered; the tool runs) and a `running` one with the menu up as
  `Approve` (a dialog no hook saw), and covers the trust dialog, which
  precedes every hook.
- `AskUserQuestion` is `input`, not `approve`: it is answered, not accepted.
- Keystrokes stay guarded by the screen: `approve` sends only while the menu
  shows and a usable probe, if any, says `approve`.

## 6. Approval

- `spec.kind`: `permission`, `plan`, `land`, `budget`. `spec.subject.pod`, `spec.subject.chain`
  (service accounts of the subject and its ancestors). `spec.question`, `spec.options`.
- Decisions are written to `spec.decision` (`pending`, `approved`, `denied`) and `spec.choice`.
  CRDs have no custom subresources, so ValidatingAdmissionPolicies enforce who may decide:
  nobody in `chain`; `land` and `budget` by humans only; `subject` and `kind` immutable.

## 7. Scan output

`obp scan --json` prints one JSON array for one tmux server, the one in
`$TMUX` or else the default: an object per pane showing an agent. rcd
(`isdg/rcd`) reads it. Fields may be added; a reader ignores those it does
not know.

| Field | Meaning |
|---|---|
| `pane` | the pane id, `%12` |
| `state` | `approve`, `input`, `running`, `idle`, `rating` or `unknown` |
| `glyph` | the state's mark in the agent plane, `[!]` |
| `agent` | the runtime's tag: `CC`, `CX`, `FX`, ... |
| `window`, `name` | `session:index`, and the tmux window's name |
| `dir` | working directory, `~` for the home directory |
| `topic` | the pane title as it is, animated status mark included |
| `question` | what the agent asks; empty unless `approve` or `input` |
| `since` | Unix seconds: when the pane entered this `state`, from the probe; else, and always for `running`, when a scan first saw it |
| `session_id` | the Claude Code session, from the probe (§5) |
| `tool`, `tool_use_id` | the call awaiting approval, from the probe |
| `server` | `{"socket", "pid"}` of the tmux server |

The last five are `null` when unknown. `session_id`, `tool` and
`tool_use_id` are always `null` on rows read back from the cache: all of
them under `--cache`, all but the one rescanned by `scan PANE --json`.
