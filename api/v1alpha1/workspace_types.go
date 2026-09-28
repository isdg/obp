package v1alpha1

import metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

type WorkspaceSpec struct {
	// Repo is the absolute path of the main checkout on the node.
	Repo string `json:"repo"`
	// Pool lists pre-provisioned worktrees to bind Tasks to before creating new ones.
	// +optional
	Pool []string `json:"pool,omitempty"`
	// Bootstrap commands run in a fresh worktree before the agent starts.
	// +optional
	Bootstrap []string `json:"bootstrap,omitempty"`
	// Verify is the command whose success is a Task's Verified condition.
	// +optional
	Verify string `json:"verify,omitempty"`
}

// Workspace is a codebase a department works in.
// +kubebuilder:object:root=true
// +kubebuilder:resource:shortName=ws,categories=orchbus
// +kubebuilder:printcolumn:name=Repo,type=string,JSONPath=`.spec.repo`
// +kubebuilder:printcolumn:name=Verify,type=string,JSONPath=`.spec.verify`
// +kubebuilder:printcolumn:name=Age,type=date,JSONPath=`.metadata.creationTimestamp`
type Workspace struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              WorkspaceSpec `json:"spec"`
}

// +kubebuilder:object:root=true
type WorkspaceList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Workspace `json:"items"`
}

func init() { SchemeBuilder.Register(&Workspace{}, &WorkspaceList{}) }
