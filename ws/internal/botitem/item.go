package botitem

import (
	"cmp"
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botrun/records"
)

var ErrTerminal = errors.New("run this command during a bot turn")
var ErrOwner = errors.New("only the owner can answer an item")

type Change struct {
	Event
	Chat                          Chat
	Title, Description, DoneMeans string
	Status, Option, AskedAt, Via  string
	Ask                           Ask
	Waiting                       Waiting
	Link                          Link
}

func (i *Item) Record(e Event) {
	i.UpdatedAt = e.At
	i.Events = append(i.Events, e)
}

func blank(s string) bool { return strings.TrimSpace(s) == "" }

func (i *Item) Apply(c Change) error {
	e := c.Event
	if e.At.IsZero() {
		e.At = time.Now()
	}
	reopen := i.Closed() && e.Kind == "set" && c.Status == "working"
	if e.By != "bot" && (e.Kind == "add" || e.Kind == "link" || e.Kind == "set" && !reopen) {
		return ErrTerminal
	}
	switch e.Kind {
	case "add":
		if blank(c.Title) || blank(c.DoneMeans) {
			return bot.ArgumentError("item add needs -title and -done-means")
		}
		i.CreatedAt, i.Chat, i.Title, i.Description, i.DoneMeans = e.At, c.Chat, c.Title, c.Description, c.DoneMeans
		e.Text = i.Title
	case "link":
		if blank(c.Link.Ref) {
			return bot.ArgumentError("provide one item link")
		}
		i.Links = append(i.Links, c.Link)
		e.Text = c.Link.Kind + " " + c.Link.Ref
	case "comment":
		if blank(e.Text) {
			return bot.ArgumentError("item comment needs -text")
		}
	case "set":
		if i.Closed() && !reopen {
			return bot.ArgumentError("reopen the item with -status working")
		}
		a, w := c.Ask, c.Waiting
		if c.Status != "needs-you" && (a.Question != "" || len(a.Options) > 0 || a.Recommended != "") ||
			c.Status != "waiting" && w != (Waiting{}) {
			return bot.ArgumentError("question and wait flags require the matching status")
		}
		switch c.Status {
		case "needs-you":
			if blank(a.Question) || len(a.Options) == 0 || slices.ContainsFunc(a.Options, blank) ||
				a.Recommended != "" && !slices.Contains(a.Options, a.Recommended) {
				return bot.ArgumentError("provide -ask and -option, with -recommended from the options")
			}
			c.Status, a.AskedAt = "needs_you", e.At
			e.Text = strings.TrimSpace(a.Question + "\n" + e.Text)
		case "waiting":
			if blank(w.Note) || blank(w.Wake) {
				return bot.ArgumentError("waiting needs -note and -wake")
			}
			e.Text = strings.TrimSpace(w.Note + "\n" + e.Text)
		case "planned", "working":
		default:
			return bot.ArgumentError("use -status planned, working, waiting or needs-you")
		}
		i.Status, i.Ask, i.Waiting = c.Status, a, w
		i.ClosedAt, i.CloseNote = time.Time{}, ""
		e.Kind = i.Status
	case "answer":
		if e.By != "owner" {
			return ErrOwner
		}
		if c.AskedAt == "" && c.Via != "terminal" {
			return bot.ArgumentError("item answer needs -asked-at from the question")
		}
		if i.Status != "needs_you" || c.AskedAt != "" && c.AskedAt != i.Ask.AskedAt.Format(time.RFC3339Nano) {
			return bot.ArgumentError("Question changed")
		}
		if c.Option != "" && !slices.Contains(i.Ask.Options, c.Option) || c.Option == "" && e.Text == "" {
			return bot.ArgumentError("provide one of the current -option values or a non-empty -text")
		}
		e.Text = cmp.Or(c.Option, e.Text)
		i.Status, i.Ask = "working", Ask{}
	case "done", "cancel":
		if i.Closed() {
			return bot.ArgumentError("item already closed")
		}
		i.Status = "done"
		if e.Kind == "cancel" {
			if blank(e.Text) {
				return bot.ArgumentError("item cancel needs -reason")
			}
			i.Status = "canceled"
		}
		i.ClosedAt, i.CloseNote, i.Ask, i.Waiting = e.At, e.Text, Ask{}, Waiting{}
	}
	i.Record(e)
	return nil
}

// WriteRun publishes a new owner request under Update's locks.
func (e Event) WriteRun(root string, record any) error {
	return write(root, filepath.Join(root, "state/runs", e.Run+".json"), record)
}

// A run can also have an owner request, worker report or limit wait events.
func (i Item) HasEvent(e Event) bool {
	return slices.ContainsFunc(i.Events, func(prev Event) bool {
		return prev.Run == e.Run && prev.Kind == e.Kind && prev.By == e.By
	})
}

func PostResult(ctx context.Context, b bot.Bot, n int, e Event) error {
	_, err := Update(ctx, b, n, func(i *Item) error {
		if i.HasEvent(e) {
			return ErrUnchanged
		}
		i.Record(e)
		return nil
	})
	return err
}

// A zero deadline releases only this run's wait.
func LimitWait(ctx context.Context, b bot.Bot, n int, run string, since time.Time, deadline func() (time.Time, error)) error {
	_, err := Update(ctx, b, n, func(i *Item) error {
		until, err := deadline()
		if err != nil {
			return err
		}
		own := i.Status == "waiting" && i.Waiting.Wake == run
		if until.IsZero() {
			if !own {
				return ErrUnchanged
			}
			i.Status, i.Waiting = "working", Waiting{}
		} else {
			note := "Usage limit resets at " + until.Format(time.RFC3339Nano)
			if own {
				if i.Waiting.Note == note {
					return ErrUnchanged
				}
			} else if i.Status != "working" || slices.ContainsFunc(i.Events, func(e Event) bool {
				return e.Run == run && e.Kind == "waiting" && !e.At.Before(since)
			}) {
				return ErrUnchanged
			}
			i.Status, i.Waiting = "waiting", Waiting{Wake: run, Note: note}
		}
		i.Record(Event{At: time.Now(), By: "herdr", Kind: i.Status, Run: run, Text: i.Waiting.Note})
		return nil
	})
	return err
}

// Resume is called with write.lock held when an automation loses its item.
func Resume(ctx context.Context, b bot.Bot, n int, rule string) error {
	root := filepath.Dir(filepath.Dir(b.Home))
	return locked(ctx, root, func() error {
		i, err := Show(root, b.ID, n)
		if err != nil || i.Status != "waiting" {
			return err
		}
		e := Event{At: time.Now(), By: "herdr", Kind: "working", Text: rule}
		if wake := i.Waiting.Wake; wake != rule {
			if !strings.HasPrefix(wake, "r_") {
				return nil
			}
			var r struct{ Automation string }
			if err := records.Load(root, wake, &r); err != nil || r.Automation != rule {
				return err
			}
			e.Run = wake
		}
		i.Status, i.Waiting = "working", Waiting{}
		i.Record(e)
		return write(root, path(root, n), i)
	})
}
