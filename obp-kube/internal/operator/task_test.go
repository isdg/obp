package operator

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	v1 "github.com/isdg/obp/obp-kube/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
)

func task(name string) *v1.Task {
	return &v1.Task{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"}, Spec: v1.TaskSpec{Prompt: "fix the flaky test", Role: "implementer"}}
}

func TestNextStatus(t *testing.T) {
	fresh := task("t")
	fresh.Status.Iteration = 3
	s, changed := nextStatus(fresh)
	if !changed || s.Phase != v1.PhasePending || s.Iteration != 3 {
		t.Errorf("a new task: %+v changed=%v", s, changed)
	}
	started := task("t")
	started.Status.Phase = v1.PhaseImplementing
	if _, changed := nextStatus(started); changed {
		t.Error("a task with a phase must be left alone")
	}
}

// c is a client of a real API server whose manager runs the TaskReconciler; nil without envtest.
var c client.Client

func TestMain(m *testing.M) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		fmt.Println("skipping operator tests against an API server: KUBEBUILDER_ASSETS unset (run make test)")
		os.Exit(m.Run())
	}
	env := &envtest.Environment{CRDDirectoryPaths: []string{filepath.Join("..", "..", "config", "crd", "bases")}, ErrorIfCRDPathMissing: true}
	cfg, err := env.Start()
	if err != nil {
		panic(err)
	}
	scheme := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(scheme)
	_ = v1.AddToScheme(scheme)
	mgr, err := ctrl.NewManager(cfg, ctrl.Options{Scheme: scheme, Metrics: metricsserver.Options{BindAddress: "0"}})
	if err != nil {
		panic(err)
	}
	if err := (&TaskReconciler{Client: mgr.GetClient()}).SetupWithManager(mgr); err != nil {
		panic(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { _ = mgr.Start(ctx) }()
	c = mgr.GetClient()
	code := m.Run()
	cancel()
	_ = env.Stop()
	os.Exit(code)
}

func eventually(t *testing.T, cond func() bool) bool {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if cond() {
			return true
		}
	}
	return false
}

func TestTheOperatorMarksANewTaskPending(t *testing.T) {
	if c == nil {
		t.Skip("no API server")
	}
	ctx := context.Background()
	if err := c.Create(ctx, task("fresh")); err != nil {
		t.Fatal(err)
	}
	var got v1.Task
	ok := eventually(t, func() bool {
		return c.Get(ctx, client.ObjectKey{Namespace: "default", Name: "fresh"}, &got) == nil && got.Status.Phase == v1.PhasePending
	})
	if !ok {
		t.Fatalf("phase is %q, want Pending", got.Status.Phase)
	}
	owner := ""
	for _, f := range got.ManagedFields {
		if f.Subresource == "status" {
			owner = f.Manager
		}
	}
	if owner != string(FieldOwner) {
		t.Errorf("status written by %q, want %q", owner, FieldOwner)
	}
}

func TestTheOperatorLeavesAStartedTaskAlone(t *testing.T) {
	if c == nil {
		t.Skip("no API server")
	}
	ctx := context.Background()
	tk := task("started")
	if err := c.Create(ctx, tk); err != nil {
		t.Fatal(err)
	}
	var got v1.Task
	eventually(t, func() bool {
		return c.Get(ctx, client.ObjectKeyFromObject(tk), &got) == nil && got.Status.Phase == v1.PhasePending
	})
	got.Status.Phase = v1.PhaseImplementing
	if err := c.Status().Update(ctx, &got); err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	if err := c.Get(ctx, client.ObjectKeyFromObject(tk), &got); err != nil || got.Status.Phase != v1.PhaseImplementing {
		t.Errorf("phase became %q, want Implementing kept", got.Status.Phase)
	}
}

func withNamespace(t *testing.T, name string) string {
	t.Helper()
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}
	if err := c.Create(context.Background(), ns); err != nil {
		t.Fatal(err)
	}
	return name
}

func TestATaskGetsItsAgentPod(t *testing.T) {
	if c == nil {
		t.Skip("no API server")
	}
	ctx := context.Background()
	ns := withNamespace(t, "schedule")
	for _, o := range []client.Object{
		&v1.AgentRole{ObjectMeta: metav1.ObjectMeta{Name: "implementer", Namespace: ns}, Spec: v1.AgentRoleSpec{Model: "opus"}},
		&v1.Workspace{ObjectMeta: metav1.ObjectMeta{Name: "webapp", Namespace: ns}, Spec: v1.WorkspaceSpec{Repo: "/repo"}},
		&v1.Task{ObjectMeta: metav1.ObjectMeta{Name: "fix-flaky", Namespace: ns}, Spec: v1.TaskSpec{Prompt: "p", Role: "implementer", Workspace: "webapp"}},
	} {
		if err := c.Create(ctx, o); err != nil {
			t.Fatal(err)
		}
	}
	var pod corev1.Pod
	var task v1.Task
	ok := eventually(t, func() bool {
		return c.Get(ctx, client.ObjectKey{Namespace: ns, Name: "fix-flaky-agent"}, &pod) == nil &&
			c.Get(ctx, client.ObjectKey{Namespace: ns, Name: "fix-flaky"}, &task) == nil && task.Status.Phase == v1.PhaseImplementing
	})
	if !ok {
		t.Fatalf("no agent pod or phase %q", task.Status.Phase)
	}
	if !metav1.IsControlledBy(&pod, &task) || pod.Annotations["obp.io/worktree"] != "/repo" || pod.Spec.Containers[0].Args[0] != "p" {
		t.Errorf("pod: owners=%v annotations=%v args=%v", pod.OwnerReferences, pod.Annotations, pod.Spec.Containers[0].Args)
	}
	if cond := meta.FindStatusCondition(task.Status.Conditions, CondScheduled); cond == nil || cond.Status != metav1.ConditionTrue {
		t.Errorf("Scheduled: %+v", cond)
	}
}

// The API server of these tests collects no garbage, so the pod of a deleted
// Task stays until the test removes it, as one does whose agent is ending.
func TestATaskMadeAgainWaitsForItsOwnPod(t *testing.T) {
	if c == nil {
		t.Skip("no API server")
	}
	ctx := context.Background()
	ns := withNamespace(t, "again")
	if err := c.Create(ctx, &v1.AgentRole{ObjectMeta: metav1.ObjectMeta{Name: "implementer", Namespace: ns}}); err != nil {
		t.Fatal(err)
	}
	fresh := func() *v1.Task {
		return &v1.Task{ObjectMeta: metav1.ObjectMeta{Name: "same", Namespace: ns}, Spec: v1.TaskSpec{Prompt: "p", Role: "implementer"}}
	}
	first, second := fresh(), fresh()
	key := client.ObjectKeyFromObject(first)
	var pod corev1.Pod
	podOf := func(task *v1.Task) bool {
		return c.Get(ctx, client.ObjectKey{Namespace: ns, Name: "same-agent"}, &pod) == nil && metav1.IsControlledBy(&pod, task)
	}
	if err := c.Create(ctx, first); err != nil {
		t.Fatal(err)
	}
	if !eventually(t, func() bool { return podOf(first) }) {
		t.Fatal("no pod for the first Task")
	}
	if err := c.Delete(ctx, first); err != nil {
		t.Fatal(err)
	}
	if err := c.Create(ctx, second); err != nil {
		t.Fatal(err)
	}
	var got v1.Task
	waits := eventually(t, func() bool {
		cond := meta.FindStatusCondition(got.Status.Conditions, CondScheduled)
		return c.Get(ctx, key, &got) == nil && cond != nil && cond.Reason == "PodNameTaken"
	})
	if !waits || got.Status.Phase != v1.PhasePending {
		t.Fatalf("want Pending with PodNameTaken, got %q %+v", got.Status.Phase, got.Status.Conditions)
	}
	if err := c.Delete(ctx, &pod, client.GracePeriodSeconds(0)); err != nil {
		t.Fatal(err)
	}
	if !eventually(t, func() bool {
		return podOf(second) && c.Get(ctx, key, &got) == nil && got.Status.Phase == v1.PhaseImplementing
	}) {
		t.Fatalf("no pod for the second Task: %q", got.Status.Phase)
	}
}

func TestATaskWaitsForItsRoleAndIsScheduledWhenItAppears(t *testing.T) {
	if c == nil {
		t.Skip("no API server")
	}
	ctx := context.Background()
	ns := withNamespace(t, "waiting")
	task := &v1.Task{ObjectMeta: metav1.ObjectMeta{Name: "later", Namespace: ns}, Spec: v1.TaskSpec{Prompt: "p", Role: "reviewer"}}
	if err := c.Create(ctx, task); err != nil {
		t.Fatal(err)
	}
	key := client.ObjectKeyFromObject(task)
	blocked := eventually(t, func() bool {
		cond := meta.FindStatusCondition(task.Status.Conditions, CondScheduled)
		return c.Get(ctx, key, task) == nil && cond != nil && cond.Reason == "AgentRoleNotFound"
	})
	if !blocked || task.Status.Phase != v1.PhasePending {
		t.Fatalf("want Pending with AgentRoleNotFound, got %q %+v", task.Status.Phase, task.Status.Conditions)
	}
	var pods corev1.PodList
	_ = c.List(ctx, &pods, client.InNamespace(ns))
	if len(pods.Items) != 0 {
		t.Fatalf("a pod was created without its role: %d", len(pods.Items))
	}
	if err := c.Create(ctx, &v1.AgentRole{ObjectMeta: metav1.ObjectMeta{Name: "reviewer", Namespace: ns}}); err != nil {
		t.Fatal(err)
	}
	if !eventually(t, func() bool { return c.Get(ctx, key, task) == nil && task.Status.Phase == v1.PhaseImplementing }) {
		t.Fatalf("creating the role did not schedule the task: %q", task.Status.Phase)
	}
}
