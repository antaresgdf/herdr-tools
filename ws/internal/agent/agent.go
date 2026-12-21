// Package agent knows how to start the coding agents ws works with: the
// flags that choose a model and an effort, for an interactive session in a
// task's space and for a one-shot answer such as a commit message.
//
// Agents change their flags between versions; this table is the one place
// that names them.
package agent

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
)

// Profile chooses an agent and, when it takes them, its model and effort.
// An empty model or effort leaves the agent's own default.
type Profile struct {
	Agent  string `json:"agent"`
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
}

// Spec is what ws knows about one agent.
type Spec struct {
	Key, Name, Program, App string
	Interactive             []Role
	Chat                    ChatAdapter
	WorkerFlags             func(context.Context, Launch, map[string]string) ([]string, error)
	Writer, Reviewer        func(Background) (string, error)
	AutoContinue            bool

	loginArgs  []string
	login      string
	signedOut  func([]byte) bool
	modelArgs  []string
	listModels func(*modelStream) ([]Model, error)
	flags      func(model, effort string) ([]string, error)
	botFlags   []string
	print      func(flags []string, out string) []string // argv after Program; prompt on stdin
	// outFile: the answer is written to the file print names, not stdout.
	outFile bool
	// parse reads the answer from stdout, which may start with what the
	// person's shell startup files print.
	parse func(stdout string) (string, error)
	help  []helpCheck
	// updateArgs: the agent's own update command (herdr-tools update); none, it has no such command.
	updateArgs []string
}

type helpCheck struct {
	args  []string
	needs []string
}

const codexBypass = "--dangerously-bypass-approvals-and-sandbox"

var noMemories = []string{"--disable", "memories", "-c", "memories.generate_memories=false"}

// Registry lists agents in display order.
var Registry = []Spec{
	{
		Key: "claude", Name: "Claude Code", Program: "claude", App: "claude-code", Chat: claudeAdapter{},
		Interactive: []Role{Worker, Task}, Writer: runClaude, Reviewer: runClaude, AutoContinue: true,
		loginArgs: []string{"auth", "status"}, login: "claude auth login", updateArgs: []string{"update"},
		signedOut: func([]byte) bool { return true },
		modelArgs: []string{"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
			"--no-session-persistence", "--strict-mcp-config", "--safe-mode"},
		listModels: claudeModels,
		flags: func(model, effort string) ([]string, error) {
			return flagPairs("--model", model, "--effort", effort), nil
		},
		botFlags: []string{"--permission-mode", "bypassPermissions"},
		print: func(flags []string, _ string) []string {
			// The system prompt replaces the person's output style and
			// instructions: they shape chat answers, not this one.
			return append([]string{"-p", "--tools", "", "--no-session-persistence", "--output-format", "json", "--system-prompt", AskSystem},
				flags...)
		},
		parse: claudeResult,
		help: []helpCheck{
			{[]string{"--help"}, []string{"--print", "--model", "--effort", "--tools", "--no-session-persistence", "--output-format", "--system-prompt", "--permission-mode", "--json-schema"}},
		},
	},
	{
		Key: "codex", Name: "Codex", Program: "codex", App: "codex", Chat: codexAdapter{}, WorkerFlags: codexWorkerFlags,
		Interactive: []Role{Worker, Task}, Writer: runCodex, Reviewer: runCodex, AutoContinue: true,
		loginArgs: []string{"login", "status"}, login: "codex login", signedOut: needsLogin.Match, updateArgs: []string{"update"},
		modelArgs:  []string{"app-server", "--listen", "stdio://"},
		listModels: codexModels,
		flags:      codexFlags,
		botFlags:   append([]string{"--no-daemon", codexBypass}, noMemories...),
		print: func(flags []string, out string) []string {
			return append(append([]string{"exec", "--ephemeral", "--sandbox", "read-only", "--skip-git-repo-check", "--color", "never", "-o", out},
				flags...), "-")
		},
		outFile: true,
		help: []helpCheck{
			{[]string{"--help"}, []string{"--model", "--config", "--no-daemon", codexBypass, "--disable"}},
			{[]string{"exec", "--help"}, []string{"--model", "--config", "--ephemeral", "--sandbox", "--skip-git-repo-check", "--color", "--output-last-message", codexBypass, "--output-schema"}},
		},
	},
	{
		Key: "pi", Name: "Pi", Program: "pi", App: "pi",
		Interactive: []Role{Worker, Task}, Writer: runPi, Reviewer: runPi,
		login:      "/login",
		modelArgs:  []string{"--mode", "rpc", "--no-session", "--no-extensions", "--no-mcp"},
		listModels: piModels,
		flags:      piFlags,
		print: func(flags []string, _ string) []string {
			return slices.Concat(piJSON, []string{"--no-tools", "--no-skills", "--system-prompt", AskSystem}, flags)
		},
		parse: piResult,
		help: []helpCheck{
			{[]string{"--help"}, []string{"--mode", "--model", "--thinking", "--no-session", "-ne", "--no-mcp", "-nc", "-nt", "-ns", "--system-prompt", "--skill", "-e"}},
		},
	},
}

func codexFlags(model, effort string) ([]string, error) {
	out := flagPairs("-m", model)
	if effort != "" {
		out = append(out, "-c", `model_reasoning_effort="`+effort+`"`)
	}
	return out, nil
}

// flagPairs returns flag, value for each pair whose value is set.
func flagPairs(pairs ...string) []string {
	var out []string
	for i := 0; i+1 < len(pairs); i += 2 {
		if pairs[i+1] != "" {
			out = append(out, pairs[i], pairs[i+1])
		}
	}
	return out
}

func (s Spec) ModelFlags() bool { return s.flags != nil }

func (p Profile) MatchesProgram(argv []string) bool {
	s, ok := Lookup(p.Agent)
	return ok && len(argv) != 0 && filepath.Base(argv[0]) == s.Program
}

// Lookup returns the spec of key.
func Lookup(key string) (Spec, bool) {
	i := slices.IndexFunc(Registry, func(s Spec) bool { return s.Key == key })
	if i < 0 {
		return Spec{}, false
	}
	return Registry[i], true
}

var (
	keyPattern    = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)
	modelPattern  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@~\[\]-]*$`)
	effortPattern = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
)

// Check validates a stored profile independently of its role.
func (p Profile) Check() error {
	if !keyPattern.MatchString(p.Agent) {
		return fmt.Errorf("agent %q: want a key such as claude or codex", p.Agent)
	}
	if p.Model != "" && !modelPattern.MatchString(p.Model) {
		return fmt.Errorf("model %q: want a name such as opus or gpt-5", p.Model)
	}
	if p.Effort != "" && !effortPattern.MatchString(p.Effort) {
		return fmt.Errorf("effort %q: want a level such as low or high", p.Effort)
	}
	if s, _ := Lookup(p.Agent); !s.ModelFlags() && (p.Model != "" || p.Effort != "") {
		return fmt.Errorf("agent %q: ws knows no model or effort flags for it; leave them empty", p.Agent)
	}
	return nil
}

type InteractiveOptions struct {
	Worker bool
}

// Interactive adds the profile and optional worker flags to Herdr's launch command.
func Interactive(p Profile, run []string, opt InteractiveOptions) ([]string, error) {
	role := Task
	if opt.Worker {
		role = Worker
	}
	if err := p.Require(role); err != nil {
		return nil, err
	}
	if len(run) == 0 {
		return nil, errors.New("no command to start the agent")
	}
	argv := slices.Clone(run)
	s, ok := Lookup(p.Agent)
	if !ok {
		return argv, nil
	}
	if opt.Worker {
		argv = append(argv, s.botFlags...)
	}
	if s.ModelFlags() {
		flags, err := s.flags(p.Model, p.Effort)
		if err != nil {
			return nil, err
		}
		argv = append(argv, flags...)
	}
	return argv, nil
}

// AskSystem is the system prompt of a one-shot answer, where the agent
// takes one.
const AskSystem = "You answer one request from a tool. Follow its instructions exactly and answer with the requested text only."

// Ask runs the agent of p once in dir with prompt on its standard input and
// returns its answer. The agent gets no tools and keeps no session. It runs
// in the person's login shell, so it finds its program and its login as in
// a terminal.
func Ask(ctx context.Context, p Profile, dir, prompt string) (string, error) {
	if err := p.Require(Commit); err != nil {
		return "", err
	}
	s, _ := Lookup(p.Agent)
	out := ""
	if s.outFile {
		f, err := os.CreateTemp("", "ws-agent-*.txt")
		if err != nil {
			return "", fmt.Errorf("answer file: %w", err)
		}
		out = f.Name()
		_ = f.Close()
		defer func() { _ = os.Remove(out) }()
	}
	flags, err := s.flags(p.Model, p.Effort)
	if err != nil {
		return "", err
	}
	argv := append([]string{s.Program}, s.print(flags, out)...)
	cmd := loginShell(ctx, argv)
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(prompt)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", fmt.Errorf("%s gave no answer in time: %w", s.Name, ctx.Err())
		}
		return "", fmt.Errorf("%s failed: %w: %s", s.Name, err, lastLine(stderr.String(), stdout.String()))
	}
	var answer string
	if s.parse != nil {
		a, err := s.parse(stdout.String())
		if err != nil {
			return "", fmt.Errorf("%s: %w", s.Name, err)
		}
		answer = a
	}
	if s.outFile {
		data, err := os.ReadFile(out)
		if err != nil {
			return "", fmt.Errorf("read the answer of %s: %w", s.Name, err)
		}
		answer = string(data)
	}
	return answer, nil
}

// RunGroup gives background commands a private controlling terminal. Losing
// the master on a daemon crash sends SIGHUP without changing standard I/O.
func RunGroup(ctx context.Context, cmd *exec.Cmd) error {
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer master.Close()
	name, err := unlockPTY(master.Fd())
	if err != nil {
		return err
	}
	tty, err := os.OpenFile(name, os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return err
	}
	defer tty.Close()
	cmd.ExtraFiles = []*os.File{tty}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 3}
	cmd.Cancel = nil
	// A detached child can keep the pipes open after the group leader exits.
	var readers, writers []*os.File
	var copies sync.WaitGroup
	for _, stream := range []*io.Writer{&cmd.Stdout, &cmd.Stderr} {
		dst := *stream
		if _, file := dst.(*os.File); file || dst == nil {
			continue
		}
		var r, w *os.File
		r, w, err = os.Pipe()
		if err != nil {
			break
		}
		readers, writers = append(readers, r), append(writers, w)
		if cmd.Stdout == cmd.Stderr {
			cmd.Stderr = w
		}
		*stream = w
		copies.Go(func() {
			defer r.Close()
			io.Copy(dst, r)
		})
	}
	if err == nil {
		err = cmd.Start()
	}
	for _, w := range writers {
		w.Close()
	}
	if err != nil {
		copies.Wait()
		return err
	}
	go io.Copy(io.Discard, master)
	defer context.AfterFunc(ctx, func() {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		for _, r := range readers {
			r.Close()
		}
	})()
	err = cmd.Wait()
	copies.Wait()
	return cmp.Or(ctx.Err(), err)
}

// loginShell runs argv through the person's interactive login shell, as
// Herdr starts agents: a GUI app's PATH often lacks the folders agents live
// in, such as ~/.local/bin, and startup files set it.
func loginShell(ctx context.Context, argv []string) *exec.Cmd {
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/sh"
	}
	// The arguments stay as given: the shell parses only the fixed script.
	script := `exec "$0" "$@"`
	if filepath.Base(shell) == "fish" {
		script = "exec $argv"
	}
	return exec.CommandContext(ctx, shell, append([]string{"-ilc", script}, argv...)...)
}

// claudeResult reads the result claude -p --output-format json prints last:
// one object, or in newer versions an array of messages that ends with it.
func claudeResult(stdout string) (string, error) {
	return parseClaude(stdout, false)
}

var errNoResult = errors.New("no JSON result in its output")

func parseClaude(stdout string, structured bool) (string, error) {
	type result struct {
		Type    string          `json:"type"`
		Result  string          `json:"result"`
		IsError bool            `json:"is_error"`
		Output  json.RawMessage `json:"structured_output"`
	}
	lines := strings.Split(strings.TrimSpace(stdout), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		var list []result
		var one result
		switch {
		case strings.HasPrefix(line, "[") && json.Unmarshal([]byte(line), &list) == nil:
		case strings.HasPrefix(line, "{") && json.Unmarshal([]byte(line), &one) == nil:
			list = []result{one}
		default:
			continue
		}
		for k := len(list) - 1; k >= 0; k-- {
			r := list[k]
			if r.Type != "" && r.Type != "result" {
				continue
			}
			if r.IsError {
				return "", errors.New(cmp.Or(r.Result, "the agent reported an error"))
			}
			if structured {
				return string(r.Output), nil
			}
			return r.Result, nil
		}
	}
	return "", errNoResult
}

func lastLine(texts ...string) string {
	for _, text := range texts {
		lines := strings.Split(strings.TrimSpace(text), "\n")
		if last := strings.TrimSpace(lines[len(lines)-1]); last != "" {
			return last
		}
	}
	return "no output"
}

type LoginStatus struct {
	Agent  string `json:"agent"`
	Status string `json:"status"`
	Login  string `json:"login,omitempty"`
	Error  string `json:"error,omitempty"`
}

func (s Spec) CheckLogin(ctx context.Context) LoginStatus {
	if s.loginArgs == nil {
		return LoginStatus{Agent: s.Key, Status: "unavailable", Login: s.login}
	}
	cmd := loginShell(ctx, s.probeArgs(s.loginArgs))
	var stderr modelLog
	cmd.Stderr = &stderr
	err := RunGroup(ctx, cmd)
	r := LoginStatus{Agent: s.Key}
	ee, _ := err.(*exec.ExitError)
	switch {
	case ctx.Err() != nil:
		r.Status, r.Error = "error", ctx.Err().Error()
	case err == nil:
		r.Status = "signed_in"
	case ee != nil && ee.ExitCode() == 127:
		r.Status = "not_installed"
	case ee != nil && ee.ExitCode() == 1 && s.signedOut(stderr):
		r.Status, r.Login = "signed_out", s.login
	default:
		r.Status = "error"
		r.Error = cmp.Or(strings.TrimSpace(string(stderr)), fmt.Sprintf("%s %s: %v", s.Program, strings.Join(s.loginArgs, " "), err))
	}
	return r
}

// Probe is what Probes found about one agent.
type Probe struct {
	Key       string
	Installed bool
	Missing   []string // flags absent from the command's help
	Err       error    // the help could not be read
}

// ProbeCommand keeps the interactive shell from taking over the caller's terminal.
func ProbeCommand(ctx context.Context, argv []string) *exec.Cmd {
	cmd := loginShell(ctx, argv)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd
}

// A missing program's exit status varies between shells.
func (s Spec) probeArgs(args []string) []string {
	return append([]string{"sh", "-c", `command -v "$0" >/dev/null || exit 127; exec "$0" "$@"`, s.Program}, args...)
}

// Probes checks the flags of each command against its own help.
func Probes(ctx context.Context) []Probe {
	var out []Probe
	for _, s := range Registry {
		out = append(out, s.Probe(ctx))
	}
	return out
}

func (s Spec) Probe(ctx context.Context) Probe {
	pr := Probe{Key: s.Key}
	for _, h := range s.help {
		cmd := ProbeCommand(ctx, s.probeArgs(h.args))
		var stdout bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stdout
		err := cmd.Run()
		var ee *exec.ExitError
		if !pr.Installed && errors.As(err, &ee) && ee.ExitCode() == 127 {
			break
		}
		pr.Installed = true
		if err != nil {
			pr.Err = fmt.Errorf("%s %s: %w", s.Program, strings.Join(h.args, " "), err)
			break
		}
		help := strings.Fields(stdout.String())
		for _, flag := range h.needs {
			if !slices.Contains(help, flag) && !slices.Contains(pr.Missing, flag) {
				pr.Missing = append(pr.Missing, flag)
			}
		}
	}
	return pr
}
