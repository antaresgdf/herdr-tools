// Package hcx runs hc for the bots daemon and herdr-tools.
package hcx

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// Client uses hc on PATH unless Run is set. Run feeds stdout to read
// and returns its error or the command failure.
type Client struct {
	Run func(ctx context.Context, stdin io.Reader, read func(io.Reader) error, args ...string) error
}

type Error struct {
	Kind    string
	Message string
	Hint    string
}

func (e *Error) Error() string {
	s := "hc: " + e.Kind + ": " + e.Message
	if e.Hint != "" {
		s += " (" + e.Hint + ")"
	}
	return s
}

func (c Client) run(ctx context.Context, in io.Reader, read func(io.Reader) error, args ...string) error {
	if c.Run != nil {
		return c.Run(ctx, in, read, args...)
	}
	cmd := exec.CommandContext(ctx, "hc", args...)
	var stderr bytes.Buffer
	cmd.Stdin, cmd.Stderr = in, &stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	readErr := read(out)
	if readErr != nil && readErr != io.EOF {
		_ = cmd.Process.Kill()
	}
	err = cmd.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err == nil || (readErr != nil && readErr != io.EOF) {
		return readErr
	}
	var failure struct{ Error *Error }
	if json.Unmarshal(stderr.Bytes(), &failure) == nil && failure.Error != nil {
		return failure.Error
	}
	if msg := strings.TrimSpace(stderr.String()); msg != "" {
		return fmt.Errorf("hc %s: %w: %s", args[0], err, msg)
	}
	return err
}

func (c Client) call(ctx context.Context, in io.Reader, result any, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	return c.run(ctx, in, func(out io.Reader) error {
		return json.NewDecoder(out).Decode(result)
	}, args...)
}

func (c Client) rpc(ctx context.Context, method string, params, result any) error {
	var in bytes.Buffer
	if err := json.NewEncoder(&in).Encode(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": method, "params": params,
	}); err != nil {
		return err
	}
	var reply struct {
		Result json.RawMessage
		Error  *struct {
			Data    Error
			Message string
		}
	}
	if err := c.call(ctx, &in, &reply, "connect"); err != nil {
		return err
	}
	if e := reply.Error; e != nil {
		e.Data.Message = e.Message
		return &e.Data
	}
	return json.Unmarshal(reply.Result, result)
}

type Terminal struct {
	PID      int
	Address  string
	Name     string
	Argv     []string
	CWD      string // Launch directory, independent of foreground.cwd.
	Parent   string
	Labels   map[string]string
	State    string // live or finished
	Status   *Status
	StatusMS int64 `json:"status_ms"`
	Turn     uint64
	ExitCode *int `json:"exit_code"`
	// Foreground is the program in front, the leader of its process group. Nil while it changes.
	Foreground *Process
}

type Process struct {
	PID  int
	Name string
	CWD  string
}

type Status struct {
	App   string
	State string
	Kind  string
	Msg   string
}

type StartOptions struct {
	Name   string            `json:"name"`
	CWD    string            `json:"cwd"`
	Argv   []string          `json:"argv"`
	Env    map[string]string `json:"env,omitempty"`
	Labels map[string]string `json:"labels,omitempty"`
}

func (c Client) Start(ctx context.Context, opts StartOptions) (Terminal, error) {
	params := struct {
		StartOptions
		NoParent bool `json:"no_parent"`
		Wait     bool `json:"wait"`
	}{StartOptions: opts, NoParent: true}
	var term Terminal
	err := c.rpc(ctx, "terminal.run", params, &term)
	return term, err
}

func (c Client) StartDaemon(ctx context.Context, link string) error {
	return c.call(ctx, nil, &Terminal{}, "run", "--json", "--bg", "--no-parent", "--no-notify", "--name", "herdr-bots", "--label", "herdr.bots=daemon", link, "serve")
}

// List includes finished terminals. The shorter hc ls output omits labels.
func (c Client) List(ctx context.Context) ([]Terminal, error) {
	var result struct{ Terminals []Terminal }
	err := c.rpc(ctx, "terminal.list", map[string]bool{"all": true}, &result)
	return result.Terminals, err
}

func (c Client) Get(ctx context.Context, address string) (Terminal, error) {
	var term Terminal
	err := c.call(ctx, nil, &term, "get", "--json", address)
	return term, err
}

// WaitResult reports a timeout as Ended=false, Reason="timeout".
// Even an ended wait can have no agent status.
type WaitResult struct {
	Ended    bool
	Reason   string
	Status   string
	Turn     uint64
	ExitCode *int `json:"exit_code"`
}

func (c Client) Wait(ctx context.Context, address string, timeout time.Duration) (WaitResult, error) {
	var result WaitResult
	seconds := strconv.FormatFloat(timeout.Seconds(), 'f', -1, 64)
	err := c.call(ctx, nil, &result, "wait", "--json", "--timeout", seconds, address)
	return result, err
}

func (c Client) Send(ctx context.Context, address, text string, ifIdle bool) (bool, error) {
	params := map[string]string{"terminal": address, "text": text}
	if ifIdle {
		params["if"] = "idle"
	}
	var result struct{ Started bool }
	err := c.rpc(ctx, "terminal.send", params, &result)
	return result.Started, err
}

// Label sets key=value labels on a terminal; key= removes one.
func (c Client) Label(ctx context.Context, address string, labels ...string) error {
	return c.call(ctx, nil, &struct{}{}, append([]string{"label", "--json", address}, labels...)...)
}

func (c Client) Kill(ctx context.Context, address string) error {
	return c.call(ctx, nil, &struct{}{}, "kill", "--json", address)
}

func (c Client) Remove(ctx context.Context, address string) error {
	return c.call(ctx, nil, &struct{}{}, "rm", "--json", address)
}

// Machine is a machine added to hc and its connection now.
type Machine struct {
	Name   string
	Target string // an ssh target, or with Via a command
	Via    bool
	State  string // connecting, connected, needs_login or unreachable
	Why    string
}

// ConnectMachine makes hc connect to a machine now instead of at its next retry. hc signs in
// with the keys ssh can use without a question; State says how that went.
func (c Client) ConnectMachine(ctx context.Context, name string) (Machine, error) {
	var m Machine
	err := c.rpc(ctx, "machine.connect", map[string]string{"machine": name}, &m)
	return m, err
}
