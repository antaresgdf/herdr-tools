package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/bothist"
	"herdr-tools/ws/internal/botjournal"
	"herdr-tools/ws/internal/testutil"
	"herdr-tools/ws/internal/version"
)

func TestCLI(t *testing.T) {
	home := t.TempDir()
	bin := filepath.Join(home, ".local/bin/herdr-bots")
	// On macOS trash.Move calls /usr/bin/osascript even with a temporary HOME.
	overlay := filepath.Join(home, "overlay.json")
	testutil.WriteFile(t, overlay, `{"Replace":{"../../internal/trash/trash.go":"testdata/trash.go","agents.go":"testdata/agents.go"}}`)
	build := exec.CommandContext(t.Context(), "go", "build", "-overlay", overlay, "-o", filepath.Dir(bin)+"/", ".", "../ws")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	t.Setenv("HOME", home)
	hc := filepath.Join(home, "hc")
	testutil.WriteFile(t, hc, "#!/bin/sh\necho '{\"result\":{\"terminals\":[]}}'\n")
	must(t, os.Chmod(hc, 0700))
	t.Setenv("PATH", home+":"+os.Getenv("PATH"))
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("HERDR_BOT_ID", "")
	t.Setenv("HC_TERMINAL_ID", "t17")
	t.Setenv("TZ", "Europe/Moscow")
	for _, tc := range []struct {
		name string
		test func(command)
	}{{"arguments", arguments}, {"profiles", profiles}, {"sessions", sessions}, {"M2a", m2a}, {"M2b", m2b}, {"sign-in", signIn}, {"templates", templateCLI}, {"projects", projects}, {"removal", removal}} {
		t.Run(tc.name, func(t *testing.T) {
			tc.test(command{T: t, bin: bin, root: filepath.Join(home, ".local/share/herdr-bots")})
		})
	}
}

type command struct {
	*testing.T
	bin, root string
}

func (c command) run(want int, input string, args ...string) string {
	c.Helper()
	cmd := exec.CommandContext(c.Context(), c.bin, args...)
	var out, stderr bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader(input), &out, &stderr
	err := cmd.Run()
	if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != want {
		c.Fatalf("%q: %v, want %d, stdout %q, stderr %q", args, err, want, out.String(), stderr.String())
	}
	if want == 0 {
		if stderr.Len() != 0 {
			c.Fatalf("%q: unexpected stderr %q", args, stderr.String())
		}
		return out.String()
	}
	if out.Len() != 0 || strings.Count(stderr.String(), "\n") != 1 || !strings.HasSuffix(stderr.String(), "\n") {
		c.Fatalf("%q: stdout %q, stderr %q", args, out.String(), stderr.String())
	}
	return stderr.String()
}

func (c command) ok(args ...string) string {
	c.Helper()
	return c.run(0, "", args...)
}

func decode[T any](t *testing.T, data string) T {
	t.Helper()
	var got T
	if err := json.Unmarshal([]byte(data), &got); err != nil {
		t.Fatal(data, err)
	}
	return got
}

func (c command) problem(code int, args ...string) string {
	c.Helper()
	data := c.run(code, "", args...)
	e := decode[map[string]map[string]string](c.T, data)["error"]
	if e["kind"] == "" || e["message"] == "" || e["hint"] == "" {
		c.Fatal(data)
	}
	return e["message"]
}

func (c command) read(path string) string {
	c.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		c.Fatal(err)
	}
	return string(data)
}

func arguments(c command) {
	if got := decode[version.Info](c.T, c.ok("version")); got != version.Get() || got.API != 18 {
		c.Fatal(got)
	}
	for _, args := range [][]string{
		{}, {"unknown"}, {"-json", "list"}, {"version", "-json"}, {"version", "extra"},
		{"new", "demo"}, {"new", "-trust", "-agent", "codex", "demo"}, {"new", "-trust", "-name", "Demo", "demo"},
		{"new", "-trust", "-name", "Demo", "-agent", "codex"}, {"new", "-trust", "-name", "Demo", "-agent", "codex", "demo", "-json"},
		{"new", "-trust", "-name", "Demo", "-agent", "codex", "bad_slug"}, {"new", "-trust", "-name", "x", "-agent", "other", "x"},
		{"list", "extra"}, {"list", "-bot", "demo"}, {"list", "--json"}, {"list", "x", "-json"},
		{"show"}, {"show", "-bot", "../x"}, {"show", "x", "-bot", "demo"}, {"show", "-bot"},
		{"set", "-name", "x"}, {"set", "-bot", "x", "-purpose", "p"}, {"set", "x", "-name", "X"},
		{"rm", "-yes"}, {"rm", "-bot", "demo", "-yes"}, {"rm", "demo", "-yes"},
		{"history"}, {"history", "-bot", "x", "diff", "H"}, {"history", "-bot", "x", "-limit", "-1"},
		{"history", "-bot", "x", "-limit", "0"}, {"history", "-bot", "x", "-limit", "bad"},
		{"history", "diff", "-bot", "x"}, {"history", "diff", "H", "-bot", "x"},
		{"undo", "-bot", "x"}, {"undo", "H", "-bot", "x"}, {"undo", "-bot", "x", "H", "-json"},
	} {
		c.run(2, "", args...)
	}
	c.problem(2, "new", "-trust", "-json", "-name", "x", "-agent", "codex", "-model", "?", "x")
	c.problem(2, "history", "-json", "-limit", "bad")
	c.problem(2, "history", "-limit", "bad", "-json")
	c.problem(2, "list", "-json", "-nope")
	c.problem(2, "list", "-nope", "-json")
	c.problem(2, "unknown", "-json")
	c.problem(3, "show", "-json", "-bot", "missing")
	c.problem(3, "set", "-bot", "missing", "-name", "Demo", "-json")
	c.problem(3, "history", "-json", "-bot", "missing")
	c.Setenv("PATH", c.TempDir())
	c.problem(1, "new", "-trust", "-name", "Demo", "-agent", "codex", "-json", "demo")
}

func profiles(c command) {
	if got := c.ok("list", "-json"); strings.TrimSpace(got) != "[]" {
		c.Fatal(got)
	}
	if got := c.ok("new", "-trust", "-agent", "codex", "-model", "gpt-5", "-effort", "high", "-name", "Demo", "profile"); !strings.Contains(got, "profile") {
		c.Fatal(got)
	}
	c.run(1, "", "new", "-trust", "-agent", "codex", "-name", "Demo", "profile")
	list := decode[[]bot.Bot](c.T, c.ok("list", "-json"))
	if len(list) != 1 || list[0].Slug != "profile" || list[0].ID == "" || !strings.Contains(c.ok("list"), list[0].ID) {
		c.Fatal(list)
	}
	b := list[0]
	if got := decode[bot.Info](c.T, c.ok("show", "-bot", b.ID, "-json")); got != b.Info {
		c.Fatal(got)
	}
	broken := filepath.Join(c.root, "bots/broken/bot.json")
	testutil.WriteFile(c.T, broken, "{")
	defer os.Remove(broken)
	for _, args := range [][]string{{"list"}, {"list", "-json"}} {
		var out, stderr bytes.Buffer
		code := run(c.Context(), args, nil, &out, &stderr)
		if code != 1 || !strings.Contains(stderr.String(), "broken") ||
			!strings.Contains(out.String(), b.ID) || strings.Contains(out.String(), "broken") ||
			len(args) == 2 && (!json.Valid(stderr.Bytes()) || !slices.Equal(decode[[]bot.Bot](c.T, out.String()), list)) {
			c.Errorf("%v: exit %d, stdout %q, stderr %q", args, code, out.String(), stderr.String())
		}
	}
	c.Setenv("HERDR_BOT_ID", b.ID)
	b.Trust = bot.Trust{}
	if got := decode[bot.Bot](c.T, c.ok("show", "-json")); got != b || !strings.Contains(c.ok("show", "-bot", b.Slug), "gpt-5") {
		c.Fatal(got)
	}
	c.run(3, "", "show", "-bot", "missing")
	c.run(2, "", "show", "-bot", "")
	c.asOwner()
	c.problem(2, "set", "-bot", b.ID, "-json", "-name", " ")
	c.problem(2, "set", "-bot", b.ID, "-json", "-agent", "other")
	c.problem(2, "set", "-bot", b.ID, "-json", "-effort", "?")
	if got := c.ok("set", "-bot", b.ID, "-name", "New name"); !strings.Contains(got, "New name") {
		c.Fatal(got)
	}
	got := decode[bot.Bot](c.T, c.ok("set", "-bot", b.Slug, "-json", "-model", ""))
	if got.Name != "New name" || got.Agent != (agent.Profile{Agent: "codex"}) {
		c.Fatal(got)
	}
	c.ok("set", "-bot", b.ID, "-model", "m", "-effort", "max")
	got = decode[bot.Bot](c.T, c.ok("set", "-bot", b.ID, "-agent", "codex", "-model", "m", "-json"))
	if got.Agent != (agent.Profile{Agent: "codex", Model: "m", Effort: "max"}) {
		c.Fatal(got)
	}
	got = decode[bot.Bot](c.T, c.ok("set", "-bot", b.ID, "-agent", "claude", "-model", "opus", "-json"))
	if got.Agent != (agent.Profile{Agent: "claude", Model: "opus"}) {
		c.Fatal(got)
	}
	c.run(2, "", "rm", "-yes")
	c.run(2, "", "rm", "-bot", b.ID, "-yes=false")
	if got := c.ok("rm", "-yes", "-bot", b.ID); !strings.Contains(got, b.Slug) {
		c.Fatal(got)
	}
	c.run(3, "", "show", "-bot", b.ID)
	c.ok("new", "-trust", "-agent", "codex", "-name", "Replacement", b.Slug)
	c.problem(3, "set", "-json", "-bot", b.ID, "-name", "Stale")
	if got := c.ok("show", "-bot", b.Slug); !strings.Contains(got, "Replacement") {
		c.Fatal(got)
	}
}

type record struct {
	bothist.Source
	ID, Time, UndoneAt string
	Paths              []string
	CanUndo            bool
}

func sessions(c command) {
	b := decode[bot.Bot](c.T, c.ok("new", "-trust", "-name", "Demo", "-agent", "codex", "-purpose", "Обзор", "-json", "demo"))
	home, err := bot.Load(c.root, "demo")
	if err != nil || b.ID != home.ID || !strings.Contains(c.read(filepath.Join(home.Home, "SOUL.md")), "Обзор") {
		c.Fatal(b, err)
	}
	c.Setenv("HERDR_BOT_ID", b.ID)
	c.problem(2, "hook", "codex", "-json")
	memory := filepath.Join(home.Home, "MEMORY.md")
	testutil.WriteFile(c.T, memory, "keep\nold\n")
	_, err = bothist.Record(c.Context(), home.Paths, bothist.Source{Author: "owner"})
	must(c.T, err)
	for _, text := range []string{"claude", "codex"} {
		testutil.WriteFile(c.T, memory, "keep\n"+text+"\n")
		must(c.T, (botjournal.Event{Session: text}).RecordBotEdits(c.Context(), home.Paths))
	}
	log := decode[[]record](c.T, c.ok("history", "-bot", "demo", "-limit", "2", "-json"))
	if len(log) != 2 || log[0].Author != "bot" || log[0].Session != "codex" || !log[0].CanUndo ||
		!slices.Equal(log[0].Paths, []string{"MEMORY.md"}) || log[1].Session != "claude" {
		c.Fatal(log)
	}
	if _, err := time.Parse(time.RFC3339, log[0].Time); err != nil || !strings.HasSuffix(log[0].Time, "+03:00") {
		c.Fatal(log, err)
	}
	id := log[0].ID
	if got := c.ok("history", "-limit", "1"); !strings.Contains(got, id) || strings.Contains(got, log[1].ID) {
		c.Fatal(got)
	}
	if got := c.ok("history", "diff", id); !strings.Contains(got, "MEMORY.md") || !strings.Contains(got, "+codex") {
		c.Fatal(got)
	}
	diff := decode[[]bothist.Change](c.T, c.ok("history", "diff", "-bot", "demo", "-json", id))
	if len(diff) != 1 || diff[0].Status != "M" || diff[0].Path != "MEMORY.md" || !slices.Contains(diff[0].Lines, "-claude") {
		c.Fatal(diff)
	}
	c.problem(3, "history", "diff", "-json", "missing")
	c.asOwner()
	c.problem(3, "undo", "-bot", b.ID, "-json", "missing")
	testutil.WriteFile(c.T, memory, "edited\n")
	if msg := c.problem(4, "undo", "-bot", b.ID, "-json", id); !strings.Contains(msg, "MEMORY.md") || c.read(memory) != "edited\n" {
		c.Fatal(msg)
	}
	testutil.WriteFile(c.T, memory, "fresh\nkeep\ncodex\n")
	undo := decode[record](c.T, c.ok("undo", "-json", "-bot", "demo", id))
	if undo.ID == "" || c.read(memory) != "fresh\nkeep\nclaude\n" {
		c.Fatal(undo, c.read(memory))
	}
	log = decode[[]record](c.T, c.ok("history", "-bot", b.ID, "-json"))
	if len(log) < 4 || log[0].ID != undo.ID || log[0].Undo != id || log[0].CanUndo || log[len(log)-1].CanUndo {
		c.Fatal(log)
	}
	i := slices.IndexFunc(log, func(r record) bool { return r.ID == id })
	if i < 0 || log[i].CanUndo || log[i].UndoneAt != log[0].Time {
		c.Fatal(log)
	}
	c.run(1, "", "undo", "-bot", b.ID, id)
	if got := c.ok("undo", "-bot", b.ID, log[i+1].ID); got == "" || c.read(memory) != "fresh\nkeep\nold\n" {
		c.Fatal(got, c.read(memory))
	}
	c.run(2, "", "rm", "-bot", b.ID)
	c.problem(3, "rm", "-json", "-bot", "00000000-0000-4000-8000-000000000123", "-yes")
	if got := decode[map[string]bool](c.T, c.ok("rm", "-bot", b.ID, "-yes", "-json")); !got["ok"] {
		c.Fatal(got)
	}
	for _, path := range []string{home.Home, home.State} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			c.Fatal(path, err)
		}
	}
	if c.read(filepath.Join(os.Getenv("HOME"), "trashed-demo/MEMORY.md")) != "fresh\nkeep\nold\n" {
		c.Fatal("missing memory in the Trash")
	}
}
