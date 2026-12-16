package main

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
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
	c.state("bots/"+b.ID+"/state.json", `{"mainConversation":"main","conversations":{"new-r_1":{"bot":"`+b.ID+`","id":"new-r_1","dedicated":true}}}`)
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
	c.problem(2, append(show, "-run", r.ID)...)
	c.problem(2, append(show, "-before", "?")...)
	target := []string{"-json", "-bot", b.ID, "-conversation", "main", "-run", r.ID, "-attempt", "1"}
	c.problem(7, append([]string{"stop"}, target...)...)
	answer := append(append([]string{"answer"}, target...), "-question", "q")
	c.problem(2, append(answer, "-answers", "{}")...)
	c.problem(2, append(answer, "-answers", "{}", "-answers-file", "absent")...)
	got := map[string]any{"chat": decode[any](c.T, address), "send": decode[any](c.T, receipt), "page": decode[any](c.T, page)}
	c.equal(encode(c.T, got), want)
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
