package v1alpha1

import metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

// Authority is what an agent in a role may decide.
// +kubebuilder:validation:Enum=worker;manager
type Authority string

const (
	AuthorityWorker  Authority = "worker"
	AuthorityManager Authority = "manager"
)

type AgentRoleSpec struct {
	// Runtime is the agent CLI the node launches.
	// +kubebuilder:default=claude
	// +optional
	Runtime string `json:"runtime,omitempty"`
	// +optional
	Model string `json:"model,omitempty"`
	// Prompt is appended to the agent's system prompt.
	// +optional
	Prompt string `json:"prompt,omitempty"`
	// +optional
	PermissionMode string `json:"permissionMode,omitempty"`
	// +optional
	Tools Tools `json:"tools,omitempty"`
	// +optional
	Skills []string `json:"skills,omitempty"`
	// +kubebuilder:default=worker
	// +optional
	Authority Authority `json:"authority,omitempty"`
}

type Tools struct {
	// +optional
	Allow []string `json:"allow,omitempty"`
	// +optional
	Deny []string `json:"deny,omitempty"`
}

// AgentRole is a job description: how an agent is launched and the authority it acts with.
// +kubebuilder:object:root=true
// +kubebuilder:resource:shortName=ar,categories=orchbus
// +kubebuilder:printcolumn:name=Runtime,type=string,JSONPath=`.spec.runtime`
// +kubebuilder:printcolumn:name=Model,type=string,JSONPath=`.spec.model`
// +kubebuilder:printcolumn:name=Authority,type=string,JSONPath=`.spec.authority`
// +kubebuilder:printcolumn:name=Age,type=date,JSONPath=`.metadata.creationTimestamp`
type AgentRole struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              AgentRoleSpec `json:"spec"`
}

// +kubebuilder:object:root=true
type AgentRoleList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []AgentRole `json:"items"`
}

func init() { SchemeBuilder.Register(&AgentRole{}, &AgentRoleList{}) }
