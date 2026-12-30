// Package operator reconciles obp.io resources.
package operator

import (
	"context"
	"time"

	v1 "github.com/isdg/obp/obp-kube/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

// FieldOwner names the operator in managed fields.
const FieldOwner = client.FieldOwner("obp-operator")

// CondScheduled says whether the Task's agent pod exists, or why it cannot.
const CondScheduled = "Scheduled"

const (
	indexRole      = "spec.role"
	indexWorkspace = "spec.workspace"
)

// TaskReconciler drives Tasks toward their target.
type TaskReconciler struct {
	client.Client
}

// nextStatus is the status a Task should have next, and whether it differs from the current one.
func nextStatus(t *v1.Task) (v1.TaskStatus, bool) {
	s := *t.Status.DeepCopy()
	if s.Phase != "" {
		return s, false
	}
	s.Phase = v1.PhasePending
	return s, true
}

// +kubebuilder:rbac:groups=obp.io,resources=tasks,verbs=get;list;watch
// +kubebuilder:rbac:groups=obp.io,resources=tasks/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=obp.io,resources=agentroles;workspaces,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=pods,verbs=get;list;watch;create

func (r *TaskReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var task v1.Task
	if err := r.Get(ctx, req.NamespacedName, &task); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	base := task.DeepCopy()
	if status, changed := nextStatus(&task); changed {
		task.Status = status
		return r.patchStatus(ctx, &task, base)
	}
	if task.Status.Phase != v1.PhasePending {
		return ctrl.Result{}, nil
	}
	pod, reason, err := r.desiredPod(ctx, &task)
	if err != nil {
		return ctrl.Result{}, err
	}
	if pod == nil {
		setScheduled(&task, metav1.ConditionFalse, reason.name, reason.message)
		return r.patchStatus(ctx, &task, base)
	}
	if err := r.Create(ctx, pod, FieldOwner); apierrors.IsAlreadyExists(err) {
		var old corev1.Pod
		if err := r.Get(ctx, client.ObjectKeyFromObject(pod), &old); client.IgnoreNotFound(err) != nil {
			return ctrl.Result{}, err
		}
		if !metav1.IsControlledBy(&old, &task) {
			setScheduled(&task, metav1.ConditionFalse, "PodNameTaken", "pod "+pod.Name+" is not this Task's, perhaps an earlier one's that is still ending")
			if result, err := r.patchStatus(ctx, &task, base); err != nil || !result.IsZero() {
				return result, err
			}
			return ctrl.Result{RequeueAfter: time.Second}, nil
		}
	} else if err != nil {
		return ctrl.Result{}, err
	}
	task.Status.Phase = v1.PhaseImplementing
	setScheduled(&task, metav1.ConditionTrue, "PodCreated", "agent pod "+pod.Name)
	log.FromContext(ctx).Info("agent pod created", "pod", pod.Name)
	return r.patchStatus(ctx, &task, base)
}

type why struct{ name, message string }

// desiredPod is the Task's agent pod, or nil with the reason it cannot be built yet.
func (r *TaskReconciler) desiredPod(ctx context.Context, task *v1.Task) (*corev1.Pod, why, error) {
	var role v1.AgentRole
	if err := r.Get(ctx, types.NamespacedName{Namespace: task.Namespace, Name: task.Spec.Role}, &role); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, why{"AgentRoleNotFound", "AgentRole " + task.Spec.Role + " does not exist"}, nil
		}
		return nil, why{}, err
	}
	var ws *v1.Workspace
	if name := task.Spec.Workspace; name != "" {
		ws = &v1.Workspace{}
		if err := r.Get(ctx, types.NamespacedName{Namespace: task.Namespace, Name: name}, ws); err != nil {
			if apierrors.IsNotFound(err) {
				return nil, why{"WorkspaceNotFound", "Workspace " + name + " does not exist"}, nil
			}
			return nil, why{}, err
		}
	}
	pod, err := agentPod(task, &role, ws)
	if err != nil {
		return nil, why{"RuntimeUnsupported", err.Error()}, nil
	}
	return pod, why{}, nil
}

func setScheduled(t *v1.Task, status metav1.ConditionStatus, reason, message string) {
	meta.SetStatusCondition(&t.Status.Conditions, metav1.Condition{
		Type: CondScheduled, Status: status, Reason: reason, Message: message, ObservedGeneration: t.Generation,
	})
}

// patchStatus writes task's status with an optimistic lock: a patch built from a stale cached
// copy is rejected, and the reconcile is retried on fresh data.
func (r *TaskReconciler) patchStatus(ctx context.Context, task, base *v1.Task) (ctrl.Result, error) {
	patch := client.MergeFromWithOptions(base, client.MergeFromWithOptimisticLock{})
	if err := r.Status().Patch(ctx, task, patch, FieldOwner); err != nil {
		if apierrors.IsConflict(err) {
			return ctrl.Result{Requeue: true}, nil
		}
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}

func (r *TaskReconciler) SetupWithManager(mgr ctrl.Manager) error {
	ctx := context.Background()
	idx := mgr.GetFieldIndexer()
	if err := idx.IndexField(ctx, &v1.Task{}, indexRole, func(o client.Object) []string {
		return []string{o.(*v1.Task).Spec.Role}
	}); err != nil {
		return err
	}
	if err := idx.IndexField(ctx, &v1.Task{}, indexWorkspace, func(o client.Object) []string {
		return []string{o.(*v1.Task).Spec.Workspace}
	}); err != nil {
		return err
	}
	return ctrl.NewControllerManagedBy(mgr).
		For(&v1.Task{}).
		Owns(&corev1.Pod{}).
		Watches(&v1.AgentRole{}, handler.EnqueueRequestsFromMapFunc(r.tasksReferencing(indexRole))).
		Watches(&v1.Workspace{}, handler.EnqueueRequestsFromMapFunc(r.tasksReferencing(indexWorkspace))).
		Named("task").
		Complete(r)
}

// tasksReferencing maps an AgentRole or Workspace to the Tasks that name it, so creating a
// missing one schedules them at once.
func (r *TaskReconciler) tasksReferencing(index string) handler.MapFunc {
	return func(ctx context.Context, o client.Object) []reconcile.Request {
		var tasks v1.TaskList
		if err := r.List(ctx, &tasks, client.InNamespace(o.GetNamespace()), client.MatchingFields{index: o.GetName()}); err != nil {
			return nil
		}
		reqs := make([]reconcile.Request, 0, len(tasks.Items))
		for _, t := range tasks.Items {
			reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&t)})
		}
		return reqs
	}
}
