package node

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/isdg/orchbus-node/internal/helper"
	"github.com/virtual-kubelet/virtual-kubelet/errdefs"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// fakeTmux plays `orchbus node`: panes keyed by uid, spawn idempotent like the real helper.
type fakeTmux struct {
	mu     sync.Mutex
	panes  map[string]helper.SpawnRequest
	states map[string]helper.AgentState
	screen map[string]string
	calls  []string
	spawns int
	next   int
}

func newFakeTmux() *fakeTmux {
	return &fakeTmux{panes: map[string]helper.SpawnRequest{}, states: map[string]helper.AgentState{}, screen: map[string]string{}}
}

func (f *fakeTmux) Call(_ context.Context, verb string, req, resp any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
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

func newTestProvider(f *fakeTmux) (*provider, *[]*corev1.Pod) {
	p := newProvider(f, "127.0.0.1")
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
	if fmt.Sprint(r.Argv) != "[claude --model opus]" || r.Cwd != "/wt/u1" || r.Session != "platform" || r.Name != "worker-u1" {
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
