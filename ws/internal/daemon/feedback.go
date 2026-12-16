package daemon

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"herdr-tools/ws/internal/botrun"
	"herdr-tools/ws/internal/source/telegram"
)

type feedback struct {
	binding string
	ctx     context.Context
	cancel  context.CancelFunc
	next    time.Time
	retryAt atomic.Pointer[time.Time]
	unsaved map[string]*botrun.Delivery
}

func (p *batch) feedback(ctx context.Context) *feedback {
	if p.h.feedback == nil {
		ctx, cancel := context.WithCancel(ctx)
		p.h.feedback = &feedback{binding: p.Telegram.Binding, ctx: ctx, cancel: cancel, unsaved: map[string]*botrun.Delivery{}}
	}
	return p.h.feedback
}

func (p *batch) signal(wg *sync.WaitGroup, send func(context.Context, telegram.Client)) {
	f := p.h.feedback
	if f == nil || f.binding != p.Telegram.Binding {
		return
	}
	wg.Go(func() {
		token, err := readToken(f.ctx, p.State)
		if err != nil {
			return
		}
		if b, err := p.currentBot(); err == nil && b.Telegram.Binding == f.binding {
			send(f.ctx, telegram.New(token))
		}
	})
}

func (p *batch) typing(ctx context.Context, wg *sync.WaitGroup) {
	if p.Telegram.Owner == 0 {
		return
	}
	f := p.feedback(ctx)
	if retry := f.retryAt.Load(); retry != nil && retry.After(f.next) {
		f.next = *retry
	}
	if p.now.Before(f.next) {
		return
	}
	f.next = time.Time{}
	for _, r := range p.runs {
		if r.Via == "telegram" && r.Delivery.Bound(p.Telegram) && r.Status == "running" && p.now.Sub(r.SendingAt) < 10*time.Minute {
			f.next = p.now.Add(5 * time.Second)
			p.signal(wg, func(ctx context.Context, c telegram.Client) {
				if e, ok := c.Typing(ctx, p.Telegram.Chat).(*telegram.APIError); ok && e.RetryAfter > 0 {
					f.retryAt.Store(new(p.Now().Add(e.RetryAfter)))
				}
			})
			return
		}
	}
}

func (p *batch) react(message int64, emoji string) {
	p.signals = append(p.signals, func(ctx context.Context, c telegram.Client) {
		c.React(ctx, p.Telegram.Chat, message, emoji)
	})
}

func (p *batch) respond(callback string, message int64, problem string) {
	if callback != "" {
		p.signals = append(p.signals, func(ctx context.Context, c telegram.Client) {
			c.AnswerCallback(ctx, callback, problem)
		})
	} else if problem != "" {
		p.signals = append(p.signals, func(ctx context.Context, c telegram.Client) {
			_, _ = telegram.SendMessage(ctx, c, p.Telegram.Chat, message, problem, nil)
		})
	}
	if problem == "" {
		p.react(message, "👀")
	}
}
