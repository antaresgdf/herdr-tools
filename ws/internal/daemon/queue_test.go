package daemon

import (
	"context"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"herdr-tools/ws/internal/automation"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botitem"
	"herdr-tools/ws/internal/botrun"
	"herdr-tools/ws/internal/hcx"
)

func TestStartWithForeignRun(t *testing.T) {
	f := setup(t, "codex")
	var err error
	f.Bot, err = f.Set(bot.Change{Setup: new("pending")})
	check(t, err)
	old := botrun.Request{Bot: f.ID, Profile: f.Agent, Now: f.now, Job: "start"}.Queue().Run
	old.Status, old.Reason, old.EndedAt = "error", "delivery_unknown", f.now
	check(t, os.MkdirAll(filepath.Join(f.Root, "state/runs"), 0700))
	check(t, botrun.Save(t.Context(), f.Bot, old))
	p := batch{Bot: f.Bot, s: f.state()}
	main := p.s.Conversations[p.s.MainConversation]
	main.StartRun, main.StartOutcome = old.ID, "queued"
	p.s.Conversations[main.ID] = main
	check(t, p.saveChat())

	f.occupy(true)
	f.pulse()
	queued := f.state().Conversations[main.ID]
	if queued.StartRun == old.ID || queued.StartOutcome != "queued" || len(f.runs()) != 2 {
		t.Fatal(queued, f.runs())
	}
	f.restart()
	f.pulse()
	start := f.load(botrun.Run{ID: queued.StartRun})
	if !start.StartJob() || start.Conversation != main.ID || len(f.sent) != 1 {
		t.Fatal(start, f.sent)
	}
	f.respond(start, "Hello")
	f.restart()
	f.pulse()
	if !f.state().Introduced || len(f.sent) != 1 || len(f.runs()) != 2 || f.load(old).Status != "error" {
		t.Fatal(f.state(), f.runs())
	}
}

func TestUnavailableInbox(t *testing.T) {
	f := setup(t, "codex")
	f.d.logger = log.New(io.Discard, "", 0)
	old := f.queue("")
	old.Status, old.EndedAt = "error", f.now
	check(t, botrun.Save(t.Context(), f.Bot, old))
	r := f.queue("")
	path := filepath.Join(f.Root, "state/inbox.jsonl")
	check(t, os.Mkdir(path, 0700))
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	tick := time.NewTicker(20 * time.Millisecond)
	go func() { defer close(done); f.d.loop(ctx, tick.C) }()
	defer func() { stop(); tick.Stop(); <-done }()
	eventually(t, func() bool { return f.load(r).Status == "running" })
	eventually(t, func() bool {
		data, _ := os.ReadFile(filepath.Join(f.Root, "state/pub/status.json"))
		return strings.Contains(string(data), `"inboxError"`) && strings.Contains(string(data), path)
	})
	check(t, os.Remove(path))
	eventually(t, func() bool { return len(f.inbox()) == 1 })
	if f.inbox()[0].Run != old.ID {
		t.Fatal(f.inbox())
	}
}

func TestUnreadableHomeSnapshots(t *testing.T) {
	f := setup(t, "codex")
	f.ready()
	a := f.rule("events")
	a.Trigger.Once = false
	f.rules(a)
	file := filepath.Join(f.Home, "MEMORY.md")
	check(t, os.Rename(file, file+".save"))
	check(t, os.Mkdir(file, 0700))
	for turn := uint64(1); turn <= 50; turn++ {
		f.event(turn)
	}
	f.pulse()
	if len(f.runs()) != 1 || f.state().LastState["t8"].Turn != 0 {
		t.Fatal("processed events during a read error")
	}
	check(t, os.Remove(file))
	check(t, os.Rename(file+".save", file))
	f.pulse()
	if len(f.runs()) != 51 || len(f.sent) != 1 || f.state().LastState["t8"].Turn != 50 {
		t.Fatal(len(f.runs()), len(f.sent), f.state().LastState)
	}
}

func TestQueuedSchedule(t *testing.T) {
	for _, why := range []string{"missed", "superseded", "precheck"} {
		t.Run(why, func(t *testing.T) {
			f := setup(t, "codex")
			f.now = f.now.Truncate(time.Hour).Add(-25 * time.Hour)
			f.ready()
			f.occupy(true)
			a := f.rule("hour")
			a.Trigger = automation.Trigger{Schedule: "hourly"}
			path := filepath.Join(f.Home, "input")
			if why == "precheck" {
				a.Precheck = "cat input"
				check(t, os.WriteFile(path, []byte("old"), 0600))
			}
			f.rules(a)
			f.pulse()
			old := f.runs()[1]
			if why == "precheck" {
				check(t, os.WriteFile(path, nil, 0600))
				f.now = f.now.Add(15 * time.Minute)
			} else if why == "superseded" {
				f.now = f.now.Add(2 * time.Hour)
				why = "missed"
			} else {
				f.now = f.now.Add(24 * time.Hour)
			}
			f.occupy(false)
			f.restart()
			f.pulse()
			if v := f.load(old); v.Status != "skipped" || v.Reason != why || v.Count != 1 || !v.SendingAt.IsZero() {
				t.Fatal(v)
			}
			if why == "missed" {
				f.complete(f.runs()[2])
			} else if len(f.sent) != 0 {
				t.Fatal(f.sent)
			}
		})
	}
}

func TestPrecheckAcrossSlots(t *testing.T) {
	for _, timeout := range []bool{false, true} {
		f := setup(t, "claude")
		f.ready()
		a := f.rule("poll")
		a.Trigger, a.Precheck = automation.Trigger{Schedule: "* * * * *"}, "exit 1"
		f.rules(a)
		f.executeBatch(f.planBatch())
		r := f.runs()[1]
		r.Precheck.Code, r.Precheck.TimedOut = new(1), timeout
		if timeout {
			r.Precheck.Code = new(-1)
		}
		check(t, botrun.Save(t.Context(), f.Bot, r))
		f.now = f.now.Add(time.Minute)
		f.pulse()
		v, cards := f.load(r), f.inbox()
		if v.Reason != "precheck_error" || len(cards) != 1 || cards[0].Run != r.ID || len(f.sent) != 0 {
			t.Errorf("timeout=%t: %s, cards=%d", timeout, v.Reason, len(cards))
		}
	}
}

func TestScheduledSkipHistory(t *testing.T) {
	f := setup(t, "codex")
	f.ready()
	a := f.rule("poll")
	a.Trigger = automation.Trigger{Schedule: "* * * * *"}
	start := f.now
	for _, minute := range []int{0, 1, 2, 3, 4, 1440, 1441} {
		f.now = start.Add(time.Duration(minute) * time.Minute)
		a.Precheck = "exit 1"
		if minute == 3 || minute == 4 {
			a.Precheck = "true"
		}
		f.rules(a)
		f.pulse()
	}
	f.restart()
	f.pulse()
	runs, cards := f.runs(), f.inbox()
	if len(runs) != 5 || len(cards) != 2 || cards[0].Run != runs[3].ID || cards[1].Run != runs[1].ID {
		t.Fatalf("runs=%d cards=%d", len(runs), len(cards))
	}
	if !runs[4].FirstAt.Equal(start.Add(time.Minute)) || !runs[2].FirstAt.Equal(start.Add(3*time.Minute)) {
		t.Fatal(runs[4].FirstAt, runs[2].FirstAt)
	}
	rows := botrun.History(runs, f.ID, "", true)
	if len(rows) != 5 || rows[0].ID != runs[4].ID || rows[0].Reason != "precheck_error" || rows[0].Count != 3 ||
		rows[1].Count != 0 || rows[2].Reason != "precheck" || rows[2].Count != 2 || rows[3].Count != 0 {
		t.Fatal(rows)
	}
	if !f.state().LastSlot[mark(a.ID, a.Since)].Equal(f.now.Truncate(time.Minute)) || len(f.sent) != 0 {
		t.Fatal(f.state().LastSlot, f.sent)
	}
	history := botrun.History(runs, f.ID, a.ID, true)
	if len(history) != 4 || history[0].Count != 3 || !history[0].LastAt.Equal(f.now) || history[1].ID != cards[0].Run {
		t.Fatal(history)
	}
}

func TestOnceAfterDescendant(t *testing.T) {
	f := setup(t, "codex")
	f.ready()
	f.rules(f.rule("one"))
	f.h.terms["t1"] = hcx.Terminal{Address: "t1", State: "live", Labels: map[string]string{"herdr.bot.worker": f.ID}}
	f.h.terms["t7"] = hcx.Terminal{Address: "t7", Parent: "t1", Turn: 1, State: "live", Status: &hcx.Status{App: "codex", State: "done"}}
	f.event(1)
	f.pulse()
	if len(f.runs()) != 3 || len(f.sent) != 1 || !strings.Contains(f.sent[0], "t8 /work/api") ||
		!slices.ContainsFunc(f.runs(), func(r botrun.Run) bool { return r.Reason == "descendant" }) {
		t.Fatal(f.runs())
	}
}

func TestOnceSkippedDeadline(t *testing.T) {
	for _, why := range []string{"stale", "paused"} {
		t.Run(why, func(t *testing.T) {
			f := setup(t, "codex")
			f.ready()
			a := f.rule("by")
			a.Trigger, a.RunsIn, a.Item = automation.Trigger{Once: true, By: f.now}, "new", f.item("").N
			f.rules(a)
			f.changeItem(a.Item, botitem.Change{Status: "waiting", Waiting: botitem.Waiting{Wake: a.ID, Note: "deadline"}})
			reset := f.now.Add(time.Minute)
			f.d.limits["codex"] = botrun.Limit{Until: reset, Reset: reset}
			f.pulse()
			var err error
			if why == "stale" {
				_, err = automation.Edit(t.Context(), f.Bot, a.ID, automation.Change{Enabled: new(false)})
			} else {
				_, err = f.Set(bot.Change{Paused: new(true)})
			}
			check(t, err)
			f.now = reset
			f.step(2)
			f.restart()
			f.pulse()
			v, i := f.runs()[1], f.showItem(a.Item)
			rule, err := automation.Show(f.Bot, a.ID)
			check(t, err)
			if v.Status != "skipped" || v.Reason != why || i.Status != "working" || rule.Enabled || len(f.sent) != 0 {
				t.Fatal(v, i, rule)
			}
		})
	}
}

func TestDisabledWait(t *testing.T) {
	for _, why := range []string{"edit", "delivery_unknown"} {
		t.Run(why, func(t *testing.T) {
			f := setup(t, "codex")
			f.ready()
			a := f.rule("one")
			a.Item = f.item("").N
			f.rules(a)
			f.changeItem(a.Item, botitem.Change{Status: "waiting", Waiting: botitem.Waiting{Wake: a.ID, Note: "CI"}})
			if why == "edit" {
				_, err := automation.Edit(t.Context(), f.Bot, a.ID, automation.Change{Enabled: new(false)})
				check(t, err)
			} else {
				f.event(1)
				f.pulse()
				f.now = f.now.Add(time.Minute)
				f.pulse()
			}
			f.restart()
			f.pulse()
			rule, err := automation.Show(f.Bot, a.ID)
			check(t, err)
			if i := f.showItem(a.Item); rule.Enabled || i.Status != "working" || i.Waiting.Wake != "" {
				t.Fatal(rule, i)
			}
		})
	}
}

func TestQueuedChatProfile(t *testing.T) {
	f := setup(t, "codex")
	f.ready()
	f.occupy(true)
	f.rules(f.rule("chat"))
	f.event(1)
	f.pulse()
	r := f.runs()[1]
	_, err := f.Set(bot.Change{Model: new("changed")})
	check(t, err)
	f.occupy(false)
	f.pulse()
	if v := f.load(r); v.Status != "running" || v.Agent.Model != "changed" || len(f.sent) != 1 {
		t.Fatal(v, f.h.starts)
	}
}

func TestPrecheckResumesChatAfterModelChange(t *testing.T) {
	f := setup(t, "claude")
	f.ready()
	cut := f.cut(f.queue(""), f.now.Add(2*time.Hour))
	_, err := f.Set(bot.Change{Model: new("sonnet")})
	check(t, err)

	a := f.rule("hour")
	a.Trigger, a.Since = automation.Trigger{Schedule: "hourly"}, f.now
	a.Precheck = "echo check >> calls; echo ready"
	f.rules(a)
	f.now = f.now.Truncate(time.Hour).Add(time.Hour)
	f.restart()
	f.pulse()
	r := f.runs()[2]
	if r.Agent.Model != "sonnet" || r.Session != cut.Session || r.Phase != "intent" ||
		f.file("bots/demo/calls") != "check\n" {
		t.Fatal(r.Status, r.Agent, f.h.starts)
	}
}

func TestPrecheckSurvivesChatRetry(t *testing.T) {
	f := setup(t, "claude")
	f.ready()
	a := f.rule("hour")
	a.Trigger, a.Precheck = automation.Trigger{Schedule: "hourly"}, "echo check >> calls; echo ready"
	f.rules(a)
	f.executeBatch(f.planBatch()) // Queue the slot.
	f.executeBatch(f.planBatch()) // Run its precheck.
	f.occupy(true)
	f.pulse()
	_, err := f.Set(bot.Change{Model: new("sonnet")})
	check(t, err)

	f.restart()
	f.pulse()
	r := f.runs()[1]
	if calls := f.file("bots/demo/calls"); calls != "check\n" || r.Agent.Model != "sonnet" || r.Precheck.Output != "ready\n" {
		t.Fatal(calls, r.Agent, r.Precheck)
	}
}

func TestOnceIgnoresEventBeforeSince(t *testing.T) {
	f := setup(t, "claude")
	f.ready()
	a := f.rule("next")
	a.Since = f.now.Truncate(time.Millisecond)
	f.rules(a)
	f.event(1)
	term := f.h.terms["t8"]
	term.StatusMS = a.Since.UnixMilli() - 1
	f.h.terms["t8"] = term
	f.restart()
	f.pulse()
	if len(f.runs()) != 1 || len(f.sent) != 0 {
		t.Fatal("old snapshot consumed the wait", f.sent)
	}
	term.Turn, term.StatusMS = 2, a.Since.UnixMilli()
	f.h.terms["t8"] = term
	f.pulse()
	if len(f.sent) != 1 || f.runs()[1].Event.Key != "herdr:t8:2:done" {
		t.Fatal(f.sent)
	}
}

func TestCanceledDeliveryAfterRouteChange(t *testing.T) {
	f := setup(t, "claude")
	f.ready()
	f.channel("old")
	var err error
	f.Bot, err = f.Set(bot.Change{Paused: new(true)})
	check(t, err)
	a := f.rule("report")
	a.ResultsTo = "telegram"
	f.rules(a)
	f.event(1)
	f.pulse()
	r := f.runs()[1]
	configureTelegram(t, f.Bot, bot.Telegram{})
	f.pulse()
	if !f.load(r).Delivery.Canceled {
		t.Fatal(f.load(r))
	}
	for _, route := range []string{"herdr", "none", "telegram"} {
		if route == "telegram" {
			f.channel("new")
		}
		_, err = automation.Edit(t.Context(), f.Bot, a.ID, automation.Change{ResultsTo: &route})
		check(t, err)
		f.pulse()
	}
	_, err = f.Set(bot.Change{Paused: new(false)})
	check(t, err)
	f.restart()
	f.pulse()
	f.complete(r)
	if d := f.load(r).Delivery; d == nil || !d.Canceled || d.Binding != "old" || f.outgoing() != nil {
		t.Fatal(d)
	}
}

func TestSkippedAfterOpen(t *testing.T) {
	f := setup(t, "codex")
	f.ready()
	a := f.rule("hour")
	a.RunsIn, a.Trigger = "new", automation.Trigger{Schedule: "hourly"}
	f.beforeIntent = func() { _, err := f.Set(bot.Change{Paused: new(true)}); check(t, err) }
	f.rules(a)
	f.pulse()
	if r := f.runs()[1]; r.Reason != "paused" || len(f.sent) > 0 {
		t.Fatal(r)
	}
}

func TestWorkerSendFailure(t *testing.T) {
	f := setup(t, "codex")
	r := f.worker(f.item("").N, "codex")
	f.pulse()
	f.status("t1", "idle")
	f.h.refusal = errors.New("cannot send task")
	f.pulse()
	f.restart()
	f.pulse()
	if v := f.load(r); v.Status != "error" || v.Reason != f.h.refusal.Error() || len(f.inbox()) != 1 {
		t.Fatal(v, f.inbox())
	}
}

func TestRebuildRule(t *testing.T) {
	for _, source := range []string{"event", "schedule", "pr", "limit", "trial", "channel"} {
		t.Run(source, func(t *testing.T) {
			f := setup(t, "claude")
			f.channel("one")
			f.ready()
			a := f.rule("edit")
			a.Item, a.ResultsTo = f.item("").N, "telegram"
			n := f.item("").N
			change := automation.Change{Item: &n, Name: new("Edited"), Prompt: new("Local only"), ResultsTo: new("herdr")}
			switch source {
			case "event", "channel":
				f.event(1)
			case "limit":
				f.changeItem(a.Item, botitem.Change{Status: "working"})
				f.changeItem(n, botitem.Change{Status: "working"})
				f.d.limits["claude"] = botrun.Limit{Until: f.now.Add(time.Second), Reset: f.now.Add(time.Second)}
				f.event(1)
			case "trial":
				a.Enabled = false
				probe := botrun.Request{Bot: f.ID, Conversation: f.state().MainConversation, Rule: &a, Job: "run", Text: "Trial only", UUID: "probe", Profile: f.Agent, Now: f.now}
				_, err := botrun.Create(t.Context(), f.Bot, probe.Queue().Run)
				check(t, err)
			case "schedule":
				a.Trigger, a.Precheck = automation.Trigger{Schedule: "hourly"}, "echo old"
				change.Precheck = new("echo fresh")
			case "pr":
				a.Trigger = automation.Trigger{Once: true, PR: prRef}
				f.gh(prBody(statusOK))
			}
			f.rules(a)
			f.occupy(source != "limit")
			f.pulse()
			r := f.runs()[1]
			if source == "channel" {
				f.channel("two")
				change.ResultsTo = nil
			}
			_, err := automation.Edit(t.Context(), f.Bot, a.ID, change)
			check(t, err)
			f.restart()
			if source == "limit" {
				f.pulse()
				if f.showItem(a.Item).Status != "working" || f.showItem(n).Waiting.Wake != r.ID {
					t.Fatal(f.showItem(a.Item), f.showItem(n))
				}
				f.now = r.ResumeAt
			}
			f.occupy(false)
			f.pulse()
			v := f.load(r)
			if source == "channel" {
				if v.Delivery == nil || !v.Delivery.Canceled || v.Delivery.Question != "Local only" {
					t.Fatal(v.Delivery)
				}
				return
			}
			if source == "trial" && !strings.Contains(v.Prompt, "Local only\nTrial only") {
				t.Fatal(v.Prompt)
			}
			if len(f.sent) != 1 || !strings.Contains(f.sent[0], "Local only") || v.Item != n || v.AutomationName != "Edited" ||
				v.ResultsTo != "herdr" || v.Delivery != nil || v.Event != r.Event || !v.Slot.Equal(r.Slot) || source == "schedule" && v.Precheck.Output != "fresh\n" {
				t.Fatal(f.sent, v)
			}
			f.complete(v)
			if events := f.showItem(n).Events; events[len(events)-1].Run != r.ID {
				t.Fatal(events)
			}
		})
	}
}

func TestCancelOpening(t *testing.T) {
	for _, why := range []string{"removed", "stale", "item_closed"} {
		t.Run(why, func(t *testing.T) {
			f := setup(t, "claude")
			f.ready()
			a := f.rule("edit")
			a.RunsIn, a.Item = "new", f.item("").N
			f.rules(a)
			f.event(1)
			f.beforeIntent = func() {
				switch why {
				case "removed":
					check(t, automation.Remove(t.Context(), f.Bot, a.ID))
				case "stale":
					_, err := automation.Edit(t.Context(), f.Bot, a.ID, automation.Change{Enabled: new(false)})
					check(t, err)
				case "item_closed":
					f.changeItem(a.Item, botitem.Change{Event: botitem.Event{Kind: "done"}})
				}
			}
			f.pulse()
			if r := f.runs()[1]; r.Reason != why || len(f.sent) != 0 || r.Phase != "final" {
				t.Fatal(r)
			}
		})
	}
}

func TestPausedMergeAtReset(t *testing.T) {
	f := setup(t, "claude")
	f.ready()
	a := f.watch(f.item("").N, time.Time{})
	f.changeItem(a.Item, botitem.Change{Status: "waiting", Waiting: botitem.Waiting{Wake: a.ID, Note: "merge"}})
	f.gh(strings.Replace(prBody(), "OPEN", "MERGED", 1))
	reset := f.now.Add(time.Minute)
	f.d.limits["claude"] = botrun.Limit{Until: reset, Reset: reset}
	f.pulse()
	_, err := f.Set(bot.Change{Paused: new(true)})
	check(t, err)
	f.now = reset
	f.pulse()
	f.restart()
	f.pulse()
	rule, err := automation.Show(f.Bot, a.ID)
	check(t, err)
	if rule.Enabled || f.showItem(a.Item).Status != "working" || len(f.inbox()) != 1 || !strings.Contains(f.inbox()[0].Body, "disabled") || f.runs()[1].Reason != "paused" {
		t.Fatal(rule, f.showItem(a.Item), f.inbox())
	}
	_, err = f.Set(bot.Change{Paused: new(false)})
	check(t, err)
	for range 3 {
		f.now = f.now.Add(16 * 24 * time.Hour)
		f.pulse()
	}
	if len(f.sent) != 0 {
		t.Fatal(f.sent)
	}
}
