package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botrun"
	"herdr-tools/ws/internal/keychain"
	"herdr-tools/ws/internal/source/telegram"
)

func configureTelegram(t *testing.T, b bot.Bot, channel bot.Telegram) {
	lock, err := b.Lock(t.Context())
	check(t, err)
	defer lock.Close()
	b.Telegram = channel
	check(t, b.WriteJSON("bot.json", b))
}

type telegramHTTP func(*http.Request) (*http.Response, error)

func (fn telegramHTTP) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func TestTelegramLongPoll(t *testing.T) {
	f := setup(t, "codex")
	other, err := bot.New(t.Context(), f.Root, "scout", "Scout", "", f.Agent, bot.NoLaunch)
	check(t, err)
	configureTelegram(t, f.Bot, bot.Telegram{ID: 1, Binding: "first"})
	configureTelegram(t, other, bot.Telegram{ID: 2, Binding: "second"})
	var elapsed, calls, updates atomic.Int64
	f.d.Now = func() time.Time { return f.now.Add(time.Duration(elapsed.Load())) }
	old, transport := readToken, http.DefaultTransport
	defer func() { readToken, http.DefaultTransport = old, transport }()
	readToken = func(ctx context.Context, state string) (string, error) { return filepath.Base(state), nil }
	canceled := make(chan struct{}, 2)
	http.DefaultTransport = telegramHTTP(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/bot"+f.ID+"/getUpdates" {
			calls.Add(1)
			<-r.Context().Done()
			canceled <- struct{}{}
			return nil, r.Context().Err()
		}
		n := updates.Add(1)
		if n > 2 {
			<-r.Context().Done()
			return nil, r.Context().Err()
		}
		body := fmt.Sprintf(`{"ok":true,"result":[{"update_id":%d,"message":{"date":90,"text":"/start","from":{"id":%d},"chat":{"type":"private","id":%d}}}]}`, n, 19+n, 20+n)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	ctx, cancel := context.WithCancel(t.Context())
	tick := time.NewTicker(20 * time.Millisecond)
	done := make(chan struct{})
	go func() { defer close(done); f.d.loop(ctx, tick.C) }()
	defer func() { cancel(); tick.Stop(); <-done }()
	eventually(t, func() bool { return calls.Load() > 0 })
	elapsed.Store(int64(time.Minute))
	eventually(t, func() bool {
		var view struct {
			Daemon struct{ TickAt time.Time }
			Bots   []botView
		}
		check(t, json.Unmarshal(f.published(), &view))
		for _, b := range view.Bots {
			if b.ID == other.ID && b.Telegram.Request.User == 21 {
				return view.Daemon.TickAt.Equal(f.d.Now())
			}
		}
		return false
	})
	if calls.Load() != 1 {
		t.Fatal("overlapping polls")
	}
	configureTelegram(t, f.Bot, bot.Telegram{Binding: "new"})
	eventually(t, func() bool { return len(canceled) == 1 && calls.Load() == 2 })
	configureTelegram(t, f.Bot, bot.Telegram{})
	eventually(t, func() bool { return len(canceled) == 2 && f.state().Telegram == (telegram.State{}) })
	if len(f.runs()) != 0 {
		t.Fatal("unexpected job")
	}
}

func TestTelegramUnrelatedHome(t *testing.T) {
	f := setup(t, "codex")
	f.channel("one")
	f.ready()
	dir := filepath.Join(f.Root, "bots/broken")
	check(t, os.Mkdir(dir, 0700))
	check(t, os.WriteFile(filepath.Join(dir, "bot.json"), []byte("{"), 0600))
	f.poll(0, message(1, 1, "request", ""))
	f.pulse()
	if len(f.sent) != 1 {
		t.Fatal(f.state().Telegram)
	}
}

func TestTelegramDuplicate(t *testing.T) {
	f := setup(t, "codex")
	first, err := bot.New(t.Context(), f.Root, "scout", "Scout", "", f.Agent, bot.NoLaunch)
	check(t, err)
	configureTelegram(t, first, bot.Telegram{ID: 88, Binding: "one", Owner: 12, Chat: 19, Since: f.now.Add(-time.Hour)})
	configureTelegram(t, f.Bot, bot.Telegram{ID: 88, Binding: "two", Owner: 12, Chat: 19, Since: f.now.Add(-time.Minute)})
	f.pulse()
	f.poll(0, message(1, 1, "request", fmt.Sprintf(`,"date":%d`, f.now.Unix())))
	f.pulse()
	var view struct {
		Daemon struct {
			Sources struct{ Telegram map[string]telegram.Source }
		}
	}
	check(t, json.Unmarshal(f.published(), &view))
	s := view.Daemon.Sources.Telegram[f.ID]
	if len(f.runs()) != 0 || s.Status != "error" || !strings.Contains(s.Message, first.Name) || view.Daemon.Sources.Telegram[first.ID].Status != "ok" {
		t.Fatal(view, f.runs())
	}
}

func TestTelegramRecovery(t *testing.T) {
	f := setup(t, "codex")
	configureTelegram(t, f.Bot, bot.Telegram{Binding: "one"})
	f.pulse()
	apply := func(source telegram.Source) {
		s := f.state().Telegram
		s.Source = source
		if s.Status == "ok" {
			s.LastAt = f.now
		}
		f.d.homes[f.ID].telegram = &telegramPoll{state: s, done: true, cancel: func() {}}
		f.pulse()
	}
	conflict := telegram.Source{Status: "conflict", Message: "Check for a webhook.", RetryAt: f.now.Add(5 * time.Minute)}
	s := f.state().Telegram
	s.Source = conflict
	f.d.homes[f.ID].telegram = &telegramPoll{state: s, done: true}
	f.step(1)
	if len(f.inbox()) != 1 || f.state().Telegram.Status != "ok" {
		t.Fatal("expected a card before the checkpoint")
	}
	f.restart()
	f.pulse()
	apply(conflict)
	f.restart()
	f.pulse()
	var v struct {
		Daemon struct {
			Sources struct{ Telegram map[string]telegram.Source }
		}
	}
	check(t, json.Unmarshal(f.published(), &v))
	if s := v.Daemon.Sources.Telegram[f.ID]; s.Status != "conflict" || s.Message != conflict.Message || !s.RetryAt.Equal(conflict.RetryAt) {
		t.Fatal(s)
	}
	p := f.d.read()[0]
	p.h, p.now = f.d.homes[f.ID], f.now.Add(299*time.Second)
	if p.startTelegram(t.Context()) != nil {
		t.Fatal("ignored retryAt")
	}
	f.now = conflict.RetryAt
	apply(conflict)
	if cards := f.inbox(); len(cards) != 1 || cards[0].Body != conflict.Message || cards[0].Kind != "error" {
		t.Fatal(cards)
	}
	apply(telegram.Source{Status: "ok"})
	apply(conflict)
	if len(f.inbox()) != 2 {
		t.Fatal("new conflict suppressed")
	}
	configureTelegram(t, f.Bot, bot.Telegram{Binding: "two"})
	f.restart()
	f.pulse()
	if s := f.state().Telegram; s.Status != "ok" || !s.RetryAt.IsZero() || s.Binding != "two" {
		t.Fatal(s)
	}
}

func TestTelegramBeforeHerdrSnapshot(t *testing.T) {
	f := setup(t, "codex")
	r := f.queue("")
	r.Status, r.EndedAt = "error", f.now
	check(t, botrun.Save(t.Context(), f.Bot, r))
	configureTelegram(t, f.Bot, bot.Telegram{Binding: "one"})
	f.step(-1)
	if !f.d.homes[f.ID].recovered || f.d.terms != nil || f.state().LastState != nil || f.state().Telegram.Binding != "one" {
		t.Fatal("chat and Telegram replay must leave the worker baseline unset")
	}
	f.pulse()
	if cards := f.inbox(); len(cards) != 1 || cards[0].ID != r.ID {
		t.Fatal(cards)
	}
}

func TestTelegramChannels(t *testing.T) {
	f := setup(t, "codex")
	type view struct{ Bots []botView }
	var expected view
	data, err := os.ReadFile("../../../mods/herdr-bots/fixtures/status.json")
	check(t, err)
	check(t, json.Unmarshal(data, &expected))
	for _, row := range expected.Bots[:2] {
		tg := row.Telegram
		tg.Storage = keychain.Storage()
		configureTelegram(t, f.Bot, tg.Telegram)
		f.pulse()
		s := f.state().Telegram
		if s.Offset != 0 || s.Request.User != 0 {
			t.Fatal("previous connection survived")
		}
		if tg.Request.User != 0 {
			s.Request, s.Offset = tg.Request, 120
			f.d.homes[f.ID].telegram = &telegramPoll{state: s, done: true, cancel: func() {}}
			f.pulse()
			f.restart()
			f.pulse()
		}
		var got view
		check(t, json.Unmarshal(f.published(), &got))
		if got.Bots[0].Telegram != tg {
			t.Fatal(got.Bots[0].Telegram, tg)
		}
	}
	configureTelegram(t, f.Bot, bot.Telegram{Binding: "fresh"})
	f.restart()
	f.pulse()
	if s := f.state().Telegram; s.Offset != 0 || s.Request.User != 0 {
		t.Fatal("stale request", s)
	}
}
