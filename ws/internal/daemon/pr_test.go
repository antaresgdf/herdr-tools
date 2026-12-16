package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"herdr-tools/ws/internal/automation"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botitem"
	"herdr-tools/ws/internal/botrun"
)

const prRef = "acme/api#87"
const statusOK = `{"__typename":"StatusContext","context":"test","targetUrl":"https://test","createdAt":"2026-01-01T10:00:00Z","state":"SUCCESS"}`
const build = `{"__typename":"CheckRun","name":"build","detailsUrl":"https://build","startedAt":"2026-01-01T11:00:00Z","status":"IN_PROGRESS","conclusion":""}`

func (f *fixture) gh(body string) {
	f.Helper()
	check(f.T, os.WriteFile(filepath.Join(f.Root, "gh"), []byte(`#!/bin/sh
echo "$*" >> "$HOME/gh.calls"
test "$*" = "pr view 87 --repo acme/api --json state,mergeable,headRefOid,statusCheckRollup" || exit 2
test -s "$HOME/pr" || { echo "cannot read PR" >&2; exit 1; }
cat "$HOME/pr"
`), 0700))
	check(f.T, os.WriteFile(filepath.Join(f.Root, "pr"), []byte(body), 0600))
}

func prBody(checks ...string) string {
	return `{"state":"OPEN","mergeable":"MERGEABLE","headRefOid":"abc","statusCheckRollup":[` + strings.Join(checks, ",") + `]}`
}

func (f *fixture) watch(item int, by time.Time) automation.Rule {
	f.Helper()
	a := f.rule("watch")
	a.Item, a.Trigger = item, automation.Trigger{Once: true, PR: prRef, By: by}
	f.rules(a)
	return a
}

func (f *fixture) complete(r botrun.Run) {
	f.Helper()
	f.respond(r, "Ready")
	f.pulse()
	if got := f.load(r); got.Status != "done" || got.Result.Text != "Ready" {
		f.Fatal(got)
	}
}

func TestPRWait(t *testing.T) {
	for _, tc := range []struct{ name, body string }{
		{"context", prBody(statusOK)},
		{"completed", prBody(statusOK, strings.ReplaceAll(strings.ReplaceAll(build, "IN_PROGRESS", "COMPLETED"), `"conclusion":""`, `"conclusion":"SUCCESS"`))},
		{"failure", prBody(build, strings.ReplaceAll(statusOK, "SUCCESS", "FAILURE"))},
		{"conflict", strings.ReplaceAll(prBody(), "MERGEABLE", "CONFLICTING")},
		{"merged", strings.ReplaceAll(prBody(), "OPEN", "MERGED")},
		{"closed", strings.ReplaceAll(prBody(), "OPEN", "CLOSED")},
		{"deadline", prBody(build)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t, "codex")
			f.now = f.now.Add(-4 * time.Minute)
			f.ready()
			_, err := f.Set(bot.Change{Paused: new(true)})
			check(t, err)
			by := time.Time{}
			if tc.name == "deadline" {
				by = f.now.Add(2 * time.Minute)
			}
			a := f.watch(f.item("").N, by)
			for step, body := range []string{prBody(), prBody(build, statusOK), tc.body} {
				f.gh(body)
				f.pulse()
				f.pulse()
				if step < 2 && len(f.runs()) != 1 {
					t.Fatal("premature wake", body)
				}
				f.now = f.now.Add(time.Minute)
			}
			if len(f.runs()) != 2 || len(f.sent) != 0 {
				t.Fatal(f.runs(), f.sent)
			}
			r := f.runs()[1]
			if r.Status != "queued" || r.Automation != a.ID || r.Item != 1 {
				t.Fatal(r)
			}
			if tc.name == "deadline" {
				if !r.Slot.Equal(by) || r.Source != "schedule" || !strings.Contains(r.Message(), "not ready") ||
					!strings.Contains(r.Message(), "IN_PROGRESS") || !strings.Contains(r.Message(), "<<<") {
					t.Fatal(r.Message())
				}
			} else if r.Source != "event" || !strings.Contains(r.Message(), "[herdr-bots event: pr · ") ||
				!strings.Contains(r.Message(), "https://github.com/acme/api/pull/87") || !strings.Contains(r.Message(), "<<<") {
				t.Fatal(r.Message())
			}
			f.restart()
			f.pulse()
			_, err = f.Set(bot.Change{Paused: new(false)})
			check(t, err)
			f.pulse()
			f.complete(r)
			f.restart()
			f.pulse()
			rules, err := automation.List(f.Bot)
			check(t, err)
			if len(f.sent) != 1 || len(f.runs()) != 2 || len(rules) != 0 || len(f.inbox()) != 1 {
				t.Fatal(f.sent, f.runs(), rules, f.inbox())
			}
		})
	}
}

func TestMovedOnce(t *testing.T) {
	for _, trigger := range []string{"pr", "by"} {
		t.Run(trigger, func(t *testing.T) {
			f := setup(t, "claude")
			f.now = f.now.Add(-time.Minute)
			f.ready()
			i, j := f.item(""), f.item("")
			a := f.rule("move")
			a.Item, a.Trigger = i.N, automation.Trigger{Once: true, By: f.now.Add(-time.Minute)}
			if trigger == "pr" {
				a.Trigger = automation.Trigger{Once: true, PR: prRef}
				f.gh(prBody(statusOK))
			}
			f.rules(a)
			f.occupy(true)
			f.pulse()
			old := f.runs()[1]
			_, err := automation.Edit(t.Context(), f.Bot, a.ID, automation.Change{Item: &j.N})
			check(t, err)
			f.changeItem(j.N, botitem.Change{Status: "waiting", Waiting: botitem.Waiting{Wake: a.ID, Note: "ready"}})
			f.now = time.Now()
			f.occupy(false)
			f.restart()
			f.pulse()
			runs := f.runs()
			if f.load(old).Status != "running" || len(runs) != 2 || runs[1].Item != j.N || len(f.sent) != 1 {
				t.Fatal(f.load(old).Reason, len(runs), f.sent)
			}
			f.complete(runs[1])
			f.restart()
			f.pulse()
			if len(f.sent) != 1 || f.showItem(j.N).Status != "working" {
				t.Fatal(f.sent, f.showItem(j.N).Status)
			}
		})
	}
}

func TestSharedPR(t *testing.T) {
	f := setup(t, "codex")
	f.now = f.now.Add(-3 * time.Minute)
	f.ready()
	a := f.watch(0, time.Time{})
	other := f.secondHome()
	a.ID = "a_second"
	check(t, other.WriteJSON("automations.json", []automation.Rule{a}))
	f.gh("")
	f.pulse()
	f.pulse()
	cards := f.inbox()
	if len(cards) != 2 || cards[0].Run != "" || cards[0].Kind != "error" || !strings.Contains(cards[0].Body, "cannot read PR") {
		t.Fatal(cards)
	}
	f.gh(prBody(build))
	f.now = f.now.Add(time.Minute - 1)
	f.pulse()
	f.now = f.now.Add(1)
	f.pulse()
	calls, err := os.ReadFile(filepath.Join(f.Root, "gh.calls"))
	check(t, err)
	if strings.Count(string(calls), "\n") != 2 || len(f.runs()) != 1 {
		t.Fatal(string(calls), f.runs())
	}
	data, err := json.Marshal(f.state().PR["a_watch"])
	check(t, err)
	if !strings.Contains(string(data), "abc") || !strings.Contains(string(data), "https://build") {
		t.Fatal(string(data))
	}
	f.gh(prBody(statusOK))
	f.now = f.now.Add(time.Minute)
	f.pulse()
	if len(f.runs()) != 3 || len(f.sent) != 1 || len(f.inbox()) != 2 {
		t.Fatal(f.runs(), f.sent, f.inbox())
	}
}

func TestPRItemClosed(t *testing.T) {
	f := setup(t, "codex")
	f.ready()
	f.gh(prBody(statusOK))
	f.watch(f.item("").N, time.Time{})
	f.occupy(true)
	f.pulse()
	_, err := botitem.Update(t.Context(), f.Bot, 1, func(i *botitem.Item) error {
		if _, err := automation.CancelOnce(f.Bot, i.N); err != nil {
			return err
		}
		return i.Apply(botitem.Change{Event: botitem.Event{By: "bot", Kind: "done"}})
	})
	check(t, err)
	f.occupy(false)
	f.restart()
	f.pulse()
	if len(f.runs()) != 2 || f.runs()[1].Reason != "item_closed" || len(f.sent) != 0 {
		t.Fatal(f.runs(), f.sent)
	}
}

func TestPRDeadlineAfterSleep(t *testing.T) {
	f := setup(t, "codex")
	f.ready()
	f.watch(0, f.now.Add(time.Hour))
	f.gh(prBody(build))
	f.pulse()
	f.now = f.now.Add(2 * time.Hour)
	f.gh(prBody(statusOK))
	f.restart()
	f.pulse()
	if len(f.runs()) != 2 || len(f.sent) != 1 || !strings.Contains(f.sent[0], "SUCCESS") || strings.Contains(f.sent[0], "not ready") {
		t.Fatal(f.sent)
	}
}

func TestPRFailureAfterRecovery(t *testing.T) {
	f := setup(t, "codex")
	f.ready()
	f.watch(0, time.Time{})
	f.gh("")
	f.pulse()
	check(t, botrun.Ack(t.Context(), f.Root, f.ID, f.d.warn, f.inbox()[0].ID))
	for _, body := range []string{"", prBody(build), "", ""} {
		f.now = f.now.Add(time.Minute)
		f.gh(body)
		f.pulse()
	}
	if cards := f.inbox(); len(cards) != 2 || cards[0].Read || !cards[1].Read {
		t.Fatal(cards)
	}
}

func TestRemoveDuringPR(t *testing.T) {
	f := setup(t, "codex")
	f.watch(0, time.Time{})
	path := func(file string) string { return filepath.Join(f.Root, file) }
	check(t, os.WriteFile(path("gh"), []byte(`#!/bin/sh
echo $$ > "$HOME/active"
exec /bin/sleep 15
`), 0700))
	ctx, cancel := context.WithCancel(t.Context())
	tick := time.NewTicker(20 * time.Millisecond)
	done := make(chan struct{})
	go func() { defer close(done); f.d.loop(ctx, tick.C) }()
	defer func() { cancel(); tick.Stop(); <-done }()
	var pid int
	eventually(t, func() bool {
		data, _ := os.ReadFile(path("active"))
		_, err := fmt.Sscan(string(data), &pid)
		return err == nil
	})
	lock, err := os.OpenFile(filepath.Join(f.State, "work.lock"), os.O_CREATE|os.O_RDWR, 0600)
	check(t, err)
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != syscall.EWOULDBLOCK {
		t.Error("gh has no work lock", err)
	}
	check(t, os.Rename(f.State, f.State+".removed"))
	eventually(t, func() bool { return syscall.Kill(pid, 0) == syscall.ESRCH })
	eventually(t, func() bool { return syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil })
}

func TestPRKey(t *testing.T) {
	f := setup(t, "codex")
	ok := strings.ReplaceAll(strings.ReplaceAll(build, "IN_PROGRESS", "COMPLETED"), `"conclusion":""`, `"conclusion":"SUCCESS"`)
	view := func(body string) prView {
		t.Helper()
		f.gh(body)
		v, err := f.d.read()[0].readPR(t.Context(), prRef)
		check(t, err)
		return v
	}
	body := prBody(statusOK, ok)
	key := view(body).event().Key
	if view(prBody(ok, statusOK)).event().Key != key {
		t.Fatal("check order affected the key")
	}
	for _, field := range []string{"OPEN", "MERGEABLE", "abc", "https://test", "https://build", "10:00", "11:00", "SUCCESS", "test", "build"} {
		if view(strings.Replace(body, field, "other", 1)).event().Key == key {
			t.Error("missing from key", field)
		}
	}
	v := view(body)
	v.PR = "acme/api#88"
	if v.event().Key == key {
		t.Fatal("PR missing from key")
	}
	failed := strings.Replace(ok, "SUCCESS", "FAILURE", 1)
	pending := strings.Replace(statusOK, "SUCCESS", "PENDING", 1)
	if !view(prBody(failed, pending)).ready() || view(prBody(ok, pending)).ready() {
		t.Fatal("wrong wake while another check is pending")
	}
}
