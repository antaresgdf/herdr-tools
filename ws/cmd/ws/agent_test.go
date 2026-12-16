package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/agent/agenttest"
	"herdr-tools/ws/internal/testutil"
)

func TestAgentLs(t *testing.T) {
	code, out, errs := ws(t, "agent", "ls")
	if code != 0 || out != "claude\tClaude Code\tclaude\ncodex\tCodex\tcodex\npi\tPi\tpi\n" {
		t.Errorf("agent ls: %d %q %q", code, out, errs)
	}
	before := agent.Registry
	t.Cleanup(func() { agent.Registry = before })
	agent.Registry = append(before, agenttest.Nova())
	code, out, errs = ws(t, "agent", "ls", "-json")
	data, err := os.ReadFile("../../../mods/herdr-bots/fixtures/agents.json")
	if err != nil {
		t.Fatal(err)
	}
	var want, got any
	if code != 0 || json.Unmarshal(data, &want) != nil || json.Unmarshal([]byte(out), &got) != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("agent ls -json: %d %q %q", code, out, errs)
	}
}

func TestAgentRoles(t *testing.T) {
	before := agent.Registry
	t.Cleanup(func() { agent.Registry = before })
	s := agenttest.Nova()
	agent.Registry = append(before, s)
	root := testutil.NewProject(t, `{}`, "api").Root
	profile := `{"agent":"nova"}`
	for _, key := range []string{"nova", "other"} {
		if code, out, errs := ws(t, "agent", "argv", "-agent", key, "--", "nova-cli"); code != 0 || !strings.Contains(out, "nova-cli") {
			t.Fatal(code, out, errs)
		}
	}
	if code, _, errs := ws(t, "-C", root, "repo", "agents", "-task", profile); code != 0 {
		t.Fatal(errs)
	}
	for _, args := range [][]string{{"repo", "agents", "-commit", profile}, {"message", "-r", "api"}, {"message", "-r", "api", "-agent", "nova"}} {
		if code, _, errs := ws(t, append([]string{"-C", root}, args...)...); code == 0 || !strings.Contains(errs, agent.Commit.Reason()) {
			t.Fatal(args, code, errs)
		}
	}
	s.Interactive = []agent.Role{agent.Worker}
	agent.Registry = append(before, s)
	for _, args := range [][]string{{"repo", "agents", "-task", profile}, {"agent", "argv", "-agent", "nova", "--", "nova-cli"}} {
		if code, _, errs := ws(t, append([]string{"-C", root}, args...)...); code == 0 || !strings.Contains(errs, agent.Task.Reason()) {
			t.Fatal(args, code, errs)
		}
	}
}

func TestAgentArgv(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", "")
	guard := filepath.Join(home, ".local/share/herdr-tools/pi-guard.js")
	for _, c := range []struct {
		agent, model string
		want         []string
	}{
		{"claude", "opus", []string{"/bin/claude", "--model", "opus", "--effort", "high"}},
		{"codex", "gpt-5", []string{"/bin/codex", "-m", "gpt-5", "-c", `model_reasoning_effort="high"`}},
		{"pi", "lab/family/reason:7b", []string{"/bin/pi", "--model", "lab/family/reason:7b", "--thinking", "high", "--extension", guard}},
	} {
		code, out, errs := ws(t, "agent", "argv", "-agent", c.agent, "-model", c.model, "-effort", "high", "--", "/bin/"+c.agent)
		var got []string
		if err := json.Unmarshal([]byte(out), &got); code != 0 || err != nil || !slices.Equal(got, c.want) {
			t.Errorf("%s: got %d %q %q, want %q", c.agent, code, out, errs, c.want)
		}
	}
	if data, err := os.ReadFile(guard); err != nil || !strings.Contains(string(data), "session_start") {
		t.Fatal("missing Pi guard", err)
	}
}

func TestAgentModels(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	const script = `#!/bin/sh
read -r request
if [ -f ./claude ]; then
  echo '{"type":"control_response","response":{"request_id":"1","subtype":"success","response":{"models":[]}}}'
else
  echo '{"type":"control_response","response":{"request_id":"1","subtype":"error","error":"Not logged in"}}'
fi
`
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ dir, code string }{{dir, ""}, {t.TempDir(), "signed_out"}} {
		status, out, errs := ws(t, "-C", tc.dir, "agent", "models", "-agent", "claude", "-json")
		var got struct {
			Agent, Code, Error string
			Models             []any
		}
		if err := json.Unmarshal([]byte(out), &got); err != nil || status != 0 || errs != "" ||
			got.Agent != "claude" || got.Models == nil || len(got.Models) != 0 || got.Code != tc.code ||
			(tc.code != "" && !strings.Contains(got.Error, "Not logged in")) {
			t.Fatalf("want code %q, got %d %q %q", tc.code, status, out, errs)
		}
	}
}
