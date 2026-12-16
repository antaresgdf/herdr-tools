package botrun

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestLimitSources(t *testing.T) {
	pr := once()
	pr.Rule.Trigger.On, pr.Rule.Trigger.PR = nil, "acme/api#1"
	for _, name := range []string{"start", "tidy", "work", "worker-stop", "notify", "retry"} {
		if job(name).Queue().CanContinue() {
			t.Fatal(name)
		}
	}
	if (Run{Source: "worker"}).CanContinue() {
		t.Fatal("worker report")
	}
	for _, q := range []Request{scheduled(), event(), pr, trial(once()), {Via: "panel"}, {Via: "telegram"},
		{Via: "terminal"}, {Via: "telegram", Action: "answer", Item: 1}, {Via: "panel", Action: "comment", Item: 1}} {
		q.Profile, q.Now = codex, now
		r, h := sent(q)
		h.At = now
		r = r.AdvanceAttempt(h).Run
		h.Kind, h.ResetAt = "limit", now.Add(time.Hour)
		d := r.AdvanceAttempt(h)
		expect(t, d, "waiting_limit", "", WriteFinal, SaveRecord)
		if d.ID != r.ID || d.Agent != r.Agent || d.Source != r.Source || d.Via != r.Via || d.ResultsTo != r.ResultsTo ||
			!d.StartedAt.Equal(now) || !d.EndedAt.IsZero() || !d.WaitUntil().Equal(h.ResetAt) || d.WaitItem {
			t.Fatal(d)
		}
		g, next := gate(q), h.ResetAt.Add(48*time.Hour)
		g.Now, g.Limits["codex"] = h.ResetAt, Limit{Until: next, Reset: next}
		d = d.Run.Admit(g)
		expect(t, d, "waiting_limit", "", SaveRecord)
		if !d.ResumeAt.Equal(next) || !d.Interruption.ResetAt.Equal(h.ResetAt) {
			t.Fatal(d)
		}
		g.Now = h.ResetAt.Add(24*time.Hour + 1)
		expect(t, d.Run.Admit(g), "skipped", "missed", SaveRecord)
		if r.Source == "schedule" {
			q.Now, q.Runs = h.ResetAt, []Run{d.Run}
			expect(t, q.Queue(), "queued", "limit", CreateRecord, MarkInput)
		}
	}
}

func TestReadmit(t *testing.T) {
	saved, send := []Action{SaveRecord}, []Action{SaveRecord, OpenProcess}
	for _, tc := range []struct {
		name           string
		q              Request
		change         func(*Gate)
		status, reason string
		actions        []Action
	}{
		{"paused", once(), func(g *Gate) { g.Paused = true }, "skipped", "paused", saved},
		{"owner", job(""), func(g *Gate) { g.Paused, g.Profile, g.Active = true, claude, 3 }, "running", "", send},
		{"closed", Request{Item: 1, Action: "answer", Profile: codex}, func(g *Gate) { g.ItemClosed = true }, "skipped", "item_closed", saved},
		{"removed", event(), func(g *Gate) { g.Rule = nil }, "skipped", "removed", saved},
		{"default profile", scheduled(), func(g *Gate) { g.Profile = claude }, "running", "", send},
		{"rule profile", scheduled(), func(g *Gate) { g.Rule.Agent = &claude }, "running", "", send},
		{"link", event(), func(g *Gate) { g.Rule.Item++ }, "running", "", send},
		{"accepted once", once(), func(g *Gate) { g.Rule = nil }, "running", "", send},
		{"probe", trial(once()), func(g *Gate) { g.Rule.Enabled = false }, "skipped", "stale", saved},
		{"message", job(""), func(g *Gate) { g.NewMessage = true }, "skipped", "superseded", saved},
		{"newer", scheduled(), func(g *Gate) { g.NewerSchedule = true }, "skipped", "superseded", saved},
		{"event", event(), func(g *Gate) { g.NewerSchedule = true }, "running", "", send},
		{"24h", scheduled(), func(g *Gate) { g.Now = now.Add(24 * time.Hour) }, "running", "", send},
		{"late", job(""), func(g *Gate) { g.Now = now.Add(24*time.Hour + 1) }, "skipped", "missed", saved},
		{"fetch", job(""), func(g *Gate) { g.Limits = map[string]Limit{} }, "queued", "", []Action{FetchLimits}},
		{"busy", scheduled(), func(g *Gate) { g.Active = 3 }, "queued", "", nil},
		{"other session", job(""), func(g *Gate) { g.Session = "other" }, "skipped", "superseded", saved},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.q.Conversation = "A"
			r, g := tc.q.Queue().Run, gate(tc.q)
			r.Segment = g.Segment
			r.Status, r.ResumeAt, r.StartedAt = "waiting_limit", now, now.Add(-time.Second)
			r.Interruption = Interruption{Session: "s", Turn: "old", At: now.Add(-1), ResetAt: now}
			r.Precheck = Precheck{Command: "check", Code: new(0), Output: "saved"}
			g.Limits, g.History, g.LastSlot = nil, []Run{r}, now.Add(time.Hour)
			queued := r.Admit(g)
			expect(t, queued, "queued", "", SaveRecord)
			tc.change(&g)
			d := queued.Run.Admit(g)
			expect(t, d, tc.status, tc.reason, tc.actions...)
			if d.Count != 0 {
				t.Fatal("grouped a run with accepted input")
			}
			if tc.status == "skipped" {
				expect(t, r.Admit(g), tc.status, tc.reason, tc.actions...)
			}
		})
	}
}

func TestContinuation(t *testing.T) {
	restart := func(d Decision, actions ...Action) Run {
		t.Helper()
		data, err := json.Marshal(d.Run)
		check(t, err)
		var r Run
		check(t, json.Unmarshal(data, &r))
		expect(t, r.Replay(now), d.Status, d.Reason, actions...)
		return r
	}
	r, h := sent(once())
	r.Item, r.Precheck.Output = 1, "saved"
	r = restart(r.AdvanceAttempt(h), RemoveOnce)
	g := gate(once())
	g.Rule, g.Limits = nil, nil
	failure := []Action{PostCard, PostItem}
	for n := 0; n <= 5; n++ {
		h.Kind, h.At, h.ResetAt = "limit", h.At.Add(time.Second), h.At.Add(time.Hour)
		h.ItemWorking = true
		unknown := h
		unknown.ResetAt = time.Time{}
		d := r.AdvanceAttempt(unknown)
		if d.Status != "error" || !strings.Contains(d.Reason, "reset") {
			t.Fatal(d)
		}
		d = r.AdvanceAttempt(h)
		if n == 5 {
			expect(t, d, "error", "Usage limit reached after five continuations.", append([]Action{WriteFinal, SaveRecord}, failure...)...)
			expect(t, restart(d, failure...).Admit(g), d.Status, d.Reason)
			break
		}
		expect(t, d, "waiting_limit", "", WriteFinal, SaveRecord, SyncWait)
		r = restart(d, SyncWait)
		if r.Due(h.ResetAt.Add(-1)) || r.Interruption.Turn != h.Turn || !r.Interruption.At.Equal(h.At) ||
			r.Interruption.Session != h.Session {
			t.Fatal(r)
		}
		g.Now = h.ResetAt
		r = restart(r.Admit(g), SyncWait)
		d = r.Admit(g)
		expect(t, d, "running", "", SaveRecord, OpenProcess)
		r = restart(d)
		d = r.Intent(g)
		expect(t, d, "running", "", WriteIntent, SaveRecord, Send)
		r = restart(d)
		if r.Turn != "" || r.Message() != "[herdr-bots job: continue · "+g.Now.Format(time.RFC3339Nano)+" · run "+r.ID+"]\nYour usage limit has reset. Check what was completed before the interruption. Resume the original task." {
			t.Fatal(r)
		}
		old := h
		old.Kind, old.At, old.Address = "accepted", g.Now, r.Address()
		expect(t, r.AdvanceAttempt(old), "running", "")
		old.Kind = "lost"
		d = r.AdvanceAttempt(old)
		expect(t, d, "error", "delivery_unknown", append([]Action{WriteFinal, SaveRecord}, failure...)...)
		expect(t, restart(d, failure...).Admit(g), "error", "delivery_unknown")
		h = Fact{Address: r.Address(), At: g.Now, Session: "s", Turn: fmt.Sprint(n), Kind: "accepted"}
		r = restart(r.AdvanceAttempt(h))
		expect(t, r.AdvanceAttempt(h), "running", "")
		if r.Precheck.Output != "saved" {
			t.Fatal(r)
		}
		if r.Turn != h.Turn || r.Continuations != n+1 || !r.StartedAt.Equal(now.Add(time.Second)) {
			t.Fatal(r)
		}
		final := h
		final.Kind, final.Text, final.Files = "completed", "new", []string{"1/report"}
		old.Kind, old.Text = "completed", "old"
		expect(t, r.AdvanceAttempt(old), "running", "")
		d = r.AdvanceAttempt(final)
		expect(t, d, "done", "", WriteFinal, SaveRecord, PostCard, PostItem)
		if got := restart(d, PostCard, PostItem); got.Result.Text != "new" || got.Result.Files[0] != "1/report" {
			t.Fatal(got)
		}
	}
}
