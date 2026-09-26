package node

import (
	"context"
	"errors"
	"io"

	dto "github.com/prometheus/client_model/go"
	"github.com/virtual-kubelet/virtual-kubelet/node/api"
	corev1 "k8s.io/api/core/v1"
	statsv1alpha1 "k8s.io/kubelet/pkg/apis/stats/v1alpha1"
)

// errNotYet marks node capabilities that land in later changes.
var errNotYet = errors.New("orchbus-node: not implemented yet")

// provider runs no pods yet; the node registers, serves an authenticated API and
// rejects work until pod lifecycle is implemented.
type provider struct{}

func (*provider) CreatePod(context.Context, *corev1.Pod) error { return errNotYet }
func (*provider) UpdatePod(context.Context, *corev1.Pod) error { return errNotYet }
func (*provider) DeletePod(context.Context, *corev1.Pod) error { return nil }
func (*provider) GetPod(context.Context, string, string) (*corev1.Pod, error) {
	return nil, nil
}
func (*provider) GetPodStatus(context.Context, string, string) (*corev1.PodStatus, error) {
	return nil, nil
}
func (*provider) GetPods(context.Context) ([]*corev1.Pod, error) { return nil, nil }
func (*provider) GetContainerLogs(context.Context, string, string, string, api.ContainerLogOpts) (io.ReadCloser, error) {
	return nil, errNotYet
}
func (*provider) RunInContainer(context.Context, string, string, string, []string, api.AttachIO) error {
	return errNotYet
}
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
