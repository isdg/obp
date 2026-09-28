package v1alpha1

import metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

// ApprovalKind is what is being decided.
// +kubebuilder:validation:Enum=permission;plan;land;budget
type ApprovalKind string

const (
	ApprovalPermission ApprovalKind = "permission"
	ApprovalPlan       ApprovalKind = "plan"
	ApprovalLand       ApprovalKind = "land"
	ApprovalBudget     ApprovalKind = "budget"
)

// +kubebuilder:validation:Enum=pending;approved;denied
type Decision string

const (
	DecisionPending  Decision = "pending"
	DecisionApproved Decision = "approved"
	DecisionDenied   Decision = "denied"
)

// ApprovalSpec rules hold for every writer; who may decide is left to admission policy.
// +kubebuilder:validation:XValidation:rule="self.kind == oldSelf.kind && self.subject == oldSelf.subject",message="kind and subject are immutable"
// +kubebuilder:validation:XValidation:rule="oldSelf.decision == 'pending' || self.decision == oldSelf.decision",message="a decision is final"
// +kubebuilder:validation:XValidation:rule="self.decision != 'approved' || !has(self.options) || size(self.options) == 0 || has(self.choice)",message="approving a menu needs a choice"
type ApprovalSpec struct {
	Kind     ApprovalKind `json:"kind"`
	Question string       `json:"question"`
	// Options are the menu options as the agent shows them, in order.
	// +optional
	Options []string `json:"options,omitempty"`
	Subject Subject  `json:"subject"`
	// +kubebuilder:default=pending
	// +optional
	Decision Decision `json:"decision,omitempty"`
	// Choice is the 1-based menu option to select when approved.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=9
	// +optional
	Choice *int32 `json:"choice,omitempty"`
}

type Subject struct {
	Pod string `json:"pod"`
	// Chain lists the service accounts of the subject and its ancestors; none of them may decide.
	// +optional
	Chain []string `json:"chain,omitempty"`
}

type ApprovalStatus struct {
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// Approval is a decision an agent is blocked on.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=ap,categories=orchbus
// +kubebuilder:printcolumn:name=Kind,type=string,JSONPath=`.spec.kind`
// +kubebuilder:printcolumn:name=Subject,type=string,JSONPath=`.spec.subject.pod`
// +kubebuilder:printcolumn:name=Question,type=string,JSONPath=`.spec.question`
// +kubebuilder:printcolumn:name=Decision,type=string,JSONPath=`.spec.decision`
// +kubebuilder:printcolumn:name=Age,type=date,JSONPath=`.metadata.creationTimestamp`
type Approval struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              ApprovalSpec   `json:"spec"`
	Status            ApprovalStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
type ApprovalList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Approval `json:"items"`
}

func init() { SchemeBuilder.Register(&Approval{}, &ApprovalList{}) }
