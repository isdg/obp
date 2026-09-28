package node

import (
	"strings"

	"github.com/isdg/orchbus-node/internal/helper"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Pod conditions carrying the agent's state (contract v0 §2).
const (
	condAwaitingApproval corev1.PodConditionType = "orchbus.io/AwaitingApproval"
	condAwaitingInput    corev1.PodConditionType = "orchbus.io/AwaitingInput"
	condIdle             corev1.PodConditionType = "orchbus.io/Idle"
)

// withAgentState returns conds with the orchbus conditions set for st. Other conditions are
// kept as they are, and a condition's transition time moves only when its status flips.
func withAgentState(conds []corev1.PodCondition, st helper.AgentState, now metav1.Time) []corev1.PodCondition {
	reason := reasonOf(st.State)
	want := []corev1.PodCondition{
		{Type: condAwaitingApproval, Status: boolStatus(st.State == "approve"), Reason: reason, Message: messageIf(st.State == "approve", st.Question)},
		{Type: condAwaitingInput, Status: boolStatus(st.State == "input"), Reason: reason, Message: messageIf(st.State == "input", st.Question)},
		{Type: condIdle, Status: boolStatus(st.State == "idle"), Reason: reason},
	}
	out := make([]corev1.PodCondition, 0, len(conds)+len(want))
	prev := map[corev1.PodConditionType]corev1.PodCondition{}
	for _, c := range conds {
		if strings.HasPrefix(string(c.Type), "orchbus.io/") {
			prev[c.Type] = c
		} else {
			out = append(out, c)
		}
	}
	for _, c := range want {
		c.LastTransitionTime = now
		if old, ok := prev[c.Type]; ok && old.Status == c.Status {
			c.LastTransitionTime = old.LastTransitionTime
		}
		out = append(out, c)
	}
	return out
}

// sameAgentState reports whether conds already say what withAgentState would.
func sameAgentState(conds []corev1.PodCondition, st helper.AgentState) bool {
	next := withAgentState(conds, st, metav1.Time{})
	have := map[corev1.PodConditionType]corev1.PodCondition{}
	for _, c := range conds {
		have[c.Type] = c
	}
	for _, c := range next {
		old, ok := have[c.Type]
		if !ok || old.Status != c.Status || old.Reason != c.Reason || old.Message != c.Message {
			return false
		}
	}
	return true
}

func reasonOf(state string) string {
	if state == "" {
		return "Unknown"
	}
	return strings.ToUpper(state[:1]) + state[1:]
}

func boolStatus(b bool) corev1.ConditionStatus {
	if b {
		return corev1.ConditionTrue
	}
	return corev1.ConditionFalse
}

func messageIf(b bool, m string) string {
	if b {
		return m
	}
	return ""
}
