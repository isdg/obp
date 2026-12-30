// Command obp-operator reconciles obp.io Tasks into agent pods.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"

	v1 "github.com/isdg/obp/obp-kube/api/v1alpha1"
	"github.com/isdg/obp/obp-kube/internal/operator"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/clientcmd"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
)

type options struct {
	kubeconfig  string
	metrics     string
	leaderElect bool
	leaderNS    string
	zap         zap.Options
}

// parseFlags uses its own flag set: controller-runtime registers a global --kubeconfig flag that
// falls back to ~/.kube/config, which this operator must never read.
func parseFlags(args []string) (options, error) {
	var o options
	fs := flag.NewFlagSet("obp-operator", flag.ContinueOnError)
	fs.StringVar(&o.kubeconfig, "kubeconfig", "", "kubeconfig of the obp cluster (required; ~/.kube/config is never read)")
	fs.StringVar(&o.metrics, "metrics-bind-address", "0", "metrics endpoint address, e.g. 127.0.0.1:8080; 0 disables it")
	fs.BoolVar(&o.leaderElect, "leader-elect", false, "take a Lease so only one operator reconciles at a time")
	fs.StringVar(&o.leaderNS, "leader-election-namespace", "kube-system", "namespace of the leader election Lease")
	o.zap.BindFlags(fs)
	if err := fs.Parse(args); err != nil {
		return o, err
	}
	if o.kubeconfig == "" {
		return o, errors.New("--kubeconfig is required")
	}
	return o, nil
}

func main() {
	o, err := parseFlags(os.Args[1:])
	if err == nil {
		ctrl.SetLogger(zap.New(zap.UseFlagOptions(&o.zap)))
		err = run(o)
	}
	if err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, "obp-operator:", err)
		os.Exit(1)
	}
}

func run(o options) error {
	cfg, err := clientcmd.BuildConfigFromFlags("", o.kubeconfig)
	if err != nil {
		return fmt.Errorf("loading kubeconfig: %w", err)
	}
	cfg.QPS, cfg.Burst = 50, 100
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		return err
	}
	if err := v1.AddToScheme(scheme); err != nil {
		return err
	}
	mgr, err := ctrl.NewManager(cfg, ctrl.Options{
		Scheme:                  scheme,
		Metrics:                 metricsserver.Options{BindAddress: o.metrics},
		LeaderElection:          o.leaderElect,
		LeaderElectionID:        "obp-operator.obp.io",
		LeaderElectionNamespace: o.leaderNS,
	})
	if err != nil {
		return err
	}
	if err := (&operator.TaskReconciler{Client: mgr.GetClient()}).SetupWithManager(mgr); err != nil {
		return err
	}
	return mgr.Start(ctrl.SetupSignalHandler())
}
