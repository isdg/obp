// Package helper calls `orchbus node <verb>`, the Rust side of the node (contract v0 §4).
package helper

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
)

// Contract is the helper protocol version this node speaks.
const Contract = "v0"

// Caller sends one JSON request to a verb and decodes its JSON reply into resp.
type Caller interface {
	Call(ctx context.Context, verb string, req, resp any) error
}

// Exec runs the orchbus binary at Path.
type Exec struct{ Path string }

func (e Exec) Call(ctx context.Context, verb string, req, resp any) error {
	in, err := json.Marshal(req)
	if err != nil {
		return err
	}
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, e.Path, "node", verb)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = bytes.NewReader(in), &stdout, &stderr
	runErr := cmd.Run()
	if runErr != nil {
		var reply struct{ Error string }
		if json.Unmarshal(stdout.Bytes(), &reply) == nil && reply.Error != "" {
			return fmt.Errorf("orchbus node %s: %s", verb, reply.Error)
		}
		return fmt.Errorf("orchbus node %s: %w: %s", verb, runErr, bytes.TrimSpace(stderr.Bytes()))
	}
	if resp == nil {
		return nil
	}
	if err := json.Unmarshal(stdout.Bytes(), resp); err != nil {
		return fmt.Errorf("orchbus node %s: decoding reply: %w", verb, err)
	}
	return nil
}

// CheckVersion fails unless the helper speaks Contract.
func CheckVersion(ctx context.Context, c Caller) error {
	var v struct{ Contract string }
	if err := c.Call(ctx, "version", struct{}{}, &v); err != nil {
		return err
	}
	if v.Contract != Contract {
		return errors.New("orchbus helper speaks contract " + v.Contract + ", this node needs " + Contract)
	}
	return nil
}

// SpawnRequest opens an agent pane; it is idempotent per UID.
type SpawnRequest struct {
	UID     string            `json:"uid"`
	Session string            `json:"session"`
	Name    string            `json:"name"`
	Cwd     string            `json:"cwd"`
	Argv    []string          `json:"argv"`
	Env     map[string]string `json:"env,omitempty"`
}

// Pane is one entry of list-panes.
type Pane struct {
	UID     string `json:"uid"`
	Pane    string `json:"pane"`
	PID     int64  `json:"pid"`
	Command string `json:"command"`
}

func Spawn(ctx context.Context, c Caller, r SpawnRequest) (string, error) {
	var out struct{ Pane string }
	err := c.Call(ctx, "spawn", r, &out)
	return out.Pane, err
}

func Kill(ctx context.Context, c Caller, uid string) error {
	return c.Call(ctx, "kill", map[string]string{"uid": uid}, nil)
}

func ListPanes(ctx context.Context, c Caller) ([]Pane, error) {
	var out []Pane
	err := c.Call(ctx, "list-panes", struct{}{}, &out)
	return out, err
}

// AgentState is what the helper reads off an agent's screen.
type AgentState struct {
	Pane     string `json:"pane"`
	State    string `json:"state"`
	Question string `json:"question"`
}

func State(ctx context.Context, c Caller, uid string) (AgentState, error) {
	var out AgentState
	err := c.Call(ctx, "state", map[string]string{"uid": uid}, &out)
	return out, err
}

// Approve picks menu option choice (nil: the highlighted default); false when no menu shows.
func Approve(ctx context.Context, c Caller, uid string, choice *int) (bool, error) {
	req := map[string]any{"uid": uid}
	if choice != nil {
		req["choice"] = *choice
	}
	var out struct{ Sent bool }
	err := c.Call(ctx, "approve", req, &out)
	return out.Sent, err
}

// Press runs a keystroke verb that only needs the pane: cancel or interrupt.
func Press(ctx context.Context, c Caller, verb, uid string) error {
	return c.Call(ctx, verb, map[string]string{"uid": uid}, nil)
}

func Send(ctx context.Context, c Caller, uid, text string) error {
	return c.Call(ctx, "send", map[string]string{"uid": uid, "text": text}, nil)
}

// Capture returns the screen with lines of scrollback before it.
func Capture(ctx context.Context, c Caller, uid string, lines int) (string, error) {
	var out struct{ Text string }
	err := c.Call(ctx, "capture", map[string]any{"uid": uid, "lines": lines}, &out)
	return out.Text, err
}
