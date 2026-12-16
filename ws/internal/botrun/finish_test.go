package botrun

import (
	"strings"
	"testing"
	"time"

	"herdr-tools/ws/internal/hcx"
)

func sent(q Request) (Run, Fact) {
	q.Conversation = "A"
	g := gate(q)
	r := q.Queue().Run.Admit(g).Run.Intent(g).Run
	return r, Fact{Address: r.Address(), Session: "s", Turn: "p", Kind: "accepted", At: now.Add(time.Second)}
}

func TestWorkerOutcome(t *testing.T) {
	r := job("work").Queue().Run
	r.Item, r.Status, r.Worker, r.SendingAt = 1, "running", "t3q", now
	o := Observation{Now: now.Add(48 * time.Hour), Recovered: true, Terminal: hcx.Terminal{Address: r.Worker, State: "live", Argv: []string{"/opt/bin/codex"}}}
	o.Terminal.Labels = map[string]string{"herdr.bot.worker": r.Bot, "herdr.bot.run": r.ID, "herdr.bot.item": "1"}
	expect(t, r.Observe(o), "running", "")
	o.Terminal.State = "finished"
	expect(t, r.Observe(o), "error", "exited", SaveRecord, PostCard, PostItem)
	o.Terminal.State, o.Terminal.Labels["herdr.bot.run"] = "live", "another"
	expect(t, r.Observe(o), "error", "exited", SaveRecord, PostCard, PostItem)
	o.Terminal.Labels["herdr.bot.run"], o.Terminal.Argv = r.ID, []string{"/bin/zsh", "-l"}
	expect(t, r.Observe(o), "error", "exited", SaveRecord, PostCard, PostItem)
	o.SendError, o.ReportedAt = "send failed", now.Add(time.Hour)
	r = r.Observe(o).Run
	if !r.EndedAt.Equal(o.ReportedAt) {
		t.Fatal(r)
	}
	expect(t, r.Replay(time.Time{}), "done", "")
	report := Run{ID: r.ID, CreatedAt: now, Source: "worker", Worker: r.Worker, Item: 1}
	line, _, _ := strings.Cut(report.Message(), "\n")
	if h, ok := ParseHeader(line); !ok || h.Source != "worker" || h.Name != "t3q item #1" {
		t.Fatal(line)
	}
	notice := job("worker-stop").Queue().Run
	notice.Item, notice.WorkID = 1, r.ID
	line, _, _ = strings.Cut(notice.Message(), "\n")
	if h, ok := ParseHeader(line); !ok || h.Source != "job" || h.Name != "worker-stop" || !notice.ItemChat() {
		t.Fatal(line)
	}
}

func TestReceipt(t *testing.T) {
	for i, q := range []Request{event(), once(), trial(once())} {
		r, f := sent(q)
		wrong := f
		wrong.Session = "another"
		expect(t, r.AdvanceAttempt(wrong), "running", "")
		actions := []Action{WriteAccepted, SaveRecord}
		if i == 1 {
			actions = append(actions, RemoveOnce)
		}
		d := r.AdvanceAttempt(f)
		expect(t, d, "running", "", actions...)
		if d.Session != "s" || d.Turn != "p" || !d.StartedAt.Equal(f.At) {
			t.Fatal(d)
		}
		expect(t, d.Run.AdvanceAttempt(f), "running", "")
	}
}

func TestFinish(t *testing.T) {
	for _, tc := range []struct {
		kind, text, status, reason string
		post                       bool
	}{
		{"completed", "answer", "done", "", true},
		{"completed", "NO_REPLY", "done", "", false},
		{"completed", "NO_REPLY\n", "done", "", true},
		{"completed", "", "error", "empty_answer", true},
		{"failed", "", "error", "failed", true},
		{"interrupted", "", "canceled", "interrupted", false},
	} {
		r, f := sent(event())
		r = r.AdvanceAttempt(f).Run
		f.Kind, f.Text = tc.kind, tc.text
		if tc.kind == "failed" {
			f.Reason = tc.reason
		}
		f.Files = []string{"1/report"}
		f.At = f.At.Add(time.Minute)
		wrong := f
		wrong.Turn = "another"
		expect(t, r.AdvanceAttempt(wrong), "running", "")
		actions := []Action{WriteFinal, SaveRecord}
		if tc.post {
			actions = append(actions, PostCard)
		}
		d := r.AdvanceAttempt(f)
		expect(t, d, tc.status, tc.reason, actions...)
		if !d.EndedAt.Equal(f.At) || d.Result.Text != tc.text || (tc.status == "done" && tc.text != "NO_REPLY") != (len(d.Result.Files) == 1) {
			t.Fatal(d)
		}
		if tc.text == "answer" {
			r.ResultsTo = "none"
			expect(t, r.AdvanceAttempt(f), "done", "", WriteFinal, SaveRecord)
		}
		f.Kind, f.Text = "completed", "late"
		after := d.Run.AdvanceAttempt(f)
		expect(t, after, tc.status, tc.reason)
		if after.Result.Text != d.Result.Text {
			t.Fatal(after)
		}
	}
}

func TestCleanup(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*hcx.Terminal, *Run, *time.Time)
		remove bool
	}{
		{"idle", nil, true},
		{"done", func(x *hcx.Terminal, r *Run, last *time.Time) { x.Status.State = "done" }, true},
		{"finished", func(x *hcx.Terminal, r *Run, last *time.Time) { x.State = "finished"; x.Status = nil }, true},
		{"working", func(x *hcx.Terminal, r *Run, last *time.Time) { x.Status.State = "working" }, false},
		{"later", func(x *hcx.Terminal, r *Run, last *time.Time) { *last = now.Add(time.Second) }, false},
		{"pending", func(x *hcx.Terminal, r *Run, last *time.Time) { r.EndedAt = time.Time{} }, false},
		{"foreign", func(x *hcx.Terminal, r *Run, last *time.Time) { x.Labels["herdr.bot.run"] = "other" }, false},
		{"program", func(x *hcx.Terminal, r *Run, last *time.Time) { x.Argv = []string{"claude"} }, false},
		{"app", func(x *hcx.Terminal, r *Run, last *time.Time) { x.Status.App = "claude-code" }, false},
		{"chat", func(x *hcx.Terminal, r *Run, last *time.Time) { delete(x.Labels, "herdr.bot.worker") }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := job("work").Queue().Run
			r.Terminal, r.Worker, r.Item = "t1", "t1", 1
			o := gate(job("work"))
			o.Terminal.Labels = map[string]string{"herdr.bot.worker": r.Bot, "herdr.bot.item": "1", "herdr.bot.run": r.ID}
			o.Terminal.Argv = []string{"codex"}
			r.Status, r.EndedAt = "done", now
			last := now
			if tc.change != nil {
				tc.change(&o.Terminal, &r, &last)
			}
			if r.CanRemove(o.Terminal, now.Add(24*time.Hour), last) != tc.remove {
				t.Error(r)
			}
		})
	}
}
