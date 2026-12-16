package botrun

import (
	"testing"
	"time"

	"herdr-tools/ws/internal/hcx"
	"herdr-tools/ws/internal/limits"
)

func gate(q Request) Gate {
	return Gate{Trusted: true, Segment: "seg", Now: now, Profile: q.Profile, Rule: q.Rule, Ready: true, Session: "s",
		Limits:   map[string]Limit{"codex": {Until: now.Add(time.Minute)}},
		Terminal: hcx.Terminal{Address: "t1", State: "live", Status: &hcx.Status{App: "codex", State: "idle"}}}
}

func TestAdmit(t *testing.T) {
	off := func(g *Gate) { g.Rule.Enabled = false }
	paused := func(g *Gate) { g.Paused = true }
	unready := func(g *Gate) { g.Ready = false }

	limited := func(g *Gate) { g.Limits["codex"] = Limit{Until: now.Add(time.Minute), Reset: now.Add(time.Hour)} }
	saved := []Action{SaveRecord}
	send := []Action{SaveRecord, OpenProcess}

	owner := job("")
	owner.Text, owner.Via = "help", "panel"
	disabled := trial(event())
	disabled.Rule.Enabled = false

	for _, tc := range []struct {
		name           string
		q              Request
		change         func(*Gate)
		status, reason string
		actions        []Action
	}{
		{"E1.02/removed", event(), func(g *Gate) { g.Rule = nil }, "skipped", "removed", saved},
		{"E1.02/off", event(), off, "skipped", "stale", saved},
		{"E1.02/probe_off", disabled, off, "running", "", send},
		{"E1.02/probe_disabled", trial(event()), off, "skipped", "stale", saved},
		{"E1.02/since", once(), func(g *Gate) { g.Rule.Since = now }, "skipped", "stale", saved},
		{"E1.02/trigger", scheduled(), func(g *Gate) { g.Rule.Trigger.Schedule = "daily@13:00" }, "skipped", "stale", saved},
		{"E1.02/mode", event(), func(g *Gate) { g.Rule.RunsIn = "chat" }, "skipped", "stale", saved},
		{"E1.02/profile", event(), func(g *Gate) { g.Profile = claude }, "running", "", send},
		{"E1.02/explicit_profile", event(), func(g *Gate) { g.Rule.Agent = &claude }, "running", "", send},
		{"E1.03/paused", scheduled(), paused, "skipped", "paused", saved},
		{"E1.03/probe_paused", trial(once()), paused, "skipped", "paused", saved},
		{"E1.03/once_paused", once(), paused, "queued", "", nil},
		{"E1.03/unready", scheduled(), unready, "skipped", "not_ready", saved},
		{"E1.03/once_unready", once(), unready, "queued", "", nil},
		{"E1.03/probe_other_agent", trial(event()), func(g *Gate) { unready(g); g.OtherAgent = true }, "running", "", send},
		{"E1.03/owner", owner, func(g *Gate) { paused(g); unready(g); limited(g); g.Active = 3 }, "running", "", send},
		{"E1.03/start", job("start"), func(g *Gate) { paused(g); unready(g); limited(g); g.BotBusy = true }, "running", "", send},
		{"E1.03/direct_input_first", job("start"), func(g *Gate) { g.Introduced = true }, "skipped", "introduced", saved},
		{"E1.07/busy_bot", event(), func(g *Gate) { g.BotBusy = true }, "queued", "", nil},
		{"E1.07/three", event(), func(g *Gate) { g.Active = 3 }, "queued", "", nil},
		{"E1.07/two", event(), func(g *Gate) { g.Active = 2 }, "running", "", send},
		{"E1.07/busy_address", owner, func(g *Gate) { g.Busy = true }, "queued", "", nil},
		{"E1.08/no_provider", event(), func(g *Gate) { g.Limits = nil }, "running", "", send},
		{"E1.08/fetch", event(), func(g *Gate) { g.Limits = map[string]Limit{} }, "queued", "", []Action{FetchLimits}},
		{"E1.08/limit", scheduled(), limited, "deferred_limit", "", saved},
		{"E1.08/once", once(), limited, "deferred_limit", "", saved},
		{"E1.08/event", event(), limited, "deferred_limit", "", saved},
		{"E1.08/probe", trial(once()), limited, "skipped", "limit", saved},
		{"no_terminal", owner, func(g *Gate) { g.Terminal = hcx.Terminal{}; g.Session = "" }, "running", "", send},
		{"no_trust", job("start"), func(g *Gate) { g.Trusted = false }, "queued", "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, g := tc.q.Queue().Run, gate(tc.q)
			tc.change(&g)
			d := r.Admit(g)
			expect(t, d, tc.status, tc.reason, tc.actions...)
			if d.Status == "running" {
				expect(t, d.Run.Admit(g), "running", "")
			}
			if d.Status == "running" && (d.Terminal != "" || d.Session != g.Session || !d.SendingAt.IsZero() || d.Phase != "preparing") {
				t.Error(d)
			}
			if d.Reason == "limit" && d.LimitNote != now.Add(time.Hour).Format(time.RFC3339Nano) {
				t.Error(d)
			}
		})
	}
}

func TestE1_04_Precheck(t *testing.T) {
	for _, tc := range []struct {
		name, output   string
		code           *int
		timeout        bool
		age            time.Duration
		status, reason string
		actions        []Action
	}{
		{"pending", "", nil, false, 0, "queued", "", []Action{CheckCommand}},
		{"empty", "\n", new(0), false, 0, "skipped", "precheck", []Action{SaveRecord}},
		{"ok", "value", new(0), false, 0, "running", "", []Action{SaveRecord, OpenProcess}},
		{"error", "ouch", new(2), false, 24 * time.Hour, "skipped", "precheck_error", []Action{SaveRecord, PostCard}},
		{"timeout", "partial", new(-1), true, 48 * time.Hour, "skipped", "precheck_error", []Action{SaveRecord, PostCard}},
		{"again", "ouch", new(3), false, 24*time.Hour - 1, "skipped", "precheck_error", []Action{SaveRecord}},
	} {
		t.Run("E1.04/"+tc.name, func(t *testing.T) {
			q := trial(scheduled())
			q.Rule.Precheck = "check"
			r, g := q.Queue().Run, gate(q)
			r.Precheck.Code, r.Precheck.Output, r.Precheck.TimedOut = tc.code, tc.output, tc.timeout
			g.LastAlert = now.Add(-tc.age)
			d := r.Admit(g)
			expect(t, d, tc.status, tc.reason, tc.actions...)
			if d.Precheck.Command != "check" || d.Precheck.Output != tc.output || d.Precheck.Code != tc.code || d.Precheck.TimedOut != tc.timeout || !d.Slot.IsZero() {
				t.Error(d)
			}
		})
	}
}

func TestMissedWhileOpening(t *testing.T) {
	q := scheduled()
	r, g := q.Queue().Run, gate(q)
	r = r.Admit(g).Run
	g.LastSlot = now.Add(time.Hour)
	expect(t, r.Intent(g), "skipped", "missed", WriteFinal, SaveRecord)

}

func TestRate(t *testing.T) {
	for _, tc := range []struct {
		name         string
		q            Request
		n            int
		age          time.Duration
		status, note string
		actions      []Action
	}{
		{"E1.06/minute", event(), 1, time.Minute - 1, "queued", "", nil},
		{"E1.06/60s", event(), 1, time.Minute, "running", "", []Action{SaveRecord, OpenProcess}},
		{"E1.06/hour", once(), 20, time.Hour - 1, "queued", "", nil},
		{"E1.06/freed", event(), 20, time.Hour, "running", "", []Action{SaveRecord, OpenProcess}},
		{"E1.06/slot_minute", scheduled(), 1, time.Second, "skipped", "60s", []Action{SaveRecord}},
		{"E1.06/slot_hour", scheduled(), 20, 50 * time.Minute, "skipped", "20/h", []Action{SaveRecord}},
		{"E1.06/probe", trial(scheduled()), 20, 19 * time.Minute, "running", "", []Action{SaveRecord, OpenProcess}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, g := tc.q.Queue().Run, gate(tc.q)
			for i := range tc.n {
				past := event().Queue().Run
				past.StartedAt = now.Add(time.Duration(i)*time.Minute - tc.age)
				g.History = append(g.History, past)
			}
			probe := trial(tc.q).Queue().Run
			probe.StartedAt = now
			g.History = append(g.History, Run{Bot: r.Bot, Automation: r.Automation, Source: "schedule", Status: "skipped", Reason: "precheck", Count: 250, EndedAt: now})
			g.History = append(g.History, probe, probe, Run{Bot: "other", Automation: r.Automation, StartedAt: now}, Run{Bot: r.Bot, Automation: "other", StartedAt: now})
			d := r.Admit(g)
			reason := ""
			if tc.note != "" {
				reason = "rate"
			}
			expect(t, d, tc.status, reason, tc.actions...)
			if d.LimitNote != tc.note {
				t.Error(d)
			}
		})
	}
}

func TestLimits(t *testing.T) {
	window := func(group string, pct float64, reset *time.Time) limits.Window {
		return limits.Window{Group: group, UsedPercent: pct, ResetsAt: reset}
	}
	early, late := now.Add(time.Minute), now.Add(2*time.Hour)
	s, w := window(limits.GroupSession, 90, &early), window(limits.GroupWeekly, 90, &late)
	scoped := w
	scoped.Scope = "model"
	for _, tc := range []struct {
		name    string
		windows []limits.Window
		code    string
		ttl     time.Duration
		reset   time.Time
		note    string
	}{
		{"E1.08/both", []limits.Window{w, s}, "", time.Minute, late, ""},
		{"E1.08/session", []limits.Window{s}, "", time.Minute, early, ""},
		{"E1.08/weekly", []limits.Window{w}, "", 5 * time.Minute, late, ""},
		{"E1.08/under", []limits.Window{window("session", 89.99, &early)}, "", time.Minute, time.Time{}, ""},
		{"E1.08/ignored", []limits.Window{scoped, window("extra", 100, &late)}, "", 5 * time.Minute, time.Time{}, ""},
		{"E1.08/missing", []limits.Window{window("session", 99, nil)}, "", 5 * time.Minute, time.Time{}, "unknown reset"},
		{"E1.08/past", []limits.Window{window("weekly", 91, &now)}, "", 5 * time.Minute, time.Time{}, "unknown reset"},
		{"E1.08/unsupported", nil, limits.CodeUnsupported, time.Minute, time.Time{}, "unsupported"},
		{"E1.08/network", nil, limits.CodeNetwork, time.Minute, time.Time{}, "network"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := Limit{}.Update(now, limits.Report{Windows: tc.windows, Code: tc.code})
			if !l.Until.Equal(now.Add(tc.ttl)) || !l.Reset.Equal(tc.reset) || l.Note != tc.note {
				t.Fatal(l)
			}
			q := event()
			g := gate(q)
			g.Limits["codex"] = l
			d := q.Queue().Run.Admit(g)
			if l.Reset.IsZero() && (d.LimitNote != tc.note || d.Status != "running") {
				t.Fatal(d)
			}
			g.Now = l.Until
			expect(t, q.Queue().Run.Admit(g), "queued", "", FetchLimits)
		})
	}
	var l Limit
	for _, mins := range []int{1, 2, 4, 8, 16, 32, 60, 60} {
		l = l.Update(now, limits.Report{Code: limits.CodeNetwork})
		if l.Until.Sub(now) != time.Duration(mins)*time.Minute {
			t.Fatal(l)
		}
	}
	l = l.Update(now, limits.Report{Code: limits.CodeRateLimited, RetryAfter: 7200})
	if !l.Until.Equal(late) {
		t.Fatal(l)
	}
	l = l.Update(late, limits.Report{Windows: []limits.Window{s}})
	if !l.Reset.IsZero() || l.Update(late, limits.Report{Code: limits.CodeNetwork}).Until.Sub(late) != time.Minute {
		t.Fatal(l)
	}
}
