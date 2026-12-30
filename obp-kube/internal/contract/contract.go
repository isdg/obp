// Package contract is the agent pod contract (obp docs/contract.md §2): the labels,
// annotations and conditions the operator writes and the node reads.
package contract

import corev1 "k8s.io/api/core/v1"

// Node selection.
const (
	NodeTypeLabel = "type"
	NodeTypeValue = "obp-tmux"
	TaintKey      = "virtual-kubelet.io/provider"
	TaintValue    = "obp"
)

// Pod labels.
const (
	LabelAgent = "obp.io/agent"
	LabelTask  = "obp.io/task"
)

// Pod annotations.
const (
	AnnWorktree  = "obp.io/worktree"
	AnnMode      = "obp.io/mode"
	AnnSessionID = "obp.io/session-id"
)

// AnnSession, on a Namespace, names the tmux session its agents open in when it
// can't be the namespace's own name, as for local/obs.
const AnnSession = "obp.io/session"

// SystemSession is where obp-kube runs its services. `obp-kube down` closes it,
// so no agent opens in it.
const SystemSession = "obp-system"

// EnvPodUID is set in every agent pane so hooks can name their pod (§5).
const EnvPodUID = "OBP_POD_UID"

// Pod conditions the node sets from the agent's screen.
const (
	CondAwaitingApproval corev1.PodConditionType = "obp.io/AwaitingApproval"
	CondAwaitingInput    corev1.PodConditionType = "obp.io/AwaitingInput"
	CondIdle             corev1.PodConditionType = "obp.io/Idle"
)

// Toleration lets a pod onto the obp node.
func Toleration() corev1.Toleration {
	return corev1.Toleration{Key: TaintKey, Operator: corev1.TolerationOpEqual, Value: TaintValue, Effect: corev1.TaintEffectNoSchedule}
}
