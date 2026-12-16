package botrun

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"herdr-tools/ws/internal/automation"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botitem"
	"herdr-tools/ws/internal/hcx"
)

func window(id string) Request {
	return Request{Bot: id, Now: now, Via: "panel", Conversation: "A", MessageID: "1", Text: "текст", Profile: codex}
}

func chatGate() Gate {
	return Gate{Now: now, Ready: true, Trusted: true, Profile: codex, Segment: "seg", Session: "s"}
}

func TestChatEnqueue(t *testing.T) {
	root := t.TempDir()
	ctx := t.Context()
	b, err := bot.New(ctx, root, "demo", "Demo", "", codex, bot.TrustHome)
	check(t, err)
	q := window(b.ID)
	r := q.Queue().Run
	var wg sync.WaitGroup
	results := make(chan bool, 4)
	for i := range cap(results) {
		wg.Go(func() {
			request := q
			request.UUID = strconv.Itoa(i)
			id, created, err := Enqueue(ctx, b, request.Queue().Run)
			if err != nil || id != r.ID {
				t.Error("concurrent repeat", id, err)
			}
			results <- created
		})
	}
	wg.Wait()
	close(results)
	n := 0
	for created := range results {
		if created {
			n++
		}
	}
	if n != 1 {
		t.Fatal("creations", n)
	}
	for _, field := range []string{"text", "route", "missing"} {
		other := q
		switch field {
		case "text":
			other.Text += " "
		case "route":
			other.Via = "terminal"
		case "missing":
			other.Conversation = ""
		}
		if _, _, err := Enqueue(ctx, b, other.Queue().Run); !errors.As(err, new(bot.ArgumentError)) {
			t.Error(field, err)
		}
	}
	got, err := Load(root, r.ID)
	check(t, err)
	if got.Prompt != q.Text || got.ResultsTo != "none" || got.Conversation != "A" || got.MessageID != "1" {
		t.Fatal(got)
	}
	check(t, got.Remove(ctx, b))
	q.Text = "changed after cleanup"
	if id, created, err := Enqueue(ctx, b, q.Queue().Run); err != nil || !created || id != r.ID {
		t.Fatal("expired key", id, created, err)
	}
}

func TestConversationGate(t *testing.T) {
	q, g := window("one"), chatGate()
	r := q.Queue().Run
	g.Trusted = false
	expect(t, r.Admit(g), "queued", "")
	g.Trusted = true
	q.Now, q.MessageID = now.Add(time.Second), "2"
	second := q.Queue().Run
	g.History = []Run{r, second}
	expect(t, second.Admit(g), "queued", "")
	g.Limits = map[string]Limit{"codex": {Reset: now.Add(time.Hour), Until: now.Add(time.Minute)}}
	first := r.Admit(g)
	expect(t, first, "running", "", SaveRecord, OpenProcess)
	if first.Attempt != 1 || first.Terminal != "" || first.Phase != "preparing" {
		t.Fatal(first)
	}
	g.History = []Run{first.Run}
	expect(t, second.Admit(g), "queued", "")
	q.Conversation = "B"
	expect(t, q.Queue().Admit(g), "running", "", SaveRecord, OpenProcess)
	start := job("start")
	start.Conversation = "A"
	g.History = nil
	intro := start.Queue().Admit(g)
	expect(t, intro, "running", "", SaveRecord, OpenProcess)
	sent := intro.Intent(g)
	expect(t, sent, "running", "", WriteIntent, SaveRecord, Send)
	g.History = []Run{second}
	expect(t, intro.Intent(g), "skipped", "superseded", WriteFinal, SaveRecord)
	expect(t, sent.Intent(g), "running", "")
	q = trial(event())
	q.Conversation = "A"
	g.Rule = q.Rule
	g.History = []Run{intro.Run}
	a := q.Queue().Run
	if a.Conversation == "" || a.Conversation == "A" {
		t.Fatal("shared trial address")
	}
	expect(t, a.Admit(g), "skipped", "limit", SaveRecord)
	g.Limits = nil
	g.Active = 3
	expect(t, a.Admit(g), "queued", "")
	g.Active, g.BotBusy = 2, true
	expect(t, a.Admit(g), "queued", "")
	g.BotBusy = false
	expect(t, a.Admit(g), "running", "", SaveRecord, OpenProcess)
	g.Rule.RunsIn = "chat"
	if a.Rebuild(g.Rule, codex, bot.Telegram{}, false).RunsIn != "new" {
		t.Fatal("rewrote route")
	}
	expect(t, a.Admit(g), "skipped", "stale", SaveRecord)
}

func TestAttemptTransitions(t *testing.T) {
	g := chatGate()
	ready := window("one").Queue().Admit(g).Run
	intent := ready.Intent(g).Run
	f := Fact{Address: intent.Address(), At: now, Kind: "accepted", Session: "s", Turn: "t", ActualProfile: codex}
	accepted := intent.AdvanceAttempt(f)
	expect(t, accepted, "running", "", WriteAccepted, SaveRecord)
	if !accepted.StartedAt.Equal(now) || accepted.ActualProfile != codex {
		t.Fatal(accepted)
	}
	for _, r := range []Run{ready, intent, accepted.Run} {
		d := r.AdvanceAttempt(Fact{Address: r.Address(), Kind: "recover"})
		expect(t, d, "running", "", SaveRecord, CheckHistory)
		expect(t, d.Intent(g), "running", "")
		expect(t, d.Admit(g), "running", "")
		lost := d.AdvanceAttempt(Fact{Address: r.Address(), Kind: "lost", At: now})
		expect(t, lost, "error", "delivery_unknown", WriteFinal, SaveRecord, PostCard)
		expect(t, lost.Replay(now), "error", "delivery_unknown", PostCard)
	}
	f.Kind, f.Text, f.Files = "completed", "NO_REPLY", []string{"one"}
	for _, change := range []func(*Fact){func(v *Fact) { v.Attempt++ }, func(v *Fact) { v.Session = "s2" }, func(v *Fact) { v.Turn = "t2" }} {
		wrong := f
		change(&wrong)
		expect(t, accepted.AdvanceAttempt(wrong), "running", "")
	}
	done := accepted.AdvanceAttempt(f)
	expect(t, done, "done", "", WriteFinal, SaveRecord)
	if len(done.Result.Files) != 0 {
		t.Fatal("silent attachment")
	}
	expect(t, done.AdvanceAttempt(f), "done", "")
	f.Text += " "
	stop := Fact{Address: ready.Address(), Kind: "stop", At: now}
	expect(t, ready.AdvanceAttempt(stop), "canceled", "before_send", WriteStop, WriteFinal, SaveRecord)
	early := intent.AdvanceAttempt(stop)
	expect(t, early, "running", "", WriteStop, SaveRecord)
	expect(t, early.AdvanceAttempt(Fact{Address: ready.Address(), Kind: "accepted", At: now, Session: "s", Turn: "t"}), "running", "", WriteAccepted, SaveRecord, Interrupt)
	stopping := accepted.AdvanceAttempt(stop)
	expect(t, stopping, "running", "", WriteStop, SaveRecord, Interrupt)
	expect(t, stopping.AdvanceAttempt(stop), "running", "")
	if d := stopping.AdvanceAttempt(f); d.Status != "done" || d.Result.Text != f.Text || len(d.Result.Files) != 1 {
		t.Fatal("stop lost completed", d)
	}
	f.Kind = "interrupted"
	expect(t, accepted.AdvanceAttempt(f), "canceled", "interrupted", WriteFinal, SaveRecord)
	recovered := accepted.AdvanceAttempt(Fact{Address: ready.Address(), Kind: "recover"})
	expect(t, recovered.AdvanceAttempt(f), "canceled", "interrupted", WriteFinal, SaveRecord)
	d := stopping.AdvanceAttempt(f)
	expect(t, d, "canceled", "", WriteFinal, SaveRecord)
	if d.Result.Text != "" {
		t.Fatal("draft escaped")
	}
	f.Kind = "rejected"
	expect(t, intent.AdvanceAttempt(f), "error", "rejected", WriteFinal, SaveRecord, PostCard)
	intent.InputID = "input"
	f.Kind, f.Turn = "accepted", ""
	expect(t, intent.AdvanceAttempt(f), "running", "")
	f.InputID = "input"
	uuid := intent.AdvanceAttempt(f)
	expect(t, uuid, "running", "", WriteAccepted, SaveRecord)
	f.Kind, f.InputID = "completed", "other"
	expect(t, uuid.AdvanceAttempt(f), "running", "")
	f.InputID = "input"
	expect(t, uuid.AdvanceAttempt(f), "done", "", WriteFinal, SaveRecord)
}

func TestChatLimit(t *testing.T) {
	g := chatGate()
	r := window("one").Queue().Admit(g).Intent(g).Run
	for i := 0; i <= 5; i++ {
		f := Fact{Address: r.Address(), Kind: "accepted", Session: g.Session, Turn: strconv.Itoa(i), At: g.Now}
		r = r.AdvanceAttempt(f).Run
		if r.Continuations != i || !r.StartedAt.Equal(now) {
			t.Fatal(r)
		}
		f.Kind = "limit"
		if d := r.AdvanceAttempt(f); d.Status != "error" || !strings.Contains(d.Reason, "unknown") {
			t.Fatal(d)
		}
		f.ResetAt = g.Now.Add(time.Hour)
		d := r.AdvanceAttempt(f)
		if i == 5 {
			expect(t, d, "error", "Usage limit reached after five continuations.", WriteFinal, SaveRecord, PostCard)
			break
		}
		expect(t, d, "waiting_limit", "", WriteFinal, SaveRecord)
		expect(t, d.Admit(g), "waiting_limit", "")
		g.Now = f.ResetAt
		wrong := g
		wrong.Segment = "other"
		expect(t, d.Admit(wrong), "skipped", "superseded", SaveRecord)
		queued := d.Admit(g)
		expect(t, queued, "queued", "", SaveRecord)
		next := queued.Admit(g)
		expect(t, next, "running", "", SaveRecord, OpenProcess)
		r = next.Intent(g).Run
		if r.Attempt != i+2 || r.ID != d.ID || r.Segment != d.Segment || strings.Contains(r.Message(), "текст") || !strings.Contains(r.Message(), "continue") {
			t.Fatal(r)
		}
		f.Kind, f.Address = "accepted", r.Address()
		expect(t, r.AdvanceAttempt(f), "running", "")
	}
}

func TestAttemptGuard(t *testing.T) {
	root, ctx := t.TempDir(), t.Context()
	b, err := bot.New(ctx, root, "demo", "Demo", "", codex, bot.TrustHome)
	check(t, err)
	r := window(b.ID).Queue().Run
	_, err = Create(ctx, b, r)
	check(t, err)
	g := chatGate()
	r = r.Admit(g).Intent(g).Run
	env := map[string]string{"HERDR_BOT_ID": b.ID, "HERDR_RUN_ID": r.ID, "HERDR_CONVERSATION_ID": "A", "HERDR_ATTEMPT": "1"}
	addr, err := ToolAddress(func(s string) string { return env[s] })
	check(t, err)
	if addr != r.Address() {
		t.Fatal(addr)
	}
	delete(env, "HERDR_ATTEMPT")
	if _, err := ToolAddress(func(s string) string { return env[s] }); err == nil {
		t.Fatal("partial address")
	}
	tool := b
	tool.Guard = addr
	setup := bot.Change{Setup: new("done")}
	check(t, Save(ctx, b, r))
	if _, err := tool.Set(setup); err == nil {
		t.Fatal("intent granted access")
	}
	r = r.AdvanceAttempt(Fact{Address: addr, Kind: "accepted", Session: "s", Turn: "t", At: now}).Run
	check(t, Save(ctx, b, r))
	for _, a := range []Address{{"other", "A", r.ID, 1}, {b.ID, "B", r.ID, 1}, {b.ID, "A", "absent", 1}, {b.ID, "A", r.ID, 2}} {
		tool.Guard = a
		if _, err := tool.Set(setup); err == nil {
			t.Fatal("wrong attempt", a)
		}
	}
	tool.Guard = addr
	_, err = tool.Set(setup)
	check(t, err)
	add := func(i *botitem.Item) error {
		return i.Apply(botitem.Change{Event: botitem.Event{By: "bot", Kind: "add"}, Title: "A", DoneMeans: "B", Chat: botitem.Chat{Conversation: addr.Conversation}})
	}
	item, err := botitem.Update(ctx, tool, 0, add)
	check(t, err)
	ch := automation.Change{Name: new("test"), Prompt: new("run"), Trigger: new("hourly")}
	_, err = automation.Add(ctx, tool, ch)
	check(t, err)
	work := Request{Bot: b.ID, Job: "work", Item: item.N, Now: now, Profile: codex, UUID: "work"}.Queue().Run
	_, created, err := Enqueue(ctx, tool, work)
	if err != nil || !created {
		t.Fatal(created, err)
	}
	w, err := Load(root, work.ID)
	check(t, err)
	if w.WorkerNotice(now).Conversation != "A" {
		t.Fatal("worker stop lost address")
	}
	file := filepath.Join(root, "one")
	check(t, os.WriteFile(file, []byte("hi"), 0600))
	check(t, r.Attach(ctx, b, []string{file}))
	first := r
	r.Attempt, r.Turn = 2, "t2"
	check(t, Save(ctx, b, r))
	if err := first.Attach(ctx, b, []string{file}); err == nil {
		t.Fatal("late attachment")
	}
	if _, err := botitem.Update(ctx, tool, 0, add); err == nil {
		t.Fatal("late item")
	}
	if _, err := automation.Add(ctx, tool, ch); err == nil {
		t.Fatal("late automation")
	}
	if _, _, err := Enqueue(ctx, tool, work); err == nil {
		t.Fatal("late work")
	}
	check(t, r.Attach(ctx, b, []string{file}))
	files, err := r.AttemptFiles(root)
	check(t, err)
	if !slices.Equal(files, []string{"attempt-2/1/one"}) {
		t.Fatal(files)
	}
	tool.Guard = r.Address()
	lock, err := b.Lock(ctx)
	check(t, err)
	done := make(chan error, 1)
	go func() { _, err := tool.Set(setup); done <- err }()
	final := r.AdvanceAttempt(Fact{Address: r.Address(), Session: "s", Turn: "t2", At: now, Kind: "completed", Text: "ok", Files: files}).Run
	check(t, final.SaveLocked(root, b, nil))
	lock.Close()
	if err := <-done; err == nil {
		t.Fatal("command crossed final")
	}
	saved, err := Load(root, r.ID)
	check(t, err)
	if !slices.Equal(saved.Result.Files, files) {
		t.Fatal(saved.Result)
	}
	if _, err := tool.Set(setup); err == nil {
		t.Fatal("completed attempt")
	}
}

func TestItemConversation(t *testing.T) {
	root, ctx := t.TempDir(), t.Context()
	b := home(t, root, "demo")
	work := Request{Bot: b.ID, Now: now, UUID: "work", Job: "work", Profile: codex, Item: 1}.Queue().Run
	work.Worker, work.SendingAt, work.Status = "t1", now, "running"
	_, err := Create(ctx, b, work)
	check(t, err)
	item, err := botitem.Update(ctx, b, 0, func(i *botitem.Item) error {
		i.Chat.Conversation = "other"
		i.Links = []botitem.Link{work.WorkerLink()}
		return OwnerAction(root, b, i, botitem.Change{Via: "panel", Event: botitem.Event{By: "owner", Kind: "comment", Text: "ok"}}, nil)
	})
	check(t, err)
	term := hcx.Terminal{Address: "t1", State: "live", Labels: map[string]string{"herdr.bot.worker": b.ID, "herdr.bot.run": work.ID, "herdr.bot.item": "1"}}
	id, err := SubmitReport(ctx, b, term, item.N, "ready", nil)
	check(t, err)
	for _, key := range []string{id, item.Events[0].Run} {
		r, err := Load(root, key)
		check(t, err)
		if r.Conversation != "other" || r.MessageID != key {
			t.Fatal("item route", r)
		}
	}
}
