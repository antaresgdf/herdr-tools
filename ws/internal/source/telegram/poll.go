package telegram

import (
	"cmp"
	"context"
	"fmt"
	"strings"
	"time"
)

type Request struct {
	User int64     `json:"user"`
	Chat int64     `json:"chat"`
	Name string    `json:"name"`
	At   time.Time `json:"at"`
}

type Source struct {
	Status  string    `json:"status"`
	Message string    `json:"message,omitempty"`
	RetryAt time.Time `json:"retryAt,omitzero"`
}

type State struct {
	Source
	Binding string    `json:"binding"`
	Request Request   `json:"request,omitzero"`
	Offset  int64     `json:"offset,omitempty"`
	LastAt  time.Time `json:"lastAt,omitzero"`
	Backoff int       `json:"backoff,omitempty"`
}

type Message struct {
	ID   int64 `json:"message_id"`
	Date int64
	Text string
	From User
	Chat struct {
		ID   int64
		Type string
	}
	Forward *struct{} `json:"forward_origin"`
	ViaBot  *struct{} `json:"via_bot"`
	Reply   struct {
		ID int64 `json:"message_id"`
	} `json:"reply_to_message"`
	Voice, Document *struct{}
	Photo           []struct{}
}

type Update struct {
	ID       int64 `json:"update_id"`
	Message  Message
	Callback struct {
		ID, Data string
		From     User
		Message  Message
	} `json:"callback_query"`
}

func (s State) Gap(since, now time.Time) bool {
	last := cmp.Or(s.LastAt, since)
	return !last.IsZero() && now.Sub(last) >= 24*time.Hour
}

func (s *State) Failed(now time.Time, err error) {
	s.Backoff = min(300, max(1, 2*s.Backoff))
	delay := time.Duration(s.Backoff) * time.Second
	if api, ok := err.(*APIError); ok {
		delay = max(delay, api.RetryAfter)
	}
	s.RetryAt = now.Add(delay)
	if s.Status != "conflict" {
		s.Status, s.Message = "error", err.Error()
	}
}

func (c Client) Poll(ctx context.Context, s *State, since time.Time, now func() time.Time) []Update {
	offset := ""
	if s.Offset != 0 && !s.Gap(since, now()) {
		offset = fmt.Sprintf(`"offset":%d,`, s.Offset)
	}
	body := `{"timeout":50,` + offset + `"allowed_updates":["message","callback_query"]}`
	var updates []Update
	err := c.Call(ctx, "getUpdates", "application/json", strings.NewReader(body), &updates)
	if err != nil {
		s.Failed(now(), err)
		if api, ok := err.(*APIError); ok && api.Code == 409 {
			s.Status = "conflict"
			s.RetryAt = now().Add(max(5*time.Minute, api.RetryAfter))
			var hook struct{ URL string }
			switch err := c.Call(ctx, "getWebhookInfo", "application/json", nil, &hook); {
			case err != nil:
				if e, ok := err.(*APIError); ok && e.RetryAfter > 0 {
					if retry := now().Add(e.RetryAfter); retry.After(s.RetryAt) {
						s.RetryAt = retry
					}
				}
				s.Message = "Telegram conflict. Check for a webhook or another client."
			case hook.URL != "":
				s.Message = "Remove the active Telegram webhook manually."
			default:
				s.Message = "Another client may be polling Telegram. Stop it and try again."
			}
		}
		return nil
	}
	// A successful request confirms the previous batch, even if the new one is empty.
	s.Source, s.Backoff, s.LastAt, s.Offset = Source{Status: "ok"}, 0, now(), 0
	return updates
}

func (s *State) Register(updates []Update, since time.Time) {
	for _, u := range updates {
		s.Offset = u.ID + 1
		m := u.Message
		if m.Text == "/start" && m.Chat.Type == "private" && m.Date >= since.Unix() && m.From.ID != 0 {
			s.Request = Request{m.From.ID, m.Chat.ID, m.From.FirstName, time.Unix(m.Date, 0)}
		}
	}
}
