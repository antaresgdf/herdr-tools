package botrun

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botitem"
	"herdr-tools/ws/internal/source/telegram"
)

type Delivery struct {
	Binding  string    `json:"binding"`
	Chat     int64     `json:"chat"`
	Message  int64     `json:"message,omitempty"`
	Question string    `json:"question"`
	Item     int       `json:"item,omitempty"`
	AskedAt  time.Time `json:"askedAt,omitzero"`
	Parts    []Part    `json:"parts,omitempty"`
	Retry    string    `json:"retry,omitempty"`
	Canceled bool      `json:"canceled,omitempty"`
}

type Part struct {
	Text      string    `json:"text,omitempty"`
	File      string    `json:"file,omitempty"`
	Options   []string  `json:"options,omitempty"`
	Attempts  int       `json:"attempts,omitempty"`
	NextAt    time.Time `json:"nextAt,omitzero"`
	Error     string    `json:"error,omitempty"`
	Permanent bool      `json:"permanent,omitempty"`
	FailedIn  string    `json:"failedIn,omitempty"`
	SentAt    time.Time `json:"sentAt,omitzero"`
	MessageID int64     `json:"messageId,omitempty"`
}

func (r *Run) route(t bot.Telegram) {
	if r.Delivery != nil {
		return
	}
	question := r.Prompt
	if r.Source == "job" {
		question = strings.TrimPrefix(question, "run\n")
	}
	if r.IsTidy() && !r.Slot.IsZero() && t.Tidy {
		question = "Nightly tidy-up"
	} else if r.ResultsTo != "telegram" {
		return
	}
	r.Delivery = &Delivery{Binding: t.Binding, Chat: t.Chat, Question: question, Canceled: t.Owner == 0}
}

func (r Run) DeliveryText() string {
	if r.IsTidy() {
		return r.Tidy.Review.Summary
	}
	return r.Result.Text
}

func (r Run) Attachment(root, file string) string {
	return filepath.Join(root, "state/runs", r.ID, "files", file)
}

func (d *Delivery) Format(text string, options []string) {
	for _, html := range telegram.Format(text) {
		d.Parts = append(d.Parts, Part{Text: html})
	}
	if len(d.Parts) != 0 {
		d.Parts[len(d.Parts)-1].Options = options
	}
}

func (r *Run) prepareDelivery(root string, t bot.Telegram) {
	if r.Delivery == nil || len(r.Delivery.Parts) != 0 {
		return
	}
	d := *r.Delivery
	r.Delivery = &d
	if !d.Bound(t) || r.IsTidy() && !t.Tidy {
		d.Canceled = true
		if d.Chat == 0 && r.ResultsTo == "telegram" && r.Status == "done" && r.Result.Text != "NO_REPLY" {
			d.Parts = []Part{{Permanent: true, Error: "Telegram was not connected when the run was queued"}}
		}
		return
	}
	if r.Status != "done" || r.Result.Text == "NO_REPLY" {
		return
	}
	d.Format(r.DeliveryText(), nil)
	for _, file := range r.Result.Files {
		p := Part{File: file}
		info, err := os.Stat(r.Attachment(root, file))
		if err == nil {
			err = telegram.CheckDocument(info)
		}
		if err != nil {
			p.Permanent, p.Error = true, err.Error()
		}
		d.Parts = append(d.Parts, p)
	}
	if len(d.Parts) == 0 {
		d.Parts = []Part{{Permanent: true, Error: "No visible text or attachments"}}
	}
}

func (d Delivery) Bound(t bot.Telegram) bool {
	return !d.Canceled && t.Owner != 0 && d.Binding == t.Binding && d.Chat == t.Chat
}

func (d Delivery) Current(i botitem.Item) bool {
	return i.N == d.Item && i.Status == "needs_you" && i.Ask.AskedAt.Equal(d.AskedAt)
}

func (r Run) Allowed(root string, b bot.Bot) bool {
	d := r.Delivery
	if !d.Bound(b.Telegram) || r.IsTidy() && !b.Telegram.Tidy {
		return false
	}
	if d.Item == 0 {
		return true
	}
	i, err := botitem.Show(root, b.ID, d.Item)
	return err == nil && d.Current(i)
}

var delays = [...]time.Duration{1, 5, 15, 30, 60}

func (p Part) Failed() bool {
	return p.Permanent || p.MessageID == 0 && p.Attempts > len(delays)
}

func (d Delivery) Next() *Part {
	for i := range d.Parts {
		if p := &d.Parts[i]; p.MessageID == 0 && !p.Permanent {
			return p
		}
	}
	return nil
}

func (d Delivery) Pending() bool {
	p := d.Next()
	return !d.Canceled && p != nil && !p.Failed()
}

func (r Run) RetryCard(root string, b bot.Bot) string {
	if r.Bot != b.ID || r.Delivery == nil || !r.Allowed(root, b) {
		return ""
	}
	for i, p := range r.Delivery.Parts {
		if !p.Permanent && p.Failed() {
			return r.DeliveryFailure(i, time.Time{}).ID
		}
	}
	return ""
}

// Retry preserves the server's deadline, including after the sixth failure.
func (d Delivery) Restart(id string) *Delivery {
	d.Parts, d.Retry = slices.Clone(d.Parts), id
	p := d.Next()
	p.Attempts, p.Error, p.FailedIn = 0, "", ""
	return &d
}

func (d Delivery) Attempt(at time.Time, id int64, err error) *Delivery {
	d.Parts = slices.Clone(d.Parts)
	p := d.Next()
	p.Attempts++
	p.NextAt = time.Time{}
	if err == nil {
		p.SentAt, p.MessageID, p.Error = at, id, ""
		return &d
	}
	p.Error = err.Error()
	var delay time.Duration
	var failure *telegram.SendError
	if errors.As(err, &failure) {
		p.Permanent, delay = failure.Permanent, failure.RetryAfter
	}
	if p.Failed() {
		p.FailedIn = d.Retry
	} else {
		delay = max(delay, delays[p.Attempts-1]*time.Minute)
	}
	if delay > 0 {
		p.NextAt = at.Add(delay)
	}
	return &d
}

func (r Run) DeliveryFailure(index int, at time.Time) Card {
	p := r.Delivery.Parts[index]
	cycle := cmp.Or(p.FailedIn, r.ID)
	label := cmp.Or(p.File, fmt.Sprintf("Part %d", index+1))
	return Card{ID: fmt.Sprintf("delivery_%s_%d", cycle, index), Bot: r.Bot, Run: r.ID, At: at,
		Kind: "delivery_failed", Title: "Telegram delivery failed", Body: label + ": " + p.Error}
}
