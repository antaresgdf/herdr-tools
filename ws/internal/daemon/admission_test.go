package daemon

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"herdr-tools/ws/internal/automation"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botrun"
)

func TestAutomationDuringChatStart(t *testing.T) {
	f := setup(t, "codex")
	f.ready()
	first, second := f.rule("one"), f.rule("two")
	first.RunsIn = "new"
	f.rules(first)
	f.event(1)
	f.pulse()
	r := f.runs()[1]
	f.accept(r)
	main := f.queue("")
	f.pulse()
	f.now = f.now.Add(time.Second)
	f.rules(second)
	f.event(2)
	f.pulse()
	if len(f.sent) != 2 || f.runs()[3].Status != "queued" || f.load(main).Status != "running" {
		t.Fatal(f.sent)
	}
	f.respond(r, "done")
	f.respond(main, "NO_REPLY")
	f.pulse()
	if len(f.sent) != 3 || f.runs()[3].Conversation != main.Conversation {
		t.Fatal(f.sent)
	}
}

func TestChatQueueOrder(t *testing.T) {
	for _, app := range []string{"claude", "codex"} {
		f := setup(t, app)
		f.ready()
		first := f.queue("")
		f.pulse()
		f.now = f.now.Add(time.Second)
		next := f.queue("")
		f.accept(first)
		f.now = f.now.Add(3 * time.Minute)
		f.pulse()
		if f.load(first).Phase != "accepted" || f.load(next).Status != "queued" {
			t.Fatal(f.runs())
		}
		f.respond(first, "done")
		f.pulse()
		if f.load(next).Status != "running" || !strings.Contains(f.sent[1], next.ID) {
			t.Fatal(f.sent)
		}
	}
}

func TestFreshTimeZone(t *testing.T) {
	old := time.Local
	defer func() { time.Local = old }()
	time.Local = time.FixedZone("east", 19800)
	f := setup(t, "claude")
	f.ready()
	a := f.rule("once")
	a.Item = f.item("").N
	a.Trigger.By = f.now.Add(time.Hour)
	f.rules(a)
	time.Local = time.UTC
	f.restart()
	f.queue("")
	f.executeBatch(f.planBatch())
	if len(f.sent) != 1 {
		t.Fatal("same instants, new location")
	}
}

func TestRepeatedChangesVisible(t *testing.T) {
	f := setup(t, "claude")
	f.ready()
	f.queue("")
	for i := range 4 {
		p := f.planBatch()
		_, err := f.Set(bot.Change{Name: new(fmt.Sprint("Name ", i))})
		check(t, err)
		f.executeBatch(p)
	}
	if h := f.d.homes[f.ID]; !strings.Contains(h.view.Error, "bot.json") || len(f.sent) != 0 {
		t.Fatal(h.view.Error, f.sent)
	}
	f.pulse()
	if len(f.sent) != 1 || f.d.homes[f.ID].view.Error != "" {
		t.Fatal(f.sent)
	}
}

func TestUnreadableBotRetainsEvents(t *testing.T) {
	f := setup(t, "claude")
	r := f.workingWorker()
	f.rules(f.rule("event"))
	f.event(1)
	delete(f.h.terms, "t8")
	f.workerState("done", 5)
	path := filepath.Join(f.Home, "bot.json")
	check(t, os.Chmod(path, 0))
	f.pulse()
	check(t, os.Chmod(path, 0600))
	if h := f.d.homes[f.ID]; h == nil || !strings.Contains(h.view.Error, path) {
		t.Error("missing read error")
	}
	f.workerState("idle", 5)
	f.pulse()
	if !f.load(r).WorkerWarned || !slices.ContainsFunc(f.runs(), func(v botrun.Run) bool { return v.Automation == "a_event" }) {
		t.Fatal(f.runs())
	}
}

func TestUnreadableBotRetainsReceipt(t *testing.T) {
	f := setup(t, "claude")
	f.channel("one")
	r := f.resultForTelegram("approved")
	f.pulse()
	path := filepath.Join(f.Home, "bot.json")
	mockDelivery(t, func(context.Context, telegramRequest) (int, int) {
		check(t, os.Chmod(path, 0))
		return 200, 42
	})
	f.sendPart()
	check(t, os.Chmod(path, 0600))
	if f.outgoing() != nil || f.load(r).Delivery.Parts[0].MessageID != 42 {
		t.Fatal("lost receipt")
	}
}

func TestUnreadableBotRetainsDraft(t *testing.T) {
	f := setup(t, "codex")
	f.nightAgents()
	f.pair("a", "keep this")
	t.Setenv("WRITE", "retained\n")
	r := f.queue("tidy")
	p := f.planBatch()
	f.executeBatch(p)
	d := p.prepareNight(t.Context())
	p.night.draft, p.night.cancel = &d, func() {}
	path := filepath.Join(f.Home, "bot.json")
	check(t, os.Chmod(path, 0))
	f.pulse()
	check(t, os.Chmod(path, 0600))
	f.pulse()
	if f.load(r).Status != "done" || f.file("bots/demo/MEMORY.md") != "retained\n" {
		t.Fatal(f.load(r).Reason)
	}
}

func TestPendingRuleEdit(t *testing.T) {
	for _, mode := range []string{"model", "mode", "unlink"} {
		t.Run(mode, func(t *testing.T) {
			f := setup(t, "claude")
			f.ready()
			a := f.watch(f.item("").N, time.Time{})
			f.d.prs[prRef] = &prPoll{At: f.now, prView: prView{PR: prRef, State: "MERGED"}}
			if mode == "unlink" {
				a.Trigger = automation.Trigger{By: f.now, Once: true}
			} else if mode == "model" {
				a.RunsIn = "new"
			}
			f.rules(a)
			_, err := f.Set(bot.Change{Paused: new(true)})
			check(t, err)
			f.pulse()
			r := f.runs()[1]
			edit := map[string]automation.Change{"mode": {RunsIn: new("new")}, "unlink": {Item: new(0)}}
			_, err = automation.Edit(t.Context(), f.Bot, a.ID, edit[mode])
			check(t, err)
			_, err = f.Set(bot.Change{Paused: new(false), Model: map[string]*string{"model": new("sonnet")}[mode]})
			check(t, err)
			f.restart()
			f.pulse()
			if mode == "mode" {
				if got := f.load(r); got.Reason != "stale" || got.RunsIn != "chat" {
					t.Fatal(got)
				}
				return
			}
			if mode == "model" && f.load(r).Agent.Model != "sonnet" {
				t.Fatal(f.load(r))
			}
			f.respond(r, "done")
			f.pulse()
			r = f.load(r)
			rules, err := automation.List(f.Bot)
			check(t, err)
			if r.Status != "done" || len(f.sent) != 1 || len(rules) != 0 || mode == "unlink" && r.Item != 0 {
				t.Fatal(r.Status, r.Reason, f.sent, rules)
			}
		})
	}
}

func TestRemovedBeforeCheck(t *testing.T) {
	f := setup(t, "claude")
	f.ready()
	a := f.rule("cron")
	a.Trigger = automation.Trigger{Schedule: "hourly"}
	a.Precheck = "touch checked; echo ready"
	f.rules(a)
	f.executeBatch(f.planBatch())
	p := f.planBatch()
	check(t, automation.Remove(t.Context(), f.Bot, a.ID))
	f.executeBatch(p)
	f.pulse()
	if _, err := os.Stat(filepath.Join(f.Home, "checked")); !os.IsNotExist(err) || f.runs()[1].Reason != "removed" {
		t.Fatal(err, f.runs())
	}
}

func TestColdEvent(t *testing.T) {
	f := setup(t, "claude")
	f.ready()
	f.rules(f.rule("event"))
	f.restart()
	delete(f.d.homes, f.ID)
	path := filepath.Join(f.Home, "bot.json")
	check(t, os.Chmod(path, 0))
	f.event(1)
	f.pulse()
	delete(f.h.terms, "t8")
	f.pulse()
	check(t, os.Chmod(path, 0600))
	f.pulse()
	if len(f.sent) != 1 || f.runs()[1].Event.Key != "herdr:t8:1:done" {
		t.Fatal(f.sent)
	}
}

func TestPiGuardInbox(t *testing.T) {
	f := setup(t, "pi")
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	var err error
	f.Bot, err = f.Set(bot.Change{Model: new("lab/plain")})
	check(t, err)
	f.ready()
	r := f.worker(f.item("").N, "pi")
	r.Agent.Model = "lab/plain"
	check(t, botrun.Save(t.Context(), f.Bot, r))
	f.pulse()
	term := f.h.terms["t2"]
	term.State, term.ExitCode = "finished", new(78)
	f.h.terms["t2"] = term
	f.restart()
	f.pulse()
	cards := f.inbox()
	if len(cards) != 1 || !strings.Contains(cards[0].Body, "lab/plain") || !strings.Contains(cards[0].Body, "hc read t2") ||
		!strings.Contains(cards[0].Body, "No request sent") || len(f.sent) != 0 {
		t.Fatal(cards, f.sent)
	}
}
