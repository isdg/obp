package operator

import (
	"fmt"
	"strings"

	v1 "github.com/isdg/obp/obp-kube/api/v1alpha1"
	"github.com/isdg/obp/obp-kube/internal/contract"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
)

// gracePeriod is short because Virtual Kubelet removes a deleted pod only after it.
const gracePeriod = 2

// agentPodName is the pod that works task.
func agentPodName(task *v1.Task) string { return task.Name + "-agent" }

// agentPod is the pod that runs task's agent in role, in ws when the Task names a Workspace.
func agentPod(task *v1.Task, role *v1.AgentRole, ws *v1.Workspace) (*corev1.Pod, error) {
	args, err := agentArgs(task, role)
	if err != nil {
		return nil, err
	}
	ann := map[string]string{contract.AnnMode: "interactive", contract.AnnSessionID: string(task.UID)}
	if ws != nil {
		ann[contract.AnnWorktree] = ws.Spec.Repo
	}
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:        agentPodName(task),
			Namespace:   task.Namespace,
			Labels:      map[string]string{contract.LabelAgent: "true", contract.LabelTask: task.Name},
			Annotations: ann,
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: v1.GroupVersion.String(), Kind: "Task", Name: task.Name, UID: task.UID,
				Controller: ptr.To(true), BlockOwnerDeletion: ptr.To(true),
			}},
		},
		Spec: corev1.PodSpec{
			NodeSelector:                  map[string]string{contract.NodeTypeLabel: contract.NodeTypeValue},
			Tolerations:                   tolerations(),
			RestartPolicy:                 corev1.RestartPolicyNever,
			TerminationGracePeriodSeconds: ptr.To[int64](gracePeriod),
			AutomountServiceAccountToken:  ptr.To(false),
			Containers:                    []corev1.Container{{Name: "agent", Image: role.Spec.Runtime, Args: args}},
		},
	}, nil
}

// tolerations let the pod onto the obp node and keep it there while the node is
// silent. By default Kubernetes deletes it after minutes of that if another is
// healthy, as after an up on a second server; the first then kills the agent.
func tolerations() []corev1.Toleration {
	out := []corev1.Toleration{contract.Toleration()}
	for _, taint := range []string{corev1.TaintNodeNotReady, corev1.TaintNodeUnreachable} {
		out = append(out, corev1.Toleration{
			Key: taint, Operator: corev1.TolerationOpExists, Effect: corev1.TaintEffectNoExecute,
		})
	}
	return out
}

// agentArgs is the runtime's argv after its binary: the Task prompt first, since the tool
// lists are variadic and would otherwise swallow it.
func agentArgs(task *v1.Task, role *v1.AgentRole) ([]string, error) {
	if role.Spec.Runtime != "claude" {
		return nil, fmt.Errorf("runtime %q is not supported yet; only claude is", role.Spec.Runtime)
	}
	a := []string{task.Spec.Prompt, "--session-id", string(task.UID)}
	add := func(flag, v string) {
		if v != "" {
			a = append(a, flag, v)
		}
	}
	add("--model", role.Spec.Model)
	add("--permission-mode", role.Spec.PermissionMode)
	add("--append-system-prompt", role.Spec.Prompt)
	add("--allowedTools", strings.Join(role.Spec.Tools.Allow, ","))
	add("--disallowedTools", strings.Join(role.Spec.Tools.Deny, ","))
	return a, nil
}
