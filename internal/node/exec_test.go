package node

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/virtual-kubelet/virtual-kubelet/errdefs"
	"github.com/virtual-kubelet/virtual-kubelet/node/api"
	utilexec "k8s.io/utils/exec"
)

type nopWriteCloser struct{ *bytes.Buffer }

func (nopWriteCloser) Close() error { return nil }

type fakeIO struct {
	stdin          io.Reader
	stdout, stderr bytes.Buffer
	tty            bool
}

func (f *fakeIO) Stdin() io.Reader            { return f.stdin }
func (f *fakeIO) Stdout() io.WriteCloser      { return nopWriteCloser{&f.stdout} }
func (f *fakeIO) Stderr() io.WriteCloser      { return nopWriteCloser{&f.stderr} }
func (f *fakeIO) TTY() bool                   { return f.tty }
func (f *fakeIO) Resize() <-chan api.TermSize { return nil }

func running(t *testing.T) (*provider, *fakeTmux) {
	t.Helper()
	f := newFakeTmux()
	p, _ := newTestProvider(f)
	pod := agentPod("u1")
	pod.Annotations[annWorktree] = t.TempDir()
	if err := p.CreatePod(context.Background(), pod); err != nil {
		t.Fatal(err)
	}
	return p, f
}

func kexec(t *testing.T, p *provider, cmd ...string) (*fakeIO, error) {
	t.Helper()
	io := &fakeIO{stdin: strings.NewReader("")}
	return io, p.RunInContainer(context.Background(), "platform", "worker-u1", "agent", cmd, io)
}

func TestLogsReturnTheTailOfTheScreen(t *testing.T) {
	p, f := running(t)
	f.screen["u1"] = "one\ntwo\nthree\n"
	r, err := p.GetContainerLogs(context.Background(), "platform", "worker-u1", "agent", api.ContainerLogOpts{Tail: 2})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(r)
	if string(b) != "two\nthree\n" {
		t.Errorf("logs: %q", b)
	}
	if !strings.Contains(f.calls[len(f.calls)-1], `"lines":2`) {
		t.Errorf("tail is passed as scrollback: %v", f.calls)
	}
	r, _ = p.GetContainerLogs(context.Background(), "platform", "worker-u1", "agent", api.ContainerLogOpts{LimitBytes: 4})
	b, _ = io.ReadAll(r)
	if string(b) != "one\n" {
		t.Errorf("limit-bytes: %q", b)
	}
}

func TestLogOptionsAScreenCannotHonourAreRefused(t *testing.T) {
	p, _ := running(t)
	for _, o := range []api.ContainerLogOpts{{Previous: true}} {
		if _, err := p.GetContainerLogs(context.Background(), "platform", "worker-u1", "agent", o); !errdefs.IsInvalidInput(err) {
			t.Errorf("%+v: got %v", o, err)
		}
	}
	if _, err := p.GetContainerLogs(context.Background(), "platform", "nope", "agent", api.ContainerLogOpts{}); !errdefs.IsNotFound(err) {
		t.Errorf("unknown pod: %v", err)
	}
}

func TestApproveOnlySucceedsWhileAMenuShows(t *testing.T) {
	p, f := running(t)
	if _, err := kexec(t, p, "orchbus:approve"); err == nil || !strings.Contains(err.Error(), "no approval menu") {
		t.Errorf("no menu: %v", err)
	}
	f.screen["u1"] = "Do you want to proceed?\n ❯ 1. Yes\n"
	out, err := kexec(t, p, "orchbus:approve", "2")
	if err != nil || out.stdout.String() != "orchbus:approve sent\n" {
		t.Fatalf("approve: %v %q", err, out.stdout.String())
	}
	if !strings.Contains(f.calls[len(f.calls)-1], `"choice":2`) {
		t.Errorf("choice not passed: %v", f.calls)
	}
	if _, err := kexec(t, p, "orchbus:approve", "12"); !errdefs.IsInvalidInput(err) {
		t.Errorf("choice 12: %v", err)
	}
}

func TestSendJoinsItsArgumentsIntoOneLine(t *testing.T) {
	p, f := running(t)
	if _, err := kexec(t, p, "orchbus:send", "add", "a", "retry"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.calls[len(f.calls)-1], `"text":"add a retry"`) {
		t.Errorf("send: %v", f.calls)
	}
	for _, cmd := range [][]string{{"orchbus:send"}, {"orchbus:dance"}} {
		if _, err := kexec(t, p, cmd...); !errdefs.IsInvalidInput(err) {
			t.Errorf("%v: %v", cmd, err)
		}
	}
	for _, verb := range []string{"orchbus:cancel", "orchbus:interrupt"} {
		if _, err := kexec(t, p, verb); err != nil {
			t.Errorf("%s: %v", verb, err)
		}
	}
}

func TestOtherCommandsRunInTheWorktreeWithTheirExitCode(t *testing.T) {
	p, _ := running(t)
	pod, _ := p.GetPod(context.Background(), "platform", "worker-u1")
	out, err := kexec(t, p, "pwd")
	if err != nil || strings.TrimSpace(out.stdout.String()) == "" || !strings.HasSuffix(strings.TrimSpace(out.stdout.String()), strings.TrimPrefix(pod.Annotations[annWorktree], "/private")) {
		t.Errorf("pwd: %v %q want %s", err, out.stdout.String(), pod.Annotations[annWorktree])
	}
	_, err = kexec(t, p, "sh", "-c", "echo nope >&2; exit 3")
	ce, ok := err.(utilexec.CodeExitError)
	if !ok || ce.Code != 3 {
		t.Errorf("exit code: %#v", err)
	}
	tty := &fakeIO{stdin: strings.NewReader(""), tty: true}
	if err := p.RunInContainer(context.Background(), "platform", "worker-u1", "agent", []string{"bash"}, tty); !errdefs.IsInvalidInput(err) {
		t.Errorf("tty: %v", err)
	}
}

func (f *fakeTmux) setScreen(uid, s string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.screen[uid] = s
}

func TestFollowStreamsOnlyTheNewLines(t *testing.T) {
	p, f := running(t)
	p.followEvery = 5 * time.Millisecond
	f.setScreen("u1", "● Reading files\n❯ ")
	ctx, cancel := context.WithCancel(context.Background())
	r, err := p.GetContainerLogs(ctx, "platform", "worker-u1", "agent", api.ContainerLogOpts{Follow: true})
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan string)
	go func() { b, _ := io.ReadAll(r); got <- string(b) }()
	time.Sleep(30 * time.Millisecond)
	f.setScreen("u1", "● Reading files\n● Editing retry.rs\n❯ ")
	time.Sleep(30 * time.Millisecond)
	cancel()
	if s := <-got; s != "● Reading files\n❯ \n● Editing retry.rs\n❯ \n" {
		t.Errorf("stream: %q", s)
	}
}

func TestNewLinesAfterTheSharedTop(t *testing.T) {
	if got := newLines("a\nb\n❯", "a\nb\nc\n❯"); got != "c\n❯" {
		t.Errorf("appended: %q", got)
	}
	if got := newLines("a\nb", "a\nb"); got != "" {
		t.Errorf("unchanged: %q", got)
	}
	if got := newLines("x\ny", "p\nq"); got != "p\nq" {
		t.Errorf("redrawn: %q", got)
	}
}

func TestTimestampsPrefixEveryLineTheWayTheKubeletDoes(t *testing.T) {
	p, f := running(t)
	f.setScreen("u1", "one\ntwo\n")
	r, err := p.GetContainerLogs(context.Background(), "platform", "worker-u1", "agent", api.ContainerLogOpts{Timestamps: true})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(r)
	want := "2026-09-27T12:00:00Z one\n2026-09-27T12:00:00Z two\n"
	if string(b) != want {
		t.Errorf("got %q want %q", b, want)
	}
}

func TestFollowWithTimestampsStampsTheNewLines(t *testing.T) {
	p, f := running(t)
	p.followEvery = 5 * time.Millisecond
	f.setScreen("u1", "a")
	ctx, cancel := context.WithCancel(context.Background())
	r, err := p.GetContainerLogs(ctx, "platform", "worker-u1", "agent", api.ContainerLogOpts{Follow: true, Timestamps: true})
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan string)
	go func() { b, _ := io.ReadAll(r); got <- string(b) }()
	time.Sleep(30 * time.Millisecond)
	f.setScreen("u1", "a\nb")
	time.Sleep(30 * time.Millisecond)
	cancel()
	if s := <-got; s != "2026-09-27T12:00:00Z a\n2026-09-27T12:00:00Z b\n" {
		t.Errorf("stream: %q", s)
	}
}
