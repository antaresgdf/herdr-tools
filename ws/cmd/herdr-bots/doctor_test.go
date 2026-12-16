package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botjournal"
	"herdr-tools/ws/internal/botrun"
	"herdr-tools/ws/internal/testutil"
)

func doctorFix(c command, b bot.Bot) {
	dir := c.TempDir()
	login := probeScript(c, "login")
	c.Setenv("SHELL", filepath.Join(dir, "no-shell"))
	c.Setenv("PATH", dir)
	c.problem(2, "doctor", "-json", "-fix", "-agent", "codex")
	for _, key := range []string{"HERDR_BOT_ID", "HERDR_BOT_WORKER", "HERDR_RUN_ID"} {
		c.Setenv(key, b.ID)
		c.problem(6, "doctor", "-json", "-fix", "-bot", b.ID)
		c.ok("doctor", "-json")
		c.Setenv(key, "")
	}
	check := func(args ...string) report {
		return decode[report](c.T, c.ok(append([]string{"doctor", "-json"}, args...)...))
	}
	want := func(r report, id, code, action string, fixable bool) {
		c.Helper()
		for _, f := range r.Findings {
			if f.Bot == id && f.Code == code && strings.Contains(f.Action, action) && f.Fixable == fixable && f.Message != "" && f.Severity != "" {
				return
			}
		}
		c.Fatalf("missing %s %s in %+v", id, code, r)
	}
	other := decode[bot.Bot](c.T, c.fixture("show"))
	other.Slug, other.ID = "docs", "41620000-d23b-4a36-a629-d7fce83501b5"
	other.Tidy.On = false
	testutil.WriteFile(c.T, filepath.Join(c.root, "bots/docs/bot.json"), encode(c.T, other))
	testutil.WriteFile(c.T, filepath.Join(c.root, "bots/docs/automations.json"), "[]")
	must(c.T, os.MkdirAll(filepath.Join(c.root, "state/bots", other.ID), 0700))
	c.publish(time.Now())
	b, err := b.ConfirmTrust()
	must(c.T, err)
	c.ok("set", "-bot", b.Slug, "-tidy=false")
	r := check("-fix")
	want(r, "", "hc", "hc ls", false)
	want(r, b.ID, "not_installed", "Install Codex CLI", false)
	want(r, other.ID, "trust", "Allow and start", false)
	var snapshot report
	snapshot.checkHome(c.Context(), b, publicBot{Warnings: []string{"Codex does not trust hook stop", "Project-local config, hooks, and exec policies are disabled", "webhook unavailable"}}, nil, nil)
	if !slices.Equal(snapshot.Warnings, []string{b.Slug + " · webhook unavailable"}) {
		c.Fatal(snapshot.Warnings)
	}
	must(c.T, os.WriteFile(filepath.Join(dir, "codex"), []byte("#!/bin/sh\n"+login+"\n"), 0700))
	want(check(), b.ID, "signed_out", "codex login", false)
	cwd, err := os.Getwd()
	must(c.T, err)
	c.acceptWake()
	c.Chdir(cwd)
	r = check()
	want(r, other.ID, "bot_error", "Open chat", false)
	want(check("-bot", other.Slug), other.ID, "bot_error", "Open chat", false)
	c.publish(time.Now().Add(-91 * time.Second))
	want(check("-fix"), "", "daemon_tick", "30 seconds", false)
	home := func(name string) string { return filepath.Join(b.Home, name) }
	files := []string{"AGENTS.md", "MEMORY.md", "memory/one", "skills/local/SKILL.md", ".claude/settings.json"}
	for _, name := range files {
		testutil.WriteFile(c.T, home(name), "mine")
	}
	main := botjournal.Conversation{Bot: b.ID, ID: "home", StartRun: "start", StartOutcome: "error", Run: "start", Status: "error", Reason: "empty_answer"}
	c.state("bots/"+b.ID+"/state.json", encode(c.T, botjournal.Snapshot{MainConversation: main.ID, Conversations: map[string]botjournal.Conversation{main.ID: main}}))
	now := time.Now()
	var inbox string
	for _, id := range []string{"start", "owner", "rule", "later", "child", "success"} {
		run := botrun.Run{ID: id, Bot: b.ID, Conversation: "home", Source: "owner", Status: "error", EndedAt: now}
		switch id {
		case "start":
			run.Source, run.Prompt = "job", "start\nHello"
		case "rule":
			run.Source, run.Automation = "schedule", "a1"
		case "later":
			run.EndedAt = now.Add(2 * time.Minute)
		case "child":
			run.Status, run.Conversation = "done", "new-one"
		case "success":
			run.Status, run.EndedAt = "done", now.Add(time.Minute)
		}
		if id == "success" {
			c.state("inbox.jsonl", inbox)
			want(check("-fix"), b.ID, "start_failed", "send a message", false)
			if _, err = os.Stat(filepath.Join(c.root, "state/inbox.acked")); !os.IsNotExist(err) {
				c.Fatal(err)
			}
		}
		c.state("runs/"+id+".json", encode(c.T, run))
		if run.Status == "error" {
			inbox += encode(c.T, botrun.Card{Bot: b.ID, ID: id, Run: id, Kind: "error", At: run.EndedAt, Body: id}) + "\n"
		}
	}
	inbox += encode(c.T, botrun.Card{Bot: b.ID, ID: "history_owner", Run: "owner", Kind: "error", At: now, Body: "File history"}) + "\n"
	c.state("inbox.jsonl", inbox)
	child := botrun.Run{ID: "pending", Bot: b.ID, Conversation: "new-one", Status: "running"}
	c.state("runs/pending.json", encode(c.T, child))
	want(check("-fix"), b.ID, "stale_inbox", "Wait", false)
	child.Status = "done"
	c.state("runs/pending.json", encode(c.T, child))
	work, err := bot.WorkLock(b.State)
	must(c.T, err)
	if got := check("-fix"); len(got.Repairs) != 1 || got.Repairs[0].Outcome != "failed" {
		c.Fatal(got)
	}
	work.Close()
	if got := check("-fix", "-bot", b.ID); len(got.Repairs) != 1 || got.Repairs[0].Outcome != "fixed" || !strings.Contains(got.Message, "shared") {
		c.Fatal(got)
	}
	if got := check("-fix"); len(got.Repairs) != 0 {
		c.Fatal(got)
	}
	if got := strings.Fields(c.read(filepath.Join(c.root, "state/inbox.acked"))); !slices.Equal(got, []string{"start", "owner"}) {
		c.Fatal(got)
	}
	if c.read(filepath.Join(c.root, "state/inbox.jsonl")) != inbox {
		c.Fatal("Inbox rewritten")
	}
	for _, name := range files {
		if c.read(home(name)) != "mine" {
			c.Fatal(name)
		}
	}
}
