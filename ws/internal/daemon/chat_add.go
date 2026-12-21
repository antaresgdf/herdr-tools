package daemon

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botjournal"
	"herdr-tools/ws/internal/botrun"
)

// addition is a queued message handed to the running turn. It stays in the
// queue on disk until the agent confirms that it has read it.
type addition struct {
	run      botrun.Run
	recorded bool // the journal has it already
}

func (t *chatTurn) takesMessages() bool {
	return t.run.TakesMessages() && slices.Contains(t.access.Capabilities, "add")
}

func (t *chatTurn) add(ctx context.Context, c control) error {
	if !t.takesMessages() || hasOpen(t.questions) {
		c.reply <- ErrStale
		return nil
	}
	id := bot.UUID()
	wait, cancel := context.WithTimeout(ctx, controlTimeout)
	defer cancel()
	r, err := botrun.AddQueued(wait, t.Bot, t.run, c.MessageID, id)
	if err != nil {
		if errors.Is(err, botrun.ErrTaken) {
			err = ErrStale
		}
		c.reply <- err
		return nil
	}
	t.added[id] = &addition{run: r}
	t.publish(ctx, "running", true, false)
	proc, input := t.proc, t.input(r, "")
	c.MessageID = id
	t.writeAsync(ctx, c, func() error {
		ctx, cancel := context.WithTimeout(ctx, controlTimeout)
		defer cancel()
		err := proc.Add(ctx, id, input)
		if errors.Is(err, agent.ErrNotTaken) {
			err = fmt.Errorf("%w: %w", ErrStale, err)
		}
		return err
	})
	return nil
}

// refused returns the message to the queue. After any other failure the agent
// may still have it, so the turn's end decides.
func (t *chatTurn) refused(ctx context.Context, id string, cause error) error {
	a := t.added[id]
	if a == nil || !errors.Is(cause, agent.ErrNotTaken) {
		return nil
	}
	t.warn(cause)
	return t.settle(ctx, id, false)
}

// join makes the message part of this turn, after the text that preceded it.
func (t *chatTurn) join(ctx context.Context, id string) error {
	if t.added[id] == nil {
		return nil
	}
	if err := t.flush(ctx); err != nil {
		return err
	}
	return t.settle(ctx, id, true)
}

// release returns the messages that the agent did not read to the queue.
func (t *chatTurn) release(ctx context.Context) error {
	for id := range t.added {
		if err := t.settle(ctx, id, false); err != nil {
			return err
		}
	}
	return nil
}

func (t *chatTurn) settle(ctx context.Context, id string, taken bool) error {
	a := t.added[id]
	err := t.persist(ctx, func() error {
		return t.changeChat(ctx, func(q *batch) error {
			if taken && !a.recorded {
				if err := q.appendChat(ctx, botjournal.AddedEvent(t.run, a.run, q.now)); err != nil {
					return err
				}
				a.recorded = true
			}
			t.conversation = q.s.Conversations[t.run.Conversation]
			return botrun.SettleAddition(q.Root, q.Bot, a.run.ID, taken || a.recorded, q.now)
		})
	})
	if err != nil {
		return err
	}
	delete(t.added, id)
	if a.recorded {
		t.joined = append(t.joined, id)
	}
	if t.run.Phase != "final" && !t.run.Reconcile {
		t.publish(ctx, "running", true, false)
	}
	return nil
}
