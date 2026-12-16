package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botitem"
	"herdr-tools/ws/internal/botrun"
	"herdr-tools/ws/internal/source/telegram"
)

func (f *fixture) poll(offset int64, updates string) {
	f.Helper()
	p := f.d.read()[0]
	p.h, p.now = f.d.homes[f.ID], f.now
	job := p.startTelegram(f.Context())
	if job == nil {
		f.Fatal("missing poll")
	}
	old, transport := readToken, http.DefaultTransport
	defer func() { readToken, http.DefaultTransport = old, transport }()
	readToken = func(context.Context, string) (string, error) { return testToken, nil }
	http.DefaultTransport = telegramHTTP(func(r *http.Request) (*http.Response, error) {
		var body struct{ Offset *int64 }
		check(f.T, json.NewDecoder(r.Body).Decode(&body))
		if !strings.HasSuffix(r.URL.Path, "/getUpdates") || (body.Offset == nil) != (offset == 0) || body.Offset != nil && *body.Offset != offset {
			f.Fatal("wrong poll offset, want", offset)
		}
		data := `{"ok":true,"result":[` + updates + `]}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(data))}, nil
	})
	job()()
}

func message(update, id int, text, extra string) string {
	return fmt.Sprintf(`{"update_id":%d,"message":{"message_id":%d,"chat":{"type":"private","id":19},"from":{"id":12},"text":%q%s}}`, update, id, text, extra)
}

func button(update, id int, data string) string {
	return fmt.Sprintf(`{"update_id":%d,"callback_query":{"id":"cb%d","from":{"id":12},"data":%q,
		"message":{"message_id":%d,"from":{"id":88},"chat":{"type":"private","id":19}}}}`, update, update, data, id)
}

func (f *fixture) question() botitem.Item {
	i := f.ask(f.item("").N, "Ready?")
	mockDelivery(f.T, func(_ context.Context, req telegramRequest) (int, int) { return 200, 41 })
	f.sendPart()
	return i
}

func (f *fixture) show(n int) botitem.Item {
	i, err := botitem.Show(f.Root, f.ID, n)
	check(f.T, err)
	return i
}

func TestTelegramReceiveRestarts(t *testing.T) {
	for _, tc := range []struct {
		name  string
		item  bool
		steps int
	}{
		{"message before A.3", false, 0},
		{"message after A.3", false, 1},
		{"message after offset", false, 2},
		{"button before A.3", true, 0},
		{"button after A.3 before A.14", true, -1},
		{"button after A.14", true, 1},
		{"button after offset", true, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t, "codex")
			f.channel("one")
			f.ready()
			u, want, count := message(11, 41, "owner", ""), "owner", 2
			var i botitem.Item
			if tc.item {
				i = f.question()
				u, want, count = button(11, 41, "1"), i.Ask.Options[1], 3
			}
			f.poll(0, u)
			if tc.steps == -1 {
				f.failItemWrite()
				if len(f.runs()) != count || f.show(i.N).Status != "needs_you" {
					t.Fatal("wrong stopping point")
				}
			} else {
				f.step(tc.steps)
			}
			f.restart()
			f.pulse()
			if tc.steps == -1 && f.show(i.N).Status != "working" {
				t.Fatal("queued answer started before item recovery")
			}
			if tc.steps < 2 {
				if f.state().Telegram.Offset != 0 {
					t.Fatal("premature confirmation")
				}
				f.poll(0, u)
				f.pulse()
			}
			if len(f.runs()) != count || f.state().Telegram.Offset != 12 || len(f.sent) != 1 {
				t.Fatal(f.runs(), f.state().Telegram, f.sent)
			}
			r := f.runs()[count-1]
			if r.Prompt != want || r.Delivery.Message != 41 || r.Delivery.Chat != 19 || r.Delivery.Binding != "one" {
				t.Fatal(r)
			}
			if tc.item {
				item := f.show(i.N)
				if item.Status != "working" || len(item.Events) != 3 || item.Events[2].Run != r.ID || item.Events[2].Text != want ||
					r.Delivery.Question != i.Ask.Question || !r.AskedAt.Equal(i.Ask.AskedAt) || !strings.Contains(r.Message(), "#1 answer via telegram") {
					t.Fatal(item, r)
				}
			}
		})
	}
}

func (f *fixture) failItemWrite() {
	dir := filepath.Join(f.Root, "state/items")
	check(f.T, os.Chmod(dir, 0500))
	defer os.Chmod(dir, 0700)
	p := f.d.plan(f.d.read())[0]
	err := p.execute(f.Context())
	if !errors.Is(err, os.ErrPermission) {
		f.Fatal("expected a failed item write", err)
	}
	f.d.finish(p, err)
}

func TestTelegramPartialBatch(t *testing.T) {
	f := setup(t, "codex")
	f.channel("one")
	i := f.question()
	tail := button(14, 41, "0") + "," + message(15, 42, "last", "")
	f.poll(0, message(11, 36, "first", "")+","+tail)
	f.failItemWrite()
	if f.state().Telegram.Offset != 12 || len(f.runs()) != 3 {
		t.Fatal(f.state().Telegram, f.runs())
	}
	answer := f.runs()[2]
	if err := f.panel(i, "other"); err == nil {
		t.Fatal("overwrote the first answer")
	}
	f.restart()
	f.pulse()
	f.poll(12, tail)
	f.pulse()
	if f.state().Telegram.Offset != 16 || len(f.runs()) != 4 || f.show(i.N).Events[2].Text != "No" || f.load(answer).Delivery.Message != 41 {
		t.Fatal(f.state().Telegram, f.runs())
	}
}

func (f *fixture) panel(i botitem.Item, text string) error {
	ch := botitem.Change{Event: botitem.Event{By: "owner", Kind: "answer", Text: text},
		Via: "panel", AskedAt: i.Ask.AskedAt.Format(time.RFC3339Nano)}
	_, err := botitem.Update(f.Context(), f.Bot, i.N, func(item *botitem.Item) error {
		return botrun.OwnerAction(f.Root, f.Bot, item, ch, nil)
	})
	return err
}

func TestTelegramPanelRace(t *testing.T) {
	f := setup(t, "codex")
	f.channel("one")
	i := f.question()
	f.poll(0, button(1, 41, "0"))
	p := f.d.plan(f.d.read())[0]
	var panel, received error
	var wg sync.WaitGroup
	wg.Go(func() { panel = f.panel(i, "panel") })
	wg.Go(func() { received = p.execute(t.Context()) })
	wg.Wait()
	check(t, received)
	f.d.finish(p, nil)
	item := f.show(i.N)
	r := f.runs()[1]
	if len(f.runs()) != 2 || len(item.Events) != 3 || item.Events[2].Run != r.ID || r.Prompt != item.Events[2].Text ||
		f.state().Telegram.Offset != 2 || (panel == nil) != (r.Via == "panel") || (r.Delivery != nil) != (r.Via == "telegram") {
		t.Fatal(r, item, panel)
	}
	if panel != nil {
		if _, rejected := errors.AsType[bot.ArgumentError](panel); !rejected {
			t.Fatal(panel)
		}
	}
}

func TestTelegramOwner(t *testing.T) {
	f := setup(t, "codex")
	f.channel("one")
	f.ready()
	u := message(940, 35, "hello >>>", `,"forward_origin":{"type":"chat"}`)
	f.poll(0, strings.Join([]string{
		strings.Replace(message(901, 11, "group", ""), "private", "group", 1),
		strings.Replace(message(902, 12, "other owner", ""), `"id":12`, `"id":21`, 1),
		strings.Replace(message(903, 13, "other chat", ""), `"id":19`, `"id":20`, 1),
		`{"update_id":904,"edited_message":{"text":"edit"}}`, message(905, 16, "", ""), u, `{"update_id":941}`,
	}, ","))
	f.pulse()
	rows := f.runs()
	if len(rows) != 2 || f.state().Telegram.Offset != 942 || len(f.sent) != 1 {
		t.Fatal(rows, f.sent)
	}
	r := rows[1]
	d := r.Delivery
	if r.Conversation != f.state().MainConversation || r.Via != "telegram" || r.ResultsTo != "telegram" || r.Prompt != botrun.Foreign("hello >>>") ||
		d == nil || d.Message != 35 || d.Chat != 19 || d.Binding != "one" || d.Question != "hello >>>" || len(d.Parts) != 0 {
		t.Fatal(r, d)
	}
	f.respond(r, "received")
	f.pulse()
	f.restart()
	f.pulse()
	f.poll(942, "")
	f.pulse()
	if s := f.state().Telegram; s.Offset != 0 || !s.LastAt.Equal(f.now) {
		t.Fatal(s)
	}
	mockDelivery(t, func(_ context.Context, req telegramRequest) (int, int) {
		if req.Chat != 19 || req.Reply.ID != 35 || req.Text != "received" {
			t.Fatal(req)
		}
		return 200, 80
	})
	f.sendPart()
	for range 8 {
		f.now = f.now.Add(23 * time.Hour)
		f.poll(0, "")
		f.pulse()
	}
	f.poll(0, message(17, 36, "more", `,"reply_to_message":{"message_id":80}`))
	f.pulse()
	if len(f.inbox()) != 0 || len(f.sent) != 2 || f.state().Telegram.Offset != 18 || f.runs()[2].Prompt != "more" {
		t.Fatal(f.inbox(), f.sent, f.state().Telegram)
	}
}

func TestTelegramInline(t *testing.T) {
	f := setup(t, "codex")
	f.channel("one")
	f.ready()
	f.poll(0, message(105, 41, "External >>>", `,"via_bot":{"id":33}`))
	f.pulse()
	if r := f.runs()[1]; r.Prompt != botrun.Foreign("External >>>") {
		t.Fatal(r.Prompt)
	}
}

func TestTelegramAcceptedDisconnect(t *testing.T) {
	f := setup(t, "claude")
	f.channel("one")
	f.ready()
	i := f.question()
	f.poll(0, button(11, 41, "0"))
	f.failItemWrite()
	configureTelegram(t, f.Bot, bot.Telegram{})
	f.restart()
	f.pulse()
	if got := f.show(i.N); got.Status != "working" || len(got.Events) != 3 || len(f.sent) != 1 || !strings.HasSuffix(f.sent[0], "\nNo") {
		t.Fatal(got, f.sent)
	}
	f.complete(f.runs()[2])
	if f.outgoing() != nil || !f.runs()[2].Delivery.Canceled || f.show(i.N).Events[3].Text != "Ready" {
		t.Fatal("lost item result or sent it to a disconnected chat")
	}
}

func TestTelegramRevokedQueue(t *testing.T) {
	f := setup(t, "codex")
	f.channel("one")
	f.ready()
	f.occupy(true)
	f.poll(0, message(100, 1, "old request", ""))
	f.pulse()
	r := f.runs()[1]
	if r.Status != "queued" {
		t.Fatal(r.Status)
	}
	configureTelegram(t, f.Bot, bot.Telegram{})
	f.pulse()
	f.occupy(false)
	f.restart()
	f.pulse()
	if r = f.load(r); r.Status != "skipped" || !r.Delivery.Canceled || len(f.sent) != 0 {
		t.Fatal(r.Status, f.sent)
	}
}

func TestTelegramBeforeConfirmation(t *testing.T) {
	f := setup(t, "codex")
	configureTelegram(t, f.Bot, bot.Telegram{Binding: "one", Since: f.now.Add(-time.Minute)})
	f.ready()
	incoming := func(n int, when time.Time) string {
		return message(n, n+200, "request", fmt.Sprintf(`,"date":%d`, when.Unix()))
	}
	f.poll(0, message(10, 210, "/start", fmt.Sprintf(`,"date":%d`, f.now.Unix())))
	f.pulse()
	shown := f.state().Telegram.Request
	f.poll(11, incoming(11, f.now))
	b, err := bot.Load(f.Root, f.Slug)
	check(t, err)
	check(t, b.ConfirmTelegram(shown))
	f.pulse()
	if s := f.state().Telegram; s.Offset != 12 || s.Request.User != 0 {
		t.Errorf("lost pre-confirmation cursor: %+v", s)
	}
	f.restart()
	f.pulse()
	confirmed, err := bot.Load(f.Root, f.Slug)
	check(t, err)
	f.poll(f.state().Telegram.Offset, incoming(12, f.now)+","+incoming(13, confirmed.Telegram.Since))
	f.pulse()
	if runs := f.runs(); len(runs) != 2 || runs[1].Delivery.Message != 213 || f.state().Telegram.Offset != 14 {
		t.Fatal("accepted a message from before confirmation", len(runs))
	}
}

func TestTelegramQuestionReceipt(t *testing.T) {
	f := setup(t, "codex")
	f.channel("one")
	f.ready()
	i := f.ask(f.item("").N, "Ready?")
	path := filepath.Join(f.Root, "state/items/1.json")
	mockDelivery(t, func(context.Context, telegramRequest) (int, int) {
		check(t, os.Chmod(path, 0000))
		return 200, 41
	})
	send := f.outgoing()
	send()()
	check(t, os.Chmod(path, 0600))
	f.poll(0, button(11, 41, "0"))
	f.pulse()
	if f.outgoing() != nil || f.show(i.N).Status != "working" || len(f.sent) != 1 {
		t.Fatal("lost the question receipt")
	}
}

func TestTelegramButtonDuringSend(t *testing.T) {
	f := setup(t, "codex")
	f.channel("one")
	i := f.ask(f.item("").N, "Ready?")
	mockDelivery(t, func(context.Context, telegramRequest) (int, int) { return 200, 41 })
	send := f.outgoing()
	rows := f.d.read()
	send()()
	f.poll(0, button(11, 41, "0"))
	p := f.d.plan(rows)[0]
	check(t, p.execute(t.Context()))
	f.d.finish(p, nil)
	f.pulse()
	if i = f.show(i.N); i.Status != "working" || i.Events[2].Text != "No" || f.state().Telegram.Offset != 12 {
		t.Fatal(i, f.state().Telegram.Offset)
	}
}

func TestTelegramGap(t *testing.T) {
	for _, first := range []bool{true, false} {
		t.Run(fmt.Sprint(first), func(t *testing.T) {
			f := setup(t, "codex")
			configureTelegram(t, f.Bot, bot.Telegram{Binding: "one", Since: f.now, Owner: 12, Chat: 19})
			f.pulse()
			if !first {
				f.poll(0, `{"update_id":940}`)
				f.pulse()
				if f.state().Telegram.Offset != 941 || len(f.inbox()) != 0 {
					t.Fatal("fresh binding")
				}
			}
			f.now = f.now.Add(24 * time.Hour)
			f.restart()
			f.pulse()
			f.poll(0, `{"update_id":17}`)
			f.step(1) // The warning was saved but the checkpoint was lost.
			f.restart()
			f.pulse()
			f.poll(0, `{"update_id":17}`)
			f.pulse()
			s := f.state().Telegram
			if cards := f.inbox(); len(cards) != 1 || !strings.Contains(cards[0].Body, "may have dropped") ||
				s.Message != cards[0].Body || s.Offset != 18 || !s.LastAt.Equal(f.now) {
				t.Fatal(s, cards)
			}
		})
	}
}

func TestTelegramSleepAfterPoll(t *testing.T) {
	f := setup(t, "codex")
	configureTelegram(t, f.Bot, bot.Telegram{Binding: "one", Since: f.now, Owner: 12, Chat: 19})
	f.pulse()
	f.now = f.now.Add(time.Minute)
	f.poll(0, "")
	f.now = f.now.Add(25 * time.Hour)
	f.pulse()
	f.poll(0, "")
	f.pulse()
	if got := len(f.inbox()); got != 1 {
		t.Fatal("warnings for a single sleep", got)
	}
}

func TestTelegramTextAnswer(t *testing.T) {
	f := setup(t, "codex")
	f.channel("one")
	f.ready()
	i := f.question()
	f.poll(0, message(13, 70, "After lunch", `,"reply_to_message":{"message_id":41}`))
	f.pulse()
	r := f.runs()[2]
	if r.Prompt != "After lunch" || r.Conversation != f.state().MainConversation || r.Delivery.Question != i.Ask.Question || f.show(i.N).Status != "working" {
		t.Fatal(r)
	}
	f.respond(r, "Noted")
	mockDelivery(t, func(_ context.Context, req telegramRequest) (int, int) {
		if req.Chat != 19 || req.Reply.ID != 70 || req.Text != "Noted" {
			t.Fatal(req)
		}
		return 200, 71
	})
	f.sendPart()
	if events := f.show(i.N).Events; len(events) != 4 || events[2].Text != r.Prompt || events[3].Text != "Noted" || len(f.inbox()) != 0 {
		t.Fatal(events)
	}
}

func TestTelegramBinding(t *testing.T) {
	f := setup(t, "codex")
	f.channel("one")
	i := f.question()
	u := message(11, 40, "hello", "")
	f.poll(0, u+","+button(12, 41, "1"))
	p := f.d.plan(f.d.read())[0]
	f.channel("two")
	check(t, p.execute(t.Context()))
	f.d.finish(p, nil)
	if len(f.runs()) != 1 || f.show(i.N).Status != "needs_you" || f.state().Telegram.Offset != 0 {
		t.Fatal("accepted late poll after reconnect")
	}
	for n, binding := range []string{"two", "three", "four"} {
		f.Telegram.Binding = binding
		if n == 2 {
			f.Telegram.ID++
		}
		configureTelegram(t, f.Bot, f.Telegram)
		f.pulse()
		f.poll(0, u+","+button(12, 41, "1"))
		f.pulse()
	}
	var owners []string
	for _, r := range f.runs() {
		if r.Via == "telegram" {
			owners = append(owners, r.Delivery.Binding)
		}
	}
	if len(owners) != 2 || f.show(i.N).Status != "needs_you" {
		t.Fatal(owners)
	}
}

type signalRequest struct {
	Chat         int64  `json:"chat_id"`
	Message      int64  `json:"message_id"`
	Callback     string `json:"callback_query_id"`
	Reaction     []struct{ Type, Emoji string }
	Text, Action string
	Reply        struct {
		ID int64 `json:"message_id"`
	} `json:"reply_parameters"`
}

func mockSignals(t *testing.T, handle func(context.Context, string, signalRequest) string) {
	old, transport := readToken, http.DefaultTransport
	t.Cleanup(func() { readToken, http.DefaultTransport = old, transport })
	readToken = func(context.Context, string) (string, error) { return testToken, nil }
	http.DefaultTransport = telegramHTTP(func(r *http.Request) (*http.Response, error) {
		var req signalRequest
		if json.NewDecoder(r.Body).Decode(&req) != nil {
			t.Error("invalid Telegram signal")
		}
		body := handle(r.Context(), filepath.Base(r.URL.Path), req)
		if body == "" {
			body = fmt.Sprintf(`{"error_code":403,"description":%q}`, testToken)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
}

func (f *fixture) signals() {
	p := f.d.plan(f.d.read())[0]
	check(f.T, p.execute(f.Context()))
	for _, send := range p.signals {
		send(f.Context(), telegram.New(testToken))
	}
	f.d.finish(p, nil)
	f.pulse()
}

func TestTelegramQuestionReplies(t *testing.T) {
	f := setup(t, "codex")
	f.channel("one")
	i := f.question()
	other := f.ask(f.item("").N, strings.Repeat("Q", 4200))
	id := 41
	mockDelivery(t, func(_ context.Context, req telegramRequest) (int, int) { id++; return 200, id })
	for range 3 {
		f.sendPart()
	}
	f.ask(i.N, "Replaced?")
	f.sendPart()
	var notices []string
	mockSignals(t, func(ctx context.Context, method string, r signalRequest) string {
		switch method {
		case "answerCallbackQuery":
			notices = append(notices, r.Callback+" "+r.Text)
		case "sendMessage":
			notices = append(notices, fmt.Sprint(r.Reply.ID, " ", r.Text))
		case "setMessageReaction":
			notices = append(notices, fmt.Sprint(r.Message, " ", r.Reaction[0].Emoji))
		default:
			t.Fatal(method)
		}
		return ""
	})
	f.poll(0, strings.Join([]string{
		button(1, 41, "1"), button(2, 42, "0"), button(3, 44, "-1"), button(4, 44, "2"), button(5, 44, "bad"),
		strings.Replace(button(6, 44, "0"), `"id":19`, `"id":22`, 1),
		strings.Replace(button(7, 44, "0"), `"id":12`, `"id":23`, 1),
		strings.Replace(button(8, 44, "0"), "private", "group", 1),
		message(9, 50, "lost", `,"reply_to_message":{"message_id":3}`),
		message(10, 51, "late", `,"reply_to_message":{"message_id":41}`),
		button(11, 0, "0"),
	}, ","))
	f.signals()
	want := []string{"cb1 This question", "cb2 Invalid", "cb3 Invalid", "cb4 Invalid", "cb5 Invalid", "cb6 Use", "cb8 Use", "50 Unknown", "51 This question", "cb11 Use"}
	if len(notices) != len(want) || len(f.runs()) != 3 || f.state().Telegram.Offset != 12 {
		t.Fatal(notices, f.runs())
	}
	for j, prefix := range want {
		if !strings.HasPrefix(notices[j], prefix) {
			t.Fatal(notices)
		}
	}
	notices = nil
	f.poll(12, message(12, 52, "choice", `,"reply_to_message":{"message_id":42},"forward_origin":{"type":"user"}`)+","+button(13, 45, "0")+","+button(14, 45, "1")+","+
		message(15, 53, "", `,"voice":{}`)+","+message(16, 54, "", `,"photo":[{}]`)+","+message(17, 55, "", `,"document":{},"caption":"file"`)+","+
		message(18, 56, "", `,"pinned_message":{}`)+","+strings.Replace(message(19, 57, "", `,"voice":{}`), `"id":12`, `"id":23`, 1))
	f.signals()
	if len(notices) != 7 || notices[0] != "52 👀" || notices[1] != "cb13 " || notices[2] != "45 👀" || !strings.HasPrefix(notices[3], "cb14 This question") ||
		strings.Join(notices[4:], ",") != "53 Text only for now.,54 Text only for now.,55 Text only for now." {
		t.Fatal(notices)
	}
	for _, tc := range []struct {
		n, id int
		text  string
	}{{other.N, 52, botrun.Foreign("choice")}, {i.N, 45, "No"}} {
		item := f.show(tc.n)
		last := item.Events[len(item.Events)-1]
		r := f.load(botrun.Run{ID: last.Run})
		if last.Text != tc.text || r.Prompt != tc.text || r.Delivery.Message != int64(tc.id) || item.Status != "working" || r.Item != tc.n {
			t.Fatal(item, r)
		}
	}
}

func TestTelegramTyping(t *testing.T) {
	f := setup(t, "codex")
	f.channel("one")
	f.ready()
	f.occupy(true)
	f.poll(0, message(1, 20, "hello", ""))
	f.pulse()
	var wg sync.WaitGroup
	p := f.d.read()[0]
	p.h = f.d.homes[f.ID]
	calls := 0
	mockSignals(t, func(_ context.Context, method string, r signalRequest) string {
		if method != "sendChatAction" || r.Chat != 19 || r.Action != "typing" {
			t.Error(method, r)
		}
		calls++
		return ""
	})
	p.now = f.now
	p.typing(t.Context(), &wg)
	wg.Wait()
	if calls != 0 {
		t.Fatal("typing while queued")
	}
	f.now = f.now.Add(11 * time.Minute)
	f.occupy(false)
	f.pulse()
	p = f.d.read()[0]
	p.h = f.d.homes[f.ID]
	for _, tc := range []struct{ sec, want int }{{0, 1}, {4, 1}, {5, 2}, {595, 3}, {600, 3}, {601, 3}} {
		p.now = f.now.Add(time.Duration(tc.sec) * time.Second)
		p.typing(t.Context(), &wg)
		wg.Wait()
		if calls != tc.want || tc.sec == 0 && !p.h.feedback.next.Equal(f.now.Add(5*time.Second)) {
			t.Fatal(tc, calls)
		}
	}
}

func TestTelegramTypingRateLimit(t *testing.T) {
	f := setup(t, "codex")
	f.channel("one")
	f.ready()
	f.poll(0, message(1, 20, "hello", ""))
	f.pulse()
	p := f.d.read()[0]
	p.h = f.d.homes[f.ID]
	calls := 0
	mockSignals(t, func(context.Context, string, signalRequest) string {
		calls++
		return `{"error_code":429,"parameters":{"retry_after":90}}`
	})
	var wg sync.WaitGroup
	for _, tc := range []struct{ sec, want int }{{0, 1}, {5, 1}, {89, 1}, {90, 2}} {
		p.now = f.now.Add(time.Duration(tc.sec) * time.Second)
		p.typing(t.Context(), &wg)
		wg.Wait()
		if calls != tc.want {
			t.Fatal(tc, calls)
		}
	}
}

func TestTelegramFeedback(t *testing.T) {
	f := setup(t, "codex")
	f.channel("one")
	f.ready()
	var polls, eyes, typing, thumbs, sent, stopped atomic.Int32
	mockSignals(t, func(ctx context.Context, method string, r signalRequest) string {
		switch method {
		case "getUpdates":
			if polls.Add(1) == 1 {
				return `{"ok":true,"result":[` + message(7, 29, "hello", "") + `]}`
			}
			<-ctx.Done()
			stopped.Add(1)
		case "sendChatAction":
			typing.Add(1)
			<-ctx.Done()
			stopped.Add(1)
		case "setMessageReaction":
			if r.Chat != 19 || r.Message != 29 || len(r.Reaction) != 1 || r.Reaction[0].Type != "emoji" {
				t.Error("wrong reaction", r)
				return ""
			}
			switch r.Reaction[0].Emoji {
			case "👀":
				eyes.Add(1)
			case "👍":
				if sent.Load() != 2 {
					t.Error("thumb before final delivery")
				}
				thumbs.Add(1)
			default:
				t.Error("unexpected reaction")
			}
		case "sendMessage":
			if r.Chat != 19 || r.Reply.ID != 29 {
				t.Error("wrong reply address")
			}
			return fmt.Sprintf(`{"ok":true,"result":{"message_id":%d}}`, 100+sent.Add(1))
		default:
			t.Error(method)
		}
		return ""
	})
	ctx, stop := context.WithCancel(t.Context())
	tick := time.NewTicker(10 * time.Millisecond)
	done := make(chan struct{})
	go func() { defer close(done); f.d.loop(ctx, tick.C) }()
	defer func() { stop(); tick.Stop(); <-done }()
	eventually(t, func() bool {
		return eyes.Load() == 1 && typing.Load() == 1 && polls.Load() == 2 && len(f.adapter.launches) == 1
	})
	r := f.runs()[1]
	proc := take(t, f.adapter.launches)
	take(t, proc.inputs)
	proc.accept("p")
	proc.complete("p", longAnswer)
	eventually(t, func() bool { return thumbs.Load() == 1 })
	r = f.load(r)
	if d := r.Delivery; r.Status != "done" || d.Pending() || d.Parts[0].Attempts != 1 || d.Parts[1].MessageID != 102 || len(f.inbox()) != 0 {
		t.Fatal(r, d)
	}
	configureTelegram(t, f.Bot, bot.Telegram{})
	eventually(t, func() bool { return stopped.Load() == 2 })
	data, err := json.Marshal([]any{f.runs(), f.state(), string(f.published()), f.inbox()})
	check(t, err)
	if strings.Contains(string(data), testToken) || sent.Load() != 2 || eyes.Load() != 1 {
		t.Fatal("secret leaked or repeated delivery")
	}
}
