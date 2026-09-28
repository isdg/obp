// Command orchbus-node registers a tmux server as a Kubernetes node for coding agents.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/isdg/orchbus-node/internal/node"
)

func main() {
	var cfg node.Config
	flag.StringVar(&cfg.Kubeconfig, "kubeconfig", "", "kubeconfig of the orchbus cluster (required; ~/.kube/config is never read)")
	flag.StringVar(&cfg.NodeName, "node-name", defaultNodeName(), "name of the Node object")
	flag.StringVar(&cfg.Listen, "listen", "127.0.0.1:10250", "address the node API (logs, exec, attach) listens on")
	flag.StringVar(&cfg.ClientCAFile, "client-ca-file", "", "CA that signs the API server's kubelet client certificate (required)")
	flag.StringVar(&cfg.TLSCertFile, "tls-cert-file", "", "serving certificate; a self-signed one is generated when empty")
	flag.StringVar(&cfg.TLSKeyFile, "tls-key-file", "", "serving key, with --tls-cert-file")
	flag.StringVar(&cfg.Helper, "helper", "orchbus", "orchbus binary that performs tmux operations")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := node.Run(ctx, cfg); err != nil && ctx.Err() == nil {
		fmt.Fprintln(os.Stderr, "orchbus-node:", err)
		os.Exit(1)
	}
}

func defaultNodeName() string {
	h, err := os.Hostname()
	if err != nil {
		return "tmux"
	}
	return "tmux-" + node.DNSLabel(h)
}
