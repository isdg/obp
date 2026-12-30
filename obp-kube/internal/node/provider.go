package node

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"github.com/isdg/obp/obp-kube/internal/contract"
	"github.com/isdg/obp/obp-kube/internal/helper"
	dto "github.com/prometheus/client_model/go"
	"github.com/virtual-kubelet/virtual-kubelet/errdefs"
	"github.com/virtual-kubelet/virtual-kubelet/log"
	"github.com/virtual-kubelet/virtual-kubelet/node/api"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	corev1client "k8s.io/client-go/kubernetes/typed/core/v1"
	statsv1alpha1 "k8s.io/kubelet/pkg/apis/stats/v1alpha1"
)

const (
	annWorktree = contract.AnnWorktree
	annMode     = contract.AnnMode
	envPodUID   = contract.EnvPodUID
)

// errNotYet marks node capabilities that land in later changes.
var errNotYet = errors.New("obp-node: not implemented yet")

// provider runs each pod as one tmux pane, through the obp helper.
type provider struct {
	helper      helper.Caller
	core        corev1client.NamespacesGetter
	nodeIP      string
	now         func() time.Time
	followEvery time.Duration
	retryEvery  time.Duration

	mu     sync.Mutex
	pods   map[string]*corev1.Pod
	notify func(*corev1.Pod)
}

func newProvider(h helper.Caller, core corev1client.NamespacesGetter, nodeIP string) *provider {
	return &provider{
		helper: h, core: core, nodeIP: nodeIP, now: time.Now,
		followEvery: time.Second, retryEvery: time.Second,
		pods: map[string]*corev1.Pod{},
	}
}

func key(ns, name string) string { return ns + "/" + name }

// spawnRequest maps a pod onto a pane: command+args when a command is given, otherwise
// the image names the agent runtime and args follow it. CreatePod adds the session.
func spawnRequest(pod *corev1.Pod) (helper.SpawnRequest, error) {
	if len(pod.Spec.Containers) != 1 {
		return helper.SpawnRequest{}, fmt.Errorf("an agent pod has exactly one container, got %d", len(pod.Spec.Containers))
	}
	if m := pod.Annotations[annMode]; m != "" && m != "interactive" {
		return helper.SpawnRequest{}, fmt.Errorf("%s=%s: %w", annMode, m, errNotYet)
	}
	c := pod.Spec.Containers[0]
	argv := append(append([]string{}, c.Command...), c.Args...)
	if len(c.Command) == 0 {
		argv = append([]string{c.Image}, c.Args...)
	}
	env := map[string]string{envPodUID: string(pod.UID)}
	for _, e := range c.Env {
		if e.ValueFrom == nil {
			env[e.Name] = e.Value
		}
	}
	cwd := pod.Annotations[annWorktree]
	if cwd == "" {
		cwd, _ = os.UserHomeDir()
	}
	return helper.SpawnRequest{UID: string(pod.UID), Name: pod.Name, Cwd: cwd, Argv: argv, Env: env}, nil
}

// CreatePod opens pod's pane, or finds it again after a node restart. An agent
// that was running and has no pane is gone: it is reported, never restarted.
func (p *provider) CreatePod(ctx context.Context, pod *corev1.Pod) error {
	req, err := spawnRequest(pod)
	if err != nil {
		return err
	}
	pane, err := p.livePane(ctx, req.UID)
	if err != nil {
		return err
	}
	if pane == "" && pod.Status.Phase == corev1.PodRunning {
		p.publish(p.terminated(pod, "PaneLost"))
		return nil
	}
	if pane == "" {
		if req.Session, err = p.session(ctx, pod.Namespace); err != nil {
			return err
		}
		if pane, err = helper.Spawn(ctx, p.helper, req); err != nil {
			return err
		}
	}
	running := p.running(pod, pane)
	p.mu.Lock()
	p.pods[key(pod.Namespace, pod.Name)] = running
	p.mu.Unlock()
	p.publish(running)
	return nil
}

// livePane is the pane running uid, or "" when there is none.
func (p *provider) livePane(ctx context.Context, uid string) (string, error) {
	var pane string
	err := p.retry(ctx, "listing panes", func() error {
		panes, err := helper.ListPanes(ctx, p.helper)
		for _, pn := range panes {
			if pn.UID == uid {
				pane = pn.Pane
			}
		}
		return err
	})
	return pane, err
}

// session is the tmux session namespace maps to: its annotation, else its name.
func (p *provider) session(ctx context.Context, namespace string) (string, error) {
	name := namespace
	err := p.retry(ctx, "reading namespace "+namespace, func() error {
		ns, err := p.core.Namespaces().Get(ctx, namespace, metav1.GetOptions{})
		if err == nil && ns.Annotations[contract.AnnSession] != "" {
			name = ns.Annotations[contract.AnnSession]
		}
		return err
	})
	return name, err
}

// retry repeats read until it succeeds or ctx ends: Virtual Kubelet fails a pod
// for good on any error from CreatePod, so a hiccup must not reach it. Only a
// missing object is returned: waiting would not bring it back.
func (p *provider) retry(ctx context.Context, what string, read func() error) error {
	return wait.PollUntilContextCancel(ctx, p.retryEvery, true, func(ctx context.Context) (bool, error) {
		err := read()
		if apierrors.IsNotFound(err) {
			return false, err
		}
		if err != nil {
			log.G(ctx).WithError(err).Warnf("%s failed, retrying", what)
		}
		return err == nil, nil
	})
}

func (p *provider) running(pod *corev1.Pod, pane string) *corev1.Pod {
	now := metav1.NewTime(p.now())
	out := pod.DeepCopy()
	c := out.Spec.Containers[0]
	out.Status = corev1.PodStatus{
		Phase:     corev1.PodRunning,
		HostIP:    p.nodeIP,
		PodIP:     p.nodeIP,
		StartTime: &now,
		Conditions: []corev1.PodCondition{
			{Type: corev1.PodScheduled, Status: corev1.ConditionTrue, LastTransitionTime: now},
			{Type: corev1.PodInitialized, Status: corev1.ConditionTrue, LastTransitionTime: now},
			{Type: corev1.ContainersReady, Status: corev1.ConditionTrue, LastTransitionTime: now},
			{Type: corev1.PodReady, Status: corev1.ConditionTrue, LastTransitionTime: now},
		},
		ContainerStatuses: []corev1.ContainerStatus{{
			Name: c.Name, Image: c.Image, ImageID: c.Image, Ready: true, Started: ptr(true),
			ContainerID: "tmux://" + pane,
			State:       corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: now}},
		}},
	}
	return out
}

// terminated marks pod finished. The pane's exit code is not observable, so a pane that
// closed is reported as exit 0 with reason PaneClosed, or PaneLost when it went while no
// node watched; a deleted pod as Killed.
func (p *provider) terminated(pod *corev1.Pod, reason string) *corev1.Pod {
	now := metav1.NewTime(p.now())
	out := pod.DeepCopy()
	out.Status.Phase = corev1.PodSucceeded
	for i := range out.Status.Conditions {
		if t := out.Status.Conditions[i].Type; t == corev1.PodReady || t == corev1.ContainersReady {
			out.Status.Conditions[i].Status = corev1.ConditionFalse
			out.Status.Conditions[i].LastTransitionTime = now
		}
	}
	out.Status.Conditions = withAgentState(out.Status.Conditions, helper.AgentState{State: "ended"}, now)
	if len(out.Status.ContainerStatuses) == 0 {
		for _, c := range out.Spec.Containers {
			out.Status.ContainerStatuses = append(out.Status.ContainerStatuses, corev1.ContainerStatus{Name: c.Name, Image: c.Image})
		}
	}
	for i := range out.Status.ContainerStatuses {
		cs := &out.Status.ContainerStatuses[i]
		var started metav1.Time
		if cs.State.Running != nil {
			started = cs.State.Running.StartedAt
		}
		cs.Ready, cs.Started = false, ptr(false)
		cs.State = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
			Reason: reason, StartedAt: started, FinishedAt: now, ContainerID: cs.ContainerID,
		}}
	}
	return out
}

func (p *provider) UpdatePod(context.Context, *corev1.Pod) error { return nil }

func (p *provider) DeletePod(ctx context.Context, pod *corev1.Pod) error {
	if err := helper.Kill(ctx, p.helper, string(pod.UID)); err != nil {
		return err
	}
	p.mu.Lock()
	k := key(pod.Namespace, pod.Name)
	known := p.pods[k]
	delete(p.pods, k)
	p.mu.Unlock()
	if known == nil {
		known = pod
	}
	p.publish(p.terminated(known, "Killed"))
	return nil
}

func (p *provider) GetPod(_ context.Context, ns, name string) (*corev1.Pod, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	pod, ok := p.pods[key(ns, name)]
	if !ok {
		return nil, errdefs.NotFoundf("pod %s/%s is not on this node", ns, name)
	}
	return pod.DeepCopy(), nil
}

func (p *provider) GetPodStatus(ctx context.Context, ns, name string) (*corev1.PodStatus, error) {
	pod, err := p.GetPod(ctx, ns, name)
	if err != nil {
		return nil, err
	}
	return &pod.Status, nil
}

func (p *provider) GetPods(context.Context) ([]*corev1.Pod, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]*corev1.Pod, 0, len(p.pods))
	for _, pod := range p.pods {
		out = append(out, pod.DeepCopy())
	}
	return out, nil
}

// NotifyPods registers the status callback and starts watching panes until ctx ends.
func (p *provider) NotifyPods(ctx context.Context, f func(*corev1.Pod)) {
	p.mu.Lock()
	p.notify = f
	p.mu.Unlock()
	go p.watch(ctx, 2*time.Second)
}

func (p *provider) publish(pod *corev1.Pod) {
	p.mu.Lock()
	f := p.notify
	p.mu.Unlock()
	if f != nil {
		f(pod)
	}
}

func (p *provider) watch(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			_ = p.sync(ctx)
		}
	}
}

// uids maps the key of every pod on the node to its uid.
func (p *provider) uids() map[string]string {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make(map[string]string, len(p.pods))
	for k, pod := range p.pods {
		out[k] = string(pod.UID)
	}
	return out
}

// sync reports every pod whose pane has closed as terminated and forgets it.
func (p *provider) sync(ctx context.Context) error {
	// Taken first: a pod created during the listing has a pane it may not show.
	known := p.uids()
	panes, err := helper.ListPanes(ctx, p.helper)
	if err != nil {
		return err
	}
	live := make(map[string]bool, len(panes))
	for _, pn := range panes {
		live[pn.UID] = true
	}
	var gone []*corev1.Pod
	p.mu.Lock()
	for k, uid := range known {
		if pod, ok := p.pods[k]; ok && string(pod.UID) == uid && !live[uid] {
			gone = append(gone, pod)
			delete(p.pods, k)
		}
	}
	p.mu.Unlock()
	for _, pod := range gone {
		p.publish(p.terminated(pod, "PaneClosed"))
	}
	p.refreshStates(ctx)
	return nil
}

// refreshStates reads each live agent's screen and publishes the pods whose state changed.
func (p *provider) refreshStates(ctx context.Context) {
	for k, uid := range p.uids() {
		st, err := helper.State(ctx, p.helper, uid)
		if err != nil {
			continue
		}
		p.mu.Lock()
		pod, ok := p.pods[k]
		if !ok || string(pod.UID) != uid || sameAgentState(pod.Status.Conditions, st) {
			p.mu.Unlock()
			continue
		}
		next := pod.DeepCopy()
		next.Status.Conditions = withAgentState(next.Status.Conditions, st, metav1.NewTime(p.now()))
		p.pods[k] = next
		p.mu.Unlock()
		p.publish(next)
	}
}

func ptr[T any](v T) *T { return &v }

func (*provider) AttachToContainer(context.Context, string, string, string, api.AttachIO) error {
	return errNotYet
}
func (*provider) GetStatsSummary(context.Context) (*statsv1alpha1.Summary, error) {
	return &statsv1alpha1.Summary{}, nil
}
func (*provider) GetMetricsResource(context.Context) ([]*dto.MetricFamily, error) { return nil, nil }
func (*provider) PortForward(context.Context, string, string, int32, io.ReadWriteCloser) error {
	return errNotYet
}
