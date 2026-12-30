package main

import (
	"strings"
	"testing"
)

func TestFlagsParseWithoutClashingWithControllerRuntime(t *testing.T) {
	o, err := parseFlags([]string{"--kubeconfig", "/k", "--leader-elect", "--zap-log-level", "debug"})
	if err != nil {
		t.Fatal(err)
	}
	if o.kubeconfig != "/k" || !o.leaderElect || o.metrics != "0" {
		t.Errorf("options: %+v", o)
	}
}

func TestKubeconfigIsRequired(t *testing.T) {
	if _, err := parseFlags(nil); err == nil || !strings.Contains(err.Error(), "--kubeconfig is required") {
		t.Fatalf("got %v", err)
	}
}
