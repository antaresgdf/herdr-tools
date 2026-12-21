package daemon

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"herdr-tools/ws/internal/automation"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botitem"
	"herdr-tools/ws/internal/botrun"
	"herdr-tools/ws/internal/keychain"
	"herdr-tools/ws/internal/source/telegram"
)

type telegramPoll struct {
	state   telegram.State
	updates []telegram.Update
	owner   int64
	cancel  context.CancelFunc
	done    bool
}

var readToken = keychain.Read

func (p *batch) telegramToken(ctx context.Context) (string, error) {
	if err := p.CheckTelegram(p.Telegram.ID); err != nil {
		return "", err
	}
	return readToken(ctx, p.State)
}

func (q *telegramPoll) current(t bot.Telegram) bool {
	// Keep the cursor of a batch already ignored before owner confirmation.
	return q.state.Binding == t.Binding && (q.owner == t.Owner || q.done && q.state.LastAt.Before(t.Since))
}

func (p *batch) startTelegram(ctx context.Context) func() func() {
	s := p.s.Telegram
	if p.err != nil || p.skip || p.again || p.h.telegram != nil || p.Telegram.Binding == "" ||
		p.now.Before(s.RetryAt) {
		return nil
	}
	ctx, cancel := context.WithCancel(ctx)
	q := &telegramPoll{state: s, owner: p.Telegram.Owner, cancel: cancel}
	p.h.telegram = q
	return func() func() {
		defer cancel()
		token, err := p.telegramToken(ctx)
		var updates []telegram.Update
		if err != nil {
			s.Failed(p.Now(), err)
			if _, duplicate := errors.AsType[bot.ArgumentError](err); duplicate {
				s.Status, s.Message = "error", err.Error()
			}
		} else if b, err := p.currentBot(); err == nil && b.Telegram.Binding == s.Binding && b.Telegram.Owner == q.owner {
			updates = telegram.New(token).Poll(ctx, &s, p.Telegram.Since, p.Now)
			if q.owner == 0 {
				s.Register(updates, p.Telegram.Since)
				updates = nil
			}
		}
		return func() { q.state, q.updates, q.done = s, updates, true }
	}
}

func (s *state) syncTelegram(t bot.Telegram) bool {
	prev := s.Telegram
	if prev.Binding != t.Binding {
		s.Telegram = telegram.State{Binding: t.Binding}
		if t.Binding != "" {
			s.Telegram.Status = "ok"
		}
	}
	if t.Owner != 0 {
		s.Telegram.Request = telegram.Request{}
	}
	return prev != s.Telegram
}

func (p *batch) applyTelegram() bool {
	q := p.h.telegram
	if q == nil || !q.done || p.again {
		return false
	}
	if p.h.sending != nil {
		for _, u := range q.updates {
			if u.Callback.ID != "" || u.Message.Reply.ID != 0 {
				return false // Wait for the message ID and a fresh run snapshot.
			}
		}
	}
	prev := p.s.Telegram
	if prev.Status != "conflict" && q.state.Status == "conflict" {
		id := mark("telegram_409_"+prev.Binding, prev.LastAt)
		card := botrun.Card{Bot: p.ID, ID: id, At: p.now, Kind: "error", Title: "Telegram conflict", Body: q.state.Message}
		p.steps = append(p.steps, func(ctx context.Context) error { return botrun.Post(ctx, p.Bot, card, p.warn) })
	}
	at := p.now
	if q.state.Status == "ok" {
		at = q.state.LastAt
	}
	if prev.Gap(p.Telegram.Since, at) {
		id := mark("telegram_"+prev.Binding, cmp.Or(prev.LastAt, p.Telegram.Since))
		card := botrun.Card{Bot: p.ID, ID: id, At: p.now, Kind: "error", Title: "Telegram offline for 24 hours",
			Body: "Telegram may have dropped messages. Check your chat for unanswered requests."}
		if _, posted := p.cards[id]; !posted {
			p.steps = append(p.steps, func(ctx context.Context) error { return botrun.Post(ctx, p.Bot, card, p.warn) })
		}
		if q.state.Status == "ok" {
			q.state.Message = card.Body
		}
	}
	p.s.Telegram, p.h.telegram = q.state, nil
	p.s.syncTelegram(p.Telegram)
	for _, u := range q.updates {
		p.steps = append(p.steps, func(ctx context.Context) error {
			if err := p.receive(ctx, u); err != nil {
				return errors.Join(err, p.checkpoint(ctx))
			}
			p.s.Telegram.Offset = u.ID + 1
			return nil
		})
	}
	return true
}

func (p *batch) replyTo(id int64) (*botrun.Delivery, []string, string) {
	for _, r := range p.runs {
		d := r.Delivery
		if d == nil || !d.Bound(p.Telegram) {
			continue
		}
		for _, part := range d.Parts {
			if part.MessageID == id {
				return d, part.Options, r.Conversation
			}
		}
	}
	return nil, nil, ""
}

func (p *batch) recoverOwner(ctx context.Context, r botrun.Run) error {
	_, err := botitem.Update(ctx, p.Bot, r.Item, func(i *botitem.Item) error {
		e := *r.OwnerEvent
		if i.HasEvent(e) {
			return botitem.ErrUnchanged
		}
		closing := e.Kind == "done" || e.Kind == "cancel"
		if e.Kind == "answer" && !r.AskedAt.Equal(i.Ask.AskedAt) || closing && i.Closed() {
			i.Record(e)
			return nil
		}
		if err := i.Apply(botitem.Change{Event: e, Via: r.Via, AskedAt: r.AskedAt.Format(time.RFC3339Nano)}); err != nil {
			return err
		}
		if closing {
			_, err := automation.CancelOnce(p.Bot, i.N)
			return err
		}
		return nil
	})
	return err
}

func (p *batch) receive(ctx context.Context, u telegram.Update) error {
	t, m, cb := p.Telegram, u.Message, u.Callback
	from, reply := m.From.ID, m.Reply.ID
	if cb.ID != "" {
		m, from, reply = cb.Message, cb.From.ID, cb.Message.ID
	}
	if from != t.Owner || cb.ID == "" && m.Date < t.Since.Unix() {
		return nil
	}
	if m.Chat.Type != "private" || m.Chat.ID != t.Chat || m.ID == 0 {
		if cb.ID != "" {
			p.respond(cb.ID, 0, "Use the question in your connected private chat.")
		}
		return nil
	} else if cb.ID == "" && m.Text == "" {
		if m.Voice != nil || len(m.Photo) != 0 || m.Document != nil {
			p.respond("", m.ID, "Text only for now.")
		}
		return nil
	}
	d := &botrun.Delivery{Binding: t.Binding, Chat: t.Chat, Message: m.ID, Question: m.Text}
	text := m.Text
	if m.Forward != nil || m.ViaBot != nil {
		text = botrun.Foreign(text)
	}
	conversation := p.s.MainConversation
	if reply != 0 {
		q, options, original := p.replyTo(reply)
		conversation = original
		if q == nil || q.Item == 0 && (cb.ID != "" || p.s.Conversations[conversation].ID == "") {
			p.respond(cb.ID, m.ID, "Unknown or expired question. Send a separate message.")
			return nil
		}
		if q.Item != 0 {
			ch := botitem.Change{Event: botitem.Event{By: "owner", Kind: "answer", Text: text},
				Via: "telegram", AskedAt: q.AskedAt.Format(time.RFC3339Nano)}
			if cb.ID != "" {
				index, err := strconv.Atoi(cb.Data)
				if err != nil || index < 0 || index >= len(options) || strconv.Itoa(index) != cb.Data {
					p.respond(cb.ID, m.ID, "Invalid choice. Use a button on the current question.")
					return nil
				}
				ch.Option = options[index]
			}
			d.Question = q.Question
			_, err := botitem.Update(ctx, p.Bot, q.Item, func(i *botitem.Item) error {
				return botrun.OwnerAction(p.Root, p.Bot, i, ch, d)
			})
			if _, rejected := errors.AsType[bot.ArgumentError](err); rejected {
				p.respond(cb.ID, m.ID, "This question has changed or was already answered.")
				return nil
			}
			if err == nil {
				p.respond(cb.ID, m.ID, "")
			}
			return err
		}
	}
	key := fmt.Sprintf("telegram:%d:%d", t.ID, u.ID)
	r := botrun.Request{Bot: p.ID, Conversation: conversation, UUID: key, Now: p.Now(), Profile: p.Agent, Via: "telegram", Text: text}.Queue().Run
	r.Delivery = d
	created, err := botrun.Create(ctx, p.Bot, r)
	if created {
		problem := ""
		if c := p.s.Conversations[conversation]; !botrun.Hold(p.runs, c.ID, c.PausedAt).IsZero() {
			problem = "Message queued. This chat's queue is paused. Resume it in Herdr."
		}
		p.respond("", m.ID, problem)
	}
	return err
}
