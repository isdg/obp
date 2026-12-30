package helper

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeObp writes a script standing in for `obp` that answers every verb with body and exit code.
func fakeObp(t *testing.T, body string, code int) Exec {
	t.Helper()
	p := filepath.Join(t.TempDir(), "obp")
	script := "#!/bin/sh\ncat >/dev/null\nprintf '%s' '" + body + "'\nexit " + string(rune('0'+code)) + "\n"
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return Exec{Path: p}
}

func TestCallDecodesTheReply(t *testing.T) {
	pane, err := Spawn(context.Background(), fakeObp(t, `{"pane":"%7"}`, 0), SpawnRequest{UID: "u"})
	if err != nil || pane != "%7" {
		t.Fatalf("pane %q err %v", pane, err)
	}
}

func TestCallSurfacesTheHelperError(t *testing.T) {
	err := Kill(context.Background(), fakeObp(t, `{"error":"no pane for uid u"}`, 1), "u")
	if err == nil || !strings.Contains(err.Error(), "obp node kill: no pane for uid u") {
		t.Fatalf("got %v", err)
	}
}

func TestCheckVersionRejectsAnotherContract(t *testing.T) {
	if err := CheckVersion(context.Background(), fakeObp(t, `{"contract":"v0"}`, 0)); err != nil {
		t.Fatal(err)
	}
	err := CheckVersion(context.Background(), fakeObp(t, `{"contract":"v9"}`, 0))
	if err == nil || !strings.Contains(err.Error(), "contract v9") {
		t.Fatalf("got %v", err)
	}
}

func TestMissingBinaryIsAnError(t *testing.T) {
	if err := Kill(context.Background(), Exec{Path: "/nonexistent/obp"}, "u"); err == nil {
		t.Fatal("want error")
	}
}
