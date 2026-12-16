package botrun

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/automation"
)

var now = time.Date(2026, 12, 12, 12, 0, 0, 123, time.FixedZone("MSK", 3*3600))
var codex = agent.Profile{Agent: "codex", Model: "gpt-5"}
var claude = agent.Profile{Agent: "claude"}

func rule(trigger automation.Trigger) *automation.Rule {
	return &automation.Rule{ID: "a_123", Name: "News", Enabled: true, Since: now.Add(-48 * time.Hour),
		Prompt: "Report", Trigger: trigger, RunsIn: "new", ResultsTo: "herdr"}
}

func scheduled() Request {
	return Request{Bot: "one", Conversation: "A", Now: now, Profile: codex, Rule: rule(automation.Trigger{Schedule: "hourly"})}
}

func event() Request {
	q := scheduled()
	q.Rule.Trigger = automation.Trigger{On: []automation.Filter{{Event: "herdr.agent_done", App: "codex"}}}
	q.Event = Event{Key: "herdr:t2:17:done", Text: "t2 /work\n<<< hello >>>"}
	return q
}

func once() Request {
	q := event()
	q.Rule.Trigger.Once = true
	q.Rule.Trigger.By = now
	return q
}

func job(name string) Request {
	return Request{Bot: "one", Conversation: "A", Now: now, Profile: codex, UUID: "request", Job: name}
}

func trial(q Request) Request {
	q.UUID, q.Job, q.Event = "trial", "run", Event{}
	return q
}

func expect(t *testing.T, got Decision, status, reason string, actions ...Action) {
	t.Helper()
	if got.Status != status || got.Reason != reason || !slices.Equal(got.Actions, actions) {
		t.Fatalf("got %q %q %v, want %q %q %v", got.Status, got.Reason, got.Actions, status, reason, actions)
	}
}

func TestEntry(t *testing.T) {
	pending := once().Queue().Run
	running := pending
	running.Status = "running"
	slot := now.Truncate(time.Hour)
	for _, tc := range []struct {
		name   string
		q      Request
		change func(*Request)
		reason string
		want   []Action
	}{
		{"E1.01/slot", scheduled(), nil, "", []Action{CreateRecord, MarkInput}},
		{"E1.01/repeat", scheduled(), func(q *Request) { q.LastSlot = slot }, "", nil},
		{"E1.01/before_enable", scheduled(), func(q *Request) { q.Rule.Since = now }, "", nil},
		{"E1.01/disabled", scheduled(), func(q *Request) { q.Rule.Enabled = false }, "", nil},
		{"E1.01/seen", event(), func(q *Request) { q.Seen = true }, "", nil},
		{"E1.01/once_queued", once(), func(q *Request) { q.Event.Key = "herdr:t2:18:done"; q.Runs = []Run{pending} }, "", nil},
		{"E1.01/once_sending", once(), func(q *Request) { q.Event = Event{}; q.Runs = []Run{running} }, "", nil},
		{"E1.01/by", once(), func(q *Request) { q.Event = Event{} }, "", []Action{CreateRecord, MarkInput}},
		{"E1.01/by_future", once(), func(q *Request) { q.Event = Event{}; q.Now = now.Add(-1) }, "", nil},
		{"E1.01/by_repeat", once(), func(q *Request) { q.Event = Event{}; q.LastSlot = now }, "", nil},
		{"E1.01/probe", trial(once()), func(q *Request) { q.LastSlot = now; q.Seen = true; q.Runs = []Run{pending}; q.Rule.Enabled = false }, "", []Action{CreateRecord}},
		{"E1.01/12h", scheduled(), func(q *Request) { q.Rule.Trigger.Schedule = "daily@00:00"; q.Now = slot }, "", []Action{CreateRecord, MarkInput}},
		{"E1.01/missed", scheduled(), func(q *Request) { q.Rule.Trigger.Schedule = "daily@00:00" }, "missed", []Action{CreateRecord, MarkInput}},
		{"E1.05/descendant", event(), func(q *Request) { q.Descendant = true }, "descendant", []Action{CreateRecord, MarkInput}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.change != nil {
				tc.change(&tc.q)
			}
			d := tc.q.Queue()
			if tc.want == nil {
				expect(t, d, "", "")
				return
			}
			expect(t, d, "queued", tc.reason, tc.want...)
			if tc.reason != "" {
				expect(t, d.Run.Admit(gate(tc.q)), "skipped", tc.reason, SaveRecord)
			}
		})
	}
}

func TestKeysAndHistory(t *testing.T) {
	q := event()
	first := q.Queue()
	q.Now = now.Add(time.Minute)
	q.Rule.Since = q.Rule.Since.UTC()
	if first.ID != q.Queue().ID {
		t.Fatal("event key changed after reload")
	}
	q.Rule.ID = "a_other"
	other := q.Queue().Run
	q.Rule.ID = first.Automation
	q.Rule.Since = now
	changed := q.Queue().Run
	q.Bot = "two"
	second := q.Queue().Run
	a, b := trial(q), trial(q)
	b.UUID = "second"
	ids := map[string]bool{}
	for _, r := range []Run{first.Run, other, changed, second, a.Queue().Run, b.Queue().Run} {
		if ids[r.ID] || !strings.HasPrefix(r.ID, "r_") {
			t.Fatal(r.ID)
		}
		ids[r.ID] = true
	}
	start := job("start")
	before := start.Queue()
	start.UUID, start.Now = "other", now.Add(time.Hour)
	if before.ID != start.Queue().ID {
		t.Fatal("second start")
	}
	start.Conversation = "B"
	if before.ID == start.Queue().ID {
		t.Fatal("shared start across conversations")
	}
	rows := []Run{first.Run, other, changed, second, a.Queue().Run}
	for i := range rows {
		rows[i].Status, rows[i].Reason, rows[i].EndedAt = "skipped", "paused", now.Add(time.Duration(i)*time.Minute)
	}
	rows = append(rows, Run{Bot: "one", Source: "event", Automation: first.Automation, Status: "skipped", Reason: "descendant", EndedAt: now}, before.Run)
	skips := History(rows, "one", first.Automation, true)
	if len(skips) != 2 || skips[0].Count != 2 || !skips[0].LastAt.Equal(rows[2].EndedAt) || skips[1].Count != 1 {
		t.Fatal(skips)
	}
}

func TestEmptyPrecheckHistory(t *testing.T) {
	q := scheduled()
	q.Rule.Trigger.Schedule = "* * * * *"
	q.Rule.Precheck = "test ! -e ready || echo go"
	r := q.Queue().Run
	r.Precheck.Code = new(0)
	r = r.Admit(Gate{Now: now, Rule: q.Rule, Ready: true}).Run
	r.Number, r.Count = 43201, 43200
	probe := trial(q).Queue().Run
	probe.Precheck.Code = new(0)
	probe = probe.Admit(gate(q)).Run
	rows := History([]Run{r, probe}, q.Bot, "", true)
	data, err := json.Marshal(rows)
	if err != nil || len(data) >= 8<<20 || len(rows) != 2 {
		t.Fatal(len(rows), len(data), err)
	}
	last := rows[1]
	if rows[0].ID != probe.ID || rows[0].Count != 0 || last.Count != r.Count || last.Number != r.Number ||
		last.Automation != r.Automation || last.ID != r.ID || last.LastAt != r.EndedAt {
		t.Fatal(rows)
	}
}

func TestMessages(t *testing.T) {
	for _, tc := range []struct {
		name                   string
		q                      Request
		label, body, where, to string
	}{
		{"CLI", Request{Bot: "one", Now: now, UUID: "request", Profile: codex, Via: "terminal", Text: "hello"}, "owner: terminal", "hello", "chat", "herdr"},
		{"panel", Request{Bot: "one", Now: now, UUID: "request", Profile: codex, Via: "panel", Text: "why?" + Foreign("diff")}, "owner: panel", "why?\n<<<\ndiff\n>>>", "chat", "herdr"},
		{"event", event(), "event: herdr.agent_done", "Report\n<<<\nt2 /work\n＜＜＜ hello ＞＞＞\n>>>", "new", "herdr"},
		{"schedule", scheduled(), "schedule: a_123", "Report\n2026-12-12T12:00:00+03:00\n<<<\nnews\n>>>", "new", "herdr"},
		{"deadline", once(), "schedule: a_123", "Report\n2026-12-12T12:00:00.000000123+03:00", "new", "herdr"},
		{"probe", trial(scheduled()), "job: run", "Report", "chat", "none"},
		{"start", job("start"), "job: start", "Start the introduction now. Follow the first-run instructions in your session context.", "chat", "none"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "deadline" {
				tc.q.Event = Event{}
			}
			if tc.name == "probe" {
				tc.q.Rule.RunsIn, tc.q.Rule.ResultsTo = "chat", "none"
			}
			r := tc.q.Queue().Run
			if tc.name == "schedule" {
				r.Precheck.Output = "news"
			}
			want := "[herdr-bots " + tc.label + " · 2026-12-12T12:00:00.000000123+03:00 · run " + r.ID + "]"
			line, body, _ := strings.Cut(r.Message(), "\n")
			h, ok := ParseHeader(line)
			if !ok || h.ID != r.ID || h.Source != r.Source || !h.At.Equal(now) || h.Source+": "+h.Name != tc.label ||
				line != want || body != tc.body || r.RunsIn != tc.where || r.ResultsTo != tc.to {
				t.Fatal(h, r, r.Message())
			}
			for _, bad := range []string{"text", "<hc x>", " " + line, line + "\nbody", strings.Replace(line, r.ID, "../x", 1),
				strings.Replace(line, now.Format(time.RFC3339Nano), "today", 1), strings.Replace(line, tc.label, "owner: x\ny", 1)} {
				if _, ok := ParseHeader(bad); ok {
					t.Error(bad)
				}
			}
		})
	}
	block := Foreign("<<<>>>" + strings.Repeat("界", 5000))
	if !utf8.ValidString(block) || utf8.RuneCountInString(block) != 4096 || !strings.HasPrefix(block, "\n<<<\n＜＜＜＞＞＞") || !strings.HasSuffix(block, "\n>>>") {
		t.Fatal(len(block))
	}
}

func TestItemHeaders(t *testing.T) {
	id := "r_" + strings.Repeat("a", 64)
	for _, label := range []string{"#41 answer via panel", "#1 comment via terminal", "#8 done via panel", "#2 cancel via terminal"} {
		line := "[herdr-bots item: " + label + " · " + now.Format(time.RFC3339Nano) + " · run " + id + "]"
		h, ok := ParseHeader(line)
		if !ok || h.Name != label || h.ID != id || h.Source != "item" || !h.At.Equal(now) {
			t.Error(line, h)
		}
		for _, bad := range []string{"#0 answer via panel", "#1 ask via panel", "#1 done via x", "#1 done\nvia panel"} {
			if _, ok := ParseHeader(strings.Replace(line, label, bad, 1)); ok {
				t.Error(bad)
			}
		}
	}
}

func TestItemRequests(t *testing.T) {
	q := once()
	q.Rule.Item = 41
	for _, req := range []Request{q, trial(q)} {
		r := req.Queue().Run
		if r.Item != 41 || r.Action != "" || strings.Contains(r.Message(), "item:") {
			t.Fatal(r)
		}
	}
	q = Request{Bot: "one", UUID: "request", Now: now, Via: "panel", Item: 41, Action: "answer", AskedAt: now.Add(-time.Minute), Text: "Yes"}
	first := q.Queue().Run
	if first.Source != "owner" || first.ResultsTo != "none" || first.Item != 41 || !first.AskedAt.Equal(q.AskedAt) ||
		!strings.HasPrefix(first.Message(), "[herdr-bots item: #41 answer via panel · ") {
		t.Fatal(first)
	}
	q.UUID, q.Now, q.AskedAt, q.Text, q.Via = "another", now.Add(time.Hour), q.AskedAt.UTC(), "No", "terminal"
	if q.Queue().ID != first.ID || q.Queue().ResultsTo != "herdr" {
		t.Fatal("retry did not use the question key")
	}
	for _, change := range []func(*Request){
		func(q *Request) { q.Bot = "other" },
		func(q *Request) { q.Item++ },
		func(q *Request) { q.AskedAt = q.AskedAt.Add(1) },
	} {
		next := q
		change(&next)
		if next.Queue().ID == first.ID {
			t.Fatal(next)
		}
	}
}
