// Package contract is the agent pod contract (orchbus docs/contract.md §2): the labels,
// annotations and conditions the operator writes and the node reads.
package contract

import corev1 "k8s.io/api/core/v1"

// Node selection.
const (
	NodeTypeLabel = "type"
	NodeTypeValue = "orchbus-tmux"
	TaintKey      = "virtual-kubelet.io/provider"
	TaintValue    = "orchbus"
)

// Pod labels.
const (
	LabelAgent = "orchbus.io/agent"
	LabelTask  = "orchbus.io/task"
)

// Pod annotations.
const (
	AnnWorktree  = "orchbus.io/worktree"
	AnnMode      = "orchbus.io/mode"
	AnnSessionID = "orchbus.io/session-id"
)

// EnvPodUID is set in every agent pane so hooks can name their pod (§5).
const EnvPodUID = "ORCHBUS_POD_UID"

// Pod conditions the node sets from the agent's screen.
const (
	CondAwaitingApproval corev1.PodConditionType = "orchbus.io/AwaitingApproval"
	CondAwaitingInput    corev1.PodConditionType = "orchbus.io/AwaitingInput"
	CondIdle             corev1.PodConditionType = "orchbus.io/Idle"
)

// Toleration lets a pod onto the orchbus node.
func Toleration() corev1.Toleration {
	return corev1.Toleration{Key: TaintKey, Operator: corev1.TolerationOpEqual, Value: TaintValue, Effect: corev1.TaintEffectNoSchedule}
}
