package agent

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"

	"herdr-tools/ws/internal/uuid"
)

// Claude Code speaks stream-json. Its control requests run in both directions.
type claudeAdapter struct{}

type claudeProcess struct {
	chatProcess
	serial    int
	calls     map[string]chan claudeReply
	actual    Profile
	sent      bool
	added     map[string]bool // messages for the running turn, true once Claude has read them
	turnState claudeTurn
	questions map[string]claudeQuestion
}

type claudeReply struct {
	RequestID      string `json:"request_id"`
	Subtype, Error string
	Response       json.RawMessage
}

var claudeStream = []string{"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose"}

func (claudeAdapter) Probe(ctx context.Context, l Launch) Diagnosis {
	_, d := inspectClaude(ctx, l)
	return d
}

func claudeSpec() Spec { s, _ := Lookup("claude"); return s }

// startClaude keeps background Bash out of a turn and Claude's own memory out of
// a bot: either could write after the answer. Long work belongs to a worker.
func startClaude(ctx context.Context, l Launch, fields map[string]string, flags ...string) (*claudeProcess, error) {
	exe := l.program("claude")
	if exe == "" {
		return nil, exec.ErrNotFound
	}
	p := &claudeProcess{calls: map[string]chan claudeReply{}, added: map[string]bool{}, questions: map[string]claudeQuestion{}}
	env := map[string]string{"CLAUDE_CODE_DISABLE_BACKGROUND_TASKS": "1"}
	if !l.Project {
		env["CLAUDE_CODE_DISABLE_AUTO_MEMORY"] = "1"
	}
	for key, value := range fields {
		env[key] = value
	}
	return p, p.start(ctx, l, exe, append(slices.Clone(claudeStream), flags...), env, p.read)
}

type claudeSettings struct {
	Applied struct{ Model, Effort, APIProvider string }
}

// inspectClaude asks for metadata only. Safe mode keeps the bot's hooks and MCP servers off.
func inspectClaude(ctx context.Context, l Launch) (Profile, Diagnosis) {
	d := Diagnosis{Stage: "cli", Login: "unknown"}
	if err := ctx.Err(); err != nil {
		d.fail("canceled", err.Error(), "")
		return Profile{}, d
	}
	flags, _ := claudeSpec().flags(l.Profile.Model, l.Profile.Effort)
	p, err := startClaude(ctx, l, nil, append(flags, "--no-session-persistence", "--strict-mcp-config", "--safe-mode")...)
	if errors.Is(err, exec.ErrNotFound) {
		d.fail("not_installed", "Claude Code is not on PATH.", "Install Claude Code.")
		return Profile{}, d
	}
	if err != nil {
		d.fail("launch", err.Error(), "Check the folder and the CLI.")
		return Profile{}, d
	}
	actual, err := p.inspect(ctx, &d)
	p.CloseInput()
	p.Wait()
	if err != nil && d.Code == "" {
		d.fail("incompatible", p.reason(err), "Check the Claude Code version and configuration.")
	}
	return actual, d
}

func (p *claudeProcess) inspect(ctx context.Context, d *Diagnosis) (Profile, error) {
	d.Stage = "initialize"
	var init struct {
		Version string `json:"claude_code_version"`
		Account struct{ TokenSource, APIKeySource, APIProvider string }
		Models  []struct{ Value, ResolvedModel, DisplayName string }
	}
	if err := p.call(ctx, "initialize", &init); err != nil {
		return Profile{}, err
	}
	d.Version, d.AuthRequired = init.Version, new(true)
	d.Stage = "model"
	var settings claudeSettings
	if err := p.call(ctx, "get_settings", &settings); err != nil {
		return Profile{}, err
	}
	a := settings.Applied
	d.Provider = cmp.Or(a.APIProvider, init.Account.APIProvider)
	d.Stage = "account"
	if init.Account.TokenSource == "none" && init.Account.APIKeySource == "" && d.Provider == "firstParty" {
		d.Login = "signed_out"
		return Profile{}, d.fail("signed_out", "Claude Code requires sign-in.", "Run "+claudeSpec().login+".")
	}
	d.Login = "signed_in"
	d.Stage = "model"
	if a.Model == "" {
		return Profile{}, d.fail("unknown_model", "Claude Code did not report a model.", "Choose a model.")
	}
	actual := Profile{Agent: "claude", Model: a.Model, Effort: a.Effort}
	for _, m := range init.Models {
		if m.Value != "default" && (m.ResolvedModel == a.Model || m.Value == a.Model) {
			d.ModelName = m.DisplayName
			break
		}
	}
	d.ActualProfile, d.Capabilities = actual, []string{"questions", "image", "add"}
	d.Stage = "ready"
	return actual, nil
}

func (claudeAdapter) Start(ctx context.Context, l Launch) (Process, error) {
	if l.HistoryOnly {
		if l.Resume.ID == "" {
			return nil, errors.New("history requires a session")
		}
		return &claudeHistory{launch: l, events: make(chan ChatEvent)}, nil
	}
	if l.BotID == "" || l.ConversationID == "" || l.RunID == "" || l.Attempt < 1 {
		return nil, errors.New("missing chat attempt address")
	}
	// A resumed session keeps its old model, so "Agent default" is resolved outside it.
	actual, d := inspectClaude(ctx, l)
	if d.Code != "" {
		return nil, &d
	}
	ref := SessionRef{Agent: "claude", ID: l.Resume.ID, Provider: d.Provider}
	flags, _ := claudeSpec().flags(actual.Model, actual.Effort)
	flags = append(flags, "--include-partial-messages", "--replay-user-messages", "--permission-prompt-tool", "stdio")
	if !l.Ask {
		flags = append(flags, claudeSpec().botFlags...)
	}
	d.Stage = "open"
	if ref.ID == "" {
		ref.ID = uuid.New()
		flags = append(flags, "--session-id", ref.ID)
	} else {
		if l.Resume.Agent != "claude" || l.Resume.Provider != "" && l.Resume.Provider != d.Provider {
			d.fail("session_mismatch", "Agent or provider changed.", "Start a new session.")
			return nil, &d
		}
		if rows, err := l.transcript(ref.ID); err != nil || l.NativeTurn != "" && !slices.ContainsFunc(rows, func(r claudeRow) bool { return r.UUID == l.NativeTurn }) {
			d.fail("history_mismatch", "Cannot confirm the last turn.", "Check the saved session.")
			return nil, &d
		}
		flags = append(flags, "--resume", ref.ID)
	}
	p, err := startClaude(ctx, l, l.attemptEnv(), flags...)
	if err != nil {
		d.fail("launch", err.Error(), "Check the folder and the CLI.")
		return nil, &d
	}
	if l.OnStart != nil {
		err = l.OnStart(p.cmd.Process.Pid)
	}
	started := err == nil
	var settings claudeSettings
	if err == nil {
		err = p.call(ctx, "initialize", &struct{}{})
	}
	if err == nil {
		err = p.call(ctx, "get_settings", &settings)
	}
	if err != nil {
		p.CloseInput()
		p.Wait()
		// Claude Code exits at once when it cannot open the session. Anything else may pass.
		if l.Resume.ID != "" && started && errors.Is(err, io.EOF) && ctx.Err() == nil {
			d.fail("resume_failed", p.reason(err), "Check the saved session.")
		} else {
			d.fail("incompatible", p.reason(err), "Check the Claude Code version and configuration.")
		}
		return nil, &d
	}
	if a := (Profile{Agent: "claude", Model: settings.Applied.Model, Effort: settings.Applied.Effort}); a != actual {
		d.Warnings = append(d.Warnings, "Claude Code uses "+a.Model+" "+a.Effort+" instead of "+actual.Model+" "+actual.Effort+".")
		actual = a
	}
	d.Stage, d.ActualProfile = "ready", actual
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.readErr != nil {
		return nil, p.readErr
	}
	p.session, p.actual = ref, actual
	p.emit(ChatEvent{Kind: Opened, Actual: actual, Diagnosis: &d})
	go p.publish(ctx)
	return p, nil
}

// Wait hides the exit status after a result: Claude Code repeats a failed one there.
func (p *claudeProcess) Wait() Exit {
	exit := p.chatProcess.Wait()
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.finished {
		exit.Err = nil
	}
	return exit
}

// reason keeps the CLI's own output out of the report: it may hold private text.
func (p *claudeProcess) reason(err error) string {
	if errors.Is(err, io.EOF) {
		return "Claude Code exited before replying."
	}
	return err.Error()
}

func (p *claudeProcess) call(ctx context.Context, subtype string, result any) error {
	p.mu.Lock()
	if p.readErr != nil {
		p.mu.Unlock()
		return p.readErr
	}
	p.serial++
	id := strconv.Itoa(p.serial)
	reply := make(chan claudeReply, 1)
	p.calls[id] = reply
	p.mu.Unlock()
	if err := p.write(claudeControl(id, subtype)); err != nil {
		select { // The exit explains a broken pipe better than the write.
		case <-p.eof:
			return p.readErr
		case <-ctx.Done():
			return err
		}
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case r, ok := <-reply:
		switch {
		case !ok:
			return p.readErr
		case r.Subtype != "success":
			return errors.New(subtype + ": " + r.Error)
		}
		return json.Unmarshal(r.Response, result)
	}
}

func claudeControl(id, subtype string) params {
	return params{"type": "control_request", "request_id": id, "request": params{"subtype": subtype}}
}

func (p *claudeProcess) read() {
	defer p.out.Close()
	lines := bufio.NewReader(p.out)
	for {
		line, err := lines.ReadBytes('\n')
		p.mu.Lock()
		if line = bytes.TrimSpace(line); len(line) > 0 && line[0] == '{' {
			var f claudeFrame
			var mismatch *json.UnmarshalTypeError
			// Newer versions may change the type of a field this adapter ignores.
			if bad := json.Unmarshal(line, &f); bad == nil || errors.As(bad, &mismatch) {
				err = cmp.Or(p.handle(f), err)
			}
		}
		if err != nil {
			p.readErr = err
			for _, reply := range p.calls {
				close(reply)
			}
			if !p.finished && p.session.ID != "" {
				p.end(ChatEvent{Kind: TransportError, Diagnosis: &Diagnosis{Stage: "transport", Code: "disconnected", Message: err.Error()}})
			}
			close(p.eof)
			p.mu.Unlock()
			return
		}
		p.mu.Unlock()
	}
}

func (p *claudeProcess) Send(input Input) error {
	p.mu.Lock()
	if p.sent || p.finished || input.Profile != p.launch.Profile {
		p.mu.Unlock()
		return errors.New("cannot send this input to the current session")
	}
	p.sent = true
	p.turnState = claudeTurn{id: uuid.New(), tools: map[string]bool{}}
	id := p.turnState.id
	p.mu.Unlock()
	frame, err := p.message(id, input)
	if err != nil {
		return err
	}
	return p.write(frame)
}

func (p *claudeProcess) message(id string, input Input) (params, error) {
	var parts []params
	for _, text := range []string{input.Context, input.Message} {
		if text != "" {
			parts = append(parts, params{"type": "text", "text": text})
		}
	}
	for _, path := range input.Images {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		parts = append(parts, params{"type": "image", "source": params{"type": "base64",
			"media_type": mime.TypeByExtension(filepath.Ext(path)), "data": base64.StdEncoding.EncodeToString(data)}})
	}
	return params{"type": "user", "uuid": id, "session_id": p.session.ID, "parent_tool_use_id": nil,
		"message": params{"role": "user", "content": parts}}, nil
}

// Add queues a message that Claude reads before its next model request. One that
// comes with the final answer gets an answer of its own in the same process.
func (p *claudeProcess) Add(_ context.Context, id string, input Input) error {
	frame, err := p.message(id, input)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrNotTaken, err)
	}
	frame["priority"] = "next"
	// Interrupt withdraws what is registered here, so it must already be written.
	p.writer.Lock()
	defer p.writer.Unlock()
	p.mu.Lock()
	if p.turn == "" || p.finished || p.stop != nil {
		p.mu.Unlock()
		return ErrNotTaken
	}
	p.added[id] = false
	p.mu.Unlock()
	return json.NewEncoder(p.in).Encode(frame)
}

// waiting lists the messages Claude has not read yet.
func (p *claudeProcess) waiting() []string {
	var ids []string
	for id, read := range p.added {
		if !read {
			ids = append(ids, id)
		}
	}
	return ids
}

func (p *claudeProcess) Interrupt(turn string) error {
	return p.interrupt("Claude Code", turn, func() []any {
		p.mu.Lock()
		defer p.mu.Unlock()
		// An interrupt alone makes Claude start on the next message.
		var frames []any
		for i, id := range p.waiting() {
			frames = append(frames, params{"type": "control_request", "request_id": "cancel" + strconv.Itoa(i),
				"request": params{"subtype": "cancel_async_message", "message_uuid": id}})
		}
		return append(frames, claudeControl("stop", "interrupt"))
	})
}

func (p *claudeProcess) History(context.Context, SessionRef, string, string) (HistoryPage, error) {
	return HistoryPage{}, errors.New("open the session for history only")
}
