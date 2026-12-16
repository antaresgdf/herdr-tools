package daemon

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"herdr-tools/ws/internal/botitem"
	"herdr-tools/ws/internal/botrun"
	"herdr-tools/ws/internal/source/herdr"
	"herdr-tools/ws/internal/source/telegram"
)

type outgoing struct {
	id, binding string
	cancel      context.CancelFunc
	done        bool
	thumb       int64
	unsaved     *botrun.Delivery
	receipt     func() bool
}

// Reserve one delivery per home until its part is on disk.
func (p *batch) startDelivery(ctx context.Context) func() func() {
	r := p.outbound
	if r == nil {
		return nil
	}
	d := *r.Delivery
	p.feedback(ctx)
	ctx, cancel := context.WithCancel(ctx)
	q := &outgoing{id: r.ID, binding: d.Binding, cancel: cancel}
	p.h.sending = q
	return func() func() {
		defer cancel()
		token, err := p.telegramToken(ctx)
		var id int64
		if b, e := p.currentBot(); e != nil || !r.Allowed(p.Root, b) {
			return func() { q.done = true }
		}
		if err == nil {
			client, part := telegram.New(token), d.Next()
			if part.File == "" {
				id, err = telegram.SendMessage(ctx, client, d.Chat, d.Message, part.Text, part.Options)
			} else {
				id, err = telegram.SendDocument(ctx, client, d.Chat, d.Message, r.Attachment(p.Root, part.File))
			}
		}
		if err == nil || ctx.Err() == nil {
			at := p.Now()
			save := func() bool {
				delivered, saveErr := r.SaveAttempt(context.WithoutCancel(ctx), p.Bot, at, id, err)
				p.warn(saveErr)
				if delivered && r.Via == "telegram" {
					q.thumb = d.Message
				}
				return saveErr == nil
			}
			if !save() {
				if id != 0 {
					q.receipt = save
				} else {
					q.unsaved = d.Attempt(at, 0, err)
				}
			}
		}
		return func() { q.done = true }
	}
}

func (p *batch) currentDelivery(d botrun.Delivery) bool {
	return d.Bound(p.Telegram) && (d.Item == 0 || slices.ContainsFunc(p.items, d.Current))
}

func (p *batch) saveDelivery(r botrun.Run) {
	p.again = true
	p.steps = append(p.steps, func(ctx context.Context) error {
		return botrun.Save(context.WithoutCancel(ctx), p.Bot, r)
	})
}

func (p *batch) deliveries() {
	if _, err := os.Stat(filepath.Join(p.State, "pending.json")); err == nil && !p.h.inboxDown {
		p.steps = append(p.steps, func(ctx context.Context) error { return botrun.FlushInbox(ctx, p.Bot, p.warn) })
	}
	if q := p.h.sending; q != nil && q.done {
		if q.receipt != nil {
			p.steps = append(p.steps, func(context.Context) error {
				if q.receipt() {
					q.receipt, p.again = nil, true
				}
				return nil
			})
			return
		}
		if q.unsaved != nil {
			p.h.feedback.unsaved[q.id] = q.unsaved
		} else {
			delete(p.h.feedback.unsaved, q.id)
		}
		if q.thumb != 0 {
			p.react(q.thumb, "👍")
		}
		// This snapshot may have overlapped SaveAttempt.
		p.h.sending, p.again = nil, true
		return
	}
	retries := map[string]botrun.Run{}
	for _, r := range p.runs {
		if r.RetryOf != "" && r.EndedAt.IsZero() {
			retries[r.RetryOf] = r
		}
	}
	for _, r := range p.runs {
		// A live chat rechecks the binding on each transition. Saving
		// this snapshot could overwrite an acceptance or a final.
		if r.Delivery == nil || r.Status == "running" && r.Conversation != "" {
			continue
		}
		d := *r.Delivery
		if r.Via == "telegram" && r.OwnerEvent == nil && (r.Status == "queued" || r.Status == "waiting_limit") && !d.Bound(p.Telegram) {
			d.Canceled, r.Delivery = true, &d
			r.Status, r.Reason, r.EndedAt = "skipped", "canceled", p.now
			delete(p.s.Opening, r.ID)
			p.saveDelivery(r)
			p.apply(r.Replay(p.now))
			continue
		}
		if !d.Canceled && (!p.currentDelivery(d) || r.IsTidy() && !p.Telegram.Tidy) && (d.Next() != nil || len(d.Parts) == 0 && r.EndedAt.IsZero()) {
			if q := p.h.sending; q != nil && q.id == r.ID {
				q.cancel()
				p.h.sending = nil
			}
			d.Canceled, r.Delivery = true, &d
			p.saveDelivery(r)
			continue
		}
		if q := p.h.sending; q != nil && q.id == r.ID {
			continue
		}
		if f := p.h.feedback; f != nil && f.unsaved[r.ID] != nil && !d.Canceled {
			r.Delivery = f.unsaved[r.ID]
			d = *r.Delivery
			if !d.Pending() || p.now.Before(d.Next().NextAt) {
				pending := r
				p.steps = append(p.steps, func(ctx context.Context) error {
					if err := botrun.Save(ctx, p.Bot, pending); err == nil {
						delete(f.unsaved, pending.ID)
					} else {
						p.warn(err)
					}
					return nil
				})
			}
		}
		job := retries[r.ID]
		if r.DeliveryJob() && r.EndedAt.IsZero() {
			job = r
		}
		var failure string
		for i, part := range d.Parts {
			if !part.Failed() {
				continue
			}
			card := r.DeliveryFailure(i, p.now)
			if job.RetryOf == "" || part.FailedIn == job.ID {
				failure = card.Body
			}
			if _, ok := p.cards[card.ID]; !ok {
				p.steps = append(p.steps, func(ctx context.Context) error {
					return botrun.Post(ctx, p.Bot, card, p.warn)
				})
			}
		}
		if !d.Canceled && job.RetryOf != "" && d.Retry != job.ID {
			r.Delivery = d.Restart(job.ID)
			p.saveDelivery(r)
			continue
		}
		if d.Pending() {
			if job.Status == "queued" {
				job.Status, job.StartedAt = "running", p.now
				p.saveDelivery(job)
			} else if p.h.sending == nil && p.outbound == nil && !p.now.Before(d.Next().NextAt) {
				p.outbound = &r
			}
		} else if job.ID != "" {
			job.Status, job.EndedAt = "done", p.now
			if d.Canceled {
				job.Status, job.Reason = "skipped", "canceled"
			} else if failure != "" {
				job.Status, job.Reason = "error", failure
			}
			p.saveDelivery(job)
		}
	}
}

func (p *batch) notify(key, title, text string, item int, ask botitem.Ask) {
	t := p.Telegram
	q := botrun.Request{Bot: p.ID, Now: p.now, UUID: t.Binding + ":" + key, Job: "notify", Text: title}
	r := q.Queue().Run
	if slices.ContainsFunc(p.runs, func(prev botrun.Run) bool { return prev.ID == r.ID }) {
		return
	}
	r.Result.Text = text
	r.Delivery = &botrun.Delivery{Binding: t.Binding, Chat: t.Chat, Question: title, Item: item, AskedAt: ask.AskedAt}
	r.Delivery.Format(text, ask.Options)
	p.create(r)
}

func (p *batch) questions() {
	if p.Telegram.Owner == 0 {
		return
	}
	for _, i := range p.items {
		if i.Status == "needs_you" {
			key := mark(fmt.Sprintf("ask:%d", i.N), i.Ask.AskedAt)
			p.notify(key, i.Ask.Question, fmt.Sprintf("#%d %s\n%s", i.N, i.Title, i.Ask.Question), i.N, i.Ask)
		}
	}
}

func (p *batch) blocked(u herdr.Update, prev map[string]herdr.State) {
	if p.Telegram.Owner == 0 {
		return
	}
	for addr, t := range u.Terminals {
		s := p.s.LastState[addr]
		if t.State != "live" || t.Labels["herdr.bot.worker"] != p.ID || s.Status != "blocked" {
			continue
		}
		if prev[addr].Status == "blocked" && (u.Address != "" || s.Turn == prev[addr].Turn) {
			continue
		}
		if u.Type == "status" {
			s.Turn++ // hc publishes the new turn after the status.
		}
		key := fmt.Sprintf("blocked:%s:%d", addr, s.Turn)
		p.notify(key, "Terminal blocked", p.Name+" · "+addr+" waits for input.", 0, botitem.Ask{})
	}
}
