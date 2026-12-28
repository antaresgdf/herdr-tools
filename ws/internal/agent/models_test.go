package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func fakeModels(t *testing.T, key, script string) (Spec, string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("SHELL", "/bin/sh")
	s, _ := Lookup(key)
	s.Program = filepath.Join(dir, key)
	if script != "" {
		if err := os.WriteFile(s.Program, []byte("#!/bin/sh\nset -e\n"+script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	return s, dir
}

func TestModels(t *testing.T) {
	for _, tc := range []struct {
		key, script string
		want        []Model
		current     *AgentDefault
	}{
		{"pi", `
[ "$*" = "--mode rpc --no-session --no-extensions --no-mcp" ]
read -r req
case "$req" in *'"type":"get_available_models"'*) ;; *) exit 2;; esac
echo '{"type":"response","id":"1","command":"get_available_models","success":true,"data":{"models":[{"provider":"lab","id":"family/reason:7b","name":"Reason"},{"provider":"lab","id":"plain","name":"Plain"},{"provider":"lab","id":"bad id","name":"Skip"},{"provider":"openrouter","id":"~lab/plain","name":"Plain"},{"provider":"other","id":"plain","name":"Other"}]}}'
read -r req
case "$req" in *'"type":"get_state"'*) ;; *) exit 5;; esac
echo '{"type":"response","id":"0","command":"get_state","success":true,"data":{"model":{"provider":"other","id":"plain"},"thinkingLevel":"xhigh"}}'
for pair in lab/family/reason:7b lab/plain openrouter/~lab/plain other/plain; do
  read -r req
  provider=$(printf %s "$pair" | cut -d/ -f1)
  model=$(printf %s "$pair" | cut -d/ -f2-)
  case "$pair" in
    lab/family/*) id=2; levels='"off","high","max"';;
    lab/plain) id=4; levels='"off"';;
    openrouter/~lab/plain) id=8; levels='"off"';;
    other/plain) id=10; levels='"low","xhigh"';;
  esac
  case "$req" in *'"modelId":"'"$model"'"'*'"provider":"'"$provider"'"'*'"type":"set_model"'*) ;; *) exit 3;; esac
  echo '{"type":"thinking_level_changed","level":"off"}'
  echo '{"type":"response","id":"0","command":"set_model","success":false}'
  echo '{"type":"response","id":"'"$id"'","command":"set_model","success":true,"data":{"provider":"'"$provider"'","id":"'"$model"'"}}'
  read -r req
  case "$req" in *'"type":"get_available_thinking_levels"'*) ;; *) exit 4;; esac
  echo '{"type":"response","id":"'"$((id+1))"'","command":"get_available_thinking_levels","success":true,"data":{"levels":['"$levels"']}}'
done
`, []Model{
			{ID: "lab/family/reason:7b", Name: "Reason", Efforts: []Effort{{ID: "off"}, {ID: "high"}, {ID: "max"}}},
			{ID: "lab/plain", Name: "Plain"},
			{ID: "openrouter/~lab/plain", Name: "Plain"},
			{ID: "other/plain", Name: "Other", Efforts: []Effort{{ID: "low"}, {ID: "xhigh"}}},
		}, &AgentDefault{Model: "other/plain", Effort: "xhigh"}},
		{"pi", `
read -r req
echo 'Warning: No models available. Use /login' >&2
echo '{"type":"response","id":"1","command":"get_available_models","success":true,"data":{"models":[]}}'
`, []Model{}, nil},
		{"codex", `
[ "$*" = "app-server --listen stdio://" ]
echo 'shell greeting'
read -r init
case "$init" in *'"method":"initialize"'*) ;; *) exit 2;; esac
echo '{"method":"event"}'
echo '{"id":0,"result":{}}'
read -r ready
case "$ready" in *'"method":"initialized"'*) ;; *) exit 3;; esac
read -r first
case "$first" in *'"method":"model/list"'*'"includeHidden":false'*) ;; *) exit 4;; esac
echo '{"id":7,"error":{"message":"other request"}}'
echo '{"id":1,"result":{"data":[{"id":"internal","model":"z","displayName":"Z","description":"fast","isDefault":true,"defaultReasoningEffort":"max","supportedReasoningEfforts":[{"reasoningEffort":"max","description":"deep"},{"reasoningEffort":"low"}]}],"nextCursor":"page two"}}'
read -r next
case "$next" in *'"method":"model/list"'*'"cursor":"page two"'*) ;; *) exit 5;; esac
echo '{"id":2,"result":{"data":[{"model":"a","displayName":"A"}],"nextCursor":null}}'
read -r cfg
case "$cfg" in *'"method":"config/read"'*'"cwd":"'"$PWD"'"'*) ;; *) exit 6;; esac
echo '{"id":3,"result":{"config":{"model":"a","model_reasoning_effort":"low","other":"private"}}}'
`, []Model{
			{ID: "z", Name: "Z", Description: "fast", Default: true, DefaultEffort: "max", Efforts: []Effort{{ID: "max", Description: "deep"}, {ID: "low"}}},
			{ID: "a", Name: "A"},
		}, &AgentDefault{Model: "a", Effort: "low"}},
		{"claude", `
[ "$*" = "-p --input-format stream-json --output-format stream-json --verbose --no-session-persistence --strict-mcp-config --safe-mode" ]
read -r request
case "$request" in *'"subtype":"initialize"'*'"type":"control_request"'*) ;; *) exit 2;; esac
echo '{"type":"system"}'
echo '{"type":"control_response","response":{"request_id":"2","subtype":"error","error":"other request"}}'
echo '{"type":"control_response","response":{"request_id":"1","subtype":"success","response":{"models":[{"value":"default","resolvedModel":"a"},{"value":"opus","displayName":"Opus","resolvedModel":"a","description":"large","supportsEffort":true,"supportedEffortLevels":["high","low"]},{"value":"b[1m]","displayName":"B","supportsEffort":false,"supportedEffortLevels":["low"]}]}}}'
read -r req
case "$req" in *'"subtype":"get_settings"'*) ;; *) exit 3;; esac
echo '{"type":"control_response","response":{"request_id":"2","subtype":"success","response":{"applied":{"model":"b[1m]","effort":"high"}}}}'
`, []Model{
			{ID: "opus", Name: "Opus", Resolved: "a", Description: "large", Efforts: []Effort{{ID: "high"}, {ID: "low"}}},
			{ID: "b[1m]", Name: "B"},
		}, &AgentDefault{Model: "b[1m]", Effort: "high"}},
	} {
		t.Run(tc.key, func(t *testing.T) {
			s, dir := fakeModels(t, tc.key, tc.script+`
if read -r extra; then exit 6; fi
echo closed > finished
`)
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			got := s.FetchModels(ctx, dir)
			if !reflect.DeepEqual(got, ModelReport{Agent: tc.key, Models: tc.want, AgentDefault: tc.current}) {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
			if _, err := os.Stat(filepath.Join(dir, "finished")); err != nil {
				t.Fatal(err)
			}
			for _, m := range got.Models {
				p := Profile{Agent: tc.key, Model: m.ID, Effort: m.DefaultEffort}
				if err := p.Check(); err != nil {
					t.Fatal(err)
				}
				for _, e := range m.Efforts {
					p.Effort = e.ID
					if err := p.Check(); err != nil {
						t.Fatal(err)
					}
				}
			}
		})
	}
}

func TestCodexSettings(t *testing.T) {
	for _, tc := range []struct {
		response string
		want     *AgentDefault
	}{
		{`"result":{"config":{}}`, &AgentDefault{Model: "recommended"}},
		{`"result":{"config":{"model":"private"}}`, &AgentDefault{Model: "private"}},
		{`"result":{}`, nil},
		{`"error":{"message":"denied"}`, nil},
	} {
		s, dir := fakeModels(t, "codex", `
read -r init
echo '{"id":0,"result":{}}'
read -r ready
read -r list
echo '{"id":1,"result":{"data":[{"model":"recommended","displayName":"M","isDefault":true}]}}'
read -r cfg
echo '{"id":2,`+tc.response+`}'
case '`+tc.response+`' in *denied*) exit 1;; esac
`)
		got := s.FetchModels(t.Context(), dir)
		if got.Error != "" || len(got.Models) != 1 || !reflect.DeepEqual(got.AgentDefault, tc.want) {
			t.Errorf("%s: %+v, default %+v", tc.response, got, got.AgentDefault)
		}
	}
}

func TestClaudeDefaultOnly(t *testing.T) {
	s, dir := fakeModels(t, "claude", `
read -r init
echo '{"type":"control_response","response":{"request_id":"1","subtype":"success","response":{"models":[{"value":"default","resolvedModel":"full","supportsEffort":true,"supportedEffortLevels":["high"]}]}}}'
read -r cfg
echo '{"type":"control_response","response":{"request_id":"2","subtype":"success","response":{"applied":{"model":"full"}}}}'
`)
	got := s.FetchModels(t.Context(), dir)
	want := &AgentDefault{Model: "full", Efforts: []Effort{{ID: "high"}}}
	if got.Error != "" || len(got.Models) != 0 || !reflect.DeepEqual(got.AgentDefault, want) {
		t.Fatalf("%+v, default %+v", got, got.AgentDefault)
	}
}

func TestPiModelSwitchFailure(t *testing.T) {
	for _, tc := range []struct{ response, code string }{
		{`"success":false,"error":"model unavailable"`, "agent_error"},
		{`"success":true,"data":{"provider":"other","id":"plain"}`, "format"},
	} {
		s, dir := fakeModels(t, "pi", `
read -r req
echo '{"type":"response","id":"1","command":"get_available_models","success":true,"data":{"models":[{"provider":"lab","id":"plain","name":"Plain"}]}}'
read -r req
echo '{"type":"response","id":"0","command":"get_state","success":false,"error":"unavailable"}'
read -r req
echo '{"type":"response","id":"2","command":"set_model",`+tc.response+`}'
if read -r extra; then echo "unexpected $extra" >&2; exit 1; fi
`)
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		got := s.FetchModels(ctx, dir)
		cancel()
		if got.Code != tc.code || len(got.Models) != 0 || strings.Contains(got.Error, "unexpected") || !strings.Contains(got.Error, "set_model") {
			t.Fatal(got)
		}
	}
}

func TestModelFailures(t *testing.T) {
	for _, tc := range []struct{ name, script, code, detail string }{
		{"missing", "", "not_installed", "not installed"},
		{"error", `read -r req; echo '{"id":0,"error":{"message":"denied"}}'; exit 1`, "agent_error", "denied"},
		{"stderr", `echo 'project settings failed' >&2; exit 1`, "agent_error", "project settings failed"},
		{"not a login error", `echo 'No login required, bad settings' >&2; exit 1`, "agent_error", "bad settings"},
		{"login", `echo 'Login required' >&2; exit 1`, "signed_out", "Login required"},
		{"json", `read -r req; echo '{"id":0,'`, "format", "invalid model list"},
		{"shape", `read -r req; echo '{"id":0,"result":{}}'; read -r ready; read -r req; echo '{"id":1,"result":{}}'`, "format", "missing model/list data"},
		{"early exit", `read -r req; exit 0`, "format", "exited before replying"},
		{"too much output", `dd if=/dev/zero bs=1048576 count=5 2>/dev/null`, "format", "4 MiB"},
		{"shutdown deadline", `read -r req; echo '{"id":0,"result":{}}'; read -r ready; read -r req; echo '{"id":1,"result":{"data":[],"nextCursor":null}}'; cat; sleep 10`, "timeout", "timed out"},
		{"deadline", `read -r req; sleep 10 & wait`, "timeout", "timed out"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, dir := fakeModels(t, "codex", tc.script)
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			got := s.FetchModels(ctx, dir)
			if got.Code != tc.code || !strings.Contains(got.Error, tc.detail) || len(got.Models) != 0 {
				t.Fatalf("got %+v, want %s %q", got, tc.code, tc.detail)
			}
		})
	}
}

func TestClaudeUsageLetsARenewalFinish(t *testing.T) {
	// Claude Code gets the end of its input as the deadline passes and saves the new sign-in after that.
	slow := `
read -r init
echo '{"type":"control_response","response":{"request_id":"1","subtype":"success","response":{}}}'
read -r usage
: > started
if read -r extra; then exit 1; fi
sleep 0.3
: > saved
`
	for _, tc := range []struct {
		name, script string
		grace        time.Duration
		saved        bool
	}{
		{"saves", slow, 10 * time.Second, true},
		{"hangs", slow + "exec sleep 30", time.Second, true},
		{"never saves", "read -r init\n: > started\nexec sleep 30", 100 * time.Millisecond, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("SHELL", filepath.Join(home, "shell"))
			if err := os.WriteFile(os.Getenv("SHELL"), []byte("#!/bin/sh\nset -e\n"+tc.script), 0700); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- ClaudeUsage(ctx, tc.grace, home, nil) }()
			for {
				if _, err := os.Stat(filepath.Join(home, "started")); err == nil {
					break
				}
				select {
				case err := <-done:
					t.Fatalf("exited early: %v", err)
				case <-time.After(10 * time.Millisecond):
				}
			}
			cancel()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
			case <-time.After(20 * time.Second):
				t.Fatal("not killed after the grace")
			}
			if _, err := os.Stat(filepath.Join(home, "saved")); (err == nil) != tc.saved {
				t.Fatalf("saved: %v", err)
			}
		})
	}
}
