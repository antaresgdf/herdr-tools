package daemon

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/bothist"
	"herdr-tools/ws/internal/botitem"
	"herdr-tools/ws/internal/botjournal"
	"herdr-tools/ws/internal/botrun"
)

func (f *fixture) cut(r botrun.Run, reset time.Time) botrun.Run {
	f.Helper()
	f.pulse()
	t := f.accept(r)
	path := filepath.Join(f.Home, "MEMORY.md")
	check(f.T, os.WriteFile(path, []byte("before limit "+r.ID), 0600))
	r = f.commit(t, botrun.Fact{Kind: "limit", Turn: t.run.Turn, ResetAt: reset})
	f.pulse()
	if reset.IsZero() {
		return r
	}
	h := f.d.homes[f.ID]
	if r.Status != "waiting_limit" || !r.ResumeAt.Equal(reset) || len(h.view.Waiting) != 1 || h.view.Needs != 0 ||
		h.attempts[r.ID] != nil || h.slots != 0 || f.d.active("darwin") || f.d.nextResume() == nil || len(f.inbox()) != 0 {
		f.Fatal(r, h.view.Waiting, h.view.Needs, h.slots)
	}
	log, err := bothist.List(f.Context(), f.Paths, 1)
	check(f.T, err)
	if len(log) != 1 || log[0].Author != "bot" || log[0].Run != r.ID {
		f.Fatal(log)
	}
	return r
}

func TestContinueRoutes(t *testing.T) {
	for _, route := range []string{"chat", "new", "item"} {
		t.Run(route, func(t *testing.T) {
			f := setup(t, "codex")
			f.ready()
			var r botrun.Run
			if route == "chat" {
				r = f.queue("")
			} else {
				f.channel("one")
				a := f.rule("review")
				a.RunsIn, a.ResultsTo = "new", "telegram"
				f.rules(a)
				f.event(1)
				f.pulse()
				r = f.runs()[1]
				if route == "item" {
					f.respond(r, "NO_REPLY")
					i := f.item(r.Conversation)
					f.changeItem(i.N, botitem.Change{Status: "working"})
					r = f.request(i, "comment", "panel")
				}
			}
			r = f.cut(r, f.now.Add(time.Minute))
			sent := len(f.sent)
			f.now = r.ResumeAt.Add(time.Second)
			f.restart()
			f.pulse()
			v := f.load(r)
			if v.Attempt != r.Attempt+1 || v.Session != r.Session || v.Conversation != r.Conversation || v.Segment != r.Segment ||
				len(f.sent) != sent+1 || !strings.HasPrefix(f.sent[sent], "[herdr-bots job: continue ") || len(f.h.starts) != 0 {
				t.Fatal(v, f.sent)
			}
			f.respond(r, "ready")
			f.restart()
			f.pulse()
			got := f.load(r)
			if got.Status != "done" || got.Continuations != 1 || got.Session != r.Session || got.Turn == r.Turn ||
				!got.StartedAt.Equal(r.StartedAt) || len(f.sent) != sent+1 {
				t.Fatal(got, f.sent)
			}
			chats, err := botjournal.List(f.Root, f.Bot, true, f.d.warn)
			check(t, err)
			if len(chats.Sessions) != 1 || chats.Sessions[0].Session != "session-"+f.state().MainConversation {
				t.Errorf("home history: %+v", chats.Sessions)
			}
			switch route {
			case "chat":
				if c := f.inbox(); len(c) != 1 || c[0].Run != r.ID || c[0].Body != "ready" {
					t.Fatal(c)
				}
			case "new":
				mockDelivery(t, func(_ context.Context, req telegramRequest) (int, int) {
					if req.Chat != 19 || req.Text != "ready" {
						t.Fatal(req)
					}
					return 200, 17
				})
				f.sendPart()
				if f.outgoing() != nil || len(f.inbox()) != 0 {
					t.Fatal(f.load(r))
				}
			case "item":
				i := f.showItem(r.Item)
				last := i.Events[len(i.Events)-1]
				if i.Status != "working" || i.Chat.Conversation != r.Conversation || last.Run != r.ID || last.Text != "ready" || len(i.Events) != 6 || len(f.inbox()) != 0 {
					t.Fatal(i)
				}
			}
		})
	}
}

func TestWorkerReviewLimit(t *testing.T) {
	f := setup(t, "codex")
	f.ready()
	work := f.worker(f.item("").N, "codex")
	f.pulse()
	f.status("t2", "idle")
	f.pulse()
	r := f.report(f.load(work), "tests done")
	check(t, work.CancelWork(t.Context(), f.Bot))
	delete(f.h.terms, r.Worker)
	f.pulse()
	turn := f.accept(r)
	f.commit(turn, botrun.Fact{Kind: "limit", Turn: turn.run.Turn, ResetAt: f.now.Add(time.Hour)})
	f.restart()
	f.pulse()
	v, cards, events := f.load(r), f.inbox(), f.showItem(work.Item).Events
	last := events[len(events)-1]
	if f.load(work).Status != "done" || v.Status != "error" || !strings.Contains(v.Reason, "limit") || v.Result.Text != "" ||
		len(cards) != 1 || cards[0].Body != v.Reason || last.By != "herdr" || last.Text != v.Reason {
		t.Fatal(v.Status, v.Reason, cards, last)
	}
}

func TestResumeRuleProfile(t *testing.T) {
	f := setup(t, "claude")
	f.ready()
	a := f.rule("repeat")
	a.Trigger.Once = false
	f.rules(a)
	f.event(1)
	f.pulse()
	r := f.cut(f.runs()[1], f.now.Add(time.Hour))
	_, err := f.Set(bot.Change{Model: new("sonnet")})
	check(t, err)
	f.now = r.ResumeAt
	f.restart()
	f.pulse()
	if got := f.load(r); got.Agent != r.Agent || got.Status != "running" || got.Reason != "" {
		t.Fatal(got)
	}
}

func TestContinueRecovery(t *testing.T) {
	for _, mode := range []string{"unknown", "repeat", "panel", "lost"} {
		t.Run(mode, func(t *testing.T) {
			f := setup(t, "codex")
			f.ready()
			if mode == "unknown" {
				r := f.cut(f.queue(""), time.Time{})
				if r.Status != "error" || len(f.inbox()) != 1 || !strings.Contains(r.Reason, "unknown") {
					t.Fatal(r)
				}
				return
			}
			r := f.cut(f.queue(""), f.now.Add(time.Minute))
			if mode == "panel" {
				panel := f.queue("")
				f.pulse()
				if f.load(r).Status != "waiting_limit" || !strings.Contains(f.sent[1], "owner: panel") {
					t.Fatal(f.sent)
				}
				f.respond(panel, "NO_REPLY")
			}
			f.now = r.ResumeAt
			f.pulse()
			if mode == "repeat" {
				f.cut(r, f.now.Add(time.Hour))
				return
			}
			f.restart()
			f.pulse()
			got := f.load(r)
			if len(f.sent) != 2 || mode == "panel" && (got.Status != "skipped" || got.Reason != "superseded") ||
				mode == "lost" && (got.Status != "error" || got.Reason != "delivery_unknown" || len(f.inbox()) != 1) {
				t.Fatal(got, f.sent)
			}
		})
	}
}
