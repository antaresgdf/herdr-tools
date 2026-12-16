package agent

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestInteractive(t *testing.T) {
	cases := []struct {
		p    Profile
		run  []string
		want []string
	}{
		{Profile{Agent: "claude", Model: "opus", Effort: "high"}, []string{"/bin/claude"}, []string{"/bin/claude", "--model", "opus", "--effort", "high"}},
		{Profile{Agent: "claude"}, []string{"claude"}, []string{"claude"}},
		{Profile{Agent: "codex", Model: "gpt-5", Effort: "xhigh"}, []string{"codex"}, []string{"codex", "-m", "gpt-5", "-c", `model_reasoning_effort="xhigh"`}},
		{Profile{Agent: "codex"}, []string{"codex"}, []string{"codex"}},
		{Profile{Agent: "pi"}, []string{"pi"}, []string{"pi"}},
		{Profile{Agent: "gemini"}, []string{"gemini", "--yolo"}, []string{"gemini", "--yolo"}},
	}
	for _, c := range cases {
		got, err := Interactive(c.p, c.run, InteractiveOptions{})
		if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Fatalf("%+v: %q %v", c.p, got, err)
		}
	}
}

func TestInteractiveWorker(t *testing.T) {
	data := t.TempDir()
	t.Setenv("XDG_DATA_HOME", data)
	guard := filepath.Join(data, "herdr-tools", "pi-guard.js")
	cases := []struct {
		p    Profile
		want []string
	}{
		{Profile{Agent: "claude"}, []string{"claude", "--permission-mode", "bypassPermissions"}},
		{Profile{Agent: "claude", Model: "opus", Effort: "high"},
			[]string{"claude", "--permission-mode", "bypassPermissions", "--model", "opus", "--effort", "high"}},
		{Profile{Agent: "codex"},
			[]string{"codex", "--no-daemon", "--dangerously-bypass-approvals-and-sandbox", "--disable", "memories", "-c", "memories.generate_memories=false"}},
		{Profile{Agent: "codex", Model: "gpt-5", Effort: "xhigh"},
			[]string{"codex", "--no-daemon", "--dangerously-bypass-approvals-and-sandbox", "--disable", "memories", "-c", "memories.generate_memories=false",
				"-m", "gpt-5", "-c", `model_reasoning_effort="xhigh"`}},
		{Profile{Agent: "pi", Model: "lab/plain", Effort: "high"}, []string{"pi", "--model", "lab/plain", "--thinking", "high", "--extension", guard}},
	}
	for _, c := range cases {
		got, err := Interactive(c.p, []string{c.p.Agent}, InteractiveOptions{Worker: true})
		if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%+v: got %q %v, want %q", c.p, got, err, c.want)
		}
	}
}

func TestPiGuardWriteFailure(t *testing.T) {
	data := t.TempDir()
	t.Setenv("XDG_DATA_HOME", data)
	if err := os.WriteFile(filepath.Join(data, "herdr-tools"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	log := fakeAgents(t)
	p := Profile{Agent: "pi", Model: "lab/plain"}
	_, task := Interactive(p, []string{"pi"}, InteractiveOptions{})
	_, ask := Ask(t.Context(), p, data, "prompt")
	_, writer := Run(t.Context(), p, data, "prompt", nil, "")
	for _, err := range []error{task, ask, writer} {
		if err == nil || !strings.Contains(err.Error(), "Pi model guard") {
			t.Errorf("want guard write error, got %v", err)
		}
	}
	if _, err := os.Stat(log); !os.IsNotExist(err) {
		t.Fatal("Pi started")
	}
}

func TestCheck(t *testing.T) {
	bad := []Profile{
		{},
		{Agent: "Claude"},
		{Agent: "pi", Model: "~alias"},
		{Agent: "claude", Model: "--dangerously"},
		{Agent: "claude", Effort: "High"},
		{Agent: "claude", Model: "a b"},
		{Agent: "gemini", Model: "x"},
	}
	for _, p := range bad {
		if p.Check() == nil {
			t.Fatalf("%+v: want error", p)
		}
	}
	for _, p := range []Profile{{Agent: "claude", Model: "claude-opus-5-5[1m]", Effort: "max"}, {Agent: "codex", Effort: "ultra"}, {Agent: "gemini"}} {
		if err := p.Check(); err != nil {
			t.Fatalf("%+v: %v", p, err)
		}
	}
}

// fakeAgents puts scripts on PATH that record their arguments and stdin.
func fakeAgents(t *testing.T) string {
	t.Helper()
	bin := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write("claude", `if [ "$*" = "--help" ]; then
  [ "$(ps -o pgid= -p $$)" -eq "$$" ] || exit 1
  echo "$WS_TEST_CLAUDE_HELP"
  exit
fi
printf '%s\n' "$@" > "$WS_TEST_LOG"; cat > "$WS_TEST_LOG.in"
echo "startup noise from a profile"
printf '%s\n' '{"type":"result","is_error":false,"result":"Add the thing\n\nBecause."}'
`)
	write("codex", `case "$*" in
  --help) echo "$WS_TEST_CODEX_HELP"; exit ;;
  "exec --help") echo "$WS_TEST_EXEC_HELP"; exit ;;
esac
printf '%s\n' "$@" > "$WS_TEST_LOG"; cat > "$WS_TEST_LOG.in"
out=""; prev=""
for a in "$@"; do [ "$prev" = "-o" ] && out="$a"; prev="$a"; done
printf '%s' "$out" > "$WS_TEST_LOG.out"
printf 'Fix it' > "$out"
echo "progress on stdout"
`)
	write("pi", `if [ "$*" = "--help" ]; then
  echo "--mode --model --thinking --no-session --no-tools, -nt --no-extensions, -ne --no-mcp --no-skills, -ns --no-context-files, -nc --system-prompt --skill --extension, -e --session"
  exit
fi
printf '%s\n' "$@" > "$WS_TEST_LOG"; cat > "$WS_TEST_LOG.in"
echo "shell greeting"
printf '%s\n' "$PI_EVENTS"
`)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Setenv("SHELL", "/bin/sh")
	log := filepath.Join(t.TempDir(), "log")
	t.Setenv("WS_TEST_LOG", log)
	return log
}

func TestAsk(t *testing.T) {
	log := fakeAgents(t)
	ctx := context.Background()
	got, err := Ask(ctx, Profile{Agent: "claude", Model: "haiku", Effort: "low"}, t.TempDir(), "the prompt")
	if err != nil || got != "Add the thing\n\nBecause." {
		t.Fatalf("claude: %q %v", got, err)
	}
	args, _ := os.ReadFile(log)
	in, _ := os.ReadFile(log + ".in")
	if want := "-p\n--tools\n\n--no-session-persistence\n--output-format\njson\n--system-prompt\n" + AskSystem + "\n--model\nhaiku\n--effort\nlow\n"; string(args) != want || string(in) != "the prompt" {
		t.Fatalf("claude args %q stdin %q", args, in)
	}
	got, err = Ask(ctx, Profile{Agent: "codex", Model: "gpt-5", Effort: "low"}, t.TempDir(), "p")
	if err != nil || got != "Fix it" {
		t.Fatalf("codex: %q %v", got, err)
	}
	args, _ = os.ReadFile(log)
	in, _ = os.ReadFile(log + ".in")
	out, _ := os.ReadFile(log + ".out")
	want := "exec\n--ephemeral\n--sandbox\nread-only\n--skip-git-repo-check\n--color\nnever\n-o\n" + string(out) + "\n-m\ngpt-5\n-c\nmodel_reasoning_effort=\"low\"\n-\n"
	if string(args) != want || string(in) != "p" {
		t.Fatalf("codex args %q stdin %q", args, in)
	}
	if _, err := Ask(ctx, Profile{Agent: "gemini"}, t.TempDir(), "p"); err == nil {
		t.Fatal("an agent without print flags must be refused")
	}
}

func TestPiAnswer(t *testing.T) {
	data := t.TempDir()
	t.Setenv("XDG_DATA_HOME", data)
	log := fakeAgents(t)
	const stop = `{"type":"turn_end","message":{"role":"assistant","stopReason":"stop","content":[{"type":"thinking","thinking":"private"},{"type":"text","text":"Fix it"},{"type":"text","text":"\nWhy."}]},"toolResults":[]}
`
	const settled = `{"type":"agent_settled","aborted":false}`
	const failure = `{"type":"turn_end","message":{"role":"assistant","stopReason":"error","errorMessage":"provider failed"}}
`
	p := Profile{Agent: "pi", Model: "lab/family/reason:7b", Effort: "high"}
	for _, tc := range []struct{ name, events, want string }{
		{"retry", failure + `{"type":"agent_end"}
{"type":"agent_start"}
{"type":"message_end","message":{"role":"system","content":"ignore"}}
` + stop + settled, ""},
		{"length", strings.Replace(stop, `"stop"`, `"length"`, 1) + settled, "length"},
		{"error", failure + settled, "provider failed"},
		{"late error", stop + failure + settled, "provider failed"},
		{"aborted", strings.Replace(stop, `"stop"`, `"aborted"`, 1) + settled, "aborted"},
		{"canceled", stop + `{"type":"agent_settled","aborted":true}`, "aborted"},
		{"unfinished", stop, "settled"},
		{"tool", strings.Replace(stop, "thinking", "toolCall", 1) + settled, "tool"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PI_EVENTS", tc.events)
			got, err := Ask(t.Context(), p, t.TempDir(), "the prompt")
			if tc.want != "" {
				if err == nil || !strings.Contains(err.Error(), tc.want) || got != "" {
					t.Fatalf("%q, %v", got, err)
				}
				return
			}
			args, _ := os.ReadFile(log)
			in, _ := os.ReadFile(log + ".in")
			want := "--mode\njson\n--no-session\n--no-extensions\n--no-mcp\n--no-context-files\n--no-tools\n--no-skills\n--system-prompt\n" + AskSystem + "\n--model\nlab/family/reason:7b\n--thinking\nhigh\n--extension\n" + filepath.Join(data, "herdr-tools", "pi-guard.js") + "\n"
			if err != nil || got != "Fix it\n\nWhy." || string(args) != want || string(in) != "the prompt" {
				t.Fatalf("%q, %v, args %q stdin %q", got, err, args, in)
			}
		})
	}
}

func TestProbes(t *testing.T) {
	fakeAgents(t)
	const claude = "--print --model --effort --tools --no-session-persistence --output-format --system-prompt"
	const codex = "--model --config"
	const bot = "--no-daemon --dangerously-bypass-approvals-and-sandbox --disable"
	const exec = "--model --config --ephemeral --sandbox --skip-git-repo-check --color --output-last-message"
	t.Setenv("WS_TEST_CLAUDE_HELP", claude+" --permission-mode --json-schema --settings --resume")
	t.Setenv("WS_TEST_CODEX_HELP", codex+" "+bot+" resume")
	t.Setenv("WS_TEST_EXEC_HELP", exec+" --dangerously-bypass-approvals-and-sandbox --output-schema")
	want := []Probe{{Key: "claude", Installed: true}, {Key: "codex", Installed: true}, {Key: "pi", Installed: true}}
	if got := Probes(context.Background()); !reflect.DeepEqual(got, want) {
		t.Fatalf("complete help: %+v", got)
	}

	// A flag listed only by the wrong command is still missing.
	t.Setenv("WS_TEST_CLAUDE_HELP", claude+" --settings-file --resume-session")
	t.Setenv("WS_TEST_CODEX_HELP", codex+" --ephemeral --resume")
	t.Setenv("WS_TEST_EXEC_HELP", strings.Replace(exec, "--ephemeral", bot, 1))
	want[0].Missing = []string{"--permission-mode", "--json-schema"}
	want[1].Missing = append(strings.Fields(bot), "--ephemeral", "--output-schema")
	if got := Probes(context.Background()); !reflect.DeepEqual(got, want) {
		t.Fatalf("incomplete help: got %+v, want %+v", got, want)
	}
}

func TestClaudeResultError(t *testing.T) {
	if _, err := claudeResult(`{"is_error":true,"result":"Not logged in"}`); err == nil || err.Error() != "Not logged in" {
		t.Fatalf("%v", err)
	}
	got, err := claudeResult("noise\n" + `[{"type":"system"},{"type":"assistant","result":"x"},{"type":"result","result":"Add y"}]`)
	if err != nil || got != "Add y" {
		t.Fatalf("array: %q %v", got, err)
	}
	if _, err := claudeResult("plain text"); err == nil {
		t.Fatal("want an error without JSON")
	}
}
