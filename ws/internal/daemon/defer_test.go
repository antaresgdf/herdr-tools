package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"herdr-tools/ws/internal/automation"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botitem"
	"herdr-tools/ws/internal/botrun"
	"herdr-tools/ws/internal/limits"
)

func (f *fixture) changeItem(n int, change botitem.Change) {
	f.Helper()
	change.By = "bot"
	if change.Kind == "" {
		change.Kind = "set"
	}
	_, err := botitem.Update(f.Context(), f.Bot, n, func(i *botitem.Item) error {
		return i.Apply(change)
	})
	check(f.T, err)
}

func (f *fixture) showItem(n int) botitem.Item {
	f.Helper()
	i, err := botitem.Show(f.Root, f.ID, n)
	check(f.T, err)
	return i
}

func TestPausedOnceChangesAgentBeforeReset(t *testing.T) {
	f := setup(t, "codex")
	f.ready()
	a := f.rule("once")
	a.RunsIn = "new"
	f.rules(a)
	reset := f.now.Add(time.Hour)
	f.d.limits["codex"] = botrun.Limit{Until: reset, Reset: reset}
	f.event(1)
	f.pulse()
	r := f.runs()[1]
	if r.Status != "deferred_limit" {
		t.Fatal(r)
	}
	_, err := f.Set(bot.Change{Paused: new(true)})
	check(t, err)
	f.pulse()
	_, err = automation.Edit(t.Context(), f.Bot, a.ID, automation.Change{Agent: new("pi")})
	check(t, err)
	f.pulse()
	cards := f.inbox()
	if f.load(r).Reason != "paused" || len(cards) != 1 || !strings.Contains(cards[0].Body, "paused") || strings.Contains(cards[0].Body, "reset") {
		t.Fatal(cards)
	}
}

func TestDeferredSchedule(t *testing.T) {
	f := setup(t, "codex")
	f.now = f.now.Truncate(time.Hour).Add(-5*time.Hour + 5*time.Minute)
	f.ready()
	a := f.rule("hour")
	a.Item, a.Trigger, a.Precheck = f.item("").N, automation.Trigger{Schedule: "hourly"}, "cat input"
	f.changeItem(a.Item, botitem.Change{Status: "working"})
	f.rules(a)
	first, next := f.now.Add(75*time.Minute), f.now.Add(90*time.Minute)
	f.d.limits["codex"] = botrun.Limit{Until: f.now.Add(time.Minute), Reset: first}
	path := filepath.Join(f.Home, "input")
	check(t, os.WriteFile(path, []byte("old"), 0600))
	f.pulse()
	r := f.runs()[1]
	waiting := func(at time.Time) {
		t.Helper()
		v, i, h := f.load(r), f.showItem(a.Item), f.d.homes[f.ID]
		if v.Status != "deferred_limit" || !v.ResumeAt.Equal(at) || v.Number != r.Number || v.Precheck.Code != nil ||
			i.Status != "waiting" || i.Waiting.Wake != r.ID || !strings.Contains(i.Waiting.Note, at.Format(time.RFC3339Nano)) ||
			h.slots != 0 || h.attempts[r.ID] != nil || f.d.active("darwin") || len(f.sent) > 0 || f.d.nextResume() == nil {
			t.Fatal(v, i, h)
		}
	}
	waiting(first)
	probe := botrun.Request{Bot: f.ID, Conversation: f.state().MainConversation, Rule: &a, Job: "run", UUID: "probe", Profile: f.Agent, Now: f.now}.Queue().Run
	_, err := botrun.Create(t.Context(), f.Bot, probe)
	check(t, err)
	f.pulse()
	if v := f.load(probe); v.Status != "skipped" || v.Reason != "limit" || !v.ResumeAt.Equal(first) || v.Precheck.Output != "old" {
		t.Fatal(v)
	}
	f.changeItem(a.Item, botitem.Change{Event: botitem.Event{Kind: "comment", Text: "Update"}})
	f.now = f.now.Add(time.Hour)
	f.restart()
	f.pulse()
	waiting(first)
	cursor := f.state().LastSlot[mark(a.ID, a.Since)]
	if runs := f.runs(); len(runs) != 4 || runs[3].Reason != "limit" || runs[3].Status != "skipped" || !cursor.Equal(r.Slot.Add(time.Hour)) {
		t.Fatal(runs, cursor)
	}
	f.now = first
	f.d.fetch = func(context.Context, string) limits.Report {
		return limits.Report{Windows: []limits.Window{{Group: limits.GroupWeekly, UsedPercent: 95, ResetsAt: &next}}}
	}
	f.pulse()
	waiting(next)
	check(t, os.WriteFile(path, []byte("fresh"), 0600))
	f.now = next
	f.restart()
	clear(f.d.limits)
	f.pulse()
	r = f.load(r)
	if r.Status != "running" || len(f.sent) != 1 || !strings.HasSuffix(f.sent[0], r.Message()) ||
		r.Precheck.Output != "fresh" || !strings.Contains(r.Message(), botrun.Foreign("fresh")) || !r.Slot.Equal(cursor.Add(-time.Hour)) ||
		!f.state().LastSlot[mark(a.ID, a.Since)].Equal(cursor) || f.showItem(a.Item).Status != "working" {
		t.Fatal(r, f.sent, f.state())
	}
	f.complete(r)
	f.restart()
	f.pulse()
	i := f.showItem(a.Item)
	if len(i.Events) != 7 || i.Events[6].Run != r.ID || i.Events[6].Text != "Ready" || len(f.sent) != 1 || len(f.inbox()) != 1 {
		t.Fatal(i.Events, f.sent, f.inbox())
	}
}

func TestRemoveBeforeSyncWait(t *testing.T) {
	f := setup(t, "codex")
	f.ready()
	a := f.rule("cron")
	a.Item, a.Trigger = f.item("").N, automation.Trigger{Schedule: "hourly"}
	f.changeItem(a.Item, botitem.Change{Status: "working"})
	f.rules(a)
	reset := f.now.Add(2 * time.Hour)
	f.d.limits["codex"] = botrun.Limit{Until: reset, Reset: reset}
	f.step(-1)
	f.step(2)
	r := f.runs()[1]
	check(t, automation.Remove(t.Context(), f.Bot, a.ID))
	f.restart()
	f.pulse()
	if i := f.show(a.Item); i.Status != "working" || len(i.Events) != 2 || f.load(r).Reason != "removed" {
		t.Fatal(i, f.load(r))
	}
	f.now = reset
	f.pulse()
	if f.load(r).Reason != "removed" || len(f.sent) != 0 {
		t.Fatal(f.load(r), f.sent)
	}
}

func TestDeferredOnce(t *testing.T) {
	for _, tc := range []struct{ change, reason, status string }{
		{"paused", "paused", "working"}, {"closed", "item_closed", "done"}, {"removed", "removed", "working"},
		{"unlink", "", "working"}, {"edited", "stale", "working"}, {"question", "", "needs_you"},
		{"other wait", "", "waiting"}, {"working", "", "working"}, {"planned", "", "planned"},
	} {
		t.Run(tc.change, func(t *testing.T) {
			f := setup(t, "codex")
			f.ready()
			a := f.rule("once")
			a.Item = f.item("").N
			f.changeItem(a.Item, botitem.Change{Status: "working"})
			f.rules(a)
			reset := f.now.Add(time.Second)
			f.d.limits["codex"] = botrun.Limit{Until: reset, Reset: reset}
			f.event(1)
			f.step(-1)
			f.step(2) // Checkpoint and deferred record, before the item.
			r := f.runs()[1]
			f.restart()
			f.pulse()
			if i := f.showItem(a.Item); i.Waiting.Wake != r.ID || len(i.Events) != 3 {
				t.Fatal(i)
			}
			var err error
			switch tc.change {
			case "paused":
				_, err = f.Set(bot.Change{Paused: new(true)})
			case "closed":
				_, err = botitem.Update(t.Context(), f.Bot, a.Item, func(i *botitem.Item) error {
					if _, err := automation.CancelOnce(f.Bot, i.N); err != nil {
						return err
					}
					return i.Apply(botitem.Change{Event: botitem.Event{Kind: "done", By: "bot"}})
				})
			case "removed":
				err = automation.Remove(t.Context(), f.Bot, a.ID)
			case "unlink":
				_, err = automation.Edit(t.Context(), f.Bot, a.ID, automation.Change{Item: new(0)})
			case "edited":
				_, err = automation.Edit(t.Context(), f.Bot, a.ID, automation.Change{Enabled: new(false)})
			case "question":
				f.changeItem(a.Item, botitem.Change{Status: "needs-you", Ask: botitem.Ask{Question: "Proceed?", Options: []string{"Yes"}}})
			case "other wait":
				f.changeItem(a.Item, botitem.Change{Status: "waiting", Waiting: botitem.Waiting{Wake: a.ID, Note: "CI"}})
			default:
				f.changeItem(a.Item, botitem.Change{Status: tc.change})
			}
			check(t, err)
			before := f.showItem(a.Item)
			if (tc.change == "removed" || tc.change == "unlink") && before.Status != "working" {
				t.Fatal(before)
			}
			f.restart()
			f.event(2)
			f.pulse()
			if i := f.showItem(a.Item); i.Status != before.Status || len(i.Events) != len(before.Events) || len(f.runs()) != 2 {
				t.Fatal(i, f.runs())
			}
			ended := f.now
			f.now = reset
			if tc.reason == "" || tc.reason == "paused" {
				ended = reset
				f.step(2) // Queued or skipped, before releasing the wait.
			}
			f.restart()
			f.pulse()
			v, i := f.load(r), f.showItem(a.Item)
			if i.Status != tc.status || v.Reason != tc.reason || len(f.runs()) != 2 || len(f.d.homes[f.ID].view.Waiting) != 0 {
				t.Fatal(v, i, f.runs())
			}
			if tc.reason != "" {
				if v.Status != "skipped" || !v.EndedAt.Equal(ended) || len(f.sent) != 0 {
					t.Fatal(v, f.sent)
				}
				return
			}
			if v.Status != "running" || len(f.sent) != 1 || !strings.Contains(f.sent[0], "event: herdr.agent_done") {
				t.Fatal(v, f.sent)
			}
			f.complete(v)
			f.restart()
			f.pulse()
			rules, err := automation.List(f.Bot)
			check(t, err)
			if len(rules) != 0 || len(f.sent) != 1 || len(f.inbox()) != 1 {
				t.Fatal(rules, f.sent, f.inbox())
			}
		})
	}
}

func TestDeferredPR(t *testing.T) {
	f := setup(t, "codex")
	f.ready()
	f.gh(prBody(statusOK))
	a := f.watch(f.item("").N, f.now.Add(time.Second))
	f.changeItem(a.Item, botitem.Change{Status: "waiting", Waiting: botitem.Waiting{Wake: a.ID, Note: "CI"}})
	reset := f.now.Add(2 * time.Second)
	f.d.limits["codex"] = botrun.Limit{Until: reset, Reset: reset}
	f.pulse()
	r := f.runs()[1]
	if r.Status != "deferred_limit" || r.Source != "event" || f.showItem(a.Item).Waiting.Wake != a.ID {
		t.Fatal(r, f.showItem(a.Item))
	}
	f.changeItem(a.Item, botitem.Change{Status: "working"})
	f.now = a.Trigger.By
	f.restart()
	f.pulse()
	if i := f.showItem(a.Item); i.Status != "working" || len(f.runs()) != 2 || len(f.sent) > 0 {
		t.Fatal(i, f.runs())
	}
	f.now = reset
	f.pulse()
	f.complete(r)
	if len(f.sent) != 1 || !strings.Contains(f.sent[0], "event: pr") || len(f.runs()) != 2 {
		t.Fatal(f.sent, f.runs())
	}
}

func TestLimitStatus(t *testing.T) {
	f := setup(t, "codex")
	var chats struct{ Runs []botrun.Run }
	var want, got struct {
		Bots []struct{ Waiting []map[string]any }
	}
	for name, dest := range map[string]any{"chats": &chats, "status": &want} {
		data, err := os.ReadFile("../../../mods/herdr-bots/fixtures/" + name + ".json")
		check(t, err)
		check(t, json.Unmarshal(data, dest))
	}
	a := f.rule("daily")
	a.ID, a.Name = chats.Runs[3].Automation, chats.Runs[3].AutomationName
	f.rules(a)
	for _, r := range chats.Runs {
		if !r.ResumeAt.IsZero() {
			r.Bot, r.Since, r.Trigger = f.ID, a.Since, a.Trigger
			_, err := botrun.Create(t.Context(), f.Bot, r)
			check(t, err)
		}
	}
	f.now = chats.Runs[3].ResumeAt.Add(-time.Hour)
	f.pulse()
	check(t, json.Unmarshal(f.published(), &got))
	if !reflect.DeepEqual(got.Bots[0].Waiting, want.Bots[0].Waiting) {
		t.Fatal(string(f.published()))
	}
}
