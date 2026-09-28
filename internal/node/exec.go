package node

import (
	"context"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/isdg/o5srm/internal/helper"
	"github.com/virtual-kubelet/virtual-kubelet/errdefs"
	"github.com/virtual-kubelet/virtual-kubelet/node/api"
	utilexec "k8s.io/utils/exec"
)

// defaultLogLines is how much scrollback `kubectl logs` returns without --tail.
const defaultLogLines = 2000

// GetContainerLogs returns the agent's screen and scrollback, and with --follow streams it.
// With --timestamps each line carries the time the node read it, which is all a screen can say.
// Transcripts replace this as the log source later.
func (p *provider) GetContainerLogs(ctx context.Context, ns, name, _ string, o api.ContainerLogOpts) (io.ReadCloser, error) {
	switch {
	case o.Previous:
		return nil, errdefs.InvalidInput("--previous: an agent pane has no previous container")
	}
	pod, err := p.GetPod(ctx, ns, name)
	if err != nil {
		return nil, err
	}
	lines := defaultLogLines
	if o.Tail > 0 {
		lines = o.Tail
	}
	uid := string(pod.UID)
	text, err := helper.Capture(ctx, p.helper, uid, lines)
	if err != nil {
		return nil, err
	}
	stamp := func(s string) string { return s }
	if o.Timestamps {
		stamp = func(s string) string { return timestamped(s, p.now()) }
	}
	snapshot := stamp(lastLines(strings.TrimRight(text, "\n"), o.Tail)) + "\n"
	if !o.Follow {
		return io.NopCloser(strings.NewReader(limit(snapshot, o.LimitBytes))), nil
	}
	r, w := io.Pipe()
	go p.follow(ctx, uid, lines, strings.TrimRight(text, "\n"), snapshot, o.LimitBytes, stamp, w)
	return r, nil
}

// follow streams the screen: the snapshot, then on every change the lines after the part the new
// capture shares with the previous one, which is the new output while the agent scrolls.
func (p *provider) follow(ctx context.Context, uid string, lines int, prev, snapshot string, max int, stamp func(string) string, w *io.PipeWriter) {
	sent := 0
	emit := func(s string) bool {
		if max > 0 && sent+len(s) > max {
			s = s[:max-sent]
		}
		n, err := io.WriteString(w, s)
		sent += n
		return err == nil && (max == 0 || sent < max)
	}
	if !emit(snapshot) {
		_ = w.Close()
		return
	}
	t := time.NewTicker(p.followEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			_ = w.Close()
			return
		case <-t.C:
		}
		text, err := helper.Capture(ctx, p.helper, uid, lines)
		if err != nil {
			_ = w.Close()
			return
		}
		next := strings.TrimRight(text, "\n")
		if next == prev {
			continue
		}
		if added := newLines(prev, next); added != "" && !emit(stamp(added)+"\n") {
			_ = w.Close()
			return
		}
		prev = next
	}
}

// newLines returns the lines of next after the longest run of lines it shares with prev from the top.
func newLines(prev, next string) string {
	a, b := strings.Split(prev, "\n"), strings.Split(next, "\n")
	i := 0
	for i < len(a) && i < len(b) && a[i] == b[i] {
		i++
	}
	return strings.Join(b[i:], "\n")
}

// timestamped prefixes every line with t the way the kubelet does: RFC 3339, a space, the line.
func timestamped(s string, t time.Time) string {
	ts := t.UTC().Format(time.RFC3339Nano) + " "
	lines := strings.Split(s, "\n")
	for i := range lines {
		lines[i] = ts + lines[i]
	}
	return strings.Join(lines, "\n")
}

func limit(s string, max int) string {
	if max > 0 && len(s) > max {
		return s[:max]
	}
	return s
}

func lastLines(s string, n int) string {
	if n <= 0 {
		return s
	}
	lines := strings.Split(s, "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// RunInContainer serves `kubectl exec`: `orchbus:` verbs act on the agent (contract v0 §3),
// anything else runs as a process in the pod's worktree and reports its exit code.
func (p *provider) RunInContainer(ctx context.Context, ns, name, _ string, cmd []string, attach api.AttachIO) error {
	defer closeOutputs(attach)
	if len(cmd) == 0 {
		return errdefs.InvalidInput("no command")
	}
	pod, err := p.GetPod(ctx, ns, name)
	if err != nil {
		return err
	}
	uid := string(pod.UID)
	if verb, ok := strings.CutPrefix(cmd[0], "orchbus:"); ok {
		return p.agentVerb(ctx, uid, verb, cmd[1:], attach)
	}
	if attach.TTY() {
		return errdefs.InvalidInput("interactive exec (-t) is not supported yet; run a command without -t")
	}
	return runIn(ctx, pod.Annotations[annWorktree], cmd, attach)
}

func (p *provider) agentVerb(ctx context.Context, uid, verb string, args []string, attach api.AttachIO) error {
	switch verb {
	case "approve":
		var choice *int
		if len(args) > 0 {
			n, err := strconv.Atoi(args[0])
			if err != nil || n < 1 || n > 9 {
				return errdefs.InvalidInput("orchbus:approve takes a menu option 1-9")
			}
			choice = &n
		}
		sent, err := helper.Approve(ctx, p.helper, uid, choice)
		if err != nil {
			return err
		}
		if !sent {
			return fmt.Errorf("no approval menu on screen; nothing was sent")
		}
	case "cancel", "interrupt":
		if err := helper.Press(ctx, p.helper, verb, uid); err != nil {
			return err
		}
	case "send":
		if len(args) == 0 {
			return errdefs.InvalidInput("orchbus:send needs text")
		}
		if err := helper.Send(ctx, p.helper, uid, strings.Join(args, " ")); err != nil {
			return err
		}
	default:
		return errdefs.InvalidInputf("unknown verb orchbus:%s (approve, cancel, interrupt, send)", verb)
	}
	if w := attach.Stdout(); w != nil {
		fmt.Fprintf(w, "orchbus:%s sent\n", verb)
	}
	return nil
}

func runIn(ctx context.Context, dir string, cmd []string, attach api.AttachIO) error {
	c := exec.CommandContext(ctx, cmd[0], cmd[1:]...)
	c.Dir = dir
	c.Stdin, c.Stdout, c.Stderr = attach.Stdin(), writerOrDiscard(attach.Stdout()), writerOrDiscard(attach.Stderr())
	err := c.Run()
	if ee, ok := err.(*exec.ExitError); ok {
		return utilexec.CodeExitError{Err: ee, Code: ee.ExitCode()}
	}
	return err
}

func writerOrDiscard(w io.WriteCloser) io.Writer {
	if w == nil {
		return io.Discard
	}
	return w
}

func closeOutputs(attach api.AttachIO) {
	for _, w := range []io.WriteCloser{attach.Stdout(), attach.Stderr()} {
		if w != nil {
			_ = w.Close()
		}
	}
}
