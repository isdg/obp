package v1alpha1_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	v1 "github.com/isdg/o5srm/api/v1alpha1"
	apiextv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
)

// c talks to a real kube-apiserver with the generated CRDs installed; nil when envtest is unavailable.
var c client.Client

func TestMain(m *testing.M) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		fmt.Println("skipping API tests: KUBEBUILDER_ASSETS unset (run make test)")
		os.Exit(m.Run())
	}
	env := &envtest.Environment{CRDDirectoryPaths: []string{filepath.Join("..", "..", "config", "crd", "bases")}, ErrorIfCRDPathMissing: true}
	cfg, err := env.Start()
	if err != nil {
		panic(err)
	}
	scheme := runtime.NewScheme()
	_ = v1.AddToScheme(scheme)
	_ = apiextv1.AddToScheme(scheme)
	if c, err = client.New(cfg, client.Options{Scheme: scheme}); err != nil {
		panic(err)
	}
	code := m.Run()
	_ = env.Stop()
	os.Exit(code)
}

func need(t *testing.T) context.Context {
	t.Helper()
	if c == nil {
		t.Skip("no API server")
	}
	return context.Background()
}

func meta(name string) metav1.ObjectMeta { return metav1.ObjectMeta{Name: name, Namespace: "default"} }

func mustReject(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("want rejection containing %q, got %v", want, err)
	}
}

func TestDefaultsAreAppliedByTheServer(t *testing.T) {
	ctx := need(t)
	task := &v1.Task{ObjectMeta: meta("defaults"), Spec: v1.TaskSpec{Prompt: "p", Role: "implementer"}}
	role := &v1.AgentRole{ObjectMeta: meta("defaults")}
	ap := &v1.Approval{ObjectMeta: meta("defaults"), Spec: v1.ApprovalSpec{Kind: v1.ApprovalPlan, Question: "q", Subject: v1.Subject{Pod: "p"}}}
	for _, o := range []client.Object{task, role, ap} {
		if err := c.Create(ctx, o); err != nil {
			t.Fatal(err)
		}
	}
	if task.Spec.Target != v1.TargetReady || role.Spec.Runtime != "claude" || role.Spec.Authority != v1.AuthorityWorker || ap.Spec.Decision != v1.DecisionPending {
		t.Errorf("defaults: target=%q runtime=%q authority=%q decision=%q", task.Spec.Target, role.Spec.Runtime, role.Spec.Authority, ap.Spec.Decision)
	}
}

func TestEnumsAreEnforced(t *testing.T) {
	ctx := need(t)
	mustReject(t, c.Create(ctx, &v1.Task{ObjectMeta: meta("bad-target"), Spec: v1.TaskSpec{Prompt: "p", Role: "r", Target: "tomorrow"}}), "Unsupported value")
	mustReject(t, c.Create(ctx, &v1.AgentRole{ObjectMeta: meta("bad-authority"), Spec: v1.AgentRoleSpec{Authority: "ceo"}}), "Unsupported value")
}

func pending(name string, options ...string) *v1.Approval {
	return &v1.Approval{ObjectMeta: meta(name), Spec: v1.ApprovalSpec{
		Kind: v1.ApprovalPermission, Question: "Allow Bash(rm -rf build)?", Options: options,
		Subject: v1.Subject{Pod: "worker-a", Chain: []string{"system:serviceaccount:default:worker-a"}},
	}}
}

func TestApprovalRulesHoldForEveryWriter(t *testing.T) {
	ctx := need(t)
	ap := pending("rules", "1. Yes", "2. No")
	if err := c.Create(ctx, ap); err != nil {
		t.Fatal(err)
	}
	noChoice := ap.DeepCopy()
	noChoice.Spec.Decision = v1.DecisionApproved
	mustReject(t, c.Update(ctx, noChoice), "approving a menu needs a choice")

	outOfRange := noChoice.DeepCopy()
	outOfRange.Spec.Choice = ptr.To[int32](12)
	mustReject(t, c.Update(ctx, outOfRange), "should be less than or equal to 9")

	rewritten := ap.DeepCopy()
	rewritten.Spec.Subject.Chain = nil
	mustReject(t, c.Update(ctx, rewritten), "kind and subject are immutable")

	approved := noChoice.DeepCopy()
	approved.Spec.Choice = ptr.To[int32](1)
	if err := c.Update(ctx, approved); err != nil {
		t.Fatalf("a valid approval: %v", err)
	}
	flipped := approved.DeepCopy()
	flipped.Spec.Decision = v1.DecisionDenied
	mustReject(t, c.Update(ctx, flipped), "a decision is final")
}

func TestAnApprovalWithoutAMenuNeedsNoChoice(t *testing.T) {
	ctx := need(t)
	ap := pending("no-menu")
	ap.Spec.Kind = v1.ApprovalLand
	if err := c.Create(ctx, ap); err != nil {
		t.Fatal(err)
	}
	ap.Spec.Decision = v1.DecisionApproved
	if err := c.Update(ctx, ap); err != nil {
		t.Fatalf("approving with no options: %v", err)
	}
}

func TestTaskStatusIsASubresource(t *testing.T) {
	ctx := need(t)
	task := &v1.Task{ObjectMeta: meta("status"), Spec: v1.TaskSpec{Prompt: "p", Role: "r"}}
	if err := c.Create(ctx, task); err != nil {
		t.Fatal(err)
	}
	task.Status = v1.TaskStatus{Phase: v1.PhaseImplementing, Iteration: 2, Cost: &v1.Cost{USD: resource.MustParse("0.42"), InputTokens: 1000}}
	task.Spec.Prompt = "changed through status"
	if err := c.Status().Update(ctx, task); err != nil {
		t.Fatal(err)
	}
	var got v1.Task
	if err := c.Get(ctx, client.ObjectKeyFromObject(task), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != v1.PhaseImplementing || got.Status.Cost.USD.String() != "420m" || got.Spec.Prompt != "p" {
		t.Errorf("phase=%q usd=%s prompt=%q", got.Status.Phase, got.Status.Cost.USD.String(), got.Spec.Prompt)
	}
	got.Status.Phase = "Sleeping"
	mustReject(t, c.Status().Update(ctx, &got), "Unsupported value")
}

func TestEveryKindIsListableTheOrchbusWay(t *testing.T) {
	ctx := need(t)
	want := map[string]string{"Task": "tk", "AgentRole": "ar", "Workspace": "ws", "Approval": "ap"}
	var crds apiextv1.CustomResourceDefinitionList
	if err := c.List(ctx, &crds); err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, crd := range crds.Items {
		short, ok := want[crd.Spec.Names.Kind]
		if !ok || crd.Spec.Group != "orchbus.io" {
			continue
		}
		seen++
		if len(crd.Spec.Names.ShortNames) != 1 || crd.Spec.Names.ShortNames[0] != short || len(crd.Spec.Names.Categories) != 1 || crd.Spec.Names.Categories[0] != "orchbus" {
			t.Errorf("%s names: %+v", crd.Spec.Names.Kind, crd.Spec.Names)
		}
		cols := crd.Spec.Versions[0].AdditionalPrinterColumns
		if len(cols) == 0 || cols[len(cols)-1].Name != "Age" {
			t.Errorf("%s columns: %+v", crd.Spec.Names.Kind, cols)
		}
	}
	if seen != len(want) {
		t.Errorf("found %d of %d orchbus kinds", seen, len(want))
	}
}
