package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os/exec"
	"slices"
	"strconv"
)

type codexAdapter struct{}

type codexFrame struct {
	ID, Result json.RawMessage
	Error      *struct{ Message string }
	Method     string
	Params     codexParams
}

type codexProcess struct {
	chatProcess
	serial int
	calls  map[string]chan codexFrame
	actual Profile
	images bool
	sent   bool
	early  []codexFrame
	phases map[string]string
	answer codexAnswer

	questions map[string]*codexQuestion
}

func codexEnvFlags(fields map[string]string) []string {
	var flags []string
	for _, key := range slices.Sorted(maps.Keys(fields)) {
		flags = append(flags, "-c", "shell_environment_policy.set."+key+"="+strconv.Quote(fields[key]))
	}
	return flags
}

func startCodex(ctx context.Context, l Launch, fields map[string]string) (*codexProcess, error) {
	exe := l.program("codex")
	if exe == "" {
		return nil, exec.ErrNotFound
	}
	args := slices.Concat(noMemories, []string{"-c", "features." + questionFeature + "=true", "-c", "suppress_unstable_features_warning=true"},
		codexEnvFlags(fields), []string{"app-server", "--listen", "stdio://"})
	p := &codexProcess{calls: make(map[string]chan codexFrame), questions: make(map[string]*codexQuestion), phases: make(map[string]string)}
	p.adjust = p.readReset
	if err := p.start(ctx, l, exe, args, fields, p.read); err != nil {
		return nil, err
	}
	return p, nil
}

type params = map[string]any

func (p *codexProcess) call(ctx context.Context, method string, args params, result any) error {
	p.mu.Lock()
	if p.readErr != nil {
		p.mu.Unlock()
		return p.readErr
	}
	p.serial++
	id := p.serial
	key := strconv.Itoa(id)
	reply := make(chan codexFrame, 1)
	p.calls[key] = reply
	p.mu.Unlock()
	defer func() { p.mu.Lock(); delete(p.calls, key); p.mu.Unlock() }()
	if err := p.write(params{"id": id, "method": method, "params": args}); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case frame, ok := <-reply:
		if !ok {
			return p.readErr
		}
		if frame.Error != nil {
			return fmt.Errorf("%s: %s", method, frame.Error.Message)
		}
		return json.Unmarshal(frame.Result, result)
	}
}

func (p *codexProcess) read() {
	defer p.out.Close()
	decoder := json.NewDecoder(p.out)
	for {
		var f codexFrame
		err := decoder.Decode(&f)
		p.mu.Lock()
		if err == nil {
			err = p.handle(f)
		}
		if err != nil {
			p.readErr = err
			for _, reply := range p.calls {
				close(reply)
			}
			if !p.finished && p.session.ID != "" && !p.launch.HistoryOnly {
				p.finish(ChatEvent{Kind: TransportError, Diagnosis: &Diagnosis{Stage: "transport", Code: "disconnected", Message: err.Error()}})
			}
			close(p.eof)
			p.mu.Unlock()
			return
		}
		p.mu.Unlock()
	}
}

func (p *codexProcess) readReset(e *ChatEvent) {
	if e.Kind == Failed && e.Diagnosis.Code == "limit" && e.Session.Path != "" && p.launch.ReadReset != nil {
		e.ResetAt = p.launch.ReadReset(e.Session.Path, e.NativeTurn)
	}
}

func (p *codexProcess) Send(input Input) error {
	p.mu.Lock()
	if p.launch.HistoryOnly || p.sent || p.finished || input.Profile != p.launch.Profile {
		p.mu.Unlock()
		return errors.New("cannot send this input to the current session")
	}
	if len(input.Images) > 0 && !p.images {
		p.mu.Unlock()
		return errors.New("model does not accept images")
	}
	var parts []params
	if input.Context != "" {
		parts = append(parts, params{"type": "text", "text": input.Context})
	}
	parts = append(parts, params{"type": "text", "text": input.Message})
	for _, path := range input.Images {
		parts = append(parts, params{"type": "localImage", "path": path})
	}
	p.sent = true
	args := params{"threadId": p.session.ID, "input": parts, "model": p.actual.Model}
	if p.actual.Effort != "" {
		args["effort"] = p.actual.Effort
	}
	p.mu.Unlock()
	return p.write(params{"method": "turn/start", "id": "send", "params": args})
}

func (p *codexProcess) Interrupt(turn string) error {
	return p.interrupt("Codex", turn, params{"method": "turn/interrupt", "id": "stop", "params": params{"threadId": p.session.ID, "turnId": turn}})
}
