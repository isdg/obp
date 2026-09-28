package v1alpha1

import (
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Target is the phase a Task is driven to.
// +kubebuilder:validation:Enum=planned;ready;landed
type Target string

const (
	TargetPlanned Target = "planned"
	TargetReady   Target = "ready"
	TargetLanded  Target = "landed"
)

// Phase is where a Task is in its lifecycle.
// +kubebuilder:validation:Enum=Pending;Planned;Implementing;Verifying;Reviewing;Ready;Landing;Landed;Suspended;Failed
type Phase string

const (
	PhasePending      Phase = "Pending"
	PhasePlanned      Phase = "Planned"
	PhaseImplementing Phase = "Implementing"
	PhaseVerifying    Phase = "Verifying"
	PhaseReviewing    Phase = "Reviewing"
	PhaseReady        Phase = "Ready"
	PhaseLanding      Phase = "Landing"
	PhaseLanded       Phase = "Landed"
	PhaseSuspended    Phase = "Suspended"
	PhaseFailed       Phase = "Failed"
)

type TaskSpec struct {
	Prompt string `json:"prompt"`
	// Role names the AgentRole the working agent is started with.
	Role      string `json:"role"`
	Workspace string `json:"workspace,omitempty"`
	// +kubebuilder:default=ready
	// +optional
	Target Target `json:"target,omitempty"`
	// Priority orders Tasks when the namespace is at its agent quota; higher runs first.
	// +optional
	Priority *int32 `json:"priority,omitempty"`
}

type TaskStatus struct {
	// +optional
	Phase Phase `json:"phase,omitempty"`
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	// Iteration is bumped on every revise; forks and rollbacks refer to iterations.
	// +optional
	Iteration int32 `json:"iteration,omitempty"`
	// +optional
	Cost *Cost `json:"cost,omitempty"`
}

type Cost struct {
	USD resource.Quantity `json:"usd"`
	// +optional
	InputTokens int64 `json:"inputTokens,omitempty"`
	// +optional
	OutputTokens int64 `json:"outputTokens,omitempty"`
}

// Task is a unit of work: an agent in an AgentRole works a prompt in a Workspace until Target.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=tk,categories=orchbus
// +kubebuilder:printcolumn:name=Phase,type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name=Role,type=string,JSONPath=`.spec.role`
// +kubebuilder:printcolumn:name=Workspace,type=string,JSONPath=`.spec.workspace`
// +kubebuilder:printcolumn:name=USD,type=string,JSONPath=`.status.cost.usd`,priority=1
// +kubebuilder:printcolumn:name=Age,type=date,JSONPath=`.metadata.creationTimestamp`
type Task struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              TaskSpec   `json:"spec"`
	Status            TaskStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
type TaskList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Task `json:"items"`
}

func init() { SchemeBuilder.Register(&Task{}, &TaskList{}) }
