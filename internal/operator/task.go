// Package operator reconciles orchbus.io resources.
package operator

import (
	"context"

	v1 "github.com/isdg/o5srm/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
)

// FieldOwner names the operator in managed fields.
const FieldOwner = client.FieldOwner("orchbus-operator")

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

// +kubebuilder:rbac:groups=orchbus.io,resources=tasks,verbs=get;list;watch
// +kubebuilder:rbac:groups=orchbus.io,resources=tasks/status,verbs=get;update;patch

func (r *TaskReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var task v1.Task
	if err := r.Get(ctx, req.NamespacedName, &task); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	status, changed := nextStatus(&task)
	if !changed {
		return ctrl.Result{}, nil
	}
	base := task.DeepCopy()
	task.Status = status
	// The optimistic lock rejects a patch built from a stale cached copy; retry on fresh data.
	patch := client.MergeFromWithOptions(base, client.MergeFromWithOptimisticLock{})
	if err := r.Status().Patch(ctx, &task, patch, FieldOwner); err != nil {
		if apierrors.IsConflict(err) {
			return ctrl.Result{Requeue: true}, nil
		}
		return ctrl.Result{}, err
	}
	log.FromContext(ctx).Info("task observed", "phase", status.Phase)
	return ctrl.Result{}, nil
}

func (r *TaskReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).For(&v1.Task{}).Named("task").Complete(r)
}
