package daemon

import (
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"herdr-tools/ws/internal/automation"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/bothist"
	"herdr-tools/ws/internal/botitem"
	"herdr-tools/ws/internal/botjournal"
	"herdr-tools/ws/internal/botrun"
	"herdr-tools/ws/internal/hcx"
	"herdr-tools/ws/internal/source/herdr"
	"herdr-tools/ws/internal/tidyup"
)

func TestDedicatedHistoryAfterCleanup(t *testing.T) {
	f := setup(t, "codex")
	f.ready()
	a := f.rule("one")
	a.RunsIn = "new"
	f.rules(a)
	f.event(1)
	f.pulse()
	r := f.runs()[1]
	f.respond(r, "NO_REPLY")
	f.pulse()
	f.now = f.now.Add(31 * 24 * time.Hour)
	f.pulse()
	chats, err := botjournal.List(f.Root, f.Bot, true, f.d.warn)
	check(t, err)
	if _, err := botrun.Load(f.Root, r.ID); !os.IsNotExist(err) || len(chats.Sessions) != 1 || chats.Sessions[0].Session != "session-"+f.state().MainConversation {
		t.Fatal(err, chats.Sessions)
	}
}

func TestStartupTransfer(t *testing.T) {
	for _, kind := range []string{"conflict", "unreadable", "invalid", "inbox down"} {
		t.Run(kind, func(t *testing.T) {
			f := setup(t, "codex")
			log, err := bothist.List(t.Context(), f.Paths, 1)
			check(t, err)
			dir := filepath.Join(f.State, "pending")
			check(t, os.Mkdir(dir, 0700))
			path, want := filepath.Join(dir, "transfer"), "transfer"
			data := fmt.Sprintf(`{"Home":%q,"Head":%q,"Tmp":%q,"Files":[{"Path":"MEMORY.md","Saved":"MEMORY.md","After":"new"}]}`, f.Home, log[0].ID+"\n", filepath.Join(f.State, "apply-test"))
			if kind == "invalid" {
				data = "{"
			}
			check(t, os.WriteFile(path, []byte(data), 0600))
			inbox := filepath.Join(f.Root, "state/inbox.jsonl")
			if kind == "inbox down" {
				check(t, os.WriteFile(inbox, nil, 0))
				check(t, os.Chmod(dir, 0))
				defer os.Chmod(dir, 0700)
			} else if kind == "unreadable" {
				check(t, os.Chmod(path, 0))
			} else if kind == "conflict" {
				want = "MEMORY.md"
			}
			for range 2 {
				f.restart()
				f.d.removals(t.Context(), true)
			}
			if kind == "inbox down" {
				check(t, os.Chmod(inbox, 0600))
			}
			if row := f.d.read()[0]; kind != "conflict" && row.err == nil {
				t.Error("read a partial transfer")
			}
			f.d.removals(t.Context(), true)
			if cards := f.inbox(); len(cards) != 1 || cards[0].Kind != "error" || cards[0].Bot != f.ID || !strings.Contains(cards[0].Body, want) {
				t.Fatal(cards)
			}
		})
	}
}

func TestStartupDuringCreate(t *testing.T) {
	f := setup(t, "codex")
	other, err := bot.New(t.Context(), f.Root, "other", "Other", "", f.Agent, bot.NoLaunch)
	check(t, err)
	stage := filepath.Join(filepath.Dir(other.State), other.Slug+".new")
	check(t, os.Rename(other.State, stage))
	check(t, os.Remove(filepath.Join(stage, "write.lock")))
	f.pulse()
	check(t, os.Chmod(filepath.Join(f.Home, "bot.json"), 0))
	f.d.removals(t.Context(), true)
	f.pulse()
	if _, err := os.Stat(filepath.Join(stage, "write.lock")); !os.IsNotExist(err) || len(f.d.homes) != 1 || f.d.homes[f.ID].view.Error == "" {
		t.Fatal("staging directory treated as a published bot", err)
	}
}

func (f *fixture) ready() {
	f.Helper()
	start := f.queue("start")
	f.pulse()
	f.respond(start, "NO_REPLY")
	f.sent = nil
	f.h.next = 1
	f.pulse()
	if !f.state().Ready[f.Agent.Agent] || !f.state().Introduced || len(f.runs()) != 1 {
		f.Fatal(f.state(), f.runs())
	}
	f.now = f.now.Add(time.Second)
}

func (f *fixture) rule(id string) automation.Rule {
	return automation.Rule{ID: "a_" + id, Name: "Review", Prompt: "Check", Enabled: true, Since: f.now.Add(-time.Hour),
		Trigger: automation.Trigger{Once: true, On: []automation.Filter{{Event: "herdr.agent_done", App: "codex"}}}, RunsIn: "chat", ResultsTo: "herdr"}
}

func (f *fixture) rules(rules ...automation.Rule) {
	f.Helper()
	lock, err := f.Lock(f.Context())
	check(f.T, err)
	defer lock.Close()
	check(f.T, f.WriteJSON("automations.json", rules))
}

func (f *fixture) event(turn uint64) {
	f.h.terms["t8"] = hcx.Terminal{Address: "t8", CWD: "/work/api", Turn: turn, State: "live", Status: &hcx.Status{App: "codex", State: "done"}}
	f.d.update(herdr.Update{Type: "snapshot", Terminals: maps.Clone(f.h.terms)})
}

func (f *fixture) step(count int) {
	f.Helper()
	p := f.d.plan(f.d.read())[0]
	if count < 0 {
		count = len(p.steps)
	}
	for _, step := range p.steps[:count] {
		check(f.T, step(f.Context()))
	}
	if count == len(p.steps) {
		f.d.finish(p, nil)
	}
}

func (f *fixture) cursor() {
	f.Helper()
	s := f.state()
	rows, end, err := botjournal.Read(f.State, botjournal.Position{}, func(e error) { f.Error(e) })
	check(f.T, err)
	if s.Journal != end || len(rows) == 0 {
		f.Fatal(s.Journal, end, rows)
	}
}

func TestPendingInboxAfterEOF(t *testing.T) {
	f := setup(t, "claude")
	check(t, os.WriteFile(filepath.Join(f.Root, "state/inbox.jsonl"), nil, 0400))
	check(t, botrun.Post(t.Context(), f.Bot, botrun.Card{Bot: f.ID, ID: "pending"}, f.d.warn))
	f.event(1)
	f.d.update(herdr.Update{Err: io.EOF})
	f.step(-1)
	p := f.d.plan(f.d.read())[0]
	check(t, p.execute(t.Context()))
	if f.d.finish(p, nil) || !p.h.recovered {
		t.Fatal("unexpected retry or missing journal replay after EOF")
	}
}

func TestReplayAfterEOF(t *testing.T) {
	for _, point := range []string{"receipt", "delivery_unknown", "exited", "paused", "precheck_error", "result", "answer", "tidy", "waiting_limit", "queued"} {
		t.Run(point, func(t *testing.T) {
			f := setup(t, "claude")
			f.ready()
			f.now = time.Now()
			a, i := f.rule("wake"), f.item("")
			a.Item = i.N
			r := botrun.Request{Bot: f.ID, Conversation: f.state().MainConversation, Rule: &a, Now: f.now, Profile: f.Agent, Event: botrun.Event{Key: "herdr:t8:1:done"}}.Queue().Run
			switch point {
			case "receipt":
				f.rules(a)
				r.Status, r.Session, r.Turn, r.SendingAt, r.Phase = "running", "s", "work", f.now, "accepted"
			case "delivery_unknown", "exited", "paused":
				f.rules(a)
				r.Status, r.Reason, r.EndedAt = "error", point, f.now
				if point == "paused" {
					r.Status = "skipped"
				}
			case "precheck_error":
				a.Trigger = automation.Trigger{Schedule: "hourly"}
				r = botrun.Request{Bot: f.ID, Conversation: f.state().MainConversation, Rule: &a, Now: f.now, Profile: f.Agent}.Queue().Run
				r.Status, r.Reason, r.EndedAt = "skipped", point, f.now
			case "result", "answer":
				if point == "answer" {
					r = f.request(f.ask(i.N, "Ready?"), "answer", "panel")
				}
				r.Status, r.Result.Text, r.EndedAt = "done", "review", f.now
			case "tidy":
				r = f.queue("tidy")
				r.Status, r.EndedAt, r.Tidy = "done", f.now, &tidyup.Result{Run: r.ID, At: f.now, Status: "applied"}
			case "waiting_limit", "queued":
				f.changeItem(i.N, botitem.Change{Status: "working"})
				r = f.request(i, "comment", "panel")
				f.pulse()
				turn := f.accept(r)
				result, err := turn.transition(t.Context(), botrun.Fact{Kind: "limit", Session: turn.run.Session, Turn: turn.run.Turn, ResetAt: f.now.Add(time.Hour)})
				check(t, err)
				r = result.Run
				r.Status = point
				if point == "queued" {
					check(t, botitem.LimitWait(t.Context(), f.Bot, i.N, r.ID, f.now, func() (time.Time, error) { return r.ResumeAt, nil }))
					f.now = r.ResumeAt
				}
			}
			check(t, botrun.Save(t.Context(), f.Bot, r))
			f.restart()
			f.d.update(herdr.Update{Type: "snapshot", Terminals: maps.Clone(f.h.terms)})
			f.d.update(herdr.Update{Err: io.EOF})
			f.step(-1)
			f.pulse()
			rules, err := automation.List(f.Bot)
			check(t, err)
			if point == "receipt" && len(rules) != 0 || r.Trigger.Once && r.Reason != "" && (len(rules) != 1 || rules[0].Enabled) {
				t.Error("unexpected one-time rules", rules)
			}
			if !r.EndedAt.IsZero() && point != "answer" && len(f.inbox()) != 1 || point == "tidy" && f.state().Tidy.Run != r.ID {
				t.Error("missing result", f.inbox())
			}
			i = f.showItem(i.N)
			if (point == "result" || point == "answer") && i.Events[len(i.Events)-1].Text != "review" ||
				point == "waiting_limit" && i.Status != "waiting" || point == "queued" && i.Status != "working" {
				t.Error(i.Status, i.Events)
			}
		})
	}
}

func TestSleepAndOnce(t *testing.T) {
	f := setup(t, "codex")
	f.now = time.Date(2026, 6, 1, 10, 5, 0, 0, time.Local)
	slow, daily, once := f.rule("hour"), f.rule("day"), f.rule("by")
	slow.Trigger = automation.Trigger{Schedule: "hourly"}
	daily.Trigger = automation.Trigger{Schedule: "daily@10:00"}
	once.Trigger = automation.Trigger{Once: true, By: f.now}
	f.rules(slow, daily, once)
	_, err := f.Set(bot.Change{Paused: new(true)})
	check(t, err)
	f.pulse()
	f.now = f.now.Add(13 * time.Hour)
	f.restart()
	f.pulse()
	f.pulse()
	r := f.runs()
	if len(r) != 3 || r[2].Slot.Hour() != 23 || r[2].Reason != "paused" || r[2].Count != 2 {
		t.Fatal(r)
	}
	f.now = f.now.Add(24 * time.Hour)
	f.pulse()
	r = f.runs()
	if len(r) != 4 || !slices.ContainsFunc(r, func(r botrun.Run) bool { return r.Automation == slow.ID && r.Count == 3 }) ||
		!slices.ContainsFunc(r, func(r botrun.Run) bool { return r.Automation == daily.ID && r.Reason == "missed" }) {
		t.Fatal(r)
	}
	_, err = f.Set(bot.Change{Paused: new(false)})
	check(t, err)
	f.pulse()
	first := f.queue("")
	f.pulse()
	f.respond(first, "NO_REPLY")
	f.sent = nil
	f.pulse()
	if len(f.sent) != 1 || len(f.runs()) != 5 || !strings.Contains(f.sent[0], "schedule: a_by") {
		t.Fatal(f.sent, f.runs())
	}
}

func TestEventPartialWrite(t *testing.T) {
	f := setup(t, "codex")
	f.pulse()
	a, b := f.rule("first"), f.rule("second")
	f.rules(a, b)
	f.event(1)
	f.step(1)
	if len(f.runs()) != 1 || len(f.state().Seen) != 0 {
		t.Fatal(f.runs(), f.state())
	}
	f.restart()
	f.pulse()
	if len(f.runs()) != 2 || len(f.state().Seen) != 2 {
		t.Fatal(f.runs(), f.state())
	}
	f.now = f.now.Add(15 * 24 * time.Hour)
	f.restart()
	f.pulse()
	if len(f.runs()) != 2 || len(f.state().Seen) != 0 || f.state().LastState["t8"].Turn != 1 {
		t.Fatal(f.runs(), f.state())
	}
}
