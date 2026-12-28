package agent

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type Model struct {
	modalities    []string
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Description   string   `json:"description,omitempty"`
	Resolved      string   `json:"resolved,omitempty"`
	DefaultEffort string   `json:"defaultEffort,omitempty"`
	Default       bool     `json:"default,omitempty"`
	Efforts       []Effort `json:"efforts,omitempty"`
}

type Effort struct {
	ID          string `json:"id"`
	Description string `json:"description,omitempty"`
}

type AgentDefault struct {
	Model  string `json:"model"`
	Effort string `json:"effort,omitempty"`
	// Claude can list the current model only under "default".
	Efforts []Effort `json:"efforts,omitempty"`
}

type ModelReport struct {
	Agent        string        `json:"agent"`
	Models       []Model       `json:"models"`
	AgentDefault *AgentDefault `json:"agentDefault,omitempty"`
	Code         string        `json:"code,omitempty"`
	Error        string        `json:"error,omitempty"`
}

type modelStream struct {
	*json.Encoder
	*bufio.Scanner
	dir         string
	current     *AgentDefault
	settingsErr error
}

// Keep the end of stderr even if the agent logs throughout startup.
type modelLog []byte

func (log *modelLog) Write(p []byte) (int, error) {
	*log = append(*log, p...)
	if n := len(*log) - 4096; n > 0 {
		*log = (*log)[n:]
	}
	return len(p), nil
}

var errAgent = errors.New("agent reported an error")
var needsLogin = regexp.MustCompile(`(?im)^(?:agent reported an error: )?(?:error: )?(not logged in|not signed in|login required|authentication required|please run /login)\b`)

// FetchModels asks only for metadata. The caller's deadline includes shutdown.
func (s Spec) FetchModels(ctx context.Context, dir string) ModelReport {
	if s.listModels == nil {
		return ModelReport{Agent: s.Key, Models: []Model{}}
	}
	var log modelLog
	fail := func(code, message string) ModelReport {
		if detail := strings.TrimSpace(string(log)); detail != "" {
			message += ": " + detail
		}
		return ModelReport{Agent: s.Key, Models: []Model{}, Code: code, Error: s.Name + ": " + message}
	}
	var models []Model
	var stream *modelStream
	err, exit, full := s.talk(ctx, 0, dir, &log, func(s2 *modelStream) (err error) {
		stream = s2
		models, err = s.listModels(s2)
		return err
	})
	if stream == nil {
		return fail("agent_error", err.Error())
	}
	var ee *exec.ExitError
	switch {
	case err == nil && stream.settingsErr != nil && !errors.Is(ctx.Err(), context.Canceled):
		// The catalog was complete before the optional request failed.
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return fail("timeout", "timed out listing models")
	case ctx.Err() != nil:
		return fail("agent_error", ctx.Err().Error())
	case errors.As(exit, &ee) && ee.ExitCode() == 127:
		return fail("not_installed", s.Program+" is not installed or not on PATH")
	case full:
		return fail("format", "model list exceeds 4 MiB")
	case err != nil || exit != nil:
		message := cmp.Or(err, exit).Error()
		if needsLogin.MatchString(message) || needsLogin.Match(log) {
			return fail("signed_out", message)
		}
		if errors.Is(err, errAgent) {
			return fail("agent_error", err.Error())
		}
		if exit != nil {
			return fail("agent_error", exit.Error())
		}
		return fail("format", "invalid model list: "+err.Error())
	}
	for _, m := range models {
		if m.ID == "" || m.Name == "" {
			return fail("format", fmt.Sprintf("invalid model %q (%q)", m.ID, m.Name))
		}
		p := Profile{Agent: s.Key, Model: m.ID, Effort: m.DefaultEffort}
		if err := p.Check(); err != nil {
			return fail("format", err.Error())
		}
		for _, e := range m.Efforts {
			if !effortPattern.MatchString(e.ID) {
				return fail("format", fmt.Sprintf("invalid effort %q for %s", e.ID, m.ID))
			}
		}
	}
	return ModelReport{Agent: s.Key, Models: models, AgentDefault: stream.current}
}

// talk runs the agent's protocol on its stdin and stdout until fn is done. It
// returns fn's error, how the agent exited, and whether it printed too much.
// When ctx ends, the agent's input closes, and after grace it is killed.
func (s Spec) talk(ctx context.Context, grace time.Duration, dir string, log io.Writer, fn func(*modelStream) error) (err, exit error, full bool) {
	life, kill := context.WithCancel(context.WithoutCancel(ctx))
	defer kill()
	// Start honors cancellation immediately. RunGroup controls shutdown after that.
	cmd := loginShell(ctx, s.probeArgs(s.modelArgs))
	cmd.Dir = dir
	in, err := cmd.StdinPipe()
	if err != nil {
		return err, nil, false
	}
	out, w := io.Pipe()
	cmd.Stdout, cmd.Stderr = w, log
	done := make(chan error, 1)
	go func() {
		done <- RunGroup(life, cmd)
		w.Close()
	}()
	defer context.AfterFunc(ctx, func() {
		in.Close()
		time.AfterFunc(grace, kill)
	})()
	const limit = 4 << 20
	r := &io.LimitedReader{R: out, N: limit}
	scan := bufio.NewScanner(r)
	scan.Buffer(nil, limit)
	err = fn(&modelStream{Encoder: json.NewEncoder(in), Scanner: scan, dir: dir})
	// Let the agent finish any sign-in updates before it exits.
	in.Close()
	io.Copy(io.Discard, out)
	return err, <-done, r.N == 0
}

// ErrNotInstalled says the agent's program is not on the login shell's PATH.
var ErrNotInstalled = errors.New("not installed")

// ClaudeUsage asks Claude Code for limits without sending a user message.
// Claude Code may renew its sign-in for that. Killed before it saves the new
// one, it would leave a used refresh token, so it has grace to finish after ctx ends.
func ClaudeUsage(ctx context.Context, grace time.Duration, dir string, result any) error {
	err, exit, full := claudeSpec().talk(ctx, grace, dir, io.Discard, func(s *modelStream) error {
		if err := s.claudeCall("1", "initialize", &struct{}{}); err != nil {
			return err
		}
		return s.claudeCall("2", "get_usage", result)
	})
	var ee *exec.ExitError
	switch {
	case err == nil && exit == nil && !full:
		return nil
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.As(exit, &ee) && ee.ExitCode() == 127:
		return ErrNotInstalled
	}
	return errors.New("Claude Code could not read plan limits")
}

// CodexServer starts Codex's app-server and gives fn a way to call it.
func CodexServer(ctx context.Context, dir string, fn func(call func(method string, params, result any) error) error) error {
	s, _ := Lookup("codex")
	var log modelLog
	err, exit, full := s.talk(ctx, 0, dir, &log, func(s *modelStream) error {
		if err := s.codexInit(); err != nil {
			return err
		}
		id := 0
		return fn(func(method string, params, result any) error {
			id++
			return s.codexCall(id, method, params, result)
		})
	})
	var ee *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.As(exit, &ee) && ee.ExitCode() == 127:
		return fmt.Errorf("%s: %w", s.Program, ErrNotInstalled)
	case full:
		return errors.New("codex app-server printed more than 4 MiB")
	case err != nil && exit != nil && len(log) > 0:
		return fmt.Errorf("codex app-server: %w: %s", err, strings.TrimSpace(string(log)))
	}
	return err
}

func (s modelStream) read(v any) error {
	for s.Scan() {
		line := bytes.TrimSpace(s.Bytes())
		// A login shell may print a greeting before the first JSON line.
		if len(line) > 0 && line[0] == '{' {
			return json.Unmarshal(line, v)
		}
	}
	return cmp.Or(s.Err(), errors.New("agent exited before replying"))
}

func (s *modelStream) codexInit() error {
	client := map[string]string{"name": "herdr_tools", "title": "Herdr Tools", "version": "1"}
	if err := s.codexCall(0, "initialize", map[string]any{"clientInfo": client}, &struct{}{}); err != nil {
		return err
	}
	return s.Encode(map[string]any{"method": "initialized", "params": struct{}{}})
}

func codexModels(s *modelStream) ([]Model, error) {
	if err := s.codexInit(); err != nil {
		return nil, err
	}
	models, next, err := listCodexModels(func(id int, args map[string]any, result any) error {
		return s.codexCall(id, "model/list", args, result)
	})
	if err != nil {
		return nil, err
	}
	if len(models) > 0 {
		s.current = s.codexDefault(next, models)
	}
	return models, nil
}

func listCodexModels(call func(int, map[string]any, any) error) ([]Model, int, error) {
	models := []Model{}
	params := map[string]any{"includeHidden": false}
	for id := 1; ; id++ {
		var page struct {
			Data []struct {
				Model, DisplayName, Description, DefaultReasoningEffort string
				IsDefault                                               bool
				InputModalities                                         []string
				SupportedReasoningEfforts                               []struct{ ReasoningEffort, Description string }
			}
			NextCursor *string
		}
		if err := call(id, params, &page); err != nil {
			return nil, 0, err
		}
		if page.Data == nil {
			return nil, 0, errors.New("missing model/list data")
		}
		for _, row := range page.Data {
			m := Model{ID: row.Model, Name: row.DisplayName, Description: row.Description,
				modalities: row.InputModalities, Default: row.IsDefault, DefaultEffort: row.DefaultReasoningEffort}
			for _, e := range row.SupportedReasoningEfforts {
				m.Efforts = append(m.Efforts, Effort{ID: e.ReasoningEffort, Description: e.Description})
			}
			models = append(models, m)
		}
		if page.NextCursor == nil {
			return models, id + 1, nil
		}
		params["cursor"] = *page.NextCursor
	}
}

func (s *modelStream) codexDefault(id int, models []Model) *AgentDefault {
	cwd, err := filepath.Abs(s.dir)
	if err != nil {
		return nil
	}
	var reply struct {
		Config *struct {
			Model  string
			Effort string `json:"model_reasoning_effort"`
		}
	}
	s.settingsErr = s.codexCall(id, "config/read", map[string]string{"cwd": cwd}, &reply)
	if s.settingsErr != nil || reply.Config == nil {
		return nil
	}
	cfg := reply.Config
	if cfg.Model == "" {
		for _, m := range models {
			if m.Default {
				cfg.Model = m.ID
				break
			}
		}
	}
	if cfg.Model == "" {
		return nil
	}
	return &AgentDefault{Model: cfg.Model, Effort: cfg.Effort}
}

func (s modelStream) codexCall(id int, method string, params, result any) error {
	if err := s.Encode(map[string]any{"id": id, "method": method, "params": params}); err != nil {
		return err
	}
	for {
		var msg struct {
			ID, Result json.RawMessage
			Method     string
			Error      *struct{ Message string }
		}
		if err := s.read(&msg); err != nil {
			return err
		}
		if msg.Method != "" || string(msg.ID) != strconv.Itoa(id) {
			continue
		}
		if msg.Error != nil {
			return fmt.Errorf("%w: %s", errAgent, msg.Error.Message)
		}
		return json.Unmarshal(msg.Result, result)
	}
}

func claudeModels(s *modelStream) ([]Model, error) {
	var init struct {
		Models []struct {
			Value, DisplayName, Description, ResolvedModel string
			SupportsEffort                                 bool
			SupportedEffortLevels                          []string
		}
	}
	if err := s.claudeCall("1", "initialize", &init); err != nil {
		return nil, err
	}
	if init.Models == nil {
		return nil, errors.New("missing models in initialize response")
	}
	var settings struct {
		Applied struct{ Model, Effort string }
	}
	s.settingsErr = s.claudeCall("2", "get_settings", &settings)
	if s.settingsErr == nil && settings.Applied.Model != "" {
		s.current = &AgentDefault{Model: settings.Applied.Model, Effort: settings.Applied.Effort}
	}
	models := []Model{}
	for _, row := range init.Models {
		m := Model{ID: row.Value, Name: row.DisplayName, Description: row.Description, Resolved: row.ResolvedModel}
		if row.SupportsEffort {
			for _, level := range row.SupportedEffortLevels {
				m.Efforts = append(m.Efforts, Effort{ID: level})
			}
		}
		if m.ID == "default" {
			if s.current != nil && m.Resolved == s.current.Model {
				s.current.Efforts = m.Efforts
			}
			continue
		}
		models = append(models, m)
	}
	return models, nil
}

func (s modelStream) claudeCall(id, subtype string, result any) error {
	request := map[string]string{"subtype": subtype}
	if err := s.Encode(map[string]any{"type": "control_request", "request_id": id, "request": request}); err != nil {
		return err
	}
	for {
		var msg struct {
			Type     string
			IsError  bool `json:"is_error"`
			Result   string
			Response struct {
				RequestID      string `json:"request_id"`
				Subtype, Error string
				Response       json.RawMessage
			}
		}
		if err := s.read(&msg); err != nil {
			return err
		}
		if msg.Type == "result" && msg.IsError {
			return fmt.Errorf("%w: %s", errAgent, msg.Result)
		}
		r := msg.Response
		if msg.Type != "control_response" || r.RequestID != id {
			continue
		}
		if r.Subtype == "error" {
			return fmt.Errorf("%w: %s", errAgent, r.Error)
		}
		if r.Subtype != "success" {
			return fmt.Errorf("invalid %s response", subtype)
		}
		return json.Unmarshal(r.Response, result)
	}
}
