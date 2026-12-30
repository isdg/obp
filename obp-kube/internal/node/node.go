// Package node wires a Virtual Kubelet node for a tmux server: registration, the
// authenticated node API, and the provider that will run agents as pods.
package node

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"

	"github.com/isdg/obp/obp-kube/internal/contract"
	"github.com/isdg/obp/obp-kube/internal/helper"
	"github.com/virtual-kubelet/virtual-kubelet/log"
	"github.com/virtual-kubelet/virtual-kubelet/log/klogv2"
	vknode "github.com/virtual-kubelet/virtual-kubelet/node"
	"github.com/virtual-kubelet/virtual-kubelet/node/nodeutil"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apiserver/pkg/server/dynamiccertificates"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
)

const maxPodCount = "50"

type Config struct {
	Kubeconfig   string
	NodeName     string
	Listen       string
	ClientCAFile string
	TLSCertFile  string
	TLSKeyFile   string
	// Helper is the obp binary that performs tmux operations.
	Helper string
}

func (c Config) validate() error {
	var errs []error
	if c.Kubeconfig == "" {
		errs = append(errs, errors.New("--kubeconfig is required"))
	}
	if c.ClientCAFile == "" {
		errs = append(errs, errors.New("--client-ca-file is required: the node API must not be open to every local process"))
	}
	if c.Helper == "" {
		errs = append(errs, errors.New("--helper is required"))
	}
	if (c.TLSCertFile == "") != (c.TLSKeyFile == "") {
		errs = append(errs, errors.New("--tls-cert-file and --tls-key-file go together"))
	}
	if _, _, err := net.SplitHostPort(c.Listen); err != nil {
		errs = append(errs, fmt.Errorf("--listen: %w", err))
	}
	return errors.Join(errs...)
}

// Run registers the node and serves until ctx is cancelled.
func Run(ctx context.Context, cfg Config) error {
	if err := cfg.validate(); err != nil {
		return err
	}
	rest, err := clientcmd.BuildConfigFromFlags("", cfg.Kubeconfig)
	if err != nil {
		return fmt.Errorf("loading kubeconfig: %w", err)
	}
	// The kubelet's own limits: client-go's default of 5 a second makes a dozen
	// Tasks created together wait for each other.
	rest.QPS, rest.Burst = 50, 100
	client, err := kubernetes.NewForConfig(rest)
	if err != nil {
		return err
	}
	serving, err := servingCert(cfg)
	if err != nil {
		return err
	}
	auth, err := webhookAuth(client, cfg)
	if err != nil {
		return err
	}
	h := helper.Exec{Path: cfg.Helper}
	if err := helper.CheckVersion(ctx, h); err != nil {
		return err
	}
	host, _, _ := net.SplitHostPort(cfg.Listen)
	mux := http.NewServeMux()
	n, err := nodeutil.NewNode(cfg.NodeName,
		func(nodeutil.ProviderConfig) (nodeutil.Provider, vknode.NodeProvider, error) {
			return newProvider(h, client.CoreV1(), host), nil, nil
		},
		nodeutil.WithClient(client),
		func(nc *nodeutil.NodeConfig) error {
			nc.HTTPListenAddr = cfg.Listen
			nc.TLSConfig = serverTLS(serving)
			nc.Handler = nodeutil.WithAuth(auth, mux)
			return applySpec(&nc.NodeSpec, cfg.Listen)
		},
		nodeutil.AttachProviderRoutes(mux),
	)
	if err != nil {
		return err
	}
	return n.Run(log.WithLogger(ctx, klogv2.New(nil)))
}

// applySpec shapes the Node object: selectable, tainted against ordinary pods, and
// reachable by the API server on the listen address.
func applySpec(n *corev1.Node, listen string) error {
	host, portStr, err := net.SplitHostPort(listen)
	if err != nil {
		return err
	}
	port, err := strconv.ParseInt(portStr, 10, 32)
	if err != nil {
		return fmt.Errorf("listen port: %w", err)
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		return errors.New("--listen needs a concrete host the API server can dial")
	}
	n.Labels[contract.NodeTypeLabel] = contract.NodeTypeValue
	n.Spec.Taints = []corev1.Taint{{Key: contract.TaintKey, Value: contract.TaintValue, Effect: corev1.TaintEffectNoSchedule}}
	n.Status.Addresses = []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: host}}
	n.Status.DaemonEndpoints.KubeletEndpoint.Port = int32(port)
	n.Status.Capacity = corev1.ResourceList{corev1.ResourcePods: resource.MustParse(maxPodCount)}
	n.Status.Allocatable = n.Status.Capacity.DeepCopy()
	n.Status.NodeInfo.OperatingSystem = "tmux"
	n.Status.NodeInfo.Architecture = "agent"
	return nil
}

func webhookAuth(client kubernetes.Interface, cfg Config) (nodeutil.Auth, error) {
	ca, err := dynamiccertificates.NewDynamicCAContentFromFile("client-ca", cfg.ClientCAFile)
	if err != nil {
		return nil, fmt.Errorf("client CA: %w", err)
	}
	return nodeutil.WebhookAuth(client, cfg.NodeName, func(w *nodeutil.WebhookAuthConfig) error {
		w.AuthnConfig.ClientCertificateCAContentProvider = ca
		return nil
	})
}

// DNSLabel lowercases s and replaces anything outside [a-z0-9-] so it can name a Node.
func DNSLabel(s string) string {
	s = strings.ToLower(strings.TrimSuffix(s, ".local"))
	b := make([]rune, 0, len(s))
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			b = append(b, r)
		} else {
			b = append(b, '-')
		}
	}
	out := strings.Trim(string(b), "-")
	if len(out) > 58 {
		out = out[:58]
	}
	return out
}
