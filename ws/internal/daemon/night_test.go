package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/automation"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/bothist"
	"herdr-tools/ws/internal/botjournal"
	"herdr-tools/ws/internal/botrun"
	"herdr-tools/ws/internal/limits"
	"herdr-tools/ws/internal/source/herdr"
	"herdr-tools/ws/internal/tidyup"
)

func nightly(t *testing.T) *fixture {
	t.Helper()
	f := setup(t, "codex")
	b, err := f.Set(bot.Change{Tidy: new(true)})
	check(t, err)
	f.Bot = b
	_, f.now = b.Tidy.Slots(time.Now())
	f.restart()
	return f
}

func TestNightSlot(t *testing.T) {
	for _, tc := range []struct {
		name   string
		age    time.Duration
		reason string
	}{
		{"before since", -time.Second, ""},
		{"off", 0, ""},
		{"slot", 0, "nothing_new"},
		{"latest", 72*time.Hour + 12*time.Hour, "nothing_new"},
		{"too late", 12*time.Hour + 1, "missed"},
		{"pause", 0, "paused"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := nightly(t)
			_, err := f.Set(bot.Change{Paused: new(tc.name == "pause"), Tidy: new(tc.name != "off")})
			check(t, err)
			f.now = f.now.Add(tc.age)
			f.pulse()
			f.restart()
			_, err = f.Set(bot.Change{Paused: new(false)})
			check(t, err)
			f.pulse()
			runs := f.runs()
			if tc.reason == "" {
				if len(runs) != 0 {
					t.Fatal(runs)
				}
				return
			}
			if len(runs) != 1 || runs[0].Reason != tc.reason || runs[0].Status != "skipped" || len(f.inbox()) != 0 || len(f.h.starts) != 0 {
				t.Fatal(runs, f.inbox())
			}
			r := runs[0]
			latest, next := f.Tidy.Slots(f.now)
			state := f.state()
			if !r.Slot.Equal(latest) || !state.Tidy.LastSlot.Equal(latest) || !state.Tidy.NextAt.Equal(next) || state.Tidy.Result != *r.Tidy || state.Tidy.Reason != tc.reason || state.Tidy.Through != (tidyup.Through{}) {
				t.Fatal(r, state)
			}
		})
	}
}

func TestNightQueuedBeforeSleep(t *testing.T) {
	f := nightly(t)
	f.nightAgents()
	f.pair("a", "remember")
	f.d.update(herdr.Update{Terminals: f.h.terms})
	f.step(-1)
	first := f.runs()[0]
	f.now = f.state().Tidy.NextAt
	f.restart()
	f.pulse()
	night := f.state().Tidy
	if got := f.load(first); got.Reason != "missed" || got.Status != "skipped" {
		t.Fatal(got)
	}
	if !night.LastSlot.Equal(f.now) || night.Status != "unchanged" || len(f.inbox()) != 1 || f.inbox()[0].ID != night.Run {
		t.Fatal(night, f.inbox())
	}
}

func TestNightManual(t *testing.T) {
	f := setup(t, "codex")
	_, err := f.Set(bot.Change{ReviewAgent: new("claude")})
	check(t, err)
	clear(f.d.limits)
	f.d.fetch = func(_ context.Context, app string) limits.Report {
		t.Errorf("checked %s without material", app)
		return limits.Report{}
	}
	r := f.queue("tidy")
	f.pulse()
	if got := f.load(r); got.Status != "skipped" || got.Tidy == nil || got.Tidy.Reason != "nothing_new" || !got.Slot.IsZero() || len(f.h.starts) != 0 {
		t.Fatal(got)
	}
}

func (f *fixture) secondHome() bot.Bot {
	f.Helper()
	b, err := bot.New(f.Context(), f.Root, "other", "Other", "", f.Agent, bot.TrustHome)
	check(f.T, err)
	b, err = b.Set(bot.Change{Setup: new("done")})
	check(f.T, err)
	p := batch{Config: f.Config, Bot: b}
	check(f.T, p.recoverJournal(f.Context()))
	f.d.homes[b.ID] = &home{attempts: map[string]*attempt{}, chats: map[string]*chatSlot{}, profile: b.Agent, access: agent.Diagnosis{Stage: "ready"}}
	return b
}

func TestNightSkipsUnreadableHome(t *testing.T) {
	f := setup(t, "codex")
	other := f.secondHome()
	first := f.queue("tidy")
	second := botrun.Request{Bot: other.ID, UUID: bot.UUID(), Profile: other.Agent, Job: "tidy", Now: f.now.Add(time.Second)}.Queue().Run
	_, err := botrun.Create(t.Context(), other, second)
	check(t, err)
	path := filepath.Join(f.Home, "MEMORY.md")
	check(t, os.Rename(path, path+".save"))
	check(t, os.Mkdir(path, 0700))
	f.pulse()
	if f.load(first).Status != "queued" || f.load(second).Reason != "nothing_new" {
		t.Fatal(f.load(first), f.load(second))
	}
	check(t, os.Remove(path))
	f.pulse()
	if f.load(first).Reason != "nothing_new" {
		t.Fatal(f.load(first))
	}
}

func TestNightFailureIsolation(t *testing.T) {
	for _, phase := range []string{"report", "draft"} {
		t.Run(phase, func(t *testing.T) {
			f := setup(t, "codex")
			other := f.secondHome()
			path := filepath.Join(f.Home, "MEMORY.md")
			if phase == "report" {
				w := f.worker(f.item("").N, "claude")
				f.pulse()
				f.status("t1", "idle")
				f.pulse()
				f.report(f.load(w), "ready")
				path = filepath.Join(f.Root, "state/items")
			} else {
				f.nightAgents()
				f.pair("a", "keep this")
				t.Setenv("WRITE", "retained\n")
			}
			first := f.queue("tidy")
			second := botrun.Request{Bot: other.ID, UUID: bot.UUID(), Profile: other.Agent, Job: "tidy", Now: f.now.Add(time.Second)}.Queue().Run
			_, err := botrun.Create(t.Context(), other, second)
			check(t, err)
			if phase == "report" {
				check(t, os.Chmod(path, 0500))
				defer os.Chmod(path, 0700)
			}
			f.d.update(herdr.Update{Terminals: f.h.terms})
			for range 6 {
				for _, p := range f.d.plan(f.d.read()) {
					f.d.finish(p, p.execute(t.Context()))
					if p.night != nil && p.night == f.d.night {
						draft := p.prepareNight(t.Context())
						p.night.draft = &draft
						if p.ID == f.ID {
							check(t, os.Chmod(path, 0))
						}
					}
				}
			}
			if f.load(second).Reason != "nothing_new" || f.d.active("darwin") || !strings.Contains(f.d.homes[f.ID].view.Error, path) {
				t.Fatal(f.load(first).Status, f.load(second).Status, f.d.active("darwin"), f.d.homes[f.ID].view.Error)
			}
			if phase == "draft" {
				check(t, os.Chmod(path, 0600))
				f.pulse()
				if f.load(first).Status != "done" || f.file("bots/demo/MEMORY.md") != "retained\n" || f.file("calls") != "codex writer\ncodex reviewer\n" {
					t.Fatal(f.load(first).Reason)
				}
			}
		})
	}
}

func TestNightReadsOldPairsBesideProtocol(t *testing.T) {
	f := setup(t, "codex")
	f.nightAgents()
	f.ready()
	f.pair("old", "remember this")
	r := f.queue("")
	f.pulse()
	f.respond(r, "result")
	f.queue("tidy")
	f.pulse()
	if text := f.file("writer.input"); !strings.Contains(text, "owner: remember this\nbot: confirmed") {
		t.Fatal(text)
	}
}

func TestNightAfterRuleEdit(t *testing.T) {
	f := setup(t, "claude")
	f.nightAgents()
	f.ready()
	a := f.rule("edit")
	f.rules(a)
	f.occupy(true)
	f.event(1)
	f.pulse()
	r := f.runs()[1]
	_, err := automation.Edit(t.Context(), f.Bot, a.ID, automation.Change{Prompt: new("Edited task")})
	check(t, err)
	f.restart()
	f.occupy(false)
	f.pulse()
	if len(f.sent) != 1 || !strings.Contains(f.sent[0], "Edited task") {
		t.Fatal(f.sent)
	}
	f.respond(r, "Automatic result")
	f.pair("old", "hi")
	f.pulse()
	detail, err := botjournal.Show(f.Root, f.Bot, "", r.ID, "journal", f.d.warn)
	check(t, err)
	if detail.Run.Status != "done" || len(detail.Journal) != 4 || detail.Journal[0].Origin != "event" {
		t.Fatal(detail)
	}
	f.queue("tidy")
	f.pulse()
	if text := f.file("writer.input"); !strings.Contains(text, "owner: hi") || strings.Contains(text, "Edited task") || strings.Contains(text, "Automatic result") {
		t.Fatal(text)
	}
}

func TestNightKeepsReview(t *testing.T) {
	for _, failure := range []string{"bot.json", "save review", "save unchanged", "index"} {
		t.Run(failure, func(t *testing.T) {
			f := setup(t, "codex")
			f.nightAgents()
			f.ready()
			f.pair("a", "remember")
			want := "reviewed\n"
			if failure == "save unchanged" {
				want = ""
			}
			t.Setenv("WRITE", want)
			r := f.queue("tidy")
			p := f.planBatch()
			f.executeBatch(p)
			draft := p.prepareNight(t.Context())
			if draft.Review.Verdict != "keep" {
				t.Fatal(draft)
			}
			p.night.draft, p.night.cancel = &draft, func() {}
			if failure == "bot.json" {
				path := filepath.Join(f.Home, failure)
				check(t, os.Chmod(path, 0))
				f.pulse()
				check(t, os.Chmod(path, 0600))
			} else if failure == "index" {
				git := filepath.Join(f.Root, "git")
				check(t, os.WriteFile(git, []byte(`#!/bin/sh
dir=${1#--git-dir=}
if [ "$3" = update-index ] && [ -d "$dir/../pending" ]; then
  chmod 0500 "$dir"
  trap 'chmod 0700 "$dir"' EXIT
  PATH=${PATH#*:} git "$@"
  exit
fi
PATH=${PATH#*:} exec git "$@"
`), 0700))
				p = f.planBatch()
				err := p.execute(t.Context())
				f.d.finish(p, err)
				check(t, os.Remove(git))
				if err == nil || !strings.Contains(f.d.homes[f.ID].view.Error, "update-index") || f.file("bots/demo/MEMORY.md") != "" {
					t.Fatal(err, f.load(r))
				}
			} else {
				p = f.planBatch()
				if failure == "save unchanged" {
					for _, step := range p.steps[:2] {
						check(t, step(t.Context()))
					}
					p.steps = p.steps[2:]
				}
				dir := filepath.Join(f.Root, "state/runs")
				check(t, os.Chmod(dir, 0500))
				err := p.execute(t.Context())
				check(t, os.Chmod(dir, 0700))
				if !errors.Is(err, os.ErrPermission) {
					t.Fatal(err)
				}
				f.d.finish(p, err)
			}
			if f.d.active("darwin") || f.load(r).Status != "running" {
				t.Fatal(f.load(r), f.d.night)
			}
			f.pulse()
			got := f.load(r)
			if got.Status != "done" || got.Tidy.Review != draft.Review || got.Tidy.Through.Pair.Key == "" ||
				f.file("bots/demo/MEMORY.md") != want || f.file("calls") != "codex writer\ncodex reviewer\n" || len(f.inbox()) != 1 {
				t.Fatal(got.Status, got.Reason, got.Tidy.Review, len(f.inbox()))
			}
		})
	}
}

func TestNightRetry(t *testing.T) {
	for _, tc := range []struct{ command, edit, status, want string }{
		{"checkout-index --force", "new\nkeep\nold\n", "applied", "new\nkeep\nreviewed\n"},
		{"checkout-index --all", "keep\nowner\n", "conflict", "keep\nowner\n"},
		{"update-index --add", "keep\nold\n", "failed", "keep\nold\n"},
	} {
		t.Run(tc.status, func(t *testing.T) {
			f := setup(t, "codex")
			f.ready()
			f.pair("a", "remember")
			f.nightAgents()
			path := filepath.Join(f.Home, "MEMORY.md")
			check(t, os.WriteFile(path, []byte("keep\nold\n"), 0600))
			t.Setenv("WRITE", "keep\nreviewed\n")
			r := f.queue("tidy")
			p := f.planBatch()
			f.executeBatch(p)
			draft := p.prepareNight(t.Context())
			p.night.draft = &draft
			git := filepath.Join(f.Root, "git")
			check(t, os.WriteFile(git, []byte(`#!/bin/sh
if [ "$1" = "--git-dir=`+f.State+`/files.git" ] && [ "$3 $4" = "`+tc.command+`" ]; then
  echo "disk full" >&2
  exit 128
fi
PATH=${PATH#*:} exec git "$@"
`), 0700))
			p = f.planBatch()
			err := p.execute(t.Context())
			f.d.finish(p, err)
			if err == nil || !strings.Contains(err.Error(), "disk full") || f.load(r).Status != "running" || f.d.active("darwin") {
				t.Fatal(err, f.load(r))
			}
			check(t, os.WriteFile(path, []byte(tc.edit), 0600))
			f.now = f.now.Add(time.Minute)
			if tc.status == "failed" {
				owner := f.queue("")
				other := f.secondHome()
				second := botrun.Request{Bot: other.ID, UUID: bot.UUID(), Profile: other.Agent, Job: "tidy", Now: f.now}.Queue().Run
				_, err = botrun.Create(t.Context(), other, second)
				check(t, err)
				for range 5 {
					for _, row := range f.d.plan(f.d.read()) {
						err := row.execute(t.Context())

						f.d.finish(row, err)
						if err == nil && row.err == nil {
							for _, turn := range row.launch {
								f.launch(turn)
							}
						}
						if row.night != nil && row.night == f.d.night {
							d := row.prepareNight(t.Context())
							row.night.draft = &d
						}
					}
					f.now = f.now.Add(time.Minute)
				}
				if len(f.sent) != 1 || f.load(owner).Status == "queued" || f.load(second).Reason != "nothing_new" || f.load(r).Status != "running" {
					t.Fatal(f.load(owner).Status, f.load(second).Status, f.load(r).Status)
				}
				f.now = draft.StartedAt.Add(12 * time.Hour)
			}
			check(t, os.Remove(git))
			f.pulse()
			got := f.load(r)
			if got.Tidy.Status != tc.status || f.file("bots/demo/MEMORY.md") != tc.want || f.file("calls") != "codex writer\ncodex reviewer\n" {
				t.Fatal(got.Tidy, f.file("bots/demo/MEMORY.md"))
			}
			if tc.status == "failed" {
				for _, card := range f.inbox() {
					if card.ID == r.ID && card.Kind == "error" && strings.Contains(card.Body, "disk full") && got.Tidy.Through == (tidyup.Through{}) {
						return
					}
				}
				t.Fatal(f.inbox(), got.Tidy)
			}
		})
	}
}

func TestNightStartChat(t *testing.T) {
	f := nightly(t)
	f.d.update(herdr.Update{Terminals: f.h.terms})
	f.step(-1)
	f.step(-1)
	chat := f.queue("")
	f.pulse()
	if got := f.load(chat); got.Terminal != "" || got.Status != "running" || f.d.night == nil {
		t.Fatal(got, f.d.night)
	}
}

func TestNightKey(t *testing.T) {
	q := botrun.Request{Bot: "b", Job: "tidy", Slot: time.Now().UTC(), Now: time.Now()}
	r := q.Queue().Run
	q.Slot = q.Slot.Local()
	q.Now = q.Now.Add(time.Hour)
	if q.Queue().ID != r.ID || !strings.HasPrefix(r.ID, "r_") {
		t.Fatal(r)
	}
	q.Bot = "other"
	if q.Queue().ID == r.ID {
		t.Fatal(r)
	}
}

func TestNightQueue(t *testing.T) {
	f := nightly(t)
	f.secondHome()
	d := f.d
	d.update(herdr.Update{Terminals: f.h.terms})
	defer d.keepAwake(false)
	step := func() *batch {
		var started *batch
		for _, p := range d.plan(d.read()) {
			check(t, p.execute(t.Context()))
			d.finish(p, nil)
			if p.night != nil && p.night == d.night {
				started = p
			}
		}
		d.keepAwake(d.active("darwin"))
		return started
	}
	step()
	first := step()
	if first == nil || d.awake == nil || d.active("linux") {
		t.Fatal(first, d.awake)
	}
	awake := d.awake
	f.now = f.now.Add(time.Second)
	manual := f.queue("tidy")
	step()
	if d.night != first.night || d.awake != awake || f.load(manual).Status != "queued" {
		t.Fatal(d.night, f.load(manual))
	}
	for _, r := range f.runs() {
		if r.ID != first.night.run.ID && r.Status != "queued" {
			t.Fatal(r)
		}
	}
	draft := first.prepareNight(t.Context())
	first.night.draft = &draft
	step()
	second := step()
	if second == nil || second.night.run.ID != manual.ID {
		t.Fatal("manual request not next", f.runs())
	}
	draft = second.prepareNight(t.Context())
	second.night.draft = &draft
	f.pulse()
	step()
	if d.awake != nil || len(f.runs()) != 3 || len(f.inbox()) != 0 {
		t.Fatal(d.awake, f.runs())
	}
	for _, r := range f.runs() {
		if r.Status != "skipped" || r.Reason != "nothing_new" {
			t.Fatal(r)
		}
	}
}

func (f *fixture) nightAgents() {
	shell := filepath.Join(f.Root, "agents")
	check(f.T, os.WriteFile(shell, []byte(`#!/bin/sh
set -eu
if [ "$#" = 2 ]; then exec /bin/sh -c "$2"; fi
app=$3
pass=writer
for arg; do
  case "$arg" in --output-schema|--json-schema) pass=reviewer;; esac
  if [ "${prev:-}" = -o ]; then out=$arg; fi
  prev=$arg
done
if [ "$app" = nova-cli ] && [ "$5" = review ]; then pass=reviewer; fi
echo "$app $pass" >> "$HOME/calls"
test -f .agents/skills/herdr-memory/SKILL.md && test -f .claude/skills/herdr-items/SKILL.md || exit 9
cat input.txt > "$HOME/$pass.input"
if [ "$pass" = "${FAIL:-}" ]; then exit 3; fi
if [ "$pass" = "${HOLD:-}" ]; then sleep 60 & echo $! > "$HOME/child"; wait; fi
if [ "$pass" = writer ]; then
  if [ -n "${WRITE:-}" ]; then printf '%s' "$WRITE" > MEMORY.md; fi
  reply='"ok"'
else
  if [ -n "${LIVE:-}" ]; then printf 'Y\nX\n' > "$LIVE/MEMORY.md"; fi
  reply='{"verdict":"keep","summary":"checked","soul":"proposal"}'
fi
if [ "$app" = nova-cli ]; then
  test "$#" = 5 && test "$4" = --batch && test -z "${CLAUDE_CODE_DISABLE_AUTO_MEMORY:-}" || exit 7
  case "$5" in write|review) echo "NOVA $reply";; *) exit 8;; esac
elif [ "$app" = claude ]; then
  echo "{\"type\":\"result\",\"result\":\"ok\",\"structured_output\":$reply}"
else
  printf '%s' "$reply" > "$out"
fi
`), 0700))
	f.Setenv("SHELL", shell)
}

func (f *fixture) file(path string) string {
	f.Helper()
	data, err := os.ReadFile(filepath.Join(f.Root, path))
	check(f.T, err)
	return string(data)
}

func TestNightErrorOnly(t *testing.T) {
	f := nightly(t)
	f.nightAgents()
	r := f.queue("")
	r.Status, r.Reason, r.EndedAt = "error", "ERR_IO", f.now
	check(t, botrun.Save(t.Context(), f.Bot, r))
	f.pulse()
	s := f.state().Tidy
	if s.Status != "unchanged" || s.Through.Run.Key != r.ID || !strings.Contains(f.file("writer.input"), "ERR_IO") || f.file("calls") != "codex writer\ncodex reviewer\n" {
		t.Fatal(s)
	}
}

func (f *fixture) record(e botjournal.Event) {
	f.Helper()
	f.now = f.now.Add(time.Second)
	e.At, e.Agent = f.now, f.Agent.Agent
	file, err := os.OpenFile(filepath.Join(f.State, "journal", e.At.UTC().Format(time.DateOnly)+".jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	check(f.T, err)
	check(f.T, json.NewEncoder(file).Encode(e))
	check(f.T, file.Close())
}

func (f *fixture) pair(key, text string) {
	f.now = f.now.Add(-2 * time.Second)
	f.record(botjournal.Event{Terminal: "t9", Session: "s", Turn: key, Event: "prompt", Origin: "owner", Text: &text})
	f.record(botjournal.Event{Terminal: "t9", Session: "s", Turn: key, Event: "answer", Text: new("confirmed")})
	p := batch{Config: f.Config, Bot: f.Bot}
	check(f.T, p.recoverJournal(f.Context()))
}

func TestNightFailure(t *testing.T) {
	for _, pass := range []string{"writer", "reviewer"} {
		t.Run(pass, func(t *testing.T) {
			f := nightly(t)
			f.nightAgents()
			f.pair("a", "test")
			f.Setenv("WRITE", "draft")
			f.Setenv("FAIL", pass)
			f.pulse()
			f.restart()
			f.pulse()
			s := f.state().Tidy
			if s.Status != "failed" || !strings.HasPrefix(s.Reason, pass+":") || !s.LastSlot.Equal(f.now) || s.Through != (tidyup.Through{}) {
				t.Fatal(s)
			}
			if len(f.runs()) != 1 || len(f.inbox()) != 1 || f.inbox()[0].Kind != "error" || f.file("bots/demo/MEMORY.md") != "" {
				t.Fatal(f.runs(), f.inbox())
			}
		})
	}
}

func TestNightRecovery(t *testing.T) {
	for _, tc := range []struct {
		at           string
		phase, steps int
		committed    bool
	}{
		{"before slot", 0, 0, true},
		{"queued", 0, 1, true},
		{"lastSlot", 0, -1, true},
		{"before start", 1, 1, true},
		{"running", 1, -1, false},
		{"reviewed", 2, 0, false},
		{"before commit", 2, 1, false},
		{"after commit", 2, 2, true},
		{"final record", 2, 3, true},
		{"card", 2, 4, true},
		{"through", 2, -1, true},
	} {
		t.Run(tc.at, func(t *testing.T) {
			f := nightly(t)
			f.nightAgents()
			f.pair("a", "hello")
			f.Setenv("WRITE", "new\n")
			f.d.update(herdr.Update{Terminals: f.h.terms})
			for phase := 0; phase < tc.phase; phase++ {
				f.step(-1)
			}
			if tc.phase == 2 {
				p := f.d.read()[0]
				p.night = f.d.night
				draft := p.prepareNight(t.Context())
				if draft.Status != "" {
					t.Fatal(draft)
				}
				p.night.draft = &draft
			}
			f.step(tc.steps)
			if tc.phase == 2 {
				r := f.runs()[0]
				if (tc.steps == 1 || tc.steps == 2) && (r.Tidy.Cut.Pair.Key == "" || r.Tidy.Review.Summary != "checked" || r.Status != "running") {
					t.Fatal(r)
				}
				if (tc.steps >= 3 || tc.steps < 0) != (r.Status == "done") || (tc.steps >= 4 || tc.steps < 0) != (len(f.inbox()) == 1) || (tc.steps < 0) != (f.state().Tidy.Run != "") {
					t.Fatal(r, f.state().Tidy)
				}
			}
			for range 2 {
				f.restart()
				f.pulse()
			}
			runs, cards, s := f.runs(), f.inbox(), f.state().Tidy
			if len(runs) != 1 || len(cards) != 1 || s.Result != *runs[0].Tidy || cards[0].Tidy != s.Result || cards[0].ID != s.Run || !s.LastSlot.Equal(f.now) {
				t.Fatal(runs, cards, s)
			}
			history, err := bothist.List(t.Context(), f.Paths, 0)
			check(t, err)
			if tc.committed {
				if s.Status != "applied" || runs[0].Status != "done" || cards[0].Kind != "tidy" || s.Through.Pair.Key == "" || len(history) != 2 || history[0].ID != s.History || history[0].Run != s.Run || history[0].Number != runs[0].Number {
					t.Fatal(s, history)
				}
			} else if s.Status != "failed" || runs[0].Status != "error" || cards[0].Kind != "error" || s.Through != (tidyup.Through{}) || len(history) != 1 {
				t.Fatal(s, history)
			}
			calls, _ := os.ReadFile(filepath.Join(f.Root, "calls"))
			if tc.at == "running" && len(calls) != 0 || tc.at != "running" && string(calls) != "codex writer\ncodex reviewer\n" {
				t.Fatal(string(calls))
			}
		})
	}
}

func TestNightHomeSizes(t *testing.T) {
	for _, stage := range []string{"normal", "restart", "read error", "unchanged"} {
		t.Run(stage, func(t *testing.T) {
			f := nightly(t)
			f.nightAgents()
			f.pair("a", "summarize")
			path := filepath.Join(f.Home, "MEMORY.md")
			old := strings.Repeat("z", 99) + "\nY\n"
			check(t, os.WriteFile(path, []byte(old+"X\n"), 0600))
			f.Setenv("LIVE", f.Home)
			if stage != "unchanged" {
				f.Setenv("WRITE", old)
			}
			if stage == "restart" || stage == "read error" {
				f.d.update(herdr.Update{Terminals: f.h.terms})
				f.step(-1)
				f.step(-1)
				p := f.d.read()[0]
				p.night = f.d.night
				draft := p.prepareNight(t.Context())
				p.night.draft = &draft
				if stage == "read error" {
					path := os.Getenv("PATH")
					git := filepath.Join(t.TempDir(), "git")
					script := `#!/bin/sh
case " $* " in *' ls-tree '*) exit 22;; esac
PATH=${PATH#*:} exec git "$@"
`
					check(t, os.WriteFile(git, []byte(script), 0700))
					t.Setenv("PATH", filepath.Dir(git)+":"+path)
					batch := f.d.plan(f.d.read())[0]
					err := batch.execute(t.Context())
					f.d.finish(batch, err)
					t.Setenv("PATH", path)
					if err == nil || f.runs()[0].Status != "running" || len(f.inbox()) != 0 {
						t.Fatal(err, f.runs(), f.inbox())
					}
				} else {
					f.step(2)
				}
				if f.file("bots/demo/MEMORY.md") != "Y\n" {
					t.Fatal("transfer did not finish")
				}
				check(t, os.WriteFile(path, []byte("later edits\n"), 0600))
				_, err := bothist.Record(t.Context(), f.Paths, bothist.Source{Author: "owner"})
				check(t, err)
				if stage == "restart" {
					f.restart()
				}
			}
			f.pulse()
			s, cards, runs := f.state().Tidy, f.inbox(), f.runs()
			status, after := "applied", tidyup.Size{Chars: 2, Lines: 1}
			if stage == "unchanged" {
				status, after = "unchanged", tidyup.Size{Chars: 4, Lines: 2}
			}
			if s.Status != status || s.Before != (tidyup.Size{Chars: 4, Lines: 2}) || s.After != after || s.Warning != (stage != "unchanged") ||
				len(cards) != 1 || cards[0].Tidy != s.Result || len(runs) != 1 || *runs[0].Tidy != s.Result {
				t.Fatal(s, cards, runs)
			}
		})
	}
}

func TestNightLimits(t *testing.T) {
	f := nightly(t)
	f.nightAgents()
	_, err := f.Set(bot.Change{ReviewAgent: new("claude")})
	check(t, err)
	f.pair("a", "input")
	reset := f.now.Add(time.Hour)
	var apps []string
	clear(f.d.limits)
	f.d.fetch = func(ctx context.Context, app string) limits.Report {
		apps = append(apps, app)
		if app == "codex" {
			return limits.Report{Code: limits.CodeNetwork}
		}
		return limits.Report{Windows: []limits.Window{{Group: limits.GroupWeekly, UsedPercent: 90, ResetsAt: &reset}}}
	}
	f.pulse()
	s := f.state().Tidy
	r := f.runs()[0]
	if strings.Join(apps, ",") != "codex,claude" || s.Status != "skipped" || s.Reason != "limit" || s.LimitNote != reset.Format(time.RFC3339Nano) || s.LimitNote != r.LimitNote || s.Through.Pair.Key != "" || len(f.inbox()) != 0 {
		t.Fatal(apps, s, r)
	}
	saved := newServer(f.Config).limits
	if saved["codex"].Note != limits.CodeNetwork || !saved["claude"].Reset.Equal(reset) {
		t.Fatal(saved)
	}
	f.now = reset
	f.restart()
	f.pulse()
	if len(f.runs()) != 1 {
		t.Fatal(f.runs())
	}
	manual := f.queue("tidy")
	f.pulse()
	if got := f.load(manual); got.Status != "done" || got.Tidy.Status != "unchanged" || got.Tidy.Through.Pair.Key == "" || f.file("calls") != "codex writer\nclaude reviewer\n" {
		t.Fatal(got)
	}
}

func TestNightConflict(t *testing.T) {
	f := nightly(t)
	f.nightAgents()
	f.pair("a", "input")
	check(t, os.WriteFile(filepath.Join(f.Home, "MEMORY.md"), []byte("X\nX\n"), 0600))
	f.Setenv("WRITE", "A\nX\n")
	f.Setenv("LIVE", f.Home)
	f.pulse()
	f.restart()
	f.pulse()
	s, r, cards := f.state().Tidy, f.runs()[0], f.inbox()
	if s.Status != "conflict" || s.Through.Pair.Key != "" || r.Status != "error" || len(cards) != 1 || cards[0].Kind != "error" || cards[0].Body != s.Reason || !strings.Contains(s.Reason, "MEMORY.md") || f.file("bots/demo/MEMORY.md") != "Y\nX\n" {
		t.Fatal(s, r, cards)
	}
}

func TestTwoNights(t *testing.T) {
	f := nightly(t)
	f.nightAgents()
	f.pair("a", "start "+strings.Repeat("ж", 40100))
	f.record(botjournal.Event{Terminal: "t9", Session: "s", Turn: "b", Event: "prompt", Origin: "owner", Text: new("late request")})
	check(t, os.WriteFile(filepath.Join(f.Home, "MEMORY.md"), []byte("123456789\n"), 0600))
	f.Setenv("WRITE", "ёж\n")
	f.pulse()
	a := f.state().Tidy
	input := f.file("writer.input")
	if len([]rune(input)) != 40000 || a.Through.Pair.Part != 1 || a.Through.Pair.Offset == 0 || a.Status != "applied" || !a.Warning || a.Before.Chars != 10 || a.After.Chars != 3 || a.After.Lines != 1 || a.Review.Soul != "proposal" {
		t.Fatal(a)
	}
	var view struct{ Bots []botView }
	check(t, json.Unmarshal(f.published(), &view))
	b := view.Bots[0]
	if b.Memory.Chars != 3 || b.Tidy.Status != a.Status || !b.Tidy.NextAt.Equal(a.NextAt) || b.Tidy.NextAt.Hour() != 3 || len(f.inbox()) != 1 || f.inbox()[0].Tidy != a.Result {
		t.Fatal(b, a)
	}
	f.record(botjournal.Event{Terminal: "t9", Session: "s", Turn: "b", Event: "answer", Text: new("late answer")})
	f.now = a.NextAt
	f.restart()
	f.pulse()
	next := f.state().Tidy
	tail := f.file("writer.input")
	for _, want := range []string{"Part 2, request: start", "owner: ж", "bot: confirmed", "owner: late request", "bot: late answer"} {
		if !strings.Contains(tail, want) {
			t.Fatal(want, tail)
		}
	}
	if next.Status != "unchanged" || next.Through.Pair.Key == a.Through.Pair.Key || next.Through.Pair.Offset != 0 || next.Through.Pair.Part != 0 || !next.LastSlot.Equal(a.NextAt) || len(f.inbox()) != 2 || next.History != "" {
		t.Fatal(next)
	}
	f.now = next.NextAt
	f.restart()
	f.pulse()
	if last := f.state().Tidy; last.Through != next.Through || last.Reason != "nothing_new" || len(f.inbox()) != 2 {
		t.Fatal(last)
	}
}
