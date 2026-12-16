package daemon

import (
	"testing"
	"time"

	"herdr-tools/ws/internal/automation"
	"herdr-tools/ws/internal/botitem"
	"herdr-tools/ws/internal/botrun"
)

func TestM2bRecovery(t *testing.T) {
	for _, source := range []string{"answer", "pr"} {
		for _, tc := range []struct {
			at           string
			phase, steps int
		}{
			{"created", 0, 1},
			{"input cursor", 0, -1},
			{"intent", 1, 0}, {"receipt", 2, 0}, {"once removed", 2, 1},
			{"result", 3, 0}, {"inbox", 3, 1}, {"comment", 3, 2},
		} {
			if source != "pr" && (tc.at == "input cursor" || tc.at == "once removed") {
				continue
			}
			t.Run(source+"/"+tc.at, func(t *testing.T) {
				f := setup(t, "codex")
				f.ready()
				i := f.item("")
				var r botrun.Run
				switch source {
				case "answer":
					q, err := botitem.Update(t.Context(), f.Bot, i.N, func(i *botitem.Item) error {
						return i.Apply(botitem.Change{Event: botitem.Event{By: "bot", Kind: "set"}, Status: "needs-you",
							Ask: botitem.Ask{Question: "Proceed?", Options: []string{"Yes"}}})
					})
					check(t, err)
					r = f.request(q, "answer", "terminal")
				case "pr":
					f.gh(prBody(statusOK))
					a := f.watch(i.N, time.Time{})
					_, err := botitem.Update(t.Context(), f.Bot, i.N, func(i *botitem.Item) error {
						return i.Apply(botitem.Change{Event: botitem.Event{By: "bot", Kind: "set"}, Status: "waiting",
							Waiting: botitem.Waiting{Wake: a.ID, Note: "CI"}})
					})
					check(t, err)
					f.d.pollPR(t.Context(), f.d.read()[0], prRef)()
					if tc.phase == 0 {
						f.step(tc.steps)
					} else {
						f.step(-1)
					}
					r = f.runs()[1]
				}
				if tc.phase > 0 {
					f.pulse()
					turn := f.d.homes[f.ID].slot(r.Conversation).turn
					if tc.phase == 2 && tc.steps == 0 {
						_, err := turn.transition(t.Context(), botrun.Fact{Kind: "accepted", Session: turn.run.Session, Turn: "p"})
						check(t, err)
					} else if tc.phase >= 2 {
						f.accept(r)
					}
					if tc.phase == 3 {
						result, err := turn.transition(t.Context(), botrun.Fact{Kind: "completed", Session: turn.run.Session, Turn: turn.run.Turn, Text: "Ready"})
						check(t, err)
						if tc.steps >= 1 {
							check(t, botrun.Deliver(t.Context(), f.Bot, result.Run, f.d.warn))
						}
						if tc.steps >= 2 {
							check(t, turn.effects(t.Context(), result))
						}
					}
				}
				f.restart()
				f.pulse()
				if tc.phase == 0 {
					f.respond(r, "Ready")
				}
				f.restart()
				f.pulse()
				f.cursor()
				r = f.load(r)
				want := "done"
				comments := 1
				if tc.phase == 1 || tc.phase == 2 {
					want = "error"
					if r.Reason != "delivery_unknown" {
						t.Fatal(r)
					}
				}
				if r.Status != want || len(f.runs()) != 2 || len(f.sent) != 1 || len(f.inbox()) != 1 {
					t.Fatal(r, f.sent, f.inbox())
				}
				i, err := botitem.Show(f.Root, f.ID, i.N)
				check(t, err)
				for _, e := range i.Events {
					if e.Kind == "comment" && e.Run == r.ID {
						comments--
					}
				}
				if comments != 0 {
					t.Fatal(i.Events)
				}
				if source == "pr" && tc.phase != 1 {
					rules, err := automation.List(f.Bot)
					check(t, err)
					if len(rules) > 0 || i.Status != "working" {
						t.Fatal(rules, i)
					}
				}
			})
		}
	}
}
