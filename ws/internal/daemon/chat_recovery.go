package daemon

import (
	"context"
	"slices"
	"time"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/botjournal"
	"herdr-tools/ws/internal/botrun"
)

func (t *chatTurn) waitPrevious(ctx context.Context) error {
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	warn := time.After(botrun.StopTimeout)
	access := t.access
	defer func() { t.access = access }()
	for t.group.alive(ctx) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case c := <-t.controls:
			c.reply <- ErrStale
		case <-warn:
			t.access = agent.Diagnosis{Stage: "recovery", Code: "group_alive", Message: "The previous process group has not exited.", Action: "Check the previous process."}
			t.publish(ctx, "error", false, false)
		case <-tick.C:
		}
	}
	t.group = processGroup{}
	return ctx.Err()
}

func (t *chatTurn) interruptedItems(ctx context.Context) error {
	if t.recover {
		recorded := map[string]bool{}
		_, err := botjournal.Scan(t.State, t.conversation.CurrentSegment.From, t.warn, func(e botjournal.Event, _ botjournal.Position) {
			if e.Bot != t.ID || e.Conversation != t.run.Conversation || e.Run != t.run.ID || e.Number != t.run.Number || e.Attempt != t.run.Attempt {
				return
			}
			switch e.Event {
			case "question", "question_answered":
				t.questions[e.QuestionID] = e
			case "question_closed":
				delete(t.questions, e.QuestionID)
			case "tool_started":
				t.tools[e.ItemID] = e
			case "tool_finished":
				delete(t.tools, e.ItemID)
			case "text":
				t.partial = true
			case "message_added":
				recorded[e.Added] = true
			}
		})
		if err != nil {
			return err
		}
		messages, err := t.run.Additions(t.Root)
		t.warn(err)
		for _, r := range messages {
			if r.Status == "queued" {
				t.added[r.Addition.ID] = &addition{run: r, recorded: recorded[r.ID]}
			} else {
				t.joined = append(t.joined, r.Addition.ID)
			}
		}
	}
	return t.closeItems(ctx, "interrupted")
}

func (t *chatTurn) history(parent context.Context) (agent.ChatEvent, error) {
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	opened := <-t.open(ctx, true)
	if opened.err != nil {
		return agent.ChatEvent{}, opened.err
	}
	defer opened.proc.close(ctx, t)
	page, err := opened.proc.History(ctx, t.ref, t.run.Turn, "")
	if err != nil {
		return agent.ChatEvent{}, err
	}
	if t.run.Turn == "" || len(page.Turns) != 1 {
		return agent.ChatEvent{}, nil
	}
	turn := page.Turns[0]
	for _, id := range turn.Added {
		if err := t.join(ctx, id); err != nil {
			return agent.ChatEvent{}, err
		}
	}
	e := turn.Result
	if turn.NativeTurn != t.run.Turn || e.NativeTurn != t.run.Turn || e.Session.ID != t.run.Session || e.Parent != "" {
		return agent.ChatEvent{}, nil
	}
	if turn.Status != string(e.Kind) || !slices.Contains([]agent.EventKind{agent.Completed, agent.Failed, agent.Interrupted}, e.Kind) {
		return agent.ChatEvent{}, nil
	}
	return e, nil
}

func (t *chatTurn) reconcile(ctx context.Context) error {
	d, err := t.transition(ctx, botrun.Fact{Kind: "recover"})
	if err != nil || !slices.Contains(d.Actions, botrun.CheckHistory) {
		return err
	}
	t.publish(ctx, "reconciling", true, false)
	if err := t.interruptedItems(ctx); err != nil {
		return err
	}
	if err := t.waitPrevious(ctx); err != nil {
		return err
	}
	if t.ref.ID != "" && t.run.Phase != "preparing" {
		e, err := t.history(ctx)
		if err != nil {
			if err := t.warning(ctx, err.Error()); err != nil {
				return err
			}
		} else if e.Kind != "" {
			return t.event(ctx, e)
		}
	}
	if len(t.added) > 0 {
		if err := t.warning(ctx, "The agent may already have read a message that is still in the queue."); err != nil {
			return err
		}
	}
	if err := t.release(ctx); err != nil {
		return err
	}
	return t.commit(ctx, botrun.Fact{Kind: "lost"})
}
