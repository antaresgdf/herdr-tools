package main

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botjournal"
	"herdr-tools/ws/internal/botrun"
)

func (c command) acceptWake() {
	c.Helper()
	c.Chdir(filepath.Join(c.root, "state"))
	listener, err := net.Listen("unix", "daemon.sock")
	must(c.T, err)
	c.Cleanup(func() { listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			var req struct{ Action string }
			if json.NewDecoder(conn).Decode(&req) == nil && (req.Action == "wake" || req.Action == "ping") {
				_ = json.NewEncoder(conn).Encode("ok")
			}
			conn.Close()
		}
	}()
}

func chatCommands(c command, b bot.Bot) {
	if msg := c.problem(2, "new", "-name", "Test", "-agent", "codex", "-json", "test"); !strings.Contains(msg, "-trust") {
		c.Fatal(msg)
	}
	if _, err := os.Stat(filepath.Join(c.root, "bots/test")); !os.IsNotExist(err) {
		c.Fatal(err)
	}
	want := c.fixture("chat-commands")
	c.publish(time.Now())
	c.acceptWake()
	address := c.ok("chat", "-bot", b.ID, "-json", "-trust")
	home, err := bot.Load(c.root, b.Slug)
	if err != nil || !home.Trusted() {
		c.Fatal(home, err)
	}
	c.state("bots/"+b.ID+"/state.json", `{"mainConversation":"main","conversations":{"main":{"bot":"`+b.ID+`","id":"main"},"new-r_1":{"bot":"`+b.ID+`","id":"new-r_1","dedicated":true}}}`)
	send := []string{"send", "-bot", b.ID, "-json", "-via", "panel", "-conversation", "main", "-message-id", "key", "-text", "Hello"}
	receipt := c.ok(send...)
	c.equal(c.ok(send...), receipt)
	r, err := botrun.Load(c.root, decode[map[string]string](c.T, receipt)["id"])
	if err != nil || r.ResultsTo != "none" || r.MessageID != "key" || r.Conversation != "main" {
		c.Fatal(r, err)
	}
	c.problem(2, append(send, "-text", "changed")...)
	c.problem(4, append(send, "-conversation", "another")...)
	other := decode[map[string]string](c.T, c.ok(append(send, "-conversation", "new-r_1")...))
	if other["conversation"] != "new-r_1" || other["id"] == r.ID {
		c.Fatal(other)
	}
	c.problem(2, "send", "-json", "-bot", b.ID, "-conversation", "main", "-text", "missing key")
	chat := []string{"-json", "-bot", b.ID, "-conversation", "main"}
	c.ok(append(send, "-message-id", "second", "-text", "Second")...)
	c.ok(append([]string{"queue", "move", "-message-id", "second", "-before", "key"}, chat...)...)
	if runs, err := botrun.List(c.root); err != nil || runs[0].MessageID != "second" {
		c.Fatal(runs, err)
	}
	c.problem(4, append([]string{"queue", "move", "-message-id", "absent"}, chat...)...)
	c.problem(2, append([]string{"queue", "move"}, chat...)...)
	// Nothing runs here, so no turn can take the message.
	c.problem(2, append([]string{"queue", "now", "-message-id", "second"}, chat...)...)
	c.problem(7, append([]string{"queue", "now", "-message-id", "second", "-run", "r_1", "-attempt", "1"}, chat...)...)
	c.ok(append([]string{"queue", "rm", "-message-id", "second"}, chat...)...)
	c.ok(append([]string{"queue", "resume"}, chat...)...)
	c.problem(4, "queue", "resume", "-json", "-bot", b.ID, "-conversation", "gone")
	c.problem(2, "queue", "resume", "-json", "-bot", b.ID)
	at := time.Date(2026, 12, 15, 7, 0, 0, 0, time.UTC)
	created := botjournal.Event{Bot: b.ID, Conversation: "main", Event: "conversation_created", At: at}
	r.Attempt, r.Number = 1, 1
	message := botjournal.RunEvent(r, "message", at)
	r.Source, r.AutomationName, r.Item = "job", "Daily", 7
	trial := botjournal.RunEvent(r, "message", at)
	if trial.AutomationName != "Daily" || trial.Item != 7 {
		c.Fatal(trial)
	}
	c.state("bots/"+b.ID+"/journal/2026-12-15.jsonl", encode(c.T, created)+"\n"+encode(c.T, message)+"\n")
	show := []string{"chats", "show", "-json", "-bot", b.ID, "-conversation", "main"}
	page := c.ok(append(show, "-limit", "1")...)
	p := decode[botjournal.Page](c.T, page)
	if len(p.Events) != 1 || !p.HasOlder || p.Events[0].Event.Event != "message" {
		c.Fatal(p)
	}
	prev := decode[botjournal.Page](c.T, c.ok(append(show, "-before", p.First, "-through", p.Through)...))
	if len(prev.Events) != 1 || prev.Events[0].Event.Event != "conversation_created" {
		c.Fatal(prev)
	}
	c.equal(c.ok(append(show, "-after", prev.Next, "-through", p.Through)...), page)
	if len(decode[botjournal.Page](c.T, c.ok(show...)).Events) != 2 {
		c.Fatal("missing history")
	}
	feed := append(show, "-view", "feed")
	first := decode[botjournal.Page](c.T, c.ok(append(feed, "-limit", "1")...))
	if !first.HasMore || len(first.Events) != 1 || first.Events[0].Event.Event != "conversation_created" {
		c.Fatal(first)
	}
	tail := decode[botjournal.Page](c.T, c.ok(append(show, "-view", "journal", "-after", first.Next, "-through", first.Through)...))
	if len(tail.Events) != 1 || tail.First != p.First || tail.Events[0].Event.MessageID != p.Events[0].Event.MessageID {
		c.Fatal(tail)
	}
	c.problem(2, append(feed, "-before", p.First)...)
	c.problem(2, append(show, "-view", "summary")...)
	c.problem(2, append(show, "-run", r.ID)...)
	c.problem(2, append(show, "-before", "?")...)
	target := []string{"-json", "-bot", b.ID, "-conversation", "main", "-run", r.ID, "-attempt", "1"}
	c.problem(7, append([]string{"stop"}, target...)...)
	answer := append(append([]string{"answer"}, target...), "-question", "q")
	c.problem(2, append(answer, "-answers", "{}")...)
	c.problem(2, append(answer, "-answers", "{}", "-answers-file", "absent")...)
	got := map[string]any{"chat": decode[any](c.T, address), "send": decode[any](c.T, receipt), "page": decode[any](c.T, page)}
	c.equal(encode(c.T, got), want)
	// A new chat answers with another agent and can become Home Chat.
	side := decode[map[string]string](c.T, c.ok("chats", "new", "-bot", b.ID, "-json"))["conversation"]
	c.ok("chats", "set", "-bot", b.ID, "-json", "-conversation", side, "-agent", "claude", "-model", "opus")
	list := func() []botjournal.Chat {
		return decode[botjournal.Chats](c.T, c.ok("chats", "-bot", b.ID, "-json")).Conversations
	}
	if rows := list(); len(rows) != 2 || rows[0].ID != "main" || rows[1].ID != side || rows[1].Agent != "claude" {
		c.Fatal(rows)
	}
	c.ok("chats", "main", "-bot", b.ID, "-json", "-conversation", side)
	if rows := list(); rows[0].ID != side || !rows[0].Main || rows[0].Agent != home.Agent.Agent {
		c.Fatal(rows)
	}
	c.problem(4, "chats", "set", "-bot", b.ID, "-json", "-conversation", side, "-agent", "claude")
	c.problem(4, "chats", "main", "-bot", b.ID, "-json", "-conversation", "new-r_1")
	c.problem(2, "chats", "main", "-bot", b.ID, "-json")
	c.problem(2, "chats", "set", "-bot", b.ID, "-json", "-conversation", "main")
	c.ok("chats", "main", "-bot", b.ID, "-json", "-conversation", "main")
}

// projects opens the owner's chats in a folder. They are no bot for other commands.
func projects(c command) {
	dir, id := c.TempDir(), bot.UUID()
	open := []string{"project", "open", "-json", "-dir", dir, "-agent", "claude", "-conversation", id}
	got := decode[map[string]string](c.T, c.ok(open...))
	if got["conversation"] != id || got["name"] != filepath.Base(dir) {
		c.Fatal(got)
	}
	c.equal(c.ok(open...), encode(c.T, got))
	second := decode[map[string]string](c.T, c.ok("project", "open", "-json", "-dir", dir, "-agent", "codex"))
	if second["bot"] != got["bot"] || second["conversation"] == id {
		c.Fatal(second)
	}
	c.problem(2, "project", "-json")
	c.problem(2, "project", "open", "-json", "-agent", "claude")
	c.problem(2, "project", "open", "-json", "-dir", dir, "-agent", "absent")
	c.problem(2, "project", "open", "-json", "-dir", dir, "-agent", "claude", "-conversation", "../x")
	c.problem(3, "project", "open", "-json", "-dir", filepath.Join(dir, "gone"), "-agent", "claude")
	owner := []string{"-json", "-bot", got["bot"]}
	// The command waits until the daemon has seen the folder.
	c.state("pub/status.json", encode(c.T, map[string]any{"daemon": map[string]any{"tickAt": time.Now()},
		"bots": []any{map[string]any{"id": got["bot"], "mainConversation": "main"}}}))
	c.acceptWake()
	c.ok(append([]string{"chat", "-trust"}, owner...)...)
	if rows := decode[botjournal.Chats](c.T, c.ok(append([]string{"chats"}, owner...)...)).Conversations; len(rows) != 2 || rows[0].Main || rows[1].Main {
		c.Fatal(rows)
	}
	c.problem(2, append([]string{"send", "-text", "No project chat"}, owner...)...)
	c.ok(append([]string{"send", "-via", "panel", "-conversation", id, "-message-id", "key", "-text", "Hello"}, owner...)...)
	c.ok(append([]string{"project", "set", "-permissions", "full"}, owner...)...)
	bots, err := bot.List(c.root)
	must(c.T, err)
	if i := slices.IndexFunc(bots, func(b bot.Bot) bool { return b.ID == got["bot"] }); i < 0 || bots[i].Asks() || !bots[i].Trusted() {
		c.Fatal(bots)
	}
	c.problem(2, append([]string{"project", "set", "-permissions", "some"}, owner...)...)
	for _, line := range []string{"set -name Other", "automations list", "chats main -conversation " + id, "tidy", "item list", "connect telegram", "history"} {
		if msg := c.problem(2, append(strings.Fields(line), owner...)...); !strings.Contains(msg, "only chats") {
			c.Fatal(line, msg)
		}
	}
	if list := c.ok("list", "-json"); strings.Contains(list, got["bot"]) {
		c.Fatal(list)
	}
	if report := c.run(0, "", "doctor", "-json"); strings.Contains(report, got["bot"]) {
		c.Fatal(report)
	}
	// An agent must not open chats or lift its own limits.
	c.Setenv("HERDR_BOT_BG", "chat")
	c.problem(6, open...)
	c.problem(6, append([]string{"project", "set", "-permissions", "full"}, owner...)...)
	c.problem(6, append([]string{"answer", "-conversation", id, "-run", "r", "-attempt", "1", "-question", "q", "-answers", "{}"}, owner...)...)
}

func toolCommands(c command, b bot.Bot) {
	c.addItem()
	rule := decode[struct{ ID string }](c.T, c.ok("automations", "add", "-json", "-name", "Demo", "-prompt", "Review", "-trigger", "hourly"))
	for _, line := range []string{"set -paused", "set -setup done -name Other", "chat -trust", "stop -conversation main -run r -attempt 1", "answer -conversation main -run r -attempt 1", "inbox -ack id", "undo 123", "rm -yes", "connect telegram", "disconnect telegram", "tidy", "retry r"} {
		c.problem(6, append(strings.Fields(line), "-bot", b.ID, "-json")...)
	}
	c.Setenv("HERDR_BOT_WORKER", b.ID)
	c.problem(6, "reply", "-file", "report", "-json")
	c.problem(6, "send", "-item", "1", "-text", "test", "-json")
	c.Setenv("HERDR_BOT_WORKER", "")
	c.Setenv("HERDR_BOT_ID", "")
	c.problem(6, "item", "comment", "-bot", b.ID, "-json", "-text", "wrong", "1")
	c.asBot(b)
	run, err := botrun.Load(c.root, os.Getenv("HERDR_RUN_ID"))
	must(c.T, err)
	run.Phase, run.Status, run.EndedAt = "final", "done", time.Now()
	must(c.T, botrun.Save(c.Context(), b, run))
	for _, line := range []string{"set -setup done", "item comment -text wrong 1", "automations edit -name Other " + rule.ID, "automations run " + rule.ID, "automations rm " + rule.ID, "automations add -name Demo -prompt Review -trigger hourly", "automations watch-pr owner/project#7"} {
		args := strings.Fields(line)
		at := 1
		if args[0] != "set" {
			at = 2
		}
		c.problem(6, append(args[:at:at], append([]string{"-json"}, args[at:]...)...)...)
	}
	c.asOwner()
	c.Setenv("HERDR_BOT_BG", "tidy")
	for _, cmd := range []string{"new", "rm", "connect", "undo", "tidy"} {
		c.problem(6, cmd, "-json")
	}
}
