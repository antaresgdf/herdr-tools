package daemon

import (
	"bytes"
	"context"
	"errors"
	"log"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"herdr-tools/ws/internal/automation"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botitem"
	"herdr-tools/ws/internal/botjournal"
	"herdr-tools/ws/internal/botrun"
	"herdr-tools/ws/internal/source/herdr"
)

func (f *fixture) planBatch() *batch {
	f.d.update(herdr.Update{Terminals: maps.Clone(f.h.terms)})
	return f.d.plan(f.d.read())[0]
}

func (f *fixture) executeBatch(p *batch) {
	f.Helper()
	check(f.T, p.execute(f.Context()))
	f.d.finish(p, nil)
	if p.err == nil {
		for _, t := range p.launch {
			f.launch(t)
		}
	}
}

func TestReadBarrier(t *testing.T) {
	for _, kind := range []string{"run", "item", "rules", "state", "journal"} {
		t.Run(kind, func(t *testing.T) {
			f := setup(t, "claude")
			f.ready()
			f.item("")
			before := f.state()
			r := f.queue("")
			other, err := bot.New(t.Context(), f.Root, "other", "Other", "", f.Agent, bot.NoLaunch)
			check(t, err)
			path := map[string]string{
				"run":     filepath.Join(f.Root, "state/runs", r.ID+".json"),
				"item":    filepath.Join(f.Root, "state/items/1.json"),
				"state":   filepath.Join(f.State, "state.json"),
				"rules":   filepath.Join(f.Home, "automations.json"),
				"journal": filepath.Join(f.State, "journal", before.Journal.File),
			}[kind]
			f.restart()
			var buf bytes.Buffer
			f.d.logger = log.New(&buf, "", 0)
			check(t, os.Chmod(path, 0))
			f.event(1)
			f.pulse()
			f.pulse()
			check(t, os.Chmod(path, 0600))
			shared := kind == "run" || kind == "item"
			if !strings.Contains(f.d.homes[f.ID].view.Error, path) || shared != strings.Contains(f.d.homes[other.ID].view.Error, path) ||
				strings.Count(buf.String(), path) != 1 || !reflect.DeepEqual(before, f.state()) || len(f.h.sent)+len(f.sent) != 0 {
				t.Errorf("read failure: %q, sent %v", buf.String(), f.h.sent)
			}
			raw, err := os.ReadFile(path)
			check(t, err)
			if kind == "journal" {
				check(t, os.WriteFile(path, append(raw, '{', '\n'), 0600))
				f.record(botjournal.Event{Event: "answer", Text: new("ok")})
			} else {
				check(t, os.WriteFile(path, []byte("{"), 0600))
				f.pulse()
				if msg := f.d.homes[f.ID].view.Error; !strings.Contains(msg, path) || !strings.Contains(msg, "restore") {
					t.Fatal(msg)
				}
				check(t, os.WriteFile(path, raw, 0600))
			}
			f.pulse()
			f.complete(r)
			if f.d.homes[f.ID].view.Error != "" || f.state().LastState["t8"].Turn != 1 || kind == "journal" && strings.Count(buf.String(), "at byte") != 1 {
				t.Fatal("did not recover", f.load(r).Status, f.state().LastState)
			}
		})
	}
}

func TestFreshSend(t *testing.T) {
	for _, name := range []string{"pause", "remove", "disable", "disconnect", "continue", "close", "stop", "manual", "late pause", "late stop"} {
		t.Run(name, func(t *testing.T) {
			change, late := strings.CutPrefix(name, "late ")
			f := setup(t, "claude")
			f.channel("one")
			f.ready()
			f.now = time.Now()
			a := f.rule("event")
			var r botrun.Run
			switch change {
			case "pause", "remove", "disable":
				a.Trigger.Once = false
				f.rules(a)
				f.event(1)
				f.step(-1)
				r = f.runs()[1]
			case "disconnect", "continue":
				f.poll(0, message(1, 41, "Request", ""))
				f.step(-1)
				r = f.runs()[1]
				if change == "continue" {
					r = f.cut(r, f.now.Add(time.Minute))
					f.now = r.ResumeAt
					f.step(-1)
				}
			case "close", "stop", "manual":
				r = f.worker(f.item("").N, "codex")
				f.pulse()
				f.status("t2", "idle")
				if change == "manual" {
					f.workerState("working", 1)
					f.changeItem(r.Item, botitem.Change{Event: botitem.Event{Kind: "done"}})
				}
			default:
				r = f.queue("")
			}
			n := len(f.h.sent) + len(f.sent)
			p := f.planBatch()
			if late && change == "stop" {
				for _, step := range p.steps[:len(p.steps)-1] {
					check(t, step(t.Context()))
				}
				p.steps = p.steps[len(p.steps)-1:]
				if f.load(r).Status != "running" {
					t.Fatal("missing send marker")
				}
			}
			update := func() {
				switch change {
				case "pause":
					_, err := f.Set(bot.Change{Paused: new(true)})
					check(t, err)
				case "remove":
					check(t, automation.Remove(t.Context(), f.Bot, a.ID))
				case "disable":
					_, err := automation.Edit(t.Context(), f.Bot, a.ID, automation.Change{Enabled: new(false)})
					check(t, err)
				case "disconnect", "continue":
					configureTelegram(t, f.Bot, bot.Telegram{})
				case "close":
					f.request(f.show(r.Item), "cancel", "panel")
				case "stop":
					check(t, r.CancelWork(t.Context(), f.Bot))
					delete(f.h.terms, "t2")
				}
			}
			if late && change == "pause" {
				f.beforeIntent = update
			} else {
				update()
			}
			f.executeBatch(p)
			got := f.load(r)
			if len(f.h.sent)+len(f.sent) != n || got.Status == "running" || change == "stop" && got.Reason != "stopped" || change == "manual" && f.h.terms["t2"].State != "live" {
				t.Fatal(got.Status, got.Reason, f.h.calls, f.h.sent)
			}
		})
	}
}

func TestFreshOutcome(t *testing.T) {
	f := setup(t, "claude")
	f.ready()
	r := f.queue("")
	f.pulse()
	turn := f.accept(r)
	f.d.update(herdr.Update{Err: errors.New("lost stream")})
	p := f.d.plan(f.d.read())
	check(t, turn.run.Attach(t.Context(), f.Bot, []string{filepath.Join(f.Home, "SOUL.md")}))
	f.respond(r, "ready")
	for _, batch := range p {
		f.executeBatch(batch)
	}
	f.pulse()
	v := f.load(r)
	if v.Status != "done" || v.Result.Text != "ready" || len(v.Result.Files) != 1 || len(f.sent) != 1 {
		t.Fatal(v, f.sent)
	}
}

func TestReportBeforeExit(t *testing.T) {
	f := setup(t, "codex")
	r := f.workingWorker()
	term := f.h.terms[r.Worker]
	delete(f.h.terms, r.Worker)
	p := f.planBatch()
	_, err := botrun.SubmitReport(t.Context(), f.Bot, term, r.Item, "ready", nil)
	check(t, err)
	f.executeBatch(p)
	f.pulse()
	if f.load(r).Status != "done" || len(f.inbox()) != 0 {
		t.Fatal(f.load(r).Status, f.inbox())
	}
}

func TestRetryDuringCleanup(t *testing.T) {
	f := setup(t, "codex")
	f.channel("one")
	r := f.resultForTelegram("done", "report.txt")
	mockDelivery(t, func(context.Context, telegramRequest) (int, int) { return 500, 0 })
	for range 6 {
		f.sendPart()
		f.now = f.now.Add(time.Hour)
	}
	check(t, botrun.Ack(t.Context(), f.Root, f.ID, f.d.warn, f.inbox()[0].ID))
	f.d.cards = f.inbox()
	f.now = f.now.Add(31 * 24 * time.Hour)
	p := f.planBatch()
	f.retry(r, true)
	f.executeBatch(p)
	f.restart()
	if f.outgoing() == nil {
		t.Fatal("lost retry")
	}
	_, err := os.Stat(r.Attachment(f.Root, "report.txt"))
	check(t, err)
}
