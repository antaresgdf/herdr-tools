package daemon

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botitem"
	"herdr-tools/ws/internal/botrun"
	"herdr-tools/ws/internal/hcx"
	"herdr-tools/ws/internal/source/herdr"
	"herdr-tools/ws/internal/testutil"
)

func (f *fixture) worker(n int, app string) botrun.Run {
	f.Helper()
	r := botrun.Request{Bot: f.ID, Conversation: f.state().MainConversation, UUID: bot.UUID(), Now: f.now, Item: n, Job: "work", Text: "Fix", Profile: agent.Profile{Agent: app}}.Queue().Run
	r.CWD, r.Task, r.Name = "/repo.tasks/fix/src", "/repo.tasks/fix", "Build"
	_, err := botrun.Create(f.Context(), f.Bot, r)
	check(f.T, err)
	return r
}

func (f *fixture) report(work botrun.Run, text string, files ...string) botrun.Run {
	f.Helper()
	id, err := botrun.SubmitReport(f.Context(), f.Bot, f.h.terms[work.Worker], work.Item, text, files)
	check(f.T, err)
	return f.load(botrun.Run{ID: id})
}

func TestWorkerReportRestart(t *testing.T) {
	for steps, point := range []string{"accepted", "comment", "input cleared", "work done"} {
		t.Run(point, func(t *testing.T) {
			f := setup(t, "codex")
			f.ready()
			work := f.worker(f.item("").N, "claude")
			f.pulse()
			f.status("t2", "idle")
			f.pulse()
			work = f.load(work)
			count := len(f.showItem(work.Item).Events)
			file := filepath.Join(f.Root, "result")
			testutil.WriteFile(t, file, "diff")
			text := "<<<test>>>" + strings.Repeat("界", 5000)
			r := f.report(work, text, file)
			if f.report(work, text, file).ID != r.ID || !strings.Contains(r.Prompt, "item show 1") ||
				!strings.HasSuffix(r.Prompt, botrun.Foreign(text)) {
				t.Fatal("duplicate or malformed report")
			}
			check(t, os.Remove(file))
			delete(f.h.terms, work.Worker)
			f.restart()
			f.d.update(herdr.Update{Type: "snapshot", Terminals: maps.Clone(f.h.terms)})
			f.step(steps)
			if (len(f.showItem(work.Item).Events) > count) != (steps >= 1) || (f.load(r).Report == nil) != (steps >= 2) ||
				(f.load(work).Status == "done") != (steps >= 3) || len(f.h.sent) != 1 {
				t.Fatal("incorrect write order", point)
			}
			f.restart()
			f.pulse()
			if w := f.load(work); w.Status != "done" || !w.EndedAt.Equal(r.CreatedAt) || f.load(r).Conversation != f.state().MainConversation {
				t.Fatal(w.Status, w.Reason, len(f.h.sent))
			}
			turn := f.accept(r)
			_, err := turn.transition(t.Context(), botrun.Fact{Kind: "completed", Session: turn.run.Session, Turn: turn.run.Turn, Text: "Reviewed"})
			check(t, err)
			for range 2 {
				f.restart()
				f.pulse()
			}
			events := f.showItem(work.Item).Events[count:]
			if len(events) != 2 || len(f.h.sent) != 1 || len(f.sent) != 1 || len(f.inbox()) != 0 || f.load(r).Status != "done" {
				t.Fatal(len(events), len(f.h.sent), f.inbox())
			}
			in, out := events[0], events[1]
			if in.By != "worker" || in.Run != r.ID || in.Text != text || in.Kind != "comment" || !in.At.Equal(r.CreatedAt) ||
				!slices.Equal(in.Files, r.Report.Files) || out.By != "bot" || out.Text != "Reviewed" || out.Run != r.ID || len(out.Files) != 0 {
				t.Fatal("incorrect item comments")
			}
			data, err := os.ReadFile(in.Files[0])
			if err != nil || string(data) != "diff" {
				t.Fatal(string(data), err)
			}
		})
	}
}

func TestWorkerReportsOnClosedItem(t *testing.T) {
	for _, outcome := range []string{"done", "error"} {
		t.Run(outcome, func(t *testing.T) {
			f := setup(t, "codex")
			f.ready()
			a := f.rule("new")
			a.RunsIn, a.Agent = "new", &agent.Profile{Agent: "claude"}
			f.rules(a)
			original := botrun.Request{Bot: f.ID, Conversation: f.state().MainConversation, Rule: &a, Job: "run", Now: f.now, UUID: "trial"}.Queue().Run
			_, err := botrun.Create(t.Context(), f.Bot, original)
			check(t, err)
			f.pulse()
			f.accept(original)
			work := f.worker(f.item(original.Conversation).N, "codex")
			f.pulse()
			if outcome == "error" {
				f.h.refusal = &hcx.Error{Kind: "failed"}
			}
			f.status("t2", "idle")
			f.pulse()
			f.h.refusal = nil
			work = f.load(work)
			f.changeItem(work.Item, botitem.Change{Event: botitem.Event{Kind: "done", Text: "closed"}})
			closed := f.showItem(work.Item)
			first := f.report(work, "fixed")
			f.pulse()
			if f.load(first).Status != "queued" || f.load(work).Status != outcome {
				t.Fatal("busy item chat or wrong outcome")
			}
			f.respond(original, "NO_REPLY")
			f.restart()
			f.pulse()
			if got := f.load(first); got.Conversation != original.Conversation || got.Agent != original.Agent {
				t.Fatal(got)
			}
			f.respond(first, "NO_REPLY")
			f.pulse()
			if f.load(first).Status != "done" {
				t.Fatal(f.load(first))
			}
			f.restart()
			second := f.report(work, "more")
			f.pulse()
			i := f.showItem(work.Item)
			if got := f.load(second); got.Conversation != original.Conversation || got.Status != "running" || !i.ClosedAt.Equal(closed.ClosedAt) ||
				i.Status != "done" || i.CloseNote != "closed" || len(i.Events) != len(closed.Events)+2 {
				t.Fatal(got, i)
			}
			ended := first.CreatedAt
			if outcome == "error" {
				ended = work.EndedAt
			}
			if w := f.load(work); w.Status != outcome || !w.EndedAt.Equal(ended) || w.Reason != work.Reason {
				t.Fatal(w)
			}
			check(t, first.Remove(t.Context(), f.Bot))
			id, err := botrun.SubmitReport(t.Context(), f.Bot, f.h.terms[work.Worker], work.Item, "fixed", nil)
			if _, loadErr := botrun.Load(f.Root, id); err != nil || id != first.ID || !os.IsNotExist(loadErr) {
				t.Fatal(id, err, loadErr)
			}
		})
	}
}

func TestWorkerRestart(t *testing.T) {
	for _, tc := range []struct {
		point               string
		phase, steps, sends int
	}{
		{"queued", 0, 0, 1},
		{"opening", 0, 1, 1},
		{"hc started before address", 0, 2, 1},
		{"address saved", 1, 2, 1},
		{"links committed", 1, 3, 1},
		{"sendingAt before input", 2, 2, 1},
		{"sent", 2, 3, 1},
	} {
		t.Run(tc.point, func(t *testing.T) {
			f := setup(t, "codex")
			i := f.item("")
			r := f.worker(i.N, "claude")
			for phase := 0; phase <= tc.phase; phase++ {
				if phase == 1 {
					f.status("t1", "idle")
				}
				f.d.update(herdr.Update{Type: "snapshot", Terminals: maps.Clone(f.h.terms)})
				if phase == tc.phase {
					f.step(tc.steps)
				} else {
					f.step(-1)
				}
			}
			f.restart()
			f.pulse()
			f.status("t1", "idle")
			f.pulse()
			f.now = f.now.Add(time.Hour)
			f.restart()
			f.pulse()
			got := f.load(r)
			if len(f.h.starts) != 1 || len(f.h.sent) != tc.sends || got.K != 1 || got.Worker != "t1" || got.SendingAt.IsZero() ||
				got.Status != "running" || got.Session != "" || len(f.inbox()) != 0 {
				t.Fatal(got, f.h.starts, f.h.sent)
			}
			o := f.h.starts[0]
			if o.Env["HERDR_BOT_WORK_ID"] != r.ID || o.CWD != r.CWD || o.Name != "w-demo-1-1" || o.Labels["herdr.bot"] != "" || o.Labels["herdr.bot.run"] != r.ID ||
				o.Labels["herdr.bot.worker"] != f.ID || o.Labels["herdr.bot.item"] != "1" || o.Env["HERDR_BOT_ID"] != "" || o.Env["HERDR_BOT_WORKER"] != f.ID ||
				!strings.HasPrefix(o.Env["PATH"], f.Root+":") || !slices.Equal(o.Argv, []string{"claude", "--permission-mode", "bypassPermissions"}) {
				t.Fatal(o)
			}
			if _, err := os.Stat(filepath.Join(f.Home, "AGENTS.md")); !os.IsNotExist(err) {
				t.Fatal("prepared the bot home")
			}
			item, err := botitem.Show(f.Root, f.ID, i.N)
			check(t, err)
			if item.Status != "working" || len(item.Events) != 4 || !slices.Equal(item.Links, []botitem.Link{{Kind: "worker", Ref: "t1", K: 1}, {Kind: "task", Ref: r.Task}}) {
				t.Fatal(item)
			}
			if report := f.report(got, "after restart"); report.WorkID != r.ID {
				t.Fatal(report)
			}
		})
	}
}

func TestWorkerUncertainInput(t *testing.T) {
	f := setup(t, "claude")
	f.ready()
	r := f.worker(f.item("").N, "codex")
	f.pulse()
	f.workerState("idle", 0)
	f.step(2)
	f.restart()
	f.workerState("idle", 0)
	p := f.d.plan(f.d.read())[0]
	f.workerState("working", 0)
	f.d.finish(p, p.execute(t.Context()))
	if got := f.load(r); got.Status != "running" {
		t.Fatal(got.Status)
	}
	f.pulse()
	f.restart()
	f.workerState("idle", 0)
	f.pulse()
	if len(f.h.sent) != 0 || len(f.sent) != 1 || !strings.Contains(f.sent[0], "worker-stop") || !f.load(r).WorkerWarned {
		t.Fatal(f.h.sent)
	}
}

func TestCanceledWorkerCleanup(t *testing.T) {
	f := setup(t, "codex")
	r := f.workingWorker()
	check(t, r.CancelWork(t.Context(), f.Bot))
	f.restart()
	f.pulse()
	if f.h.terms[r.Worker].Address != "" || f.load(r).Reason != "stopped" || len(f.h.sent) != 1 {
		t.Fatal(f.h.calls, f.h.sent)
	}
}

func TestWorkerRetention(t *testing.T) {
	f := setup(t, "claude")
	r := f.workingWorker()
	report := f.report(r, "ready")
	f.workerState("done", 5)
	f.pulse()
	f.complete(report)
	f.now = time.Now().Add(25 * time.Hour)
	f.pulse()
	if f.h.terms[r.Worker].Address == "" {
		t.Fatal("removed with open item")
	}
	f.changeItem(r.Item, botitem.Change{Event: botitem.Event{Kind: "done", At: f.now}})
	f.now = f.now.Add(23 * time.Hour)
	f.pulse()
	if f.h.terms[r.Worker].Address == "" {
		t.Fatal("removed within 24h of closure")
	}
	f.workerState("working", 5)
	f.pulse()
	f.now = f.now.Add(time.Hour)
	f.workerState("done", 6)
	f.pulse()
	if f.h.terms[r.Worker].Address == "" {
		t.Fatal("removed after a fresh turn")
	}
	f.now = f.now.Add(24 * time.Hour)
	f.restart()
	f.pulse()
	if f.h.terms[r.Worker].Address != "" {
		t.Fatal("expired worker retained")
	}
}

func (f *fixture) workerState(state string, turn uint64) {
	f.status("t2", state)
	v := f.h.terms["t2"]
	v.Turn = turn
	if state == "" {
		v.Status = nil
	}
	f.h.terms["t2"] = v
	f.d.update(herdr.Update{Type: "missed", Terminals: maps.Clone(f.h.terms)})
}

func (f *fixture) workingWorker() botrun.Run {
	f.ready()
	r := f.worker(f.item("").N, "claude")
	f.pulse()
	f.workerState("idle", 4)
	f.pulse()
	f.workerState("working", 4)
	f.pulse()
	r = f.load(r)
	if r.WorkerTurn != 4 || r.Turn != "" {
		f.Fatal(r)
	}
	return r
}

func TestWorkerWithoutReport(t *testing.T) {
	for _, end := range []string{"done", "idle", "error", "blocked", "exit"} {
		t.Run(end, func(t *testing.T) {
			f := setup(t, "codex")
			r := f.workingWorker()
			f.workerState("", 4)
			f.workerState("idle", 4)
			f.pulse()
			if len(f.h.sent) != 1 {
				t.Fatal(f.h.sent)
			}
			f.workerState("working", 4)
			switch end {
			case "blocked":
				f.workerState(end, 5)
				f.pulse()
				if len(f.h.sent) != 1 || f.d.homes[f.ID].view.Needs != 1 {
					t.Fatal(f.h.sent)
				}
				f.workerState("working", 5)
				f.workerState("done", 6)
			case "exit":
				f.workerState("done", 5)
				delete(f.h.terms, r.Worker)
				f.d.update(herdr.Update{Terminals: maps.Clone(f.h.terms)})
				f.step(1) // Exit persisted before its effects.
			default:
				f.workerState(end, 5)
			}
			if end != "exit" {
				f.workerState("working", 6)
				f.step(1) // Message persisted before the work record and checkpoint.
				if len(f.runs()) != 3 {
					t.Fatal("missed the end of a turn within a batch")
				}
			}
			f.restart()
			f.pulse()
			if len(f.h.sent) != 1 || len(f.sent) != 1 || !strings.Contains(f.sent[0], "[herdr-bots job: worker-stop ") {
				t.Fatal(f.h.sent)
			}
			if end != "exit" {
				if f.load(r).Status != "running" || len(f.inbox()) != 0 || !strings.Contains(f.sent[0], "still open") {
					t.Fatal(f.load(r), f.inbox(), f.h.sent)
				}
				f.respond(f.d.homes[f.ID].slot(r.Conversation).turn.run, "Asked for a report")
				f.pulse()
				f.now = f.now.Add(31 * 24 * time.Hour)
				f.pulse()
				if slices.ContainsFunc(f.runs(), func(v botrun.Run) bool { return v.WorkID == r.ID }) {
					t.Fatal("message was not cleaned up", f.runs())
				}
				f.restart()
				f.workerState("done", 7)
				f.pulse()
				delete(f.h.terms, r.Worker)
				f.pulse()
			} else {
				if !strings.Contains(f.sent[0], "exited") {
					t.Fatal(f.h.sent)
				}
				f.respond(f.d.homes[f.ID].slot(r.Conversation).turn.run, "NO_REPLY")
			}
			f.restart()
			f.pulse()
			events := f.showItem(r.Item).Events
			if got := f.load(r); got.Status != "error" || got.Reason != "exited" || len(f.inbox()) != 1 ||
				events[len(events)-1].Text != "exited" || len(f.h.sent) != 1 || len(f.sent) != 1 {
				t.Fatal(got, events, f.h.sent)
			}
		})
	}
}

func TestQueuedWorkerNotice(t *testing.T) {
	for _, cause := range []string{"report", "before send", "stop", "exit"} {
		t.Run(cause, func(t *testing.T) {
			f := setup(t, "codex")
			r := f.workingWorker()
			f.occupy(true)
			f.workerState("done", 5)
			f.pulse()
			if len(f.runs()) != 3 || len(f.h.sent) != 1 {
				t.Fatal("expected a queued notice")
			}
			f.occupy(false)
			if cause == "exit" {
				delete(f.h.terms, r.Worker)
				f.pulse()
				if len(f.h.sent) != 1 || len(f.sent) != 1 || !strings.Contains(f.sent[0], "exited") || strings.Contains(f.sent[0], "still open") {
					t.Fatal(f.h.sent)
				}
				return
			}
			if cause == "stop" {
				check(t, r.CancelWork(t.Context(), f.Bot))
				delete(f.h.terms, r.Worker)
			} else if cause == "before send" {
				f.d.update(herdr.Update{Terminals: maps.Clone(f.h.terms)})
				p := f.d.plan(f.d.read())[0]
				f.report(r, "late")
				check(t, p.execute(t.Context()))
				f.d.finish(p, nil)
			} else {
				f.report(r, "late")
			}
			f.pulse()
			if !slices.ContainsFunc(f.runs(), func(v botrun.Run) bool { return v.WorkID == r.ID && v.Status == "skipped" }) ||
				strings.Contains(strings.Join(f.sent, "\n"), "job: worker-stop") || cause != "stop" && f.load(r).Status != "done" {
				t.Fatal(f.h.sent, f.load(r))
			}
		})
	}
}

func TestPiWorkerRestartDuringSend(t *testing.T) {
	f := setup(t, "claude")
	f.ready()
	r := f.worker(f.item("").N, "pi")
	f.pulse()
	f.workerState("idle", 0)
	f.h.notStarted = true
	f.step(3)
	f.restart()
	f.pulse()
	got := f.load(r)
	if got.WorkerSent || !got.WorkerWarned || len(f.h.sent) != 1 || len(f.sent) != 1 || !strings.Contains(f.sent[0], "worker-stop") {
		t.Fatal(got, f.h.sent)
	}
}

func TestWorkerSendStarted(t *testing.T) {
	for _, tc := range []struct {
		app           string
		started, sent bool
	}{
		{"pi", true, true}, {"pi", false, false},
		{"claude", false, true}, {"codex", false, true},
	} {
		f := setup(t, "claude")
		r := f.worker(f.item("").N, tc.app)
		f.pulse()
		if tc.app == "pi" && (len(f.h.starts) != 1 || !slices.Equal(f.h.starts[0].Argv, []string{"pi"}) || f.h.starts[0].Env["HERDR_BOT_HOOK"] != "") {
			t.Fatal(f.h.starts)
		}
		f.h.notStarted = !tc.started
		f.status("t1", "idle")
		f.pulse()
		f.restart()
		f.pulse()
		got := f.load(r)
		if got.WorkerSent != tc.sent || len(f.h.sent) != 1 || !strings.Contains(f.h.sent[0], "job: work") {
			t.Fatal(tc, got, f.h.sent)
		}
		if tc.sent {
			env := f.h.starts[0].Env
			if env["HERDR_BOT_WORKER"] != f.ID || env["HERDR_BOT_WORK_ID"] != r.ID || f.report(got, "done").WorkID != r.ID {
				t.Fatal(tc.app, env)
			}
		}
		if !tc.sent && (got.Status != "error" || !strings.Contains(got.Reason, "Pi") || len(f.inbox()) != 1) {
			t.Fatal(got)
		}
	}
}

func TestWorkerReadiness(t *testing.T) {
	f := setup(t, "claude")
	r := f.worker(f.item("").N, "codex")
	f.pulse()
	if o := f.h.starts[0]; !slices.Contains(o.Argv, "--no-daemon") || !slices.Contains(o.Argv, "--dangerously-bypass-approvals-and-sandbox") {
		t.Fatal(o)
	}
	f.status("t1", "blocked")
	f.pulse()
	if len(f.h.sent) != 0 || f.d.homes[f.ID].view.Needs != 1 {
		t.Fatal(f.h.sent)
	}
	f.status("t1", "idle")
	f.h.refusal = &hcx.Error{Kind: "status_mismatch"}
	f.pulse()
	if got := f.load(r); got.Status != "queued" || !got.SendingAt.IsZero() {
		t.Fatal(got)
	}
	f.h.refusal = nil
	f.status("t1", "done")
	f.pulse()
	if len(f.h.sent) != 1 || !strings.HasPrefix(f.h.sent[0], "t1 [herdr-bots job: work ") {
		t.Fatal(f.h.sent)
	}
	f.now = f.now.Add(time.Hour)
	f.pulse()
	if f.load(r).Status != "running" {
		t.Fatal(f.load(r))
	}
	f.restart()
	for _, state := range []string{"done", "working", "idle"} {
		f.status("t1", state)
		f.pulse()
		if f.d.active("darwin") != (state == "working") {
			t.Fatal("wrong sleep assertion", state)
		}
	}
	delete(f.h.terms, "t1")
	f.restart()
	f.pulse()
	if f.load(r).Reason != "exited" || len(f.h.starts) != 1 || len(f.sent) != 1 || !strings.Contains(f.sent[0], "worker-stop") {
		t.Fatal(f.load(r))
	}
}

func TestWorkerStoppedBeforeReady(t *testing.T) {
	f := setup(t, "codex")
	r := f.worker(f.item("").N, "codex")
	f.pulse()
	r = f.load(r)
	if r.Worker == "" || !f.d.active("darwin") {
		t.Fatal(r)
	}
	r.Status, r.Reason, r.EndedAt = "skipped", "stopped", f.now
	check(t, botrun.Save(t.Context(), f.Bot, r))
	delete(f.h.terms, r.Worker)
	f.restart()
	f.pulse()
	if f.d.active("darwin") || len(f.state().Opening) != 0 || len(f.inbox()) != 0 {
		t.Fatal(f.state().Opening, f.inbox())
	}
}

func TestWorkerStartFailure(t *testing.T) {
	for _, reason := range []string{"exited", "not_ready", "item_closed"} {
		t.Run(reason, func(t *testing.T) {
			f := setup(t, "codex")
			r := f.worker(f.item("").N, "claude")
			f.d.update(herdr.Update{Terminals: maps.Clone(f.h.terms)})
			f.step(-1)
			switch reason {
			case "item_closed":
				_, err := botitem.Update(t.Context(), f.Bot, r.Item, func(i *botitem.Item) error {
					return i.Apply(botitem.Change{Event: botitem.Event{Kind: "done", By: "owner"}})
				})
				check(t, err)
			case "exited":
				v := f.h.terms["t1"]
				v.State = "finished"
				f.h.terms["t1"] = v
			case "not_ready":
				f.status("t1", "idle")
				f.h.refusal = &hcx.Error{Kind: "blocked"}
				f.pulse()
				f.now = f.now.Add(120 * time.Second)
			}
			f.restart()
			f.pulse()
			f.restart()
			f.pulse()
			if len(f.h.starts) != 1 || len(f.h.sent) != 0 || f.load(r).Reason != reason {
				t.Fatal(f.load(r), f.h.starts, f.h.sent)
			}
			i, err := botitem.Show(f.Root, f.ID, r.Item)
			check(t, err)
			if reason == "item_closed" {
				if len(f.h.terms) != 0 || len(i.Links) != 0 || !i.Closed() {
					t.Fatal(i, f.h.terms)
				}
			} else if e := i.Events[len(i.Events)-1]; e.By != "herdr" || e.Run != r.ID || e.Text != reason || len(f.inbox()) != 1 {
				t.Fatal(i, f.inbox())
			}
		})
	}
}

func TestWorkerLinksAndEvents(t *testing.T) {
	f := setup(t, "claude")
	n := f.item("").N
	first := f.worker(n, "codex")
	f.pulse()
	f.status("t1", "idle")
	f.pulse()
	f.now = f.now.Add(time.Second)
	a := f.rule("done")
	a.Trigger.Once = false
	f.rules(a)
	f.status("t1", "done")
	f.h.terms["t2"] = hcx.Terminal{Address: "t2", Parent: "t1", State: "live", Status: &hcx.Status{State: "done", App: "codex"}}
	f.pulse()
	if runs := f.runs(); len(runs) != 3 || runs[1].Reason != "descendant" || runs[2].Reason != "descendant" {
		t.Fatal(runs)
	}
	check(t, first.Remove(t.Context(), f.Bot))
	delete(f.h.terms, "t1")
	delete(f.h.terms, "t2")
	_, err := botitem.Update(t.Context(), f.Bot, n, func(i *botitem.Item) error {
		return i.Apply(botitem.Change{Event: botitem.Event{By: "bot", Kind: "set"}, Status: "needs-you", Ask: botitem.Ask{Question: "Ready?", Options: []string{"Yes"}}})
	})
	check(t, err)
	next := f.worker(n, "claude")
	f.pulse()
	i, err := botitem.Show(f.Root, f.ID, n)
	check(t, err)
	if f.load(next).K != 2 || len(i.Links) != 3 || i.Status != "needs_you" || i.Ask.Question != "Ready?" {
		t.Fatal(i, f.load(next))
	}
}

func TestWorkerStatus(t *testing.T) {
	f := setup(t, "codex")
	r := f.worker(40, "claude")
	r.Worker, r.Terminal, r.K, r.Status = "t51", "t51", 1, "running"
	r.StartedAt, _ = time.Parse(time.RFC3339, "2026-12-12T11:54:00+03:00")
	check(t, botrun.Save(t.Context(), f.Bot, r))
	f.h.terms[r.Worker] = hcx.Terminal{Address: r.Worker, State: "live", Labels: map[string]string{"herdr.bot.worker": f.ID, "herdr.bot.item": "40", "herdr.bot.run": r.ID}, Status: &hcx.Status{App: "claude-code", State: "working"}}
	data, err := json.Marshal(botitem.Item{Bot: f.ID, N: 40, Status: "working", Links: []botitem.Link{r.WorkerLink(), {Kind: "pr", Ref: "acme/api#87"}}})
	check(t, err)
	testutil.WriteFile(t, filepath.Join(f.Root, "state/items/40.json"), string(data))
	f.pulse()
	workers := func(data []byte) string {
		var s struct{ Bots []struct{ Workers []any } }
		check(t, json.Unmarshal(data, &s))
		v, err := json.Marshal(s.Bots[0].Workers)
		check(t, err)
		return string(v)
	}
	data, err = os.ReadFile("../../../mods/herdr-bots/fixtures/status.json")
	check(t, err)
	if got := workers(f.published()); got != workers(data) || f.d.homes[f.ID].busyChat(f.state().MainConversation) {
		t.Fatal(got)
	}
}
