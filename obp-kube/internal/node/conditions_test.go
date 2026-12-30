package node

import (
	"testing"
	"time"

	"github.com/isdg/obp/obp-kube/internal/helper"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func find(conds []corev1.PodCondition, t corev1.PodConditionType) corev1.PodCondition {
	for _, c := range conds {
		if c.Type == t {
			return c
		}
	}
	return corev1.PodCondition{}
}

func TestEveryStateSetsTheThreeConditions(t *testing.T) {
	now := metav1.NewTime(time.Unix(100, 0))
	for state, want := range map[string][3]corev1.ConditionStatus{
		"approve": {corev1.ConditionTrue, corev1.ConditionFalse, corev1.ConditionFalse},
		"input":   {corev1.ConditionFalse, corev1.ConditionTrue, corev1.ConditionFalse},
		"idle":    {corev1.ConditionFalse, corev1.ConditionFalse, corev1.ConditionTrue},
		"running": {corev1.ConditionFalse, corev1.ConditionFalse, corev1.ConditionFalse},
	} {
		c := withAgentState(nil, helper.AgentState{State: state, Question: "q?"}, now)
		got := [3]corev1.ConditionStatus{find(c, condAwaitingApproval).Status, find(c, condAwaitingInput).Status, find(c, condIdle).Status}
		if got != want {
			t.Errorf("%s: got %v want %v", state, got, want)
		}
		if find(c, condIdle).Reason != reasonOf(state) {
			t.Errorf("%s: reason %q", state, find(c, condIdle).Reason)
		}
	}
	if reasonOf("") != "Unknown" {
		t.Error("an empty state reads as Unknown")
	}
}

func TestTheQuestionIsOnlyOnTheTrueCondition(t *testing.T) {
	c := withAgentState(nil, helper.AgentState{State: "approve", Question: "Proceed?"}, metav1.Now())
	if find(c, condAwaitingApproval).Message != "Proceed?" || find(c, condAwaitingInput).Message != "" {
		t.Errorf("messages: %+v", c)
	}
}

func TestTransitionTimeMovesOnlyWhenStatusFlips(t *testing.T) {
	t1, t2 := metav1.NewTime(time.Unix(100, 0)), metav1.NewTime(time.Unix(200, 0))
	running := withAgentState(nil, helper.AgentState{State: "running"}, t1)
	idle := withAgentState(running, helper.AgentState{State: "idle"}, t2)
	if !find(idle, condIdle).LastTransitionTime.Time.Equal(t2.Time) {
		t.Error("Idle flipped to True, so its time must move")
	}
	if !find(idle, condAwaitingApproval).LastTransitionTime.Time.Equal(t1.Time) {
		t.Error("AwaitingApproval stayed False, so its time must not move")
	}
}

func TestOtherConditionsAreKept(t *testing.T) {
	base := []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
	c := withAgentState(base, helper.AgentState{State: "idle"}, metav1.Now())
	if len(c) != 4 || find(c, corev1.PodReady).Status != corev1.ConditionTrue {
		t.Errorf("conditions: %+v", c)
	}
	if !sameAgentState(c, helper.AgentState{State: "idle"}) || sameAgentState(c, helper.AgentState{State: "running"}) {
		t.Error("sameAgentState")
	}
}
