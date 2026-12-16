package bot

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/agent/agenttest"
	"herdr-tools/ws/internal/bothist"
	"herdr-tools/ws/internal/testutil"
)

func create(t *testing.T, root string) Bot {
	t.Helper()
	b, err := New(t.Context(), root, "demo", "Demo", "Обзор", agent.Profile{Agent: "codex", Model: "gpt-5", Effort: "high"}, TrustHome)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func read(t *testing.T, home, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(home, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// same compares bots with Since as an instant: in UTC a time read from JSON has
// another Location than time.Now, so == differs.
func same(a, b Bot) bool {
	if !a.Tidy.Since.Equal(b.Tidy.Since) {
		return false
	}
	a.Tidy.Since = b.Tidy.Since
	return a == b
}

func TestHome(t *testing.T) {
	before := agent.Registry
	t.Cleanup(func() { agent.Registry = before })
	agent.Registry = agenttest.ChatRoles("claude")
	root := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	if list, err := List(root); err != nil || len(list) != 0 {
		t.Fatal(list, err)
	}
	for _, slug := range []string{"", "-abc", "A", "../outside", "a_b", strings.Repeat("a", 21)} {
		if _, err := New(t.Context(), root, slug, "Name", "", agent.Profile{Agent: "claude"}, NoLaunch); err == nil {
			t.Errorf("accepted slug %q", slug)
		}
	}
	b := create(t, root)
	if config := read(t, b.Home, "bot.json"); !strings.Contains(config, `"paused": false`) || !strings.Contains(config, `"setup": "pending"`) {
		t.Error(config)
	}
	if got := strings.TrimSpace(read(t, b.Home, "automations.json")); got != "[]" {
		t.Fatalf("initial automations: %q", got)
	}
	if !regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-4[a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12}$`).MatchString(b.ID) ||
		b.Home != filepath.Join(root, "bots/demo") || b.State != filepath.Join(root, "state/bots", b.ID) {
		t.Fatalf("identity: %+v", b)
	}
	if _, err := New(t.Context(), root, b.Slug, "Other", "", b.Agent, NoLaunch); !errors.Is(err, os.ErrExist) {
		t.Fatal(err)
	}
	if got, err := Load(root, "demo"); err != nil || !same(got, b) {
		t.Fatal(got, err)
	}
	name, other, model, empty := "Новое имя", "claude", "opus", ""
	if _, err := b.Set(Change{Name: &name}); err != nil {
		t.Fatal(err)
	}
	next, err := b.Set(Change{Agent: &other})
	if err != nil || next.Name != name || next.Agent != (agent.Profile{Agent: other}) {
		t.Fatal(next, err)
	}
	if _, err := b.Set(Change{Model: &model}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Set(Change{Agent: &model}); err == nil {
		t.Fatal("accepted unknown agent")
	}
	testutil.WriteFile(t, filepath.Join(root, "bots/broken/bot.json"), "{}")
	if got, err := ByID(root, b.ID); err != nil || got.Agent.Model != model {
		t.Error(got, err)
	}
	if _, err := b.Set(Change{Model: &empty}); err != nil {
		t.Fatal(err)
	}
	if list, err := List(root); err == nil || !strings.Contains(err.Error(), "broken") || len(list) != 1 || list[0] != next {
		t.Fatal(list, err)
	}
}

func TestPrepare(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	b := create(t, root)
	if soul := read(t, b.Home, "SOUL.md"); !strings.HasPrefix(soul, "# Demo\n\nОбзор\n") || !strings.Contains(soul, "## Never") {
		t.Fatal(soul)
	}
	if err := os.Remove(filepath.Join(b.Home, "MEMORY.md")); err != nil {
		t.Fatal(err)
	}
	if err := b.PrepareChat(); err != nil {
		t.Fatal(err)
	}
	if read(t, b.Home, "MEMORY.md") != "" || read(t, b.Home, "CLAUDE.md") != "@AGENTS.md\n" {
		t.Fatal("missing memory or Claude instructions")
	}
	generated := map[string]string{}
	for _, file := range []string{"AGENTS.md", "skills/herdr-memory/SKILL.md", "skills/herdr-skills/SKILL.md", "skills/herdr-items/SKILL.md", "skills/herdr-workers/SKILL.md"} {
		generated[file] = read(t, b.Home, file)
		testutil.WriteFile(t, filepath.Join(b.Home, file), "edited")
	}
	if rules := generated["AGENTS.md"]; !strings.HasPrefix(rules, "<!-- Regenerated before every session. Put your own rules in SOUL.md. -->\n# Demo\n") ||
		!strings.Contains(rules, "Your home is "+b.Home+".") || !strings.Contains(rules, "herdr-bots reply -file P") ||
		!strings.Contains(rules, "NO_REPLY") || !strings.Contains(rules, "herdr-bots automations add") || !strings.Contains(rules, "herdr-bots chats") ||
		!strings.Contains(rules, "Read herdr-items") || strings.Contains(rules, "herdr-bots new-chat") || !strings.Contains(rules, "Read herdr-workers") {
		t.Fatal(rules)
	}
	for _, part := range []string{"explicitly asks for that edit", "approves the exact text", "2–3 examples", "without changing files",
		"setup questions and simple clarifications in chat", "decisions on the item", "owner-only actions, use this map", "SOUL.md, memory and your own skills",
		"watch-pr", "Herdr events", "one-time reminders", "herdr-bots inbox", "herdr-bots history", "herdr-bots doctor", "Channels", "token"} {
		if !strings.Contains(generated["AGENTS.md"], part) {
			t.Error(part)
		}
	}
	for _, part := range []string{"name: herdr-workers", "work list", "work start -item", "work stop", "ws -C", "diff, tests and PR", "automatically", "final answer"} {
		if !strings.Contains(generated["skills/herdr-workers/SKILL.md"], part) {
			t.Error(part)
		}
	}
	for _, part := range []string{"name: herdr-items", "-done-means", "-status needs-you", "-recommended", "-once", "-wake", "item comment", "item done", "item cancel",
		"only matching items", "only matching rules", "herdr-bots chats -all -json", "do not recreate it"} {
		if !strings.Contains(generated["skills/herdr-items/SKILL.md"], part) {
			t.Error(part)
		}
	}
	own := []string{"SOUL.md", "MEMORY.md", "memory/topic.md", "skills/my-skill/SKILL.md", "skills/herdr-memory/notes.md"}
	for _, file := range own {
		testutil.WriteFile(t, filepath.Join(b.Home, file), "mine")
	}
	if err := b.PrepareChat(); err != nil {
		t.Fatal(err)
	}
	for file, want := range generated {
		if got := read(t, b.Home, file); got != want || got == "" {
			t.Errorf("%s not restored", file)
		}
	}
	for _, file := range own {
		if read(t, b.Home, file) != "mine" {
			t.Errorf("changed %s", file)
		}
	}
	for _, dir := range []string{".claude", ".agents", ".codex"} {
		if _, err := os.Lstat(filepath.Join(os.Getenv("HOME"), dir)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("unexpected owner directory %s: %v", dir, err)
		}
	}
	for _, dir := range []string{".claude", ".agents"} {
		if target, err := os.Readlink(filepath.Join(b.Home, dir, "skills")); err != nil || target != "../skills" {
			t.Fatal(target, err)
		}
	}
}

func TestPrepareLinkedSkill(t *testing.T) {
	for _, dir := range []string{"skills", "skills/herdr-workers"} {
		b := create(t, t.TempDir())
		link := filepath.Join(b.Home, dir)
		target := filepath.Join(b.Home, "local")
		file := strings.TrimPrefix("skills/herdr-workers/SKILL.md", dir+"/")
		testutil.WriteFile(t, filepath.Join(target, file), "mine")
		if err := os.MkdirAll(filepath.Dir(link), 0700); err != nil {
			t.Fatal(err)
		}
		rel, err := filepath.Rel(filepath.Dir(link), target)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(rel, link); err != nil {
			t.Fatal(err)
		}
		if err := b.PrepareChat(); err == nil || !strings.Contains(err.Error(), dir) || read(t, target, file) != "mine" {
			t.Error(dir, err)
		}
	}
}

func TestPrepareExternalLinks(t *testing.T) {
	for _, dir := range []string{".claude", ".agents", "skills/herdr-memory"} {
		t.Run(dir, func(t *testing.T) {
			b := create(t, t.TempDir())
			out := t.TempDir()
			testutil.WriteFile(t, filepath.Join(out, "settings.json"), "mine")
			if err := os.Symlink("../mine", filepath.Join(out, "skills")); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(b.Home, dir)
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(out, path); err != nil {
				t.Fatal(err)
			}
			err := b.PrepareChat()
			link, _ := os.Readlink(filepath.Join(out, "skills"))
			_, generated := os.Stat(filepath.Join(b.Home, "AGENTS.md"))
			files, _ := os.ReadDir(out)
			if err == nil || !strings.Contains(err.Error(), dir) || !os.IsNotExist(generated) ||
				link != "../mine" || read(t, out, "settings.json") != "mine" || len(files) != 2 {
				t.Fatal(err, generated, link, files)
			}
		})
	}
	b := create(t, t.TempDir())
	out := t.TempDir()
	testutil.WriteFile(t, filepath.Join(out, "shared"), "mine")
	if err := os.Link(filepath.Join(out, "shared"), filepath.Join(b.Home, "AGENTS.md")); err != nil {
		t.Fatal(err)
	}
	if err := b.PrepareChat(); err != nil || read(t, out, "shared") != "mine" {
		t.Fatal("overwrote a hard link", err)
	}
}

func TestRemovedTelegramBinding(t *testing.T) {
	b := create(t, t.TempDir())
	b.Telegram.Binding = UUID()
	b.ExpectedBinding = b.Telegram.Binding
	_, set := b.Set(Change{TelegramTidy: new(true)})
	disconnect := b.DisconnectTelegram(t.Context())
	if !errors.Is(set, ErrTelegramBinding) || !errors.Is(disconnect, ErrTelegramBinding) {
		t.Fatalf("set: %v, disconnect: %v", set, disconnect)
	}
}

func TestPauseAndSetup(t *testing.T) {
	root := t.TempDir()
	b := create(t, root)
	if b.Paused || b.Setup != "pending" {
		t.Fatal(b)
	}
	if _, err := b.Set(Change{Paused: new(true)}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Set(Change{Setup: new("invalid"), Paused: new(false)}); err == nil {
		t.Fatal("accepted invalid setup")
	}
	if got, err := b.Set(Change{Setup: new("done")}); err != nil || !got.Paused || got.Setup != "done" {
		t.Fatal(got, err)
	}
	if _, err := b.Set(Change{Paused: new(false)}); err != nil {
		t.Fatal(err)
	}
	if got, err := Load(root, b.Slug); err != nil || got.Paused || got.Setup != "done" {
		t.Fatal(got, err)
	}
}

func TestInterruptedNew(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "bots/demo")
	testutil.WriteFile(t, filepath.Join(home, "SOUL.md"), "unfinished")
	if _, err := New(t.Context(), root, "demo", "Demo", "", agent.Profile{Agent: "codex"}, NoLaunch); !errors.Is(err, os.ErrExist) {
		t.Fatal("claimed an unrelated folder", err)
	}
	pending := filepath.Join(root, "state/bots/demo.new")
	testutil.WriteFile(t, filepath.Join(pending, "files.git/index.lock"), "")
	b := create(t, root)
	if _, err := os.Stat(pending); !os.IsNotExist(err) || !strings.Contains(read(t, home, "SOUL.md"), "Обзор") {
		t.Fatal("unfinished creation", err)
	}
	if log, err := bothist.List(t.Context(), b.Paths, 0); err != nil || len(log) != 1 {
		t.Fatal(log, err)
	}
}

func TestNewRequiresHistory(t *testing.T) {
	root := t.TempDir()
	t.Setenv("PATH", t.TempDir())
	if _, err := New(t.Context(), root, "demo", "Demo", "", agent.Profile{Agent: "codex"}, NoLaunch); err == nil {
		t.Fatal("created bot without git")
	}
	for _, dir := range []string{"bots", "state/bots"} {
		if files, err := os.ReadDir(filepath.Join(root, dir)); err != nil || len(files) != 0 {
			t.Fatal(files, err)
		}
	}
}

func TestRemoveAndReuse(t *testing.T) {
	root := t.TempDir()
	b := create(t, root)
	t.Setenv("PATH", root+":"+os.Getenv("PATH"))
	t.Setenv("UUID", b.ID)
	t.Setenv("CALLS", filepath.Join(root, "calls"))
	testutil.WriteFile(t, filepath.Join(root, "hc"), `#!/bin/sh
echo "$*" >> "$CALLS"
echo '{"result":{"terminals":[{"address":"t1","state":"live","labels":{"herdr.bot":"'${UUID}'","herdr.bot.kind":"connect"}}]}}'
`)
	if err := os.Chmod(filepath.Join(root, "hc"), 0700); err != nil {
		t.Fatal(err)
	}
	trashDir := filepath.Join(root, "trash")
	original := moveToTrash
	defer func() { moveToTrash = original }()
	moveToTrash = func(_ context.Context, home string) error {
		if _, err := os.Stat(b.State); !errors.Is(err, os.ErrNotExist) || home != b.Home {
			t.Fatalf("state still present or wrong home: %s, %v", home, err)
		}
		return os.Rename(home, trashDir)
	}
	if err := b.Retire("wrong"); err == nil {
		t.Fatal("accepted wrong confirmation")
	}
	testutil.WriteFile(t, filepath.Join(b.Home, "MEMORY.md"), "old")
	if _, err := bothist.Record(t.Context(), b.Paths, bothist.Source{Author: "bot"}); err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, filepath.Join(b.State, "pending/transfer"), "{")
	if err := os.Chmod(filepath.Join(b.State, "pending"), 0); err != nil {
		t.Fatal(err)
	}
	if err := b.Retire(b.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := FinishRemoval(t.Context(), root, b.ID, func(err error) { t.Error(err) }, func(int) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if calls := read(t, root, "calls"); calls != "connect\nkill --json t1\nrm --json t1\n" {
		t.Fatal(calls)
	}
	if files, err := os.ReadDir(filepath.Dir(b.State)); err != nil || len(files) != 0 || read(t, trashDir, "MEMORY.md") != "old" {
		t.Fatal(files, err)
	}
	next := create(t, root)
	if next.ID == b.ID || read(t, next.Home, "MEMORY.md") != "" {
		t.Fatal(next)
	}
	log, err := bothist.List(t.Context(), next.Paths, 0)
	if err != nil || len(log) != 1 || log[0].Author != "owner" || log[0].CanUndo {
		t.Fatal(log, err)
	}
	if err := b.PrepareChat(); err == nil {
		t.Fatal("prepared a missing state")
	}
	if _, err := os.Stat(b.State); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if err := os.Mkdir(b.State, 0o700); err != nil {
		t.Fatal(err)
	}
	prepareErr := b.PrepareChat()
	if _, err := b.Set(Change{Name: &b.ID}); err == nil || prepareErr == nil || b.Retire(b.ID) == nil {
		t.Fatal("stale UUID changed the new bot")
	}
	if files, err := os.ReadDir(b.State); err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
	if got, err := Load(root, "demo"); err != nil || !same(got, next) {
		t.Fatal(got, err)
	}
}

func TestChatConsent(t *testing.T) {
	before := agent.Registry
	t.Cleanup(func() { agent.Registry = before })
	agent.Registry = agenttest.ChatRoles("claude")
	root := t.TempDir()
	ctx := t.Context()
	profile := agent.Profile{Agent: "codex"}
	if _, err := New(ctx, root, "demo", "Test", "", profile, ""); err == nil {
		t.Fatal("missing consent decision")
	}
	if _, err := os.Stat(filepath.Join(root, "bots")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("created before consent decision", err)
	}
	b, err := New(ctx, root, "demo", "Test", "", profile, TrustHome)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := ByID(root, b.ID)
	if err != nil || !loaded.Trusted() || loaded.Trust != b.Trust {
		t.Fatal("trust missing from published home", err)
	}
	changed, err := b.Set(Change{Name: new("Changed"), Paused: new(true), Agent: new("claude")})
	if err != nil || !changed.Trusted() || changed.Trust != b.Trust {
		t.Fatal("settings lost trust", err)
	}
	changed.ID = UUID()
	if changed.Trusted() {
		t.Fatal("wrong UUID")
	}
	other, err := New(ctx, root, "other", "Test", "", profile, NoLaunch)
	if err != nil || other.Trusted() || !errors.Is(other.PrepareChat(), ErrTrust) {
		t.Fatal("untrusted home", err)
	}
	changed = b
	changed.Home = other.Home
	if changed.Trusted() {
		t.Fatal("wrong path")
	}
	other, err = other.ConfirmTrust()
	if err != nil || !other.Trusted() {
		t.Fatal("later consent", err)
	}
	if _, err := os.Stat(filepath.Join(other.Home, "AGENTS.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	testutil.WriteFile(t, filepath.Join(other.Home, ".codex/hooks.json"), "project")
	if err := other.PrepareChat(); err != nil {
		t.Fatal(err)
	}
	if read(t, other.Home, ".codex/hooks.json") != "project" || read(t, other.Home, "AGENTS.md") == "" || read(t, other.Home, "skills/herdr-memory/SKILL.md") == "" {
		t.Fatal("project hook or instructions")
	}
	for _, file := range []string{".claude/settings.json", ".herdr-bots-pi.js"} {
		if _, err := os.Stat(filepath.Join(other.Home, file)); !errors.Is(err, os.ErrNotExist) {
			t.Fatal(file, err)
		}
	}
}
