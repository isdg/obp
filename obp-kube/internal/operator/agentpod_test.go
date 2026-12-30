package operator

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	v1 "github.com/isdg/obp/obp-kube/api/v1alpha1"
	"github.com/isdg/obp/obp-kube/internal/contract"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func fixtures() (*v1.Task, *v1.AgentRole, *v1.Workspace) {
	task := &v1.Task{ObjectMeta: metav1.ObjectMeta{Name: "fix-flaky", Namespace: "platform", UID: "11111111-2222-3333-4444-555555555555"},
		Spec: v1.TaskSpec{Prompt: "Fix the flaky retry test", Role: "implementer", Workspace: "webapp"}}
	role := &v1.AgentRole{Spec: v1.AgentRoleSpec{Runtime: "claude", Model: "opus", PermissionMode: "plan",
		Prompt: "Prefer the smallest diff.", Tools: v1.Tools{Allow: []string{"Read", "Edit"}, Deny: []string{"Bash(git push:*)"}}}}
	ws := &v1.Workspace{Spec: v1.WorkspaceSpec{Repo: "/Users/dev/webapp-main"}}
	return task, role, ws
}

func TestTheAgentPodFollowsTheContract(t *testing.T) {
	task, role, ws := fixtures()
	pod, err := agentPod(task, role, ws)
	if err != nil {
		t.Fatal(err)
	}
	if pod.Name != "fix-flaky-agent" || pod.Namespace != "platform" {
		t.Errorf("name: %s/%s", pod.Namespace, pod.Name)
	}
	if pod.Labels[contract.LabelAgent] != "true" || pod.Labels[contract.LabelTask] != "fix-flaky" {
		t.Errorf("labels: %v", pod.Labels)
	}
	if pod.Annotations[contract.AnnWorktree] != ws.Spec.Repo || pod.Annotations[contract.AnnSessionID] != string(task.UID) || pod.Annotations[contract.AnnMode] != "interactive" {
		t.Errorf("annotations: %v", pod.Annotations)
	}
	o := pod.OwnerReferences
	if len(o) != 1 || o[0].UID != task.UID || o[0].Kind != "Task" || !*o[0].Controller {
		t.Errorf("owner: %+v", o)
	}
	s := pod.Spec
	if s.NodeSelector[contract.NodeTypeLabel] != contract.NodeTypeValue || s.Tolerations[0] != contract.Toleration() {
		t.Errorf("placement: %v %v", s.NodeSelector, s.Tolerations)
	}
	if *s.TerminationGracePeriodSeconds != gracePeriod || s.RestartPolicy != corev1.RestartPolicyNever || *s.AutomountServiceAccountToken {
		t.Errorf("lifecycle: %+v", s)
	}
	if c := s.Containers[0]; c.Image != "claude" || len(c.Command) != 0 {
		t.Errorf("container: %+v", c)
	}
}

func TestTheAgentPodOutlastsASilentNode(t *testing.T) {
	task, role, ws := fixtures()
	pod, err := agentPod(task, role, ws)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"node.kubernetes.io/not-ready", "node.kubernetes.io/unreachable"} {
		forever := corev1.Toleration{Key: key, Operator: corev1.TolerationOpExists, Effect: corev1.TaintEffectNoExecute}
		if !slices.Contains(pod.Spec.Tolerations, forever) {
			t.Errorf("%s is not tolerated without a time limit: %+v", key, pod.Spec.Tolerations)
		}
	}
}

func TestAgentArgsPutThePromptFirstAndMapTheRole(t *testing.T) {
	task, role, _ := fixtures()
	args, err := agentArgs(task, role)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"Fix the flaky retry test", "--session-id", string(task.UID),
		"--model", "opus", "--permission-mode", "plan", "--append-system-prompt", "Prefer the smallest diff.",
		"--allowedTools", "Read,Edit", "--disallowedTools", "Bash(git push:*)",
	}
	if !reflect.DeepEqual(args, want) {
		t.Errorf("args:\n got  %q\n want %q", args, want)
	}
	bare, _ := agentArgs(task, &v1.AgentRole{Spec: v1.AgentRoleSpec{Runtime: "claude"}})
	if len(bare) != 3 {
		t.Errorf("a bare role adds no flags: %q", bare)
	}
}

func TestAWorkspacelessTaskHasNoWorktreeAndOtherRuntimesAreRefused(t *testing.T) {
	task, role, _ := fixtures()
	pod, _ := agentPod(task, role, nil)
	if _, ok := pod.Annotations[contract.AnnWorktree]; ok {
		t.Error("no workspace, no worktree annotation")
	}
	role.Spec.Runtime = "codex"
	if _, err := agentPod(task, role, nil); err == nil || !strings.Contains(err.Error(), "codex") {
		t.Errorf("codex: %v", err)
	}
}
