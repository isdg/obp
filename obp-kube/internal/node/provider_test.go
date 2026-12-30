package node

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/isdg/obp/obp-kube/internal/contract"
	"github.com/isdg/obp/obp-kube/internal/helper"
	"github.com/virtual-kubelet/virtual-kubelet/errdefs"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
)

// fakeTmux plays `obp node`: panes keyed by uid, spawn idempotent like the real helper.
type fakeTmux struct {
	mu     sync.Mutex
	panes  map[string]helper.SpawnRequest
	states map[string]helper.AgentState
	screen map[string]string
	calls  []string
	spawns int
	next   int
	// failing is how many of the next calls to a verb fail.
	failing map[string]int
	// listed runs once, between a listing of the panes and its reply.
	listed func()
}

func newFakeTmux() *fakeTmux {
	return &fakeTmux{panes: map[string]helper.SpawnRequest{}, states: map[string]helper.AgentState{}, screen: map[string]string{}}
}

func (f *fakeTmux) Call(_ context.Context, verb string, req, resp any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failing[verb] > 0 {
		f.failing[verb]--
		return fmt.Errorf("%s: tmux is busy", verb)
	}
	raw, _ := json.Marshal(req)
	reply := func(v any) error {
		if resp == nil {
			return nil
		}
		b, _ := json.Marshal(v)
		return json.Unmarshal(b, resp)
	}
	switch verb {
	case "spawn":
		var r helper.SpawnRequest
		_ = json.Unmarshal(raw, &r)
		if _, ok := f.panes[r.UID]; !ok {
			f.spawns++
			f.panes[r.UID] = r
		}
		return reply(map[string]string{"pane": "%" + r.UID})
	case "kill":
		var r struct{ UID string }
		_ = json.Unmarshal(raw, &r)
		_, had := f.panes[r.UID]
		delete(f.panes, r.UID)
		return reply(map[string]bool{"killed": had})
	case "state":
		var r struct{ UID string }
		_ = json.Unmarshal(raw, &r)
		st, ok := f.states[r.UID]
		if _, live := f.panes[r.UID]; !ok || !live {
			return fmt.Errorf("no pane for uid %s", r.UID)
		}
		return reply(st)
	case "approve", "cancel", "interrupt", "send", "capture":
		var r struct {
			UID    string
			Choice *int
			Text   string
			Lines  int
		}
		_ = json.Unmarshal(raw, &r)
		if _, live := f.panes[r.UID]; !live {
			return fmt.Errorf("no pane for uid %s", r.UID)
		}
		f.calls = append(f.calls, fmt.Sprintf("%s %s", verb, string(raw)))
		switch verb {
		case "approve":
			return reply(map[string]bool{"sent": strings.Contains(f.screen[r.UID], "❯ 1.")})
		case "capture":
			return reply(map[string]string{"text": f.screen[r.UID]})
		}
		return reply(map[string]bool{"sent": true})
	case "list-panes":
		out := []helper.Pane{}
		for uid := range f.panes {
			out = append(out, helper.Pane{UID: uid, Pane: "%" + uid})
		}
		if then := f.listed; then != nil {
			f.listed = nil
			f.mu.Unlock()
			then()
			f.mu.Lock()
		}
		return reply(out)
	}
	return fmt.Errorf("unexpected verb %s", verb)
}

func (f *fakeTmux) closePane(uid string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.panes, uid)
}

func agentPod(uid string) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: "platform", Name: "worker-" + uid, UID: types.UID(uid),
			Annotations: map[string]string{annWorktree: "/wt/" + uid}},
		Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "agent", Image: "claude",
			Args: []string{"--model", "opus"}, Env: []corev1.EnvVar{{Name: "A", Value: "1"}}}}},
	}
}

func namespace(name string, annotations map[string]string) *corev1.Namespace {
	return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name, Annotations: annotations}}
}

func newTestProvider(f *fakeTmux) (*provider, *[]*corev1.Pod) {
	return newTestProviderOn(f, fake.NewClientset(namespace("platform", nil)))
}

func newTestProviderOn(f *fakeTmux, client kubernetes.Interface) (*provider, *[]*corev1.Pod) {
	p := newProvider(f, client.CoreV1(), "127.0.0.1")
	p.now = func() time.Time { return time.Date(2026, 9, 27, 12, 0, 0, 0, time.UTC) }
	var seen []*corev1.Pod
	p.notify = func(pod *corev1.Pod) { seen = append(seen, pod) }
	return p, &seen
}

func TestSpawnRequestFollowsThePodContract(t *testing.T) {
	r, err := spawnRequest(agentPod("u1"))
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(r.Argv) != "[claude --model opus]" || r.Cwd != "/wt/u1" || r.Name != "worker-u1" {
		t.Errorf("request: %+v", r)
	}
	if r.Env[envPodUID] != "u1" || r.Env["A"] != "1" {
		t.Errorf("env: %v", r.Env)
	}
	withCommand := agentPod("u2")
	withCommand.Spec.Containers[0].Command = []string{"/bin/stub"}
	r, _ = spawnRequest(withCommand)
	if fmt.Sprint(r.Argv) != "[/bin/stub --model opus]" {
		t.Errorf("command overrides the runtime: %v", r.Argv)
	}
}

func TestSpawnRequestRejectsWhatItCannotRun(t *testing.T) {
	two := agentPod("u")
	two.Spec.Containers = append(two.Spec.Containers, corev1.Container{Name: "b"})
	if _, err := spawnRequest(two); err == nil {
		t.Error("two containers must be rejected")
	}
	headless := agentPod("u")
	headless.Annotations[annMode] = "headless"
	if _, err := spawnRequest(headless); err == nil {
		t.Error("headless is not implemented yet")
	}
}

func TestCreateReportsARunningPod(t *testing.T) {
	f := newFakeTmux()
	p, seen := newTestProvider(f)
	if err := p.CreatePod(context.Background(), agentPod("u1")); err != nil {
		t.Fatal(err)
	}
	got, err := p.GetPod(context.Background(), "platform", "worker-u1")
	if err != nil {
		t.Fatal(err)
	}
	cs := got.Status.ContainerStatuses[0]
	if got.Status.Phase != corev1.PodRunning || !cs.Ready || cs.State.Running == nil || cs.ContainerID != "tmux://%u1" {
		t.Errorf("status: %+v", got.Status)
	}
	if len(*seen) != 1 {
		t.Errorf("notifications: %d", len(*seen))
	}
}

func TestRecreatingAfterANodeRestartReusesThePane(t *testing.T) {
	f := newFakeTmux()
	first, _ := newTestProvider(f)
	_ = first.CreatePod(context.Background(), agentPod("u1"))
	restarted, _ := newTestProvider(f)
	if _, err := restarted.GetPod(context.Background(), "platform", "worker-u1"); !errdefs.IsNotFound(err) {
		t.Fatalf("a fresh provider knows no pods, got %v", err)
	}
	_ = restarted.CreatePod(context.Background(), agentPod("u1"))
	if f.spawns != 1 {
		t.Errorf("the agent was started %d times", f.spawns)
	}
}

// startedPod is agentPod as the API server returns it once its agent has started.
func startedPod(uid string) *corev1.Pod {
	pod := agentPod(uid)
	pod.Status = corev1.PodStatus{
		Phase:      corev1.PodRunning,
		Conditions: []corev1.PodCondition{{Type: condAwaitingApproval, Status: corev1.ConditionTrue, Reason: "Approve", Message: "Proceed?"}},
		ContainerStatuses: []corev1.ContainerStatus{{Name: "agent", Ready: true, ContainerID: "tmux://%" + uid,
			State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}},
	}
	return pod
}

func TestARunningAgentWithoutAPaneIsLostNotRestarted(t *testing.T) {
	f := newFakeTmux()
	p, seen := newTestProvider(f)
	if err := p.CreatePod(context.Background(), startedPod("u1")); err != nil {
		t.Fatal(err)
	}
	if f.spawns != 0 {
		t.Fatalf("the agent was started again")
	}
	last := (*seen)[len(*seen)-1]
	term := last.Status.ContainerStatuses[0].State.Terminated
	if last.Status.Phase != corev1.PodSucceeded || term == nil || term.Reason != "PaneLost" {
		t.Errorf("status: %+v", last.Status)
	}
	if pods, _ := p.GetPods(context.Background()); len(pods) != 0 {
		t.Errorf("a lost pod is still on the node: %v", pods)
	}
}

func TestARunningAgentWhosePaneLivesIsFoundAgain(t *testing.T) {
	f := newFakeTmux()
	first, _ := newTestProvider(f)
	_ = first.CreatePod(context.Background(), agentPod("u1"))
	restarted, seen := newTestProvider(f)
	if err := restarted.CreatePod(context.Background(), startedPod("u1")); err != nil {
		t.Fatal(err)
	}
	last := (*seen)[len(*seen)-1]
	if f.spawns != 1 || last.Status.Phase != corev1.PodRunning || last.Status.ContainerStatuses[0].ContainerID != "tmux://%u1" {
		t.Errorf("spawns %d, status %+v", f.spawns, last.Status)
	}
}

func TestAnEndedAgentNoLongerShowsAState(t *testing.T) {
	f := newFakeTmux()
	p, seen := newTestProvider(f)
	_ = p.CreatePod(context.Background(), agentPod("u1"))
	f.setState("u1", "approve", "Do you want to proceed?")
	_ = p.sync(context.Background())
	f.closePane("u1")
	_ = p.sync(context.Background())
	last := (*seen)[len(*seen)-1]
	for _, c := range []corev1.PodConditionType{condAwaitingApproval, condAwaitingInput, condIdle} {
		got := condition(last, c)
		if got.Status != corev1.ConditionFalse || got.Reason != "Ended" || got.Message != "" {
			t.Errorf("%s: %+v", c, got)
		}
	}
}

func waitingReason(pod *corev1.Pod) string {
	for _, cs := range pod.Status.ContainerStatuses {
		if cs.State.Waiting != nil {
			return cs.State.Waiting.Reason + ": " + cs.State.Waiting.Message
		}
	}
	return ""
}

func TestAFailedSpawnIsTriedAgainAndSaysWhy(t *testing.T) {
	f := newFakeTmux()
	f.failing = map[string]int{"spawn": 2}
	p, seen := newTestProvider(f)
	if err := p.CreatePod(context.Background(), agentPod("u1")); err != nil {
		t.Fatalf("Virtual Kubelet would fail the pod for good: %v", err)
	}
	last := (*seen)[len(*seen)-1]
	if last.Status.Phase != corev1.PodPending || waitingReason(last) != "PaneNotOpen: spawn: tmux is busy" {
		t.Errorf("status: %+v", last.Status)
	}
	p.openWaiting(context.Background())
	if len(*seen) != 1 {
		t.Error("the same reason was published twice")
	}
	p.openWaiting(context.Background())
	last = (*seen)[len(*seen)-1]
	if f.spawns != 1 || last.Status.Phase != corev1.PodRunning || waitingReason(last) != "" {
		t.Errorf("spawns %d, status %+v", f.spawns, last.Status)
	}
	p.openWaiting(context.Background())
	if len(*seen) != 2 {
		t.Error("an open pod was opened again")
	}
}

func TestALiveAgentIsNotWrittenOffWhileItsPaneCannotBeListed(t *testing.T) {
	f := newFakeTmux()
	f.panes["u1"] = helper.SpawnRequest{UID: "u1"}
	f.failing = map[string]int{"list-panes": 1}
	p, seen := newTestProvider(f)
	if err := p.CreatePod(context.Background(), startedPod("u1")); err != nil {
		t.Fatal(err)
	}
	if len(*seen) != 0 {
		t.Errorf("published before its pane was looked up: %+v", (*seen)[0].Status)
	}
	if known, err := p.GetPod(context.Background(), "platform", "worker-u1"); err != nil || known.Status.Phase != corev1.PodRunning {
		t.Errorf("%v %+v", err, known)
	}
	p.openWaiting(context.Background())
	if len(*seen) != 1 || (*seen)[0].Status.Phase != corev1.PodRunning || f.spawns != 0 {
		t.Errorf("spawns %d, seen %+v", f.spawns, *seen)
	}
}

func TestAPodDeletedWhileItWaitsIsNeverOpened(t *testing.T) {
	f := newFakeTmux()
	f.failing = map[string]int{"spawn": 1, "kill": 1}
	p, _ := newTestProvider(f)
	_ = p.CreatePod(context.Background(), agentPod("u1"))
	if err := p.DeletePod(context.Background(), agentPod("u1")); err == nil {
		t.Fatal("a failed kill must be reported")
	}
	p.openWaiting(context.Background())
	if f.spawns != 0 {
		t.Error("a deleted pod got its agent")
	}
	if _, err := p.GetPod(context.Background(), "platform", "worker-u1"); err != nil {
		t.Errorf("forgotten before the kill worked: %v", err)
	}
	if err := p.DeletePod(context.Background(), agentPod("u1")); err != nil {
		t.Fatal(err)
	}
	if pods, _ := p.GetPods(context.Background()); len(pods) != 0 {
		t.Errorf("still known: %v", pods)
	}
}

func TestAPodMadeAgainReplacesItsNamesake(t *testing.T) {
	f := newFakeTmux()
	p, seen := newTestProvider(f)
	_ = p.CreatePod(context.Background(), agentPod("u1"))
	again := agentPod("u2")
	again.Name = "worker-u1"
	for range 2 {
		if err := p.UpdatePod(context.Background(), again); err != nil {
			t.Fatal(err)
		}
	}
	if _, old := f.panes["u1"]; old || f.spawns != 2 || len(f.panes) != 1 {
		t.Errorf("spawns %d, panes %v", f.spawns, f.panes)
	}
	for _, pod := range *seen {
		if pod.Status.Phase != corev1.PodRunning {
			t.Errorf("the new pod was told of the old one's end: %+v", pod.Status)
		}
	}
}

func TestOneStuckPodHoldsNobodyUp(t *testing.T) {
	f := newFakeTmux()
	client := fake.NewClientset(namespace("platform", nil))
	p, _ := newTestProviderOn(f, client)
	stuck := agentPod("u1")
	stuck.Namespace = "missing"
	_ = p.CreatePod(context.Background(), stuck)
	_ = p.CreatePod(context.Background(), agentPod("u2"))
	if _, ok := f.panes["u2"]; !ok || f.spawns != 1 {
		t.Errorf("spawns %d, panes %v", f.spawns, f.panes)
	}
}

func TestWhatCannotWorkIsReturned(t *testing.T) {
	p, _ := newTestProvider(newFakeTmux())
	two := agentPod("u1")
	two.Spec.Containers = append(two.Spec.Containers, corev1.Container{Name: "b"})
	if err := p.CreatePod(context.Background(), two); err == nil {
		t.Error("two containers must be rejected")
	}
	if pods, _ := p.GetPods(context.Background()); len(pods) != 0 {
		t.Errorf("a rejected pod is on the node: %v", pods)
	}
}

func TestANamespaceMapsToItsSession(t *testing.T) {
	for want, ns := range map[string]*corev1.Namespace{
		"platform":  namespace("platform", nil),
		"local/obs": namespace("platform", map[string]string{contract.AnnSession: "local/obs"}),
	} {
		f := newFakeTmux()
		p, _ := newTestProviderOn(f, fake.NewClientset(ns))
		if err := p.CreatePod(context.Background(), agentPod("u1")); err != nil {
			t.Fatal(err)
		}
		if got := f.panes["u1"].Session; got != want {
			t.Errorf("session %q, want %q", got, want)
		}
	}
}

func TestNoAgentOpensAmongTheServices(t *testing.T) {
	for _, ns := range []*corev1.Namespace{
		namespace("obp-system", nil),
		namespace("team", map[string]string{contract.AnnSession: "obp-system"}),
	} {
		f := newFakeTmux()
		client := fake.NewClientset(ns)
		p, seen := newTestProviderOn(f, client)
		pod := agentPod("u1")
		pod.Namespace = ns.Name
		_ = p.CreatePod(context.Background(), pod)
		if why := waitingReason((*seen)[0]); f.spawns != 0 || !strings.Contains(why, "obp.io/session of namespace "+ns.Name) {
			t.Errorf("%s: spawns %d, %q", ns.Name, f.spawns, why)
		}
		moved := namespace(ns.Name, map[string]string{contract.AnnSession: "work"})
		_, _ = client.CoreV1().Namespaces().Update(context.Background(), moved, metav1.UpdateOptions{})
		p.openWaiting(context.Background())
		if got := f.panes["u1"].Session; got != "work" {
			t.Errorf("%s: session %q once it is moved", ns.Name, got)
		}
	}
}

func TestAnAgentWaitsUntilItsNamespaceCanBeRead(t *testing.T) {
	client := fake.NewClientset(namespace("platform", map[string]string{contract.AnnSession: "local/obs"}))
	failures := 3
	client.PrependReactor("get", "namespaces", func(clienttesting.Action) (bool, runtime.Object, error) {
		failures--
		return failures >= 0, nil, errors.New("connection refused")
	})
	f := newFakeTmux()
	p, _ := newTestProviderOn(f, client)
	if err := p.CreatePod(context.Background(), agentPod("u1")); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		p.openWaiting(context.Background())
	}
	if f.spawns != 0 {
		t.Fatalf("opened in session %q before the namespace was read", f.panes["u1"].Session)
	}
	p.openWaiting(context.Background())
	if got := f.panes["u1"].Session; f.spawns != 1 || got != "local/obs" {
		t.Errorf("spawns %d, session %q", f.spawns, got)
	}
}

func TestDeleteKillsThePaneAndReportsATerminalStatus(t *testing.T) {
	f := newFakeTmux()
	p, seen := newTestProvider(f)
	_ = p.CreatePod(context.Background(), agentPod("u1"))
	for range 2 {
		if err := p.DeletePod(context.Background(), agentPod("u1")); err != nil {
			t.Fatal(err)
		}
	}
	last := (*seen)[len(*seen)-1]
	term := last.Status.ContainerStatuses[0].State.Terminated
	if last.Status.Phase != corev1.PodSucceeded || term == nil || term.Reason != "Killed" {
		t.Errorf("final status: %+v", last.Status)
	}
	if len(f.panes) != 0 {
		t.Error("pane still open")
	}
	if len(last.Status.ContainerStatuses) != 1 {
		t.Errorf("a repeated delete must still report every container terminated: %+v", last.Status)
	}
}

func TestAPaneThatClosesTerminatesItsPod(t *testing.T) {
	f := newFakeTmux()
	p, seen := newTestProvider(f)
	_ = p.CreatePod(context.Background(), agentPod("u1"))
	_ = p.CreatePod(context.Background(), agentPod("u2"))
	f.closePane("u1")
	if err := p.sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	last := (*seen)[len(*seen)-1]
	if last.Name != "worker-u1" || last.Status.ContainerStatuses[0].State.Terminated.Reason != "PaneClosed" {
		t.Errorf("last notification: %s %+v", last.Name, last.Status)
	}
	if pods, _ := p.GetPods(context.Background()); len(pods) != 1 || pods[0].Name != "worker-u2" {
		t.Errorf("remaining pods: %v", pods)
	}
}

func (f *fakeTmux) setState(uid, state, question string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.states[uid] = helper.AgentState{Pane: "%" + uid, State: state, Question: question}
}

func condition(pod *corev1.Pod, t corev1.PodConditionType) corev1.PodCondition {
	for _, c := range pod.Status.Conditions {
		if c.Type == t {
			return c
		}
	}
	return corev1.PodCondition{}
}

func TestAnAgentStartedDuringASyncIsNotTakenForAClosedOne(t *testing.T) {
	f := newFakeTmux()
	p, seen := newTestProvider(f)
	f.listed = func() { _ = p.CreatePod(context.Background(), agentPod("u1")) }
	if err := p.sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	if last := (*seen)[len(*seen)-1]; last.Status.Phase != corev1.PodRunning {
		t.Errorf("a live agent was written off: %+v", last.Status)
	}
}

func TestNobodyEndsWhileTmuxDoesNotAnswer(t *testing.T) {
	f := newFakeTmux()
	p, seen := newTestProvider(f)
	_ = p.CreatePod(context.Background(), agentPod("u1"))
	f.failing = map[string]int{"list-panes": 1}
	if err := p.sync(context.Background()); err == nil || len(*seen) != 1 {
		t.Errorf("err %v, seen %d", err, len(*seen))
	}
}

func TestAnApprovalMenuSurfacesAsAConditionWithTheQuestion(t *testing.T) {
	f := newFakeTmux()
	p, seen := newTestProvider(f)
	_ = p.CreatePod(context.Background(), agentPod("u1"))
	f.setState("u1", "approve", "Do you want to proceed?")
	_ = p.sync(context.Background())

	last := (*seen)[len(*seen)-1]
	c := condition(last, condAwaitingApproval)
	if c.Status != corev1.ConditionTrue || c.Reason != "Approve" || c.Message != "Do you want to proceed?" {
		t.Errorf("AwaitingApproval: %+v", c)
	}
	if condition(last, condIdle).Status != corev1.ConditionFalse || condition(last, corev1.PodReady).Status != corev1.ConditionTrue {
		t.Errorf("other conditions: %+v", last.Status.Conditions)
	}
}

func TestAnUnchangedStateIsNotRepublished(t *testing.T) {
	f := newFakeTmux()
	p, seen := newTestProvider(f)
	_ = p.CreatePod(context.Background(), agentPod("u1"))
	f.setState("u1", "running", "")
	_ = p.sync(context.Background())
	n := len(*seen)
	_ = p.sync(context.Background())
	if len(*seen) != n {
		t.Errorf("republished an unchanged state: %d -> %d", n, len(*seen))
	}
	f.setState("u1", "idle", "")
	_ = p.sync(context.Background())
	if len(*seen) != n+1 || condition((*seen)[n], condIdle).Status != corev1.ConditionTrue {
		t.Errorf("the change to idle was not published")
	}
}

func TestAStateReadFailureKeepsThePodAsItWas(t *testing.T) {
	f := newFakeTmux()
	p, seen := newTestProvider(f)
	_ = p.CreatePod(context.Background(), agentPod("u1"))
	n := len(*seen)
	_ = p.sync(context.Background())
	if len(*seen) != n {
		t.Error("a pod whose state could not be read was republished")
	}
}
