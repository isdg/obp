package node

import (
	"crypto/x509"
	"github.com/isdg/o5srm/internal/contract"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestValidateRequiresKubeconfigAndClientCA(t *testing.T) {
	err := Config{Listen: "127.0.0.1:10250"}.validate()
	if err == nil || !strings.Contains(err.Error(), "--kubeconfig") || !strings.Contains(err.Error(), "--client-ca-file") {
		t.Fatalf("want both required flags reported, got %v", err)
	}
	err = Config{Kubeconfig: "k", ClientCAFile: "ca", Helper: "orchbus", Listen: "127.0.0.1:1", TLSCertFile: "c"}.validate()
	if err == nil || !strings.Contains(err.Error(), "go together") {
		t.Fatalf("want cert/key pairing error, got %v", err)
	}
	if err := (Config{Kubeconfig: "k", ClientCAFile: "ca", Helper: "orchbus", Listen: "127.0.0.1:1"}).validate(); err != nil {
		t.Fatal(err)
	}
}

func TestApplySpecMakesAnAgentOnlyReachableNode(t *testing.T) {
	n := corev1.Node{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{}}}
	if err := applySpec(&n, "127.0.0.1:10251"); err != nil {
		t.Fatal(err)
	}
	if n.Labels[contract.NodeTypeLabel] != contract.NodeTypeValue {
		t.Errorf("label: %v", n.Labels)
	}
	if len(n.Spec.Taints) != 1 || n.Spec.Taints[0].Key != contract.TaintKey || n.Spec.Taints[0].Effect != corev1.TaintEffectNoSchedule {
		t.Errorf("taints: %v", n.Spec.Taints)
	}
	if n.Status.DaemonEndpoints.KubeletEndpoint.Port != 10251 || n.Status.Addresses[0].Address != "127.0.0.1" {
		t.Errorf("endpoint: %v %v", n.Status.DaemonEndpoints, n.Status.Addresses)
	}
	if n.Status.Allocatable.Pods().String() != maxPodCount {
		t.Errorf("allocatable pods: %v", n.Status.Allocatable)
	}
}

func TestApplySpecRejectsWildcardListen(t *testing.T) {
	n := corev1.Node{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{}}}
	if err := applySpec(&n, "0.0.0.0:10250"); err == nil {
		t.Fatal("a wildcard address cannot be dialled by the API server")
	}
}

func TestDNSLabel(t *testing.T) {
	for in, want := range map[string]string{"Some-Build-Host.local": "some-build-host", "a_b.c": "a-b-c", "--x--": "x"} {
		if got := DNSLabel(in); got != want {
			t.Errorf("DNSLabel(%q) = %q, want %q", in, got, want)
		}
	}
	if len(DNSLabel(strings.Repeat("a", 100))) > 58 {
		t.Error("label too long")
	}
}

func TestSelfSignedCoversTheListenHost(t *testing.T) {
	now := time.Now()
	c, err := selfSigned("tmux-x", "127.0.0.1", now)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(c.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := leaf.VerifyHostname("127.0.0.1"); err != nil {
		t.Error(err)
	}
	if !leaf.NotAfter.After(now.Add(24 * time.Hour)) {
		t.Error("certificate expires too soon")
	}
}
