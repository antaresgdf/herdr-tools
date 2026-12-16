package automation

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/agent/agenttest"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/testutil"
)

const deadline = "2027-01-13T14:30:00+03:00"
const done = "herdr.agent_done app=codex project=/work/a project"

func home(t *testing.T) bot.Bot {
	t.Helper()
	b, err := bot.New(t.Context(), t.TempDir(), "demo", "Demo", "", agent.Profile{Agent: "codex", Model: "gpt-5", Effort: "high"}, bot.NoLaunch)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func add(t *testing.T, b bot.Bot, c Change) Rule {
	t.Helper()
	c.Name, c.Prompt = new("Report"), new("Summarize")
	r, err := Add(t.Context(), b, c)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestEdit(t *testing.T) {
	before := agent.Registry
	t.Cleanup(func() { agent.Registry = before })
	agent.Registry = agenttest.ChatRoles("claude")
	b := home(t)
	r := add(t, b, Change{Trigger: new("hourly")})
	if !strings.HasPrefix(r.ID, "a_") || !r.Enabled || r.Since.IsZero() || r.RunsIn != "new" || r.ResultsTo != "herdr" || r.Agent != nil || r.Precheck != "" {
		t.Fatal(r)
	}
	edit := func(c Change) Rule {
		t.Helper()
		next, err := Edit(t.Context(), b, r.ID, c)
		if err != nil {
			t.Fatal(err)
		}
		return next
	}
	off := edit(Change{Enabled: new(false), Precheck: new("check"), ResultsTo: new("none"), Model: new("other")})
	if off.Enabled || !r.Since.Equal(off.Since) || off.Agent == nil || *off.Agent != (agent.Profile{Agent: "codex", Model: "other"}) {
		t.Fatal(off)
	}
	same := edit(Change{Trigger: new("hourly"), Agent: new("codex"), Model: new(""), Precheck: new("")})
	if same.Enabled || !same.Since.Equal(off.Since) || same.Precheck != "" || same.Agent.Model != "" || same.Agent.Effort != "" {
		t.Fatal(same)
	}
	on := edit(Change{Enabled: new(true), Precheck: new("check"), Agent: new("claude"), Model: new("opus")})
	if !on.Enabled || !on.Since.After(off.Since) || *on.Agent != (agent.Profile{Agent: "claude", Model: "opus"}) {
		t.Errorf("enable and change agent: %+v, %+v", on, on.Agent)
	}
	again := edit(Change{Enabled: new(true), Effort: new("low")})
	if !again.Since.Equal(on.Since) || again.Precheck != "check" || again.Agent.Model != "opus" {
		t.Fatal(again)
	}
	reset := edit(Change{Effort: new("")})
	if reset.Agent.Effort != "" || reset.Agent.Model != "opus" {
		t.Fatal(reset)
	}
	once := edit(Change{Once: new(true), By: new(deadline), On: []string{done}})
	if !once.Since.After(on.Since) || once.Trigger.Schedule != "" || !once.Trigger.Once || once.Precheck != "" || once.Trigger.By.Format(time.RFC3339) != deadline {
		t.Fatal(once)
	}
	chat := edit(Change{RunsIn: new("chat")})
	if chat.Agent != nil || !chat.Since.Equal(once.Since) || !chat.Trigger.Equal(once.Trigger) || chat.ResultsTo != "none" || chat.Name != r.Name || chat.Prompt != r.Prompt {
		t.Fatal(chat)
	}
	event := edit(Change{On: []string{done}, RunsIn: new("new")})
	if event.Agent != nil || !event.Since.After(chat.Since) || event.Trigger.Once || !event.Trigger.By.IsZero() || !event.Trigger.Match("herdr.agent_done", "codex", "/work/a project") {
		t.Fatal(event)
	}
}

func TestInvalidFlags(t *testing.T) {
	b := home(t)
	r := add(t, b, Change{Trigger: new("daily@12:34")})
	for _, tc := range []struct {
		c    Change
		flag string
	}{
		{Change{Name: new(" ")}, "-name"},
		{Change{Prompt: new("")}, "-prompt"},
		{Change{Trigger: new("")}, "-trigger"},
		{Change{Trigger: new("60 * * * *")}, "-trigger"},
		{Change{Trigger: new("hourly"), On: []string{done}}, "-trigger"},
		{Change{Trigger: new("hourly"), Once: new(true), By: new(deadline)}, "-once"},
		{Change{Once: new(true)}, "-once"},
		{Change{By: new(deadline)}, "-by"},
		{Change{Once: new(true), By: new("tomorrow")}, "-by"},
		{Change{Once: new(true), By: new("")}, "-by"},
		{Change{On: []string{""}}, "-on"},
		{Change{On: []string{done, "herdr.agent_error"}}, "-on"},
		{Change{On: []string{"herdr.agent_blocked app="}}, "-on"},
		{Change{On: []string{"herdr.agent_done space=x"}}, "-on"},
		{Change{On: []string{"herdr.agent_done app=x app=y"}}, "-on"},
		{Change{On: []string{"herdr.agent_done project=~/Work/api"}}, "-on requires an absolute path"},
		{Change{On: []string{"herdr.agent_done app=codex project=Work/api"}}, "-on requires an absolute path"},
		{Change{On: []string{"herdr.idle project=/p"}}, "-on"},
		{Change{On: []string{done}, Precheck: new("check")}, "-precheck"},
		{Change{On: []string{done}, Precheck: new("")}, "-precheck"},
		{Change{RunsIn: new("chat"), Agent: new("codex")}, "-agent"},
		{Change{RunsIn: new("chat"), Effort: new("")}, "-effort"},
		{Change{RunsIn: new("chat"), Model: new("opus")}, "-model"},
		{Change{Agent: new("other")}, "-agent"},
		{Change{Model: new("bad model")}, "-model"},
		{Change{Effort: new("bad effort")}, "-effort"},
		{Change{RunsIn: new("")}, "-runs-in"},
		{Change{ResultsTo: new("elsewhere")}, "-results-to"},
	} {
		if _, err := Edit(t.Context(), b, r.ID, tc.c); err == nil || !strings.Contains(err.Error(), tc.flag) {
			t.Errorf("want %s error, got %v for %+v", tc.flag, err, tc.c)
		}
	}
	if _, err := Add(t.Context(), b, Change{Name: &r.Name, Prompt: &r.Prompt}); err == nil || !strings.Contains(err.Error(), "-trigger") {
		t.Fatal(err)
	}
	if got, err := Show(b, r.ID); err != nil || !r.Trigger.Equal(got.Trigger) {
		t.Fatal(got, err)
	}
}

func TestMatch(t *testing.T) {
	r := add(t, home(t), Change{On: []string{done, "herdr.agent_blocked project=/b/", "herdr.agent_error app=test"}})
	match := r.Trigger.Match
	for _, path := range []string{"/work/a project", "/work/a project/sub", "/work/a project.tasks", "/work/a project.tasks/one/sub"} {
		if !match("herdr.agent_done", "codex", path) {
			t.Error(path)
		}
	}
	for _, path := range []string{"/work", "/work/a projects", "/work/a project.tasks2", "/work/a project/../other"} {
		if match("herdr.agent_done", "codex", path) {
			t.Error(path)
		}
	}
	if match("herdr.agent_done", "Codex", "/work/a project") || match("herdr.agent_error", "codex", "/work/a project") ||
		!match("herdr.agent_blocked", "other", "/b.tasks/one") || !match("herdr.agent_error", "test", "/elsewhere") {
		t.Fatal(r.Trigger)
	}
}

func TestMatchProjectCase(t *testing.T) {
	base := t.TempDir()
	if err := os.Symlink("Work/nested", filepath.Join(base, "alias")); err != nil {
		t.Fatal(err)
	}
	match := add(t, home(t), Change{On: []string{"herdr.agent_done project=" + filepath.Join(base, "work")}}).Trigger.Match
	other := add(t, home(t), Change{On: []string{"herdr.agent_done project=" + base + "/alias/../work"}}).Trigger.Match
	for _, dir := range []string{"Work", "Work.tasks"} {
		path := filepath.Join(base, dir)
		testutil.WriteFile(t, filepath.Join(path, "nested", "file"), "")
		testutil.WriteFile(t, filepath.Join(base, "Work", dir, "file"), "")
		_, err := os.Stat(filepath.Join(base, strings.ToLower(dir)))
		for _, cwd := range []string{path, filepath.Join(path, "nested")} {
			if match("herdr.agent_done", "codex", cwd) != (err == nil) || other("herdr.agent_done", "codex", cwd) {
				t.Error(cwd)
			}
		}
	}
}

func TestDamagedFile(t *testing.T) {
	b := home(t)
	add(t, b, Change{On: []string{done}})
	r := add(t, b, Change{Trigger: new("hourly")})
	path := filepath.Join(b.Home, file)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"null", "{", "{}", "[null]", strings.Replace(string(data), "hourly", "bad", 1),
		strings.Replace(string(data), `"enabled": true,`, "", 1)} {
		testutil.WriteFile(t, path, bad)
		if _, err := List(b); err == nil || !strings.Contains(err.Error(), b.Slug) || !strings.Contains(err.Error(), file) {
			t.Fatal(bad, err)
		} else if strings.Contains(bad, "bad") && (!strings.Contains(err.Error(), r.ID) || !strings.Contains(err.Error(), "-trigger")) {
			t.Fatal(err)
		}
		if err := Remove(t.Context(), b, r.ID); err == nil || errors.Is(err, os.ErrNotExist) {
			t.Fatal(bad, err)
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != bad {
			t.Fatal(string(got), err)
		}
	}
}

func TestFinishOnce(t *testing.T) {
	ctx, b := t.Context(), home(t)
	r := add(t, b, Change{Once: new(true), By: new(deadline)})
	other := add(t, b, Change{Once: new(true), On: []string{done}})
	for _, change := range []func(*Rule){
		func(s *Rule) { s.ID = "gone" },
		func(s *Rule) { s.Since = s.Since.Add(-time.Second) },
		func(s *Rule) { s.Trigger.By = s.Trigger.By.Add(time.Hour) },
		func(s *Rule) { s.Trigger.On = other.Trigger.On },
	} {
		snapshot := r
		change(&snapshot)
		for _, accepted := range []bool{true, false} {
			if err := FinishOnce(ctx, b, snapshot, accepted); err != nil {
				t.Fatal(err)
			}
			if got, err := Show(b, r.ID); err != nil || !got.Enabled {
				t.Fatal(got, err)
			}
		}
	}
	if _, err := Edit(ctx, b, r.ID, Change{Prompt: new("updated")}); err != nil {
		t.Fatal(err)
	}
	if err := FinishOnce(ctx, b, r, false); err != nil {
		t.Fatal(err)
	}
	if got, err := Show(b, r.ID); err != nil || got.Enabled || got.Prompt != "updated" || !r.Since.Equal(got.Since) {
		t.Fatal(got, err)
	}
	for range 2 {
		if err := FinishOnce(ctx, b, other, true); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Show(b, other.ID); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if err := Remove(ctx, b, r.ID); err != nil {
		t.Fatal(err)
	}
	if rules, err := List(b); err != nil || rules == nil || len(rules) != 0 {
		t.Fatal(rules, err)
	}
}

func TestParallelEdits(t *testing.T) {
	if root := os.Getenv("AUTOMATION_TEST_ROOT"); root != "" {
		b, err := bot.Load(root, "demo")
		if err != nil {
			t.Fatal(err)
		}
		id := os.Getenv("AUTOMATION_TEST_ID")
		c := Change{Name: new("renamed")}
		if os.Getenv("AUTOMATION_TEST_FIELD") == "prompt" {
			c = Change{Prompt: new("updated")}
		}
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		defer cancel()
		if _, err := Edit(ctx, b, id, c); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected to wait for write.lock, got %v", err)
		}
		fmt.Println("locked")
		if _, err := Edit(t.Context(), b, id, c); err != nil {
			t.Fatal(err)
		}
		return
	}

	b := home(t)
	r := add(t, b, Change{Trigger: new("0 9 * * 1-5")})
	lock, err := b.Lock(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Dir(filepath.Dir(b.Home))
	var commands []*exec.Cmd
	for _, field := range []string{"name", "prompt"} {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestParallelEdits$")
		cmd.Env = append(os.Environ(), "AUTOMATION_TEST_ROOT="+root, "AUTOMATION_TEST_ID="+r.ID, "AUTOMATION_TEST_FIELD="+field)
		cmd.Stderr = os.Stderr
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		commands = append(commands, cmd)
		if line, err := bufio.NewReader(out).ReadString('\n'); err != nil || line != "locked\n" {
			t.Fatalf("child %s: %q, %v", field, line, err)
		}
	}
	lock.Close()
	for _, cmd := range commands {
		if err := cmd.Wait(); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := Show(b, r.ID); err != nil || got.Name != "renamed" || got.Prompt != "updated" || !got.Since.Equal(r.Since) {
		t.Fatal(got, err)
	}
}
