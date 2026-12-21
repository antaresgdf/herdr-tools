package botrun

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botitem"
	"herdr-tools/ws/internal/botrun/records"
)

func (r Run) locked(ctx context.Context, b bot.Bot, fn func(string, bot.Bot) error) error {
	return r.withCurrentBot(ctx, b, func(root string, current bot.Bot) error {
		return records.Guard(root, syscall.LOCK_SH, func() error { return fn(root, current) })
	})
}

func (r Run) withCurrentBot(ctx context.Context, b bot.Bot, fn func(string, bot.Bot) error) error {
	f, err := b.Lock(ctx)
	if err != nil {
		return err
	}
	defer f.Close()
	root := filepath.Dir(filepath.Dir(b.Home))
	current, err := bot.Load(root, b.Slug)
	if err != nil {
		return err
	}
	if current.ID != b.ID || r.Bot != b.ID {
		return errors.New("run and home bot UUIDs do not match")
	}
	if b.Guard != nil {
		if err := b.Guard.Check(current); err != nil {
			return err
		}
	}
	return fn(root, current)
}

// Create returns false without replacing an existing run.
func Create(ctx context.Context, b bot.Bot, r Run) (bool, error) {
	_, created, err := Enqueue(ctx, b, r)
	return created, err
}

// Enqueue copies the files and returns the existing ID for a repeat of the same input.
func Enqueue(ctx context.Context, b bot.Bot, r Run, files ...string) (string, bool, error) {
	created := false
	err := r.locked(ctx, b, func(root string, current bot.Bot) error {
		if r.Conversation == "" && (r.MessageID != "" || current.Trusted() && (r.RunsIn == "chat" || r.RunsIn == "new")) {
			return bot.ArgumentError("missing conversation")
		}
		if r.RunsIn == "worker" && b.Guard != nil {
			item, err := botitem.Show(root, b.ID, r.Item)
			if err != nil {
				return err
			}
			r.Conversation = item.Chat.Conversation
		}
		if r.IsTidy() {
			if err := current.CheckTidy(); err != nil {
				return bot.ArgumentError(err.Error())
			}
		} else if r.RunsIn != "" && r.Agent.Agent != "" {
			if err := r.Agent.Require(agent.InteractiveRole(r.RunsIn)); err != nil {
				return bot.ArgumentError(err.Error())
			}
		}
		if r.Via == "telegram" && !r.Delivery.Bound(current.Telegram) {
			return nil
		}
		if r.RetryOf != "" {
			runs, err := List(root)
			if err != nil {
				return err
			}
			valid := false
			for _, prev := range runs {
				if prev.ID == r.RetryOf {
					valid = prev.RetryCard(root, current) != ""
				}
				if prev.Bot != r.Bot || !prev.EndedAt.IsZero() {
					continue
				}
				if r.RetryOf == prev.RetryOf {
					return bot.ArgumentError("Telegram retry already queued")
				}
			}
			if !valid {
				return bot.ArgumentError("no retryable Telegram delivery for this run")
			}
		}
		dir := filepath.Join(root, "state/runs")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		if prev, err := Load(root, r.ID); !errors.Is(err, os.ErrNotExist) {
			if err == nil && r.Source == "owner" && r.MessageID != "" && (prev.MessageID != r.MessageID || prev.Conversation != r.Conversation || prev.Prompt != r.Prompt || prev.Via != r.Via || prev.ResultsTo != r.ResultsTo ||
				!slices.EqualFunc(prev.Attachments, files, func(name, path string) bool { return filepath.Base(name) == filepath.Base(path) })) {
				return bot.ArgumentError("message id already used for different input or route")
			}
			if err == nil && prev.Reason == withdrawn {
				return ErrTaken
			}
			return err
		}
		if r.Choice != nil {
			if err := r.Choice.Require(agent.Bot); err != nil {
				return bot.ArgumentError(err.Error())
			}
		}
		if err := r.takeInput(root, files); err != nil {
			return err
		}
		created = true
		r.route(b.Telegram)
		return r.write(root)
	})
	return r.ID, created && err == nil, err
}

// ErrTaken means that the agent already has the message or it was removed.
var ErrTaken = errors.New("message is no longer in the queue")

const withdrawn = "withdrawn"

const added = "added" // reason of a message that became part of another turn

// Editable limits the owner's queue to plain chat messages not yet taken by a turn.
func (r Run) Editable() bool {
	return r.Status == "queued" && r.Attempt == 0 && r.Source == "owner" && r.Action == "" && r.OwnerEvent == nil && r.Via != "telegram" && r.Addition == nil
}

// EditQueued replaces the text in place. A nil text withdraws the message with its files.
func EditQueued(ctx context.Context, b bot.Bot, conversation, message string, text *string) error {
	return (Run{Bot: b.ID}).locked(ctx, b, func(root string, _ bot.Bot) error {
		runs, err := List(root)
		i := slices.IndexFunc(runs, func(r Run) bool {
			return r.Bot == b.ID && r.Conversation == conversation && r.MessageID == message
		})
		if i < 0 {
			return cmp.Or(err, ErrTaken)
		}
		r := runs[i]
		if !r.Editable() {
			return ErrTaken
		}
		if text != nil {
			r.Prompt = *text
			return r.write(root)
		}
		r.Status, r.Reason, r.EndedAt = "canceled", withdrawn, time.Now()
		if err := r.write(root); err != nil {
			return err
		}
		return os.RemoveAll(r.inputDir(root))
	})
}

// Only messages answered in the chat can share a reply.
func (r Run) TakesMessages() bool {
	return r.Status == "running" && r.Phase == "accepted" && r.StopAt.IsZero() && r.Source == "owner" && r.Action == "" && r.ResultsTo == "none"
}

func (r Run) Addable() bool {
	return r.Editable() && r.ResultsTo == "none" && r.Choice == nil && !r.Fresh
}

// AddQueued reserves the message for turn before the agent gets it, so a crash
// cannot hide that it may already have been read.
func AddQueued(ctx context.Context, b bot.Bot, turn Run, message, id string) (r Run, err error) {
	err = turn.locked(ctx, b, func(root string, _ bot.Bot) error {
		runs, err := List(root)
		i := slices.IndexFunc(runs, func(r Run) bool {
			return r.Bot == b.ID && r.Conversation == turn.Conversation && r.MessageID == message
		})
		if i < 0 {
			return cmp.Or(err, ErrTaken)
		}
		r = runs[i]
		if !r.Addable() {
			return ErrTaken
		}
		r.Addition = &Addition{Run: turn.ID, Attempt: turn.Attempt, ID: id}
		return r.write(root)
	})
	return r, err
}

// Additions includes confirmed messages so history can recognize the whole turn.
func (r Run) Additions(root string) ([]Run, error) {
	runs, err := List(root)
	return slices.DeleteFunc(runs, func(m Run) bool {
		return m.Bot != r.Bot || m.Addition == nil || m.Addition.Run != r.ID || m.Addition.Attempt != r.Attempt
	}), err
}

// SettleAddition closes the message the agent has, or returns it to the queue.
// The caller holds the bot's lock.
func SettleAddition(root string, current bot.Bot, id string, taken bool, at time.Time) error {
	r, err := Load(root, id)
	if err != nil || r.Status != "queued" || r.Addition == nil {
		return err
	}
	if taken {
		// The turn's own answer is the only one, so nothing is left to deliver.
		r.Status, r.Reason, r.EndedAt, r.Delivery = "done", added, at, nil
	} else {
		r.Addition = nil
	}
	return r.SaveLocked(root, current, nil)
}

// MoveQueued puts the message before another one, or last without it. Other
// messages keep their order: the same places are shared out again.
func MoveQueued(ctx context.Context, b bot.Bot, conversation, message, before string) error {
	return (Run{Bot: b.ID}).locked(ctx, b, func(root string, _ bot.Bot) error {
		runs, err := List(root)
		if err != nil {
			return err
		}
		queue := slices.DeleteFunc(runs, func(r Run) bool {
			return r.Bot != b.ID || r.Conversation != conversation || r.Status != "queued" || r.RunsIn == "worker"
		})
		find := func(id string) int { return slices.IndexFunc(queue, func(r Run) bool { return r.MessageID == id }) }
		from := find(message)
		if from < 0 || !queue[from].Editable() || before != "" && find(before) < 0 {
			return ErrTaken
		}
		if before == message {
			return nil
		}
		places := make([]time.Time, len(queue))
		for i, r := range queue {
			places[i] = r.Position()
			if i > 0 && !places[i].After(places[i-1]) {
				places[i] = places[i-1].Add(1)
			}
		}
		moved := queue[from]
		queue = slices.Delete(queue, from, from+1)
		to := len(queue)
		if before != "" {
			to = find(before)
		}
		for i, r := range slices.Insert(queue, to, moved) {
			if r.Position().Equal(places[i]) {
				continue
			}
			r.QueueAt = places[i]
			if err := r.write(root); err != nil {
				return err
			}
		}
		return nil
	})
}

// TakeChoice applies the message's agent and forgets the choice, so a later change wins.
func TakeChoice(ctx context.Context, b bot.Bot, id string, apply func(agent.Profile) error) error {
	root := filepath.Dir(filepath.Dir(b.Home))
	r, err := Load(root, id)
	if err != nil || r.Choice == nil || r.Status != "queued" {
		return err
	}
	if err := apply(*r.Choice); err != nil {
		return err
	}
	return r.locked(ctx, b, func(root string, _ bot.Bot) error {
		live, err := Load(root, id)
		if err != nil {
			return err
		}
		live.Choice = nil
		return live.write(root)
	})
}

// OwnerAction runs under botitem.Update's locks. A retry must keep the first route.
func OwnerAction(root string, b bot.Bot, i *botitem.Item, ch botitem.Change, delivery *Delivery) error {
	if delivery != nil {
		current, err := bot.Load(root, b.Slug)
		if err != nil {
			return err
		}
		if !delivery.Bound(current.Telegram) {
			return bot.ArgumentError("Telegram disconnected")
		}
	}
	askedAt := i.Ask.AskedAt
	if err := i.Apply(ch); err != nil {
		return err
	}
	e := &i.Events[len(i.Events)-1]
	q := Request{Conversation: i.Chat.Conversation, Bot: b.ID, UUID: bot.UUID(), Profile: b.Agent, Now: e.At, Via: ch.Via, Text: e.Text, Item: i.N, Action: e.Kind}
	switch e.Kind {
	case "answer":
		q.AskedAt = askedAt
	case "done":
		q.Text = "Your owner marked the item done."
	case "cancel":
		q.Text = "Your owner dropped the item: " + e.Text
	case "comment":
		for _, path := range e.Files {
			q.Text += "\n" + path
		}
	}
	r := q.Queue().Run
	e.Run, r.OwnerEvent, r.Delivery = r.ID, e, delivery
	prev, err := Load(root, r.ID)
	if errors.Is(err, os.ErrNotExist) {
		return e.WriteRun(root, r)
	}
	if err != nil {
		return err
	}
	if prev.Prompt != r.Prompt {
		return bot.ArgumentError("a different answer was already accepted")
	}
	e.At, i.UpdatedAt = prev.CreatedAt, prev.CreatedAt
	return nil
}

func Save(ctx context.Context, b bot.Bot, r Run) error {
	return r.locked(ctx, b, r.save)
}

// SaveLocked is called with the bot lock but without the state directory lock.
func (r *Run) SaveLocked(root string, current bot.Bot, runs []Run) error {
	return records.Guard(root, syscall.LOCK_SH, func() error {
		var previous string
		if r.Count != 0 {
			for _, prev := range slices.Backward(runs) {
				if prev.Count != 0 && prev.Bot == r.Bot && prev.Automation == r.Automation && prev.Reason == r.Reason {
					r.Count, r.FirstAt, previous = prev.Count+1, prev.FirstAt, prev.ID
					break
				}
			}
		}
		if err := r.save(root, current); err != nil || previous == "" {
			return err
		}
		return records.RemoveRun(root, previous)
	})
}

func (r *Run) save(root string, current bot.Bot) error {
	// Delivery can be canceled or acknowledged while a snapshot is held.
	if (r.IsTidy() || r.Conversation != "") && r.Delivery != nil && !r.Delivery.Canceled && len(r.Delivery.Parts) == 0 {
		live, err := Load(root, r.ID)
		if err != nil {
			return err
		}
		if r.IsTidy() || live.Delivery != nil && (live.Delivery.Canceled || len(live.Delivery.Parts) > 0) {
			r.Delivery = live.Delivery
		}
	}
	r.prepareDelivery(root, current.Telegram)
	return r.write(root)
}

func (r Run) Restore(ctx context.Context, b bot.Bot, sent time.Time) error {
	return r.locked(ctx, b, func(root string, current bot.Bot) error {
		live, err := Load(root, r.ID)
		if err != nil || live.Status != "running" || !live.SendingAt.Equal(sent) {
			return err
		}
		return r.save(root, current)
	})
}

func (r Run) SaveAttempt(ctx context.Context, b bot.Bot, at time.Time, id int64, failure error) (bool, error) {
	delivered := false
	err := r.locked(ctx, b, func(root string, current bot.Bot) error {
		if !r.Delivery.Bound(current.Telegram) {
			return nil
		}
		r.Delivery = r.Delivery.Attempt(at, id, failure)
		delivered = !slices.ContainsFunc(r.Delivery.Parts, func(p Part) bool { return p.MessageID == 0 })
		return r.write(root)
	})
	return delivered && err == nil, err
}

func (r Run) Remove(ctx context.Context, b bot.Bot) error {
	return r.locked(ctx, b, func(root string, _ bot.Bot) error {
		if r.Delivery != nil {
			runs, err := List(root)
			if err != nil || slices.ContainsFunc(runs, func(q Run) bool { return q.RetryOf == r.ID && q.EndedAt.IsZero() }) {
				return err
			}
		}
		return records.RemoveRun(root, r.ID)
	})
}

func (r Run) write(root string) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return records.Replace(filepath.Join(root, "state/runs", r.ID+".json"), data)
}

func Load(root, id string) (r Run, err error) {
	err = records.Load(root, id, &r)
	return r, err
}

// List returns readable records in queue order alongside errors for damaged ones.
func List(root string) ([]Run, error) {
	rows := []Run{}
	err := records.Scan(root, func(id string) error {
		r, err := Load(root, id)
		if err == nil {
			rows = append(rows, r)
		} else if !errors.As(err, new(*os.PathError)) {
			return fmt.Errorf("%s: %w", filepath.Join(root, "state/runs", id+".json"), err)
		}
		return err
	})
	slices.SortFunc(rows, Run.compare)
	return rows, err
}

type Card = records.Card

func ReadInbox(ctx context.Context, root string, warn func(error)) ([]Card, error) {
	var rows []Card
	err := records.Inbox(ctx, root, warn, false, func(cards []Card) error { rows = cards; return nil })
	slices.Reverse(rows)
	slices.SortStableFunc(rows, func(a, b Card) int { return b.At.Compare(a.At) })
	return rows, err
}

// RecentInbox bounds both parts of the panel's snapshot.
func RecentInbox(cards []Card) []Card {
	var rows []Card
	left := map[bool]int{true: 100, false: 1000}
	for _, c := range cards {
		if left[c.Read] == 0 {
			continue
		}
		left[c.Read]--
		if title := []rune(c.Title); len(title) > 300 {
			c.Title = string(title[:300])
		}
		rows = append(rows, c)
	}
	return rows
}

func Deliver(ctx context.Context, b bot.Bot, r Run, warn func(error)) error {
	title := r.Prompt
	if r.Source == "job" {
		_, title, _ = strings.Cut(title, "\n")
	}
	title, _, _ = strings.Cut(strings.TrimSpace(title), "\n")
	c := Card{ID: r.ID, Run: r.ID, Bot: r.Bot, At: r.EndedAt, Title: cmp.Or(r.AutomationName, strings.TrimSpace(title)), Kind: "result", Body: r.Result.Text}
	if r.IsTidy() {
		c.Title, c.Kind, c.Body, c.Tidy = "Tidy-up", "tidy", r.Tidy.Review.Summary, *r.Tidy
	}
	if r.Status != "done" {
		c.Kind, c.Body = "error", cmp.Or(r.Reason, r.Status)
	}
	if r.once() && r.Status == "skipped" && r.Reason == "paused" {
		c.Body = "One-time automation disabled because automations were paused."
	}
	return Post(ctx, b, c, warn)
}

func Post(ctx context.Context, b bot.Bot, card Card, warn func(error)) error {
	return (Run{Bot: card.Bot}).post(ctx, b, warn, &card)
}

func FlushInbox(ctx context.Context, b bot.Bot, warn func(error)) error {
	return (Run{Bot: b.ID}).post(ctx, b, warn, nil)
}

func (r Run) post(ctx context.Context, b bot.Bot, warn func(error), add *Card) error {
	return r.withCurrentBot(ctx, b, func(root string, _ bot.Bot) error {
		return PostLocked(ctx, root, b.State, warn, add)
	})
}

// PostLocked keeps notices until Inbox confirms every ID. The caller holds write.lock.
func PostLocked(ctx context.Context, root, state string, warn func(error), add *Card) error {
	return records.Guard(root, syscall.LOCK_SH, func() error {
		path := filepath.Join(state, "pending.json")
		var pending []Card
		data, err := os.ReadFile(path)
		if err == nil {
			err = json.Unmarshal(data, &pending)
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		changed := add != nil && !slices.ContainsFunc(pending, func(c Card) bool { return c.ID == add.ID })
		if changed {
			pending = append(pending, *add)
		}
		ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		err = records.Inbox(ctx, root, warn, true, func(cards []Card) error {
			for _, card := range pending {
				if slices.ContainsFunc(cards, func(c Card) bool { return c.ID == card.ID }) {
					continue
				}
				line, err := json.Marshal(card)
				if err != nil {
					return err
				}
				if err := records.AppendLine(root, line); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			warn(err)
			if changed {
				data, err := json.Marshal(pending)
				if err != nil {
					return err
				}
				return records.Replace(path, data)
			}
		} else if data != nil {
			return os.Remove(path)
		}
		return nil
	})
}

func Ack(ctx context.Context, root, botID string, warn func(error), ids ...string) error {
	return records.Inbox(ctx, root, warn, false, func(cards []Card) error { return records.Marks(root, cards, botID, ids...) })
}
