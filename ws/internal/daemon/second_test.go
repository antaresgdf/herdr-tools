package daemon

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"herdr-tools/ws/internal/automation"
	"herdr-tools/ws/internal/botrun"
	"herdr-tools/ws/internal/limits"
	"herdr-tools/ws/internal/source/herdr"
)

func TestReadError(t *testing.T) {
	f := setup(t, "codex")
	r := f.queue("")
	r.Status, r.EndedAt, r.Reason = "error", f.now, "not_ready"
	check(t, botrun.Save(t.Context(), f.Bot, r))
	f.pulse()
	if !strings.Contains(string(f.published()), `"error":"not_ready"`) {
		t.Fatal(string(f.published()))
	}
	check(t, botrun.Ack(t.Context(), f.Root, f.ID, f.d.warn, r.ID))
	f.restart()
	f.pulse()
	if strings.Contains(string(f.published()), `"error":"not_ready"`) {
		t.Fatal(string(f.published()))
	}
}

func TestCachedRunsAndReplay(t *testing.T) {
	f := setup(t, "codex")
	r := f.queue("")
	r.Status, r.EndedAt = "error", f.now
	check(t, botrun.Save(t.Context(), f.Bot, r))
	check(t, botrun.Deliver(t.Context(), f.Bot, r, f.d.warn))
	f.d.update(herdr.Update{Terminals: f.h.terms})
	f.d.cards = f.inbox()
	a, b := f.d.read(), f.d.read()
	if &a[0].runs[0] != &b[0].runs[0] {
		t.Error("reread unchanged runs")
	}
	work := f.d.plan(b)[0]
	if work.again {
		t.Error("replaying an already delivered card")
	}
	next := f.queue("")
	if len(f.d.read()[0].runs) != 2 {
		t.Fatal("missed CLI enqueue")
	}
	next.Status, next.EndedAt = "timeout", f.now
	check(t, botrun.Save(t.Context(), f.Bot, next))
	f.d.finish(work, fmt.Errorf("retry"))
	f.pulse()
	if cards := f.inbox(); len(cards) != 2 || cards[0].ID != next.ID {
		t.Fatal(cards)
	}
}

func (f *fixture) trial(command string) botrun.Run {
	f.Helper()
	a := f.rule("cron")
	a.Trigger, a.Precheck, a.Enabled = automation.Trigger{Schedule: "hourly"}, command, false
	f.rules(a)
	r := botrun.Request{Bot: f.ID, Conversation: f.state().MainConversation, Profile: f.Agent, Rule: &a, Now: f.now, Job: "run", UUID: fmt.Sprint(len(f.runs()))}.Queue().Run
	_, err := botrun.Create(f.Context(), f.Bot, r)
	check(f.T, err)
	f.pulse()
	return f.load(r)
}

func TestLimitRestart(t *testing.T) {
	for _, stage := range []string{"restart", "write failure"} {
		t.Run(stage, func(t *testing.T) {
			f := setup(t, "codex")
			f.ready()
			calls := 0
			f.Config.fetch = func(context.Context, string) limits.Report {
				calls++
				switch calls {
				case 1:
					return limits.Report{Code: limits.CodeRateLimited, RetryAfter: 3600}
				case 2:
					return limits.Report{Code: limits.CodeNetwork}
				default:
					return limits.Report{}
				}
			}
			run := func() {
				t.Helper()
				r := f.trial("echo report")
				if r.Status != "running" {
					t.Fatal(r)
				}
				f.respond(r, "NO_REPLY")
			}
			f.d = newServer(f.Config)
			dir := filepath.Join(f.Root, "state")
			if stage == "write failure" {
				check(t, os.Chmod(dir, 0500))
				defer os.Chmod(dir, 0700)
			}
			run()
			until := f.now.Add(time.Hour)
			f.now = f.now.Add(time.Second)
			if stage == "write failure" {
				run()
				if calls != 1 {
					t.Fatal("retried during in-memory pause", calls)
				}
				check(t, os.Chmod(dir, 0700))
				f.pulse()
			}
			f.d = newServer(f.Config)
			run()
			if l := f.d.limits["codex"]; calls != 1 || l.Note != limits.CodeRateLimited || !l.Until.Equal(until) || !f.d.limits["claude"].Until.IsZero() {
				t.Fatal("lost RetryAfter", calls, l)
			}
			f.now = until
			f.d = newServer(f.Config)
			run()
			if l := f.d.limits["codex"]; calls != 2 || l.Until.Sub(f.now) != 2*time.Minute {
				t.Fatal("lost backoff", calls, l)
			}
			f.now = f.now.Add(2 * time.Minute)
			run()
			f.d = newServer(f.Config)
			l := f.d.limits["codex"]
			if calls != 3 || l.Until.Sub(f.now) != 5*time.Minute || l.Update(f.now, limits.Report{Code: limits.CodeNetwork}).Until.Sub(f.now) != time.Minute {
				t.Fatal("success did not reset backoff", calls, l)
			}
		})
	}
}

func TestLimitBadCache(t *testing.T) {
	for _, stage := range []string{"corrupt", "unreadable"} {
		t.Run(stage, func(t *testing.T) {
			f := setup(t, "codex")
			f.ready()
			file := filepath.Join(f.Root, "state/limits-codex.json")
			if stage == "unreadable" {
				check(t, os.WriteFile(file, []byte(`{"until":"2099-01-01T00:00:00Z"}`), 0))
			} else {
				check(t, os.WriteFile(file, []byte(`{"until":"2099-01-01T00:00:00Z","backoffNs":"bad"}`), 0600))
			}
			var warnings strings.Builder
			f.Config.logger = log.New(&warnings, "", 0)
			calls := 0
			f.Config.fetch = func(context.Context, string) limits.Report {
				calls++
				return limits.Report{}
			}
			f.d = newServer(f.Config)
			r := f.trial("echo report")
			f.pulse()
			saved := newServer(f.Config).limits["codex"]
			if r.Status != "running" || calls != 1 || !saved.Until.Equal(f.now.Add(5*time.Minute)) ||
				strings.Count(warnings.String(), "\n") != 1 || !strings.Contains(warnings.String(), filepath.Base(file)) {
				t.Fatal(r.Status, calls, saved, warnings.String())
			}
		})
	}
}

func TestLoginPathAndPrecheck(t *testing.T) {
	f := setup(t, "codex")
	dir := filepath.Join(f.Root, "tools with spaces")
	check(t, os.Mkdir(dir, 0700))
	sh := filepath.Join(dir, "shell")
	t.Setenv("SHELL", sh)
	t.Setenv("LOGIN_BIN", dir)
	check(t, os.WriteFile(sh, []byte("#!/bin/sh\n[ \"$1\" = -ilc ] || exit 2\necho banner\nexport PATH=\"$LOGIN_BIN:$PATH\"\nshift\nexec /bin/sh -c \"$@\"\n"), 0700))
	check(t, os.WriteFile(filepath.Join(dir, "gh"), []byte("#!/bin/sh\nprintf '%s' \"$HERDR_BOT_ID\"\n"), 0700))
	f.ready()
	if path, err := f.d.read()[0].loginPath(t.Context()); err != nil || !strings.HasPrefix(path, f.Root+":"+dir+":") {
		t.Error(path)
	}
	if r := f.trial("true"); r.Reason != "precheck" || r.Precheck.Code == nil || *r.Precheck.Code != 0 {
		t.Error(r)
	}
	for i, age := range []time.Duration{0, 23 * time.Hour, time.Hour} {
		f.now = f.now.Add(age)
		f.restart()
		r := f.trial("echo oops >&2; exit 3")
		if r.Reason != "precheck_error" || r.Precheck.Code == nil || *r.Precheck.Code != 3 || !strings.Contains(r.Precheck.Output, "oops") || len(f.inbox()) != 1+i/2 {
			t.Error(r, f.inbox())
		}
	}
	f.restart()
	r := f.trial("test -f bot.json && gh")
	if r.Status != "running" || r.Precheck.Code == nil || *r.Precheck.Code != 0 || r.Precheck.Output != f.ID || !strings.Contains(f.sent[0], botrun.Foreign(f.ID)) || len(f.state().LastSlot) != 0 || len(f.inbox()) != 2 {
		t.Fatal(r, f.sent, f.inbox())
	}
	t.Setenv("PATH", t.TempDir()) // not /bin: on Linux it is /usr/bin, which may have a real gh
	check(t, os.WriteFile(filepath.Join(dir, "gh"), []byte("#!/bin/sh\necho '"+prBody(statusOK)+"'\n"), 0700))
	if v, err := f.d.read()[0].readPR(t.Context(), prRef); err != nil || !v.ready() {
		t.Error(v, err)
	}
	t.Setenv("LOGIN_BIN", f.Root)
	if _, err := f.d.read()[0].readPR(t.Context(), prRef); err == nil || !strings.Contains(err.Error(), "GitHub CLI (gh)") {
		t.Error(err)
	}
}

func TestRetention(t *testing.T) {
	f := setup(t, "codex")
	f.ready()
	now := f.now
	old := now.Add(-31 * 24 * time.Hour)
	var ids []string
	for _, kind := range []string{"read", "unread", "missing", "no_card", "young", "queued"} {
		r := f.queue("")
		r.CreatedAt, r.Status, r.EndedAt, r.Result.Text = old, "done", old, kind
		switch kind {
		case "no_card":
			r.ResultsTo = "none"
		case "young":
			r.EndedAt = now.Add(-29 * 24 * time.Hour)
			r.ResultsTo = "none"
		case "queued":
			r.Status, r.EndedAt = "queued", time.Time{}
		case "read", "unread":
			check(t, botrun.Deliver(t.Context(), f.Bot, r, f.d.warn))
		}
		check(t, botrun.Save(t.Context(), f.Bot, r))
		check(t, os.MkdirAll(filepath.Join(f.Root, "state/runs", r.ID, "files"), 0700))
		ids = append(ids, r.ID)
	}
	check(t, botrun.Ack(t.Context(), f.Root, f.ID, f.d.warn, ids[0]))
	file := func(days int) string {
		return filepath.Join(f.State, "journal", now.AddDate(0, 0, -days).Format(time.DateOnly)+".jsonl")
	}
	for _, days := range []int{91, 89} {
		check(t, os.WriteFile(file(days), nil, 0600))
	}
	f.restart()
	f.pulse()
	for i, id := range ids {
		gone := i == 0 || i == 3
		for _, suffix := range []string{".json", "/files"} {
			_, err := os.Stat(filepath.Join(f.Root, "state/runs", id+suffix))
			if os.IsNotExist(err) != gone {
				t.Error(i, suffix, err)
			}
		}
	}
	if _, err := os.Stat(file(91)); !os.IsNotExist(err) {
		t.Error("old journal", err)
	}
	_, err := os.Stat(file(89))
	check(t, err)
	if len(f.inbox()) != 3 {
		t.Fatal(f.inbox())
	}
}
