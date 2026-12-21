package agent

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
)

const questionFeature = "default_mode_request_user_input"

func (d *Diagnosis) fail(code, message, action string) error {
	d.Code, d.Message, d.Action = code, message, action
	return d
}

func (a codexAdapter) Probe(ctx context.Context, l Launch) Diagnosis {
	l.BotID, l.ConversationID, l.RunID, l.Attempt = "probe", "probe", "probe", 1
	_, d := a.prepare(ctx, l, true, l.attemptEnv())
	return d
}

func codexWorkerFlags(ctx context.Context, l Launch, fields map[string]string) ([]string, error) {
	_, d := (codexAdapter{}).prepare(ctx, l, true, fields)
	if d.Code != "" {
		return nil, &d
	}
	return codexEnvFlags(fields), nil
}

func (a codexAdapter) Start(ctx context.Context, l Launch) (Process, error) {
	if !l.HistoryOnly && (l.BotID == "" || l.ConversationID == "" || l.RunID == "" || l.Attempt < 1) {
		return nil, errors.New("missing chat attempt address")
	}
	if l.HistoryOnly && l.Resume.ID == "" {
		return nil, errors.New("history requires a session")
	}
	p, d := a.prepare(ctx, l, false, l.attemptEnv())
	if p == nil {
		return nil, &d
	}
	return p, nil
}

func (codexAdapter) prepare(ctx context.Context, l Launch, probe bool, fields map[string]string) (*codexProcess, Diagnosis) {
	d := Diagnosis{Stage: "cli", Login: "unknown"}
	if err := ctx.Err(); err != nil {
		d.fail("canceled", err.Error(), "")
		return nil, d
	}

	p, err := startCodex(ctx, l, fields)
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			d.fail("not_installed", "Codex is not on PATH.", "Install Codex CLI.")
		} else {
			d.fail("launch", err.Error(), "Check the folder and the CLI.")
		}
		return nil, d
	}
	if l.OnStart != nil {
		err = l.OnStart(p.cmd.Process.Pid)
	}
	if err == nil {
		err = p.inspect(ctx, &d, fields)
	}
	if err == nil && !probe {
		err = p.open(ctx, &d)
		if err == nil {
			go p.publish(ctx)
			return p, d
		}
	}
	if err != nil && d.Code == "" {
		d.fail("incompatible", err.Error(), "Check the Codex CLI version and configuration.")
	}
	p.CloseInput()
	p.Wait()
	p.mu.Lock()
	p.openWarnings(&d)
	p.mu.Unlock()
	return nil, d
}

// Startup notifications arrive on the reader before the event stream is published.
func (p *codexProcess) openWarnings(d *Diagnosis) {
	p.queue = slices.DeleteFunc(p.queue, func(e ChatEvent) bool {
		if e.Kind != Warning {
			return false
		}
		d.Warnings = append(d.Warnings, e.Text)
		return true
	})
}

type shellPolicy struct {
	Inherit     string
	IncludeOnly []string `json:"include_only"`
	Exclude     []string
	Filters     map[string]string
	Set         map[string]string
}

func (p *codexProcess) checkEnvironment(ctx context.Context, d *Diagnosis, policy shellPolicy, fields map[string]string) error {
	_, pathSet := policy.Set["PATH"]
	_, homeSet := policy.Set["HOME"]
	if len(fields) == 0 || p.launch.Project || policy.Inherit != "none" && len(policy.IncludeOnly)+len(policy.Exclude)+len(policy.Filters) == 0 && !pathSet && !homeSet {
		return nil
	}
	cli := p.launch.program("herdr-bots")
	var home string
	for _, pair := range p.cmd.Env {
		if value, ok := strings.CutPrefix(pair, "HOME="); ok {
			home = value
		}
	}
	script := `test "$(command -v herdr-bots)" -ef "$1" && test "$HOME" -ef "$2"`
	args := []string{cli, home}
	for key, value := range fields {
		args = append(args, value)
		script += fmt.Sprintf(` && test "$%s" = "$%d"`, key, len(args))
	}
	cmd := append([]string{"/bin/sh", "-c", script, "herdr-bots"}, args...)
	var result struct{ ExitCode int }
	if err := p.call(ctx, "command/exec", params{"command": cmd, "cwd": p.launch.Dir}, &result); err != nil {
		return d.fail("command_exec", "Codex environment check failed: "+err.Error(), "Check the Codex app-server and retry.")
	}
	if result.ExitCode != 0 {
		return d.fail("shell_environment_policy", "Codex shell_environment_policy blocks bot commands. Allow HERDR_*, HOME and PATH to herdr-bots.",
			"Check inherit, include_only, exclude, filters and set in Codex config.toml.")
	}
	return nil
}

func (p *codexProcess) inspect(ctx context.Context, d *Diagnosis, fields map[string]string) error {
	d.Stage = "initialize"
	var init struct{ UserAgent string }
	if err := p.call(ctx, "initialize", params{"clientInfo": params{"name": "herdr_tools", "version": "1"},
		"capabilities": params{"experimentalApi": true}}, &init); err != nil {
		return err
	}
	_, version, _ := strings.Cut(init.UserAgent, "/")
	d.Version, _, _ = strings.Cut(version, " ")
	if d.Version == "" {
		return errors.New("missing Codex CLI version")
	}
	if err := p.write(params{"method": "initialized"}); err != nil {
		return err
	}
	d.Stage = "account"
	var account struct {
		Account            *struct{}
		RequiresOpenaiAuth *bool
	}
	if err := p.call(ctx, "account/read", params{}, &account); err != nil {
		return err
	}
	d.AuthRequired = account.RequiresOpenaiAuth
	d.Stage = "config"
	var reply struct {
		Config struct {
			Policy    shellPolicy `json:"shell_environment_policy"`
			Model     string
			Effort    string `json:"model_reasoning_effort"`
			Provider  string `json:"model_provider"`
			Providers map[string]struct {
				EnvKey string `json:"env_key"`
			} `json:"model_providers"`
			Approval json.RawMessage `json:"approval_policy"`
			Sandbox  json.RawMessage `json:"sandbox_mode"`
			Profile  json.RawMessage `json:"default_permissions"`
		}
	}
	if err := p.call(ctx, "config/read", params{"cwd": p.launch.Dir}, &reply); err != nil {
		return err
	}
	cfg := reply.Config
	set := func(v json.RawMessage) bool { return len(v) > 0 && string(v) != "null" }
	p.ownApproval, p.ownSandbox = set(cfg.Approval), set(cfg.Sandbox) || set(cfg.Profile)
	if err := p.checkEnvironment(ctx, d, cfg.Policy, fields); err != nil {
		return err
	}
	if fields["HERDR_BOT_WORKER"] != "" {
		return nil
	}
	// config/read leaves the built-in OpenAI provider unset.
	d.Provider = cmp.Or(cfg.Provider, "openai")
	if d.AuthRequired == nil {
		return errors.New("missing authentication requirements")
	}
	d.Stage = "account"
	if key := cfg.Providers[d.Provider].EnvKey; key != "" {
		d.AuthRequired = new(true)
		if !slices.ContainsFunc(p.cmd.Env, func(pair string) bool {
			k, v, _ := strings.Cut(pair, "=")
			return k == key && strings.TrimSpace(v) != ""
		}) {
			d.Login = "signed_out"
			return d.fail("signed_out", "Missing provider environment variable "+key+".", "Set "+key+" for the bot.")
		}
		d.Login = "signed_in"
	} else if account.Account != nil {
		d.Login = "signed_in"
	} else if *d.AuthRequired {
		d.Login = "signed_out"
		return d.fail("signed_out", "Codex requires sign-in.", "Run codex login.")
	} else {
		d.Login = "not_required"
	}

	d.Stage = "capabilities"
	var enabled bool
	args := params{}
	for {
		var features struct {
			Data []struct {
				Name    string
				Enabled bool
			}
			NextCursor string
		}
		if err := p.call(ctx, "experimentalFeature/list", args, &features); err != nil {
			d.Warnings = append(d.Warnings, "Could not check Codex questions: "+err.Error())
			break
		}
		for _, f := range features.Data {
			if f.Name == questionFeature {
				enabled = f.Enabled
			}
		}
		if enabled {
			d.Capabilities = append(d.Capabilities, "questions")
			break
		}
		if features.NextCursor == "" {
			d.Warnings = append(d.Warnings, "Codex questions are unavailable in Default mode.")
			break
		}
		args["cursor"] = features.NextCursor
	}
	d.Stage = "model"
	models, _, err := listCodexModels(func(_ int, args params, result any) error { return p.call(ctx, "model/list", args, result) })
	if err != nil {
		return err
	}
	profile := p.launch.Profile
	id := cmp.Or(profile.Model, cfg.Model)
	for _, m := range models {
		if id == "" && m.Default {
			id = m.ID
		}
		if id == "" || m.ID != id {
			continue
		}
		effort := cmp.Or(profile.Effort, cfg.Effort, m.DefaultEffort)
		if effort == "" || !slices.ContainsFunc(m.Efforts, func(e Effort) bool { return e.ID == effort }) {
			return d.fail("unknown_effort", fmt.Sprintf("Cannot confirm effort %q for %s.", effort, id), "Choose a supported effort.")
		}
		if !slices.Contains(m.modalities, "text") {
			return errors.New("model does not advertise text input")
		}
		p.images = slices.Contains(m.modalities, "image")
		if p.images {
			d.Capabilities = append(d.Capabilities, "image")
		}
		d.Capabilities = append(d.Capabilities, "add")
		d.ModelName = m.Name
		p.actual = Profile{Agent: "codex", Model: id, Effort: effort}
		break
	}
	if id == "" {
		return d.fail("unknown_model", "Codex did not report a default model.", "Choose a model.")
	}
	if p.actual.Model == "" {
		d.Warnings = append(d.Warnings, fmt.Sprintf("Codex did not list model %q. Using the specified ID.", id))
		p.actual = Profile{Agent: "codex", Model: id, Effort: cmp.Or(profile.Effort, cfg.Effort)}
	}
	d.ActualProfile = p.actual
	if err := p.hooks(ctx, d, params{"cwds": []string{p.launch.Dir}}); err != nil {
		return err
	}
	d.Stage = "ready"
	return nil
}

func (p *codexProcess) hooks(ctx context.Context, d *Diagnosis, args params) error {
	d.Stage = "hooks"
	var list struct {
		Data []struct {
			Hooks    []struct{ EventName, TrustStatus string }
			Warnings []string
			Errors   []struct{ Message string }
		}
	}
	if err := p.call(ctx, "hooks/list", args, &list); err != nil {
		return err
	}
	for _, row := range list.Data {
		d.Warnings = append(d.Warnings, row.Warnings...)
		for _, e := range row.Errors {
			d.Warnings = append(d.Warnings, e.Message)
		}
		for _, h := range row.Hooks {
			if h.TrustStatus == "untrusted" {
				d.Warnings = append(d.Warnings, "Codex does not trust hook "+h.EventName)
			}
		}
	}
	return nil
}

func (p *codexProcess) open(ctx context.Context, d *Diagnosis) error {
	l := p.launch
	d.Stage = "open"
	method := "thread/start"
	args := params{"cwd": l.Dir, "model": p.actual.Model}
	if !l.Ask {
		args["sandbox"], args["approvalPolicy"] = "danger-full-access", "never"
	} else {
		// What Codex uses in a trusted folder: the owner has confirmed this one.
		if !p.ownSandbox {
			args["sandbox"] = "workspace-write"
		}
		if !p.ownApproval {
			args["approvalPolicy"] = "on-request"
		}
	}
	if p.actual.Effort != "" {
		args["config"] = params{"model_reasoning_effort": p.actual.Effort}
	}
	if ref := l.Resume; ref.ID != "" {
		if ref.Agent != "codex" || ref.Provider != "" && ref.Provider != d.Provider {
			return d.fail("session_mismatch", "Agent or provider changed.", "Start a new session.")
		}
		method = "thread/resume"
		args["threadId"], args["excludeTurns"] = ref.ID, true
	} else {
		args["ephemeral"] = false
	}
	var r struct {
		Thread                                     struct{ ID, Path string }
		Model, ModelProvider, ReasoningEffort, Cwd string
		ApprovalPolicy                             json.RawMessage // a name or granular rules
		Sandbox                                    struct{ Type string }
	}
	if err := p.call(ctx, method, args, &r); err != nil {
		if l.Resume.ID != "" {
			return d.fail("resume_failed", err.Error(), "Check the saved session.")
		}
		return err
	}
	actual := Profile{Agent: "codex", Model: r.Model, Effort: r.ReasoningEffort}
	if p.actual.Effort == "" {
		p.actual.Effort = actual.Effort
	}
	if r.Thread.ID == "" || l.Resume.ID != "" && r.Thread.ID != l.Resume.ID || r.ModelProvider != d.Provider ||
		actual != p.actual || !l.Ask && (string(r.ApprovalPolicy) != `"never"` || r.Sandbox.Type != "dangerFullAccess") || r.Cwd != l.Dir {
		return d.fail("session_mismatch", fmt.Sprintf("Unexpected Codex session %q, %s/%s (%s), %s, %s, %s.",
			r.Thread.ID, r.ModelProvider, r.Model, r.ReasoningEffort, r.Cwd, r.ApprovalPolicy, r.Sandbox.Type), "Check the session and profile.")
	}
	if err := p.hooks(ctx, d, params{"threadId": r.Thread.ID}); err != nil {
		return err
	}
	p.mu.Lock()
	p.session = SessionRef{Agent: "codex", ID: r.Thread.ID, Path: r.Thread.Path, Provider: r.ModelProvider}
	p.mu.Unlock()
	var history *HistoryPage
	if l.Resume.ID != "" && !l.HistoryOnly {
		d.Stage = "history"
		page, err := p.History(ctx, p.session, "", "")
		if err != nil {
			return err
		}
		if len(page.Turns) == 0 || l.NativeTurn != "" && page.Turns[0].NativeTurn != l.NativeTurn || page.Turns[0].Result.Kind == "" {
			return d.fail("history_mismatch", "Cannot confirm the last turn.", "Check the saved session.")
		}
		history = &page
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.readErr != nil {
		return p.readErr
	}
	d.Stage = "ready"
	d.ActualProfile = actual
	p.openWarnings(d)
	p.emit(ChatEvent{Kind: Opened, Actual: actual, Diagnosis: d, History: history})
	return nil
}
