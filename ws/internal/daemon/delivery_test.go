package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"herdr-tools/ws/internal/automation"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botitem"
	"herdr-tools/ws/internal/botrun"
	"herdr-tools/ws/internal/hcx"
	"herdr-tools/ws/internal/source/herdr"
)

const testToken = "123:fake-http-secret"

type telegramRequest struct {
	Chat  int64 `json:"chat_id"`
	Text  string
	File  string
	Reply struct {
		ID int64 `json:"message_id"`
	} `json:"reply_parameters"`
	Markup struct {
		Rows [][]struct {
			Text string
			Data string `json:"callback_data"`
		} `json:"inline_keyboard"`
	} `json:"reply_markup"`
}

func (f *fixture) channel(binding string) {
	f.Telegram = bot.Telegram{Binding: binding, Owner: 12, Chat: 19}
	configureTelegram(f.T, f.Bot, f.Telegram)
}

func mockDelivery(t *testing.T, handle func(context.Context, telegramRequest) (int, int)) {
	old, transport := readToken, http.DefaultTransport
	t.Cleanup(func() { readToken, http.DefaultTransport = old, transport })
	readToken = func(context.Context, string) (string, error) { return testToken, nil }
	http.DefaultTransport = telegramHTTP(func(r *http.Request) (*http.Response, error) {
		var req telegramRequest
		switch r.URL.Path {
		case "/bot" + testToken + "/getUpdates":
			<-r.Context().Done()
			return nil, r.Context().Err()
		case "/bot" + testToken + "/sendMessage":
			if json.NewDecoder(r.Body).Decode(&req) != nil || req.Text == "" {
				t.Error("invalid message")
			}
		case "/bot" + testToken + "/sendDocument":
			file, header, err := r.FormFile("document")
			if err != nil {
				t.Error(err)
				return nil, err
			}
			file.Close()
			req.File = header.Filename
			fmt.Sscan(r.FormValue("chat_id"), &req.Chat)
			if reply := r.FormValue("reply_parameters"); reply != "" {
				json.Unmarshal([]byte(reply), &req.Reply)
			}
		default:
			t.Error("unexpected Telegram request")
		}
		code, value := handle(r.Context(), req)
		if code == 0 {
			return nil, io.ErrUnexpectedEOF
		}
		body := fmt.Sprintf(`{"ok":true,"result":{"message_id":%d}}`, value)
		if code != 200 {
			body = fmt.Sprintf(`{"error_code":%d,"description":%q,"parameters":{"retry_after":%d}}`, code, testToken, value)
		}
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
}

func (f *fixture) outgoing() func() func() {
	f.Helper()
	f.pulse()
	p := f.d.plan(f.d.read())[0]
	send := p.startDelivery(f.Context())
	check(f.T, p.execute(f.Context()))
	f.d.finish(p, nil)
	return send
}

func (f *fixture) sendPart() {
	f.Helper()
	send := f.outgoing()
	if send == nil {
		f.Fatal("missing delivery")
	}
	send()()
	f.pulse()
}

func (f *fixture) telegramTurn() botrun.Run {
	f.ready()
	a := f.rule("telegram")
	a.ResultsTo = "telegram"
	f.rules(a)
	f.event(1)
	f.pulse()
	r := f.runs()[1]
	f.accept(r)
	f.pulse()
	return f.load(r)
}

const firstPart = "<b>A &amp; B</b>\n\n"

var longAnswer = "**A & B**\n\n" + strings.Repeat("я", 4090)

func TestDeliveryRestarts(t *testing.T) {
	for _, tc := range []struct {
		name  string
		saved int
		lost  bool
	}{
		{"before HTTP", 0, false},
		{"first ack", 1, false},
		{"second ack", 2, false},
		{"document ack", 3, false},
		{"lost second ack", 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t, "codex")
			f.channel("one")
			r := f.telegramTurn()
			check(t, r.Attach(t.Context(), f.Bot, []string{filepath.Join(f.Home, "SOUL.md")}))
			f.respond(r, longAnswer)
			f.pulse()
			var calls []int
			mockDelivery(t, func(_ context.Context, req telegramRequest) (int, int) {
				d := f.load(r).Delivery
				if d.Binding != "one" || d.Chat != 19 || d.Question != "Check" || len(d.Parts) != 3 ||
					d.Parts[0].Text != firstPart || d.Parts[2].File != "attempt-1/1/SOUL.md" || req.Chat != 19 {
					t.Fatal("missing snapshot before send")
				}
				n := 0
				for n < 3 && d.Parts[n].MessageID != 0 {
					if d.Parts[n].SentAt.IsZero() {
						t.Fatal("missing sentAt")
					}
					n++
				}
				if n == 3 || req.Text != d.Parts[n].Text || n == 2 && req.File != "SOUL.md" {
					t.Fatal("unexpected part", n)
				}
				calls = append(calls, n)
				if tc.lost && len(calls) == 2 {
					return 0, 0
				}
				return 200, 100 + len(calls)
			})
			for range tc.saved {
				f.sendPart()
			}
			if tc.lost {
				f.sendPart()
				f.now = f.now.Add(time.Minute)
			}
			f.restart()
			for n := tc.saved; n < 3; n++ {
				f.sendPart()
			}
			want := []int{0, 1, 2}
			if tc.lost {
				want = []int{0, 1, 1, 2}
			}
			got := f.load(r)
			if f.outgoing() != nil || !slices.Equal(calls, want) || got.Status != "done" || got.Result.Text != longAnswer ||
				len(f.sent) != 1 || len(f.inbox()) != 0 || got.Delivery.Parts[2].MessageID != int64(100+len(want)) {
				t.Fatal(calls, got.Status, f.inbox())
			}
		})
	}
}

func (f *fixture) resultForTelegram(text string, files ...string) botrun.Run {
	f.Helper()
	r := botrun.Request{Bot: f.ID, Conversation: f.state().MainConversation, UUID: bot.UUID(), Now: f.now, Text: "What's new?"}.Queue().Run
	r.ResultsTo = "telegram"
	r.Delivery = &botrun.Delivery{Binding: f.Telegram.Binding, Chat: f.Telegram.Chat, Message: 73, Question: r.Prompt}
	_, err := botrun.Create(f.Context(), f.Bot, r)
	check(f.T, err)
	for _, name := range files {
		path := r.Attachment(f.Root, name)
		check(f.T, os.MkdirAll(filepath.Dir(path), 0700))
		check(f.T, os.WriteFile(path, []byte("report"), 0600))
		if name == "big" {
			check(f.T, os.Truncate(path, (50<<20)+1))
		}
	}
	r.Status, r.EndedAt, r.Result = "done", f.now, botrun.Result{Text: text, Files: files}
	check(f.T, botrun.Save(f.Context(), f.Bot, r))
	return f.load(r)
}

func (f *fixture) retry(r botrun.Run, valid bool) botrun.Run {
	f.Helper()
	job := botrun.Request{Bot: f.ID, UUID: bot.UUID(), Job: "retry", Now: f.now, Text: r.ID}.Queue().Run
	created, err := botrun.Create(f.Context(), f.Bot, job)
	var usage bot.ArgumentError
	if created != valid || valid && err != nil || !valid && !errors.As(err, &usage) {
		f.Fatal(created, err)
	}
	return job
}

func TestDeliveryReceiptWriteFailure(t *testing.T) {
	f := setup(t, "codex")
	f.channel("one")
	r := f.resultForTelegram(longAnswer)
	calls := 0
	mockDelivery(t, func(_ context.Context, req telegramRequest) (int, int) {
		if calls > 0 && (req.Text == firstPart || f.load(r).Delivery.Parts[0].MessageID != 1) {
			t.Fatal("sent before saving the first receipt")
		}
		calls++
		return 200, calls
	})
	dir := filepath.Join(f.Root, "state/runs")
	check(t, os.Chmod(dir, 0500))
	defer os.Chmod(dir, 0700)
	f.sendPart()
	f.now = f.now.Add(time.Hour)
	if f.outgoing() != nil {
		t.Fatal("retry despite a message ID")
	}
	check(t, os.Chmod(dir, 0700))
	f.sendPart()
	if p := f.load(r).Delivery.Parts[1]; p.MessageID != 2 || p.Attempts != 1 || f.outgoing() != nil {
		t.Fatal(p)
	}
}

func TestQuestionReceiptExhausted(t *testing.T) {
	f := setup(t, "codex")
	f.channel("one")
	f.ask(f.item("").N, "Ready?")
	mockDelivery(t, func(context.Context, telegramRequest) (int, int) { return 500, 0 })
	send := f.outgoing()
	dir := filepath.Join(f.Root, "state/runs")
	check(t, os.Chmod(dir, 0500))
	defer os.Chmod(dir, 0700)
	for _, delay := range []time.Duration{1, 5, 15, 30, 60} {
		send()()
		f.now = f.now.Add(delay * time.Minute)
		send = f.outgoing()
		if send == nil {
			t.Fatal("missing retry after", delay)
		}
	}
	send()()
	check(t, os.Chmod(dir, 0700))
	f.pulse()
	r := f.runs()[0]
	if r.Status != "error" || r.Delivery.Parts[0].Attempts != 6 || f.outgoing() != nil || len(f.inbox()) != 1 {
		t.Fatal(r.Status, r.Delivery.Parts, f.inbox())
	}
}

func TestPendingNotice(t *testing.T) {
	for _, title := range []string{"Telegram delivery failed", "PR " + prRef, "Telegram offline for 24 hours"} {
		t.Run(title, func(t *testing.T) {
			f := setup(t, "codex")
			f.channel("one")
			f.ready()
			switch title {
			case "Telegram delivery failed":
				f.resultForTelegram("done")
				mockDelivery(t, func(context.Context, telegramRequest) (int, int) { return 403, 0 })
				f.outgoing()()()
				f.queue("")
			case "PR " + prRef:
				f.watch(0, time.Time{})
				f.d.prs[prRef] = &prPoll{At: f.now, err: errors.New("offline")}
				f.queue("")
			default:
				f.poll(0, "")
				f.d.homes[f.ID].telegram.state.LastAt = f.now.Add(-25 * time.Hour)
				f.pulse()
				f.poll(0, message(71, 4, "go", ""))
			}
			path := filepath.Join(f.Root, "state/inbox.jsonl")
			check(t, os.WriteFile(path, nil, 0000))
			f.d.inboxErr = os.ErrPermission
			for i := range 7 {
				p := f.d.plan(f.d.read())[0]
				check(t, p.execute(t.Context()))
				f.d.finish(p, nil)
				for _, turn := range p.launch {
					f.launch(turn)
				}
				if i == 4 && len(f.sent) == 1 {
					f.respond(f.d.homes[f.ID].slot(f.state().MainConversation).turn.run, "NO_REPLY")
				}

			}
			if len(f.sent) != 1 || title == "Telegram offline for 24 hours" && f.state().Telegram.Offset != 72 {
				t.Fatal(f.sent, f.state().Telegram)
			}
			f.rules(f.rule("event"))
			check(t, os.Chmod(path, 0600))
			for range 2 {
				f.restart()
				f.pulse()
				if cards := f.inbox(); len(cards) != 1 || cards[0].Title != title {
					t.Fatal(cards)
				}
			}
		})
	}
}

func TestUnreadDeliveryRetention(t *testing.T) {
	for _, mode := range []string{"inbox unavailable", "late failure"} {
		t.Run(mode, func(t *testing.T) {
			f := setup(t, "claude")
			f.channel("one")
			f.ready()
			r := f.resultForTelegram("done", "proof.txt")
			mockDelivery(t, func(context.Context, telegramRequest) (int, int) { return 500, 0 })
			for range 5 {
				f.sendPart()
				f.now = f.now.Add(2 * time.Hour)
			}
			if mode == "inbox unavailable" {
				f.sendPart()
				f.now = f.now.Add(31 * 24 * time.Hour)
				f.restart()
				path := filepath.Join(f.Root, "state/inbox.jsonl")
				check(t, os.Chmod(path, 0))
				_, f.d.inboxErr = botrun.ReadInbox(t.Context(), f.Root, f.d.warn)
				if f.d.inboxErr == nil {
					t.Fatal("expected read failure")
				}
				for range 2 {
					f.executeBatch(f.planBatch())
				}
				check(t, os.Chmod(path, 0600))
				f.d.inboxErr = nil
			} else {
				f.now = f.now.Add(31 * 24 * time.Hour)
				send := f.outgoing()
				f.now = f.now.Add(time.Minute)
				send()()
			}
			f.pulse()
			cards := f.inbox()
			if len(cards) != 1 || cards[0].Read || cards[0].Run != r.ID || cards[0].Kind != "delivery_failed" {
				t.Fatal(cards)
			}
			f.load(r)
			_, err := os.Stat(r.Attachment(f.Root, "proof.txt"))
			check(t, err)
			check(t, botrun.Ack(t.Context(), f.Root, f.ID, f.d.warn, cards[0].ID))
			f.now = f.now.Add(time.Minute)
			f.pulse()
			if _, err := botrun.Load(f.Root, r.ID); !os.IsNotExist(err) {
				t.Fatal("read delivery retained", err)
			}
		})
	}
}

func TestDeliveryNoText(t *testing.T) {
	for _, text := range []string{" \n ", "```text\n```"} {
		f := setup(t, "codex")
		f.channel("one")
		r := f.resultForTelegram(text)
		f.pulse()
		if c := f.inbox(); len(c) != 1 || c[0].Kind != "delivery_failed" || c[0].Run != r.ID {
			t.Errorf("%q: %v", text, c)
		}
	}
}

func TestDeliveryWithoutConnection(t *testing.T) {
	f := setup(t, "codex")
	r := f.telegramTurn()
	f.respond(r, "Ready")
	f.pulse()
	if c := f.inbox(); len(c) != 1 || c[0].Kind != "delivery_failed" || c[0].Run != r.ID || f.load(r).Result.Text != "Ready" {
		t.Fatal(c)
	}
}

func TestDeliveryRetry(t *testing.T) {
	f := setup(t, "codex")
	f.channel("one")
	r := f.resultForTelegram(longAnswer, "big", "ok")
	failures := 0
	var calls []string
	mockDelivery(t, func(_ context.Context, req telegramRequest) (int, int) {
		if req.Chat != 19 || req.Reply.ID != 73 {
			t.Fatal("wrong destination")
		}
		switch {
		case req.Text == firstPart:
			calls = append(calls, "first")
		case req.Text != "":
			if failures < 6 {
				failures++
				f.now = f.now.Add(4 * time.Second)
				return 429, []int{125, 20, 0, 0, 0, 7200}[failures-1]
			}
			calls = append(calls, "second")
		default:
			calls = append(calls, req.File)
		}
		return 200, len(calls)
	})
	f.pulse()
	if c := f.inbox(); len(c) != 1 || c[0].Run != r.ID || !strings.Contains(c[0].Body, "50 MB") {
		t.Fatal(c)
	}
	f.retry(r, false)
	f.sendPart()
	for n, seconds := range []int{125, 300, 900, 1800, 3600, 7200} {
		f.sendPart()
		p := f.load(r).Delivery.Parts[1]
		if p.Attempts != n+1 || p.Error != "Telegram API error 429" || !p.NextAt.Equal(f.now.Add(time.Duration(seconds)*time.Second)) {
			t.Fatal(n, p.Attempts, p.Error, p.NextAt)
		}
		f.restart()
		f.now = p.NextAt.Add(-1)
		if f.outgoing() != nil {
			t.Fatal("early retry")
		}
		f.now = p.NextAt
	}
	cards := f.inbox()
	if f.outgoing() != nil || len(cards) != 2 || cards[0].Kind != "delivery_failed" || cards[0].Run != r.ID ||
		!strings.Contains(cards[0].Body, "Part 2") || f.load(r).Status != "done" || failures != 6 {
		t.Fatal(cards, failures)
	}
	if strings.Contains(f.file("state/inbox.jsonl")+f.file("state/runs/"+r.ID+".json")+string(f.published()), testToken) {
		t.Fatal("token leaked")
	}
	f.now = f.now.Add(-time.Hour)
	job := f.retry(r, true)
	f.retry(r, false)
	f.restart()
	if f.outgoing() != nil || f.load(job).Status != "running" {
		t.Fatal("manual retry ignored retry_after")
	}
	f.now = f.now.Add(time.Hour)
	f.sendPart()
	f.restart()
	f.sendPart()
	job = f.load(job)
	if f.outgoing() != nil || !slices.Equal(calls, []string{"first", "second", "ok"}) || job.Status != "done" ||
		job.RetryOf != r.ID || job.Delivery != nil || len(f.h.calls) != 0 || len(f.inbox()) != 2 {
		t.Fatal(calls, job, f.h.calls)
	}
	f.retry(r, false)
}

func (f *fixture) ask(n int, question string) botitem.Item {
	f.Helper()
	i, err := botitem.Update(f.Context(), f.Bot, n, func(i *botitem.Item) error {
		return i.Apply(botitem.Change{Event: botitem.Event{By: "bot", Kind: "set"}, Status: "needs-you",
			Ask: botitem.Ask{Question: question, Options: []string{"No", strings.Repeat("👍", 80)}}})
	})
	check(f.T, err)
	return i
}

func TestDeliveryQuestion(t *testing.T) {
	f := setup(t, "codex")
	f.channel("one")
	i := f.ask(f.item("").N, strings.Repeat("Q", 4200))
	var calls []telegramRequest
	mockDelivery(t, func(_ context.Context, req telegramRequest) (int, int) {
		calls = append(calls, req)
		return 200, 10 + len(calls)
	})
	f.sendPart()
	f.restart()
	f.sendPart()
	f.sendPart()
	r := f.runs()[0]
	d := r.Delivery
	rows := calls[2].Markup.Rows
	if len(calls[0].Markup.Rows)+len(calls[1].Markup.Rows) != 0 || len(rows) != 2 || rows[1][0].Data != "1" || rows[1][0].Text != i.Ask.Options[1] ||
		d.Question != i.Ask.Question || !d.AskedAt.Equal(i.Ask.AskedAt) || d.Item != i.N || d.Message != 0 ||
		!slices.Equal(d.Parts[2].Options, i.Ask.Options) || d.Parts[0].MessageID != 11 || d.Parts[1].MessageID != 12 || d.Parts[2].MessageID != 13 ||
		r.Status != "done" || len(f.inbox()) != 0 || len(f.h.calls) != 0 {
		t.Fatal("bad question or buttons")
	}
	f.now = f.now.Add(31 * 24 * time.Hour)
	f.restart()
	if f.outgoing() != nil || f.load(r).ID != r.ID || len(f.runs()) != 1 {
		t.Fatal("lost or repeated active question")
	}
	f.ask(i.N, "second")
	f.now = f.now.Add(time.Minute)
	f.pulse()
	if _, err := botrun.Load(f.Root, r.ID); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("retained replaced question", err)
	}
	old := f.runs()[0]
	send := f.outgoing()
	f.ask(i.N, "third")
	send()()
	f.pulse()
	if len(calls) != 3 || f.load(old).Status != "skipped" || !f.load(old).Delivery.Canceled {
		t.Fatal("sent a stale question")
	}
	f.sendPart()
	if len(calls) != 4 || !strings.Contains(calls[3].Text, "third") {
		t.Fatal("did not send replacement")
	}
}

func TestDeliveryBlocked(t *testing.T) {
	f := setup(t, "codex")
	f.channel("one")
	term := hcx.Terminal{Address: "t1", State: "live", Argv: []string{"codex"},
		Labels: map[string]string{"herdr.bot.worker": f.ID},
		Status: &hcx.Status{App: "codex", State: "blocked", Msg: "private prompt"}}
	f.h.terms["t1"] = term
	stranger := term
	stranger.Address, stranger.Labels = "t9", nil
	f.h.terms["t9"] = stranger
	calls := 0
	mockDelivery(t, func(_ context.Context, req telegramRequest) (int, int) {
		if req.Text != "Demo · t1 waits for input." || req.Reply.ID != 0 {
			t.Fatal(req)
		}
		calls++
		return 200, calls
	})
	f.sendPart()
	f.restart()
	if f.outgoing() != nil {
		t.Fatal("repeated blocked notification")
	}
	f.restart()
	term.Turn++
	f.h.terms["t1"] = term
	f.sendPart()
	f.status("t1", "working")
	f.d.update(herdr.Update{Terminals: maps.Clone(f.h.terms)})
	term.Turn++
	f.h.terms["t1"] = term
	f.sendPart()
	if calls != 3 || len(f.h.calls) != 0 || len(f.inbox()) != 0 || len(f.runs()) != 3 {
		t.Fatal(f.h.calls, f.runs())
	}
}

func TestDeliveryBlockedTurns(t *testing.T) {
	f := setup(t, "codex")
	f.channel("one")
	f.h.terms["t1"] = hcx.Terminal{Address: "t1", State: "live", Turn: 1, Argv: []string{"codex"},
		Labels: map[string]string{"herdr.bot.worker": f.ID}, Status: &hcx.Status{App: "codex", State: "blocked"}}
	f.pulse()
	for _, status := range []string{"working", "blocked"} {
		f.status("t1", status)
		f.d.update(herdr.Update{Type: "status", Address: "t1", Terminals: maps.Clone(f.h.terms)})
	}
	term := f.h.terms["t1"]
	term.Turn++
	f.h.terms["t1"] = term
	f.pulse()
	if n := len(f.runs()); n != 2 {
		t.Error("after status then turn", n)
	}
	term.Turn++
	f.h.terms["t1"] = term
	f.d.update(herdr.Update{Type: "missed", Terminals: maps.Clone(f.h.terms)})
	f.pulse()
	if n := len(f.runs()); n != 3 {
		t.Error("after missed", n)
	}
}

func TestDeliveryBlockedWorker(t *testing.T) {
	f := setup(t, "claude")
	f.channel("one")
	f.worker(f.item("").N, "codex")
	f.pulse()
	f.now = f.now.Add(time.Second)
	f.status("t1", "blocked")
	f.pulse()
	if runs := f.runs(); len(runs) != 2 || runs[1].Delivery == nil || !strings.Contains(runs[1].Result.Text, "t1") {
		t.Fatal("missing blocked worker notification")
	}
}

func TestNightDeliveryCanceledDuringReview(t *testing.T) {
	for _, ready := range []bool{false, true} {
		t.Run(fmt.Sprintf("ready=%t", ready), func(t *testing.T) {
			f := nightly(t)
			slot := f.now
			f.now = slot.Add(-time.Hour)
			f.ready()
			f.now = slot
			f.nightAgents()
			f.pair("hello", "remember")
			f.channel("one")
			toggle := func(on bool) {
				_, err := f.Set(bot.Change{TelegramTidy: &on})
				check(t, err)
			}
			toggle(true)
			var p *batch
			for range 4 {
				p = f.planBatch()
				f.executeBatch(p)
				if p.night != nil {
					break
				}
			}
			n := p.night
			draft := p.prepareNight(t.Context())
			toggle(false)
			if ready {
				n.draft = &draft
				p = f.planBatch()
				toggle(true)
				f.executeBatch(p)
			} else {
				a := f.rule("poll")
				a.Trigger, a.Precheck = automation.Trigger{Schedule: "* * * * *"}, "echo check >> checks"
				f.rules(a)
				f.pulse()
				if !f.load(n.run).Delivery.Canceled {
					t.Fatal("delivery still active")
				}
				f.now = f.now.Add(time.Minute)
				f.pulse()
				toggle(true)
				n.draft = &draft
			}
			f.pulse()
			if r := f.load(n.run); r.Status != "done" || !r.Delivery.Canceled || f.outgoing() != nil {
				t.Fatal(r.Status, r.Delivery)
			}
			if !ready {
				runs := f.runs()
				if len(runs) != 3 || runs[2].Reason != "precheck" || runs[2].Count != 2 || f.file("bots/demo/checks") != "check\ncheck\n" {
					t.Fatal("expected one grouped skip and one check per slot", runs)
				}
			}
		})
	}
}

func TestNightDeliveryDisabledRetry(t *testing.T) {
	f := nightly(t)
	f.nightAgents()
	f.pair("hello", "remember")
	f.channel("one")
	_, err := f.Set(bot.Change{TelegramTidy: new(true)})
	check(t, err)
	calls := 0
	mockDelivery(t, func(context.Context, telegramRequest) (int, int) { calls++; return 429, 1 })
	f.sendPart()
	f.now = f.now.Add(time.Hour)
	f.restart()
	retry := f.outgoing()
	_, err = f.Set(bot.Change{TelegramTidy: new(false)})
	check(t, err)
	retry()()
	f.restart()
	f.now = f.now.Add(time.Hour)
	if f.outgoing() != nil || calls != 1 || !f.runs()[0].Delivery.Canceled {
		t.Fatal("disabled summary retried", calls)
	}
}

func TestNightDelivery(t *testing.T) {
	for _, on := range []bool{false, true} {
		t.Run(fmt.Sprint(on), func(t *testing.T) {
			f := nightly(t)
			f.nightAgents()
			f.pair("hello", "remember")
			f.channel("one")
			_, err := f.Set(bot.Change{TelegramTidy: &on})
			check(t, err)
			mockDelivery(t, func(_ context.Context, req telegramRequest) (int, int) {
				if req.Text != "checked" {
					t.Fatal(req)
				}
				return 403, 0
			})
			if on {
				f.sendPart()
			}
			f.pulse()
			f.restart()
			r := f.runs()[0]
			if f.outgoing() != nil || len(f.runs()) != 1 || r.Status != "done" || (r.Delivery != nil) != on {
				t.Fatal("wrong summary", r)
			}
			c := f.inbox()
			if !on {
				if len(c) != 1 || c[0].Kind != "tidy" {
					t.Fatal(c)
				}
				return
			}
			if len(c) != 2 || c[0].Run != r.ID || c[1].Run != r.ID || c[0].ID == c[1].ID || c[0].Kind != "delivery_failed" {
				t.Fatal(c)
			}
			f.retry(r, false)
			check(t, botrun.Ack(t.Context(), f.Root, f.ID, f.d.warn, r.ID))
			_, err = f.Set(bot.Change{Tidy: new(false)})
			check(t, err)
			f.now = f.now.Add(31 * 24 * time.Hour)
			f.pulse()
			f.load(r)
			check(t, botrun.Ack(t.Context(), f.Root, f.ID, f.d.warn, c[0].ID))
			f.now = f.now.Add(time.Minute)
			f.pulse()
			if _, err := botrun.Load(f.Root, r.ID); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("did not clean up read delivery", err)
			}
		})
	}
}

func TestDeliveryLateStop(t *testing.T) {
	f := setup(t, "codex")
	f.channel("one")
	r := f.telegramTurn()
	f.channel("two")
	f.respond(r, "private")
	f.restart()
	send := f.outgoing()
	got := f.load(r)
	if send != nil || got.Status != "done" || got.Result.Text != "private" || !got.Delivery.Canceled || len(got.Delivery.Parts) != 0 {
		t.Fatal(got)
	}
}

func TestDeliveryOverlapsChatFinal(t *testing.T) {
	f := setup(t, "codex")
	f.channel("one")
	r := f.telegramTurn()
	f.channel("two")
	p := f.d.plan(f.d.read())[0]
	f.respond(r, "private")
	check(t, p.execute(t.Context()))
	f.d.finish(p, nil)
	got := f.load(r)
	if got.Status != "done" || got.Result.Text != "private" || !got.Delivery.Canceled || len(got.Delivery.Parts) != 0 {
		t.Fatalf("late cancellation overwrote final: %s %s %q %+v", got.Status, got.Phase, got.Result.Text, got.Delivery)
	}
	f.restart()
	if f.outgoing() != nil || len(f.sent) != 1 {
		t.Fatal("delivered or sent again")
	}
}

func TestDeliveryDoesNotBlock(t *testing.T) {
	f := setup(t, "codex")
	f.channel("old")
	r := f.resultForTelegram(longAnswer)
	other, err := bot.New(t.Context(), f.Root, "second", "Second", "", f.Agent, bot.NoLaunch)
	check(t, err)
	channel := bot.Telegram{ID: 2, Binding: "other", Owner: 17, Chat: 21}
	configureTelegram(t, other, channel)
	var clock, sent atomic.Int64
	f.d.Now = func() time.Time { return f.now.Add(time.Duration(clock.Load())) }
	waiting, canceled := make(chan struct{}), make(chan struct{})
	mockDelivery(t, func(ctx context.Context, req telegramRequest) (int, int) {
		switch sent.Add(1) {
		case 1:
			close(waiting)
			<-ctx.Done()
			close(canceled)
		case 2:
			if req.Chat != 21 || req.Text != "other" {
				t.Error("wrong destination")
			}
		default:
			t.Error("old delivery resumed")
		}
		return 200, 10
	})
	ctx, stop := context.WithCancel(t.Context())
	tick := time.NewTicker(10 * time.Millisecond)
	done := make(chan struct{})
	go func() { defer close(done); f.d.loop(ctx, tick.C) }()
	defer func() { stop(); tick.Stop(); <-done }()
	select {
	case <-waiting:
	case <-time.After(5 * time.Second):
		t.Fatal("no delivery")
	}
	clock.Store(int64(time.Minute))
	j := botrun.Request{Bot: other.ID, UUID: "other", Job: "notify", Now: f.now}.Queue().Run
	j.Delivery = &botrun.Delivery{Binding: channel.Binding, Chat: 21, Parts: []botrun.Part{{Text: "other"}}}
	_, err = botrun.Create(t.Context(), other, j)
	check(t, err)
	eventually(t, func() bool {
		var view struct{ Daemon struct{ TickAt time.Time } }
		check(t, json.Unmarshal(f.published(), &view))
		return f.load(j).Status == "done" && view.Daemon.TickAt.Equal(f.d.Now())
	})
	configureTelegram(t, f.Bot, bot.Telegram{})
	f.channel("new")
	eventually(t, func() bool { return f.load(r).Delivery.Canceled })
	select {
	case <-canceled:
	case <-time.After(5 * time.Second):
		t.Fatal("request not canceled")
	}
	if sent.Load() != 2 || f.load(r).Delivery.Parts[0].MessageID != 0 {
		t.Fatal("late result accepted")
	}
}

func TestDeliveryRetryRejected(t *testing.T) {
	f := setup(t, "codex")
	f.channel("one")
	r := f.resultForTelegram("again")
	r.Delivery.Parts[0].Attempts, r.Delivery.Parts[0].Error = 6, "cannot reach Telegram"
	check(t, botrun.Save(t.Context(), f.Bot, r))
	job := f.retry(r, true)
	mockDelivery(t, func(context.Context, telegramRequest) (int, int) { return 403, 0 })
	f.sendPart()
	if got := f.load(job); got.Status != "error" || !strings.Contains(got.Reason, "403") {
		t.Fatal(got.Status, got.Reason)
	}
	f.retry(r, false)
}

func TestDeliveryImmediate(t *testing.T) {
	f := setup(t, "codex")
	f.channel("one")
	r := f.resultForTelegram("delivered")
	mockDelivery(t, func(context.Context, telegramRequest) (int, int) { return 200, 55 })
	apply := f.outgoing()()
	if f.load(r).Delivery.Parts[0].MessageID != 55 {
		t.Fatal("ack waiting for another batch")
	}
	apply()
	f.restart()
	if f.outgoing() != nil {
		t.Fatal("already acknowledged")
	}
}

func TestDeliveryWaitAllowsChat(t *testing.T) {
	f := setup(t, "codex")
	f.channel("one")
	f.resultForTelegram("NO_REPLY")
	if f.outgoing() != nil {
		t.Fatal("sent NO_REPLY")
	}
	i := f.ask(f.item("").N, "private")
	mockDelivery(t, func(context.Context, telegramRequest) (int, int) { return 429, 125 })
	f.sendPart()
	var old botrun.Run
	for _, r := range f.runs() {
		if r.Delivery.Item == i.N {
			old = r
		}
	}
	chat := f.queue("")
	f.pulse()
	if f.load(chat).Status != "running" {
		t.Fatal("waiting notification blocked opening chat")
	}
	f.respond(chat, "NO_REPLY")
	configureTelegram(t, f.Bot, bot.Telegram{Binding: "next", Owner: 12, Chat: 19, Since: i.Ask.AskedAt.Add(time.Second)})
	f.now = f.now.Add(time.Hour)
	f.restart()
	f.sendPart()
	if runs := f.runs(); len(runs) != 4 || !f.load(old).Delivery.Canceled || runs[3].Delivery.Binding != "next" ||
		runs[3].Delivery.Item != i.N || runs[3].Delivery.Parts[0].Attempts != 1 {
		t.Fatal("expected only the active question on the new connection", runs)
	}
}

func TestPendingPrecheck(t *testing.T) {
	f := setup(t, "claude")
	f.ready()
	path := filepath.Join(f.Root, "state/inbox.jsonl")
	check(t, os.WriteFile(path, nil, 0))
	f.d.inboxErr = os.ErrPermission
	a := f.rule("cron")
	a.Trigger, a.Precheck = automation.Trigger{Schedule: "hourly"}, "exit 13"
	f.rules(a)
	for range 5 {
		f.executeBatch(f.planBatch())
	}
	r := f.runs()[1]
	if _, err := os.Stat(filepath.Join(f.State, "pending.json")); err != nil || r.Reason != "precheck_error" {
		t.Fatal(r.Reason, err)
	}
	check(t, os.Chmod(path, 0600))
	f.restart()
	f.pulse()
	f.now = f.now.Add(time.Hour)
	f.trial("exit 3")
	if cards := f.inbox(); len(cards) != 1 || cards[0].ID != r.ID {
		t.Fatal(cards)
	}
}
