package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"slices"
	"time"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/automation"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botitem"
	"herdr-tools/ws/internal/botjournal"
	"herdr-tools/ws/internal/botrun"
	"herdr-tools/ws/internal/botrun/records"
)

// Only the state read under this lock may carry a chat update.
func (p *batch) changeChat(ctx context.Context, change func(*batch) error) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	lock, err := p.Lock(ctx)
	if err != nil {
		return err
	}
	defer lock.Close()
	b, err := p.currentBot()
	if err != nil {
		return err
	}
	q := &batch{Config: p.Config, Bot: b, now: p.Now()}
	if err = q.loadState(); err != nil {
		return err
	}
	rows, end, err := botjournal.Read(q.State, q.s.Journal, p.warn)
	if err != nil {
		return err
	}
	if end != q.s.Journal {
		q.s.Snapshot = q.s.Advance(rows, end)
		for _, e := range rows {
			q.s.observe(e)
			if e.Bot != q.ID || e.Run == "" {
				continue
			}
			r, err := botrun.Load(q.Root, e.Run)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return err
			}
			next := e.Restore(r)
			if !sameJSON(next, r) {
				if err := next.SaveLocked(q.Root, b, nil); err != nil {
					return err
				}
			}
		}
	}
	if err := change(q); err != nil {
		return err
	}
	return q.saveChat()
}

func (p *batch) saveChat() error {
	data, err := json.Marshal(p.s)
	if err != nil {
		return err
	}
	if err = records.Replace(filepath.Join(p.State, "state.json"), data); err == nil {
		p.raw, p.end = data, p.s.Journal
	}
	return err
}

func (p *batch) appendChat(ctx context.Context, e botjournal.Event) error {
	next, err := p.s.Append(ctx, p.Bot, e)
	if err == nil {
		p.s.Snapshot = next
		p.s.observe(e)
	}
	return err
}

func (p *batch) conversation(ctx context.Context, id, segment, title string, profile agent.Profile, dedicated bool) error {
	c := p.s.Conversations[id]
	e := botjournal.Event{At: p.now, Bot: p.ID, Conversation: id, Profile: profile, Dedicated: dedicated, Agent: profile.Agent}
	if c.ID == "" {
		e.Event, e.Title = "conversation_created", title
		if err := p.appendChat(ctx, e); err != nil {
			return err
		}
	}
	if c.CurrentSegment.ID == "" {
		e.Event, e.Segment, e.Title = "segment_started", segment, ""
		return p.appendChat(ctx, e)
	}
	return nil
}

// An owner can send before Serve has discovered a new home.
func ResolveConversation(ctx context.Context, root string, b bot.Bot, id string) (c botjournal.Conversation, err error) {
	p := ownerBatch(root, b)
	if err = p.loadState(); err != nil {
		return c, err
	}
	if id != "" {
		if b.Project != "" && !p.sideChat(id) {
			return c, ErrStale
		}
		if id != p.s.MainConversation && p.s.Conversations[id].Bot != b.ID {
			return c, ErrStale
		}
	} else if id = p.s.MainConversation; id == "" {
		if b.Guard != nil {
			return c, ErrStale
		}
		if err = p.recoverJournal(ctx); err != nil {
			return c, err
		}
		if err = p.loadState(); err != nil {
			return c, err
		}
		id = p.s.MainConversation
	}
	return p.s.Conversations[id], nil
}

// An own chat of the owner, apart from Home Chat and the runs of automations.
func (p *batch) sideChat(id string) bool {
	c := p.s.Conversations[id]
	return c.ID != "" && !c.Dedicated && id != p.s.MainConversation
}

func ownerBatch(root string, b bot.Bot) *batch {
	return &batch{Config: Config{Root: root, Now: time.Now, logger: log.Default()}, Bot: b}
}

// NewConversation opens a chat with the bot's agent. One that was never used is returned again.
func NewConversation(ctx context.Context, root string, b bot.Bot) (id string, err error) {
	if _, err = ResolveConversation(ctx, root, b, ""); err != nil {
		return "", err
	}
	err = ownerBatch(root, b).changeChat(ctx, func(q *batch) error {
		runs, err := botrun.List(root)
		if err != nil {
			return err
		}
		for _, c := range q.s.Chats(b) {
			used := q.s.Conversations[c.ID].LastMessageID != "" || slices.ContainsFunc(runs, func(r botrun.Run) bool { return r.Conversation == c.ID })
			if q.sideChat(c.ID) && !used {
				id = c.ID
				return nil
			}
		}
		id = bot.UUID()
		return q.conversation(ctx, id, bot.UUID(), "", q.Agent, false)
	})
	return id, err
}

// OpenProject shows a chat in a project folder. The window names the chat, so
// opening it again, also after a restart, returns the same one.
func OpenProject(ctx context.Context, root, dir, id string, profile agent.Profile) (b bot.Bot, err error) {
	if b, err = bot.OpenProject(ctx, root, dir, profile); err != nil {
		return b, err
	}
	// The main conversation stays unused: every chat of a folder keeps its own agent.
	if _, err = ResolveConversation(ctx, root, b, ""); err != nil {
		return b, err
	}
	return b, ownerBatch(root, b).changeChat(ctx, func(q *batch) error {
		if id == q.s.MainConversation {
			return ErrStale
		}
		return q.conversation(ctx, id, bot.UUID(), "", profile, false)
	})
}

// SelectMain sends new Telegram messages and automations to another chat. What
// already waits stays where it was sent.
func SelectMain(ctx context.Context, root string, b bot.Bot, id string) error {
	if b.Project != "" {
		return bot.ArgumentError("a project folder has no Home Chat")
	}
	return ownerBatch(root, b).changeChat(ctx, func(q *batch) error {
		if id == q.s.MainConversation && id != "" {
			return nil
		}
		if !q.sideChat(id) {
			return ErrStale
		}
		runs, err := botrun.List(root)
		if err != nil {
			return err
		}
		// The owner picked that agent for one of these chats, not for the other.
		if slices.ContainsFunc(runs, func(r botrun.Run) bool {
			return r.Bot == b.ID && r.Status == "queued" && r.Choice != nil && (r.Conversation == id || r.Conversation == q.s.MainConversation)
		}) {
			return bot.ArgumentError("a queued message changes the agent of this chat or Home Chat, wait for it or remove it")
		}
		return q.appendChat(ctx, botjournal.Event{Event: "main_selected", At: q.now, Bot: q.ID, Conversation: id, Profile: q.Agent})
	})
}

// SelectAgent changes the agent of one chat from its next turn. Home Chat follows the bot's own agent.
func SelectAgent(ctx context.Context, root string, b bot.Bot, id string, profile agent.Profile) error {
	if err := profile.Require(agent.Bot); err != nil {
		return bot.ArgumentError(err.Error())
	}
	return ownerBatch(root, b).changeChat(ctx, func(q *batch) error { return q.selectAgent(ctx, id, profile) })
}

func (p *batch) selectAgent(ctx context.Context, id string, profile agent.Profile) error {
	if !p.sideChat(id) {
		return ErrStale
	}
	if p.s.Conversations[id].Profile == profile {
		return nil
	}
	return p.appendChat(ctx, botjournal.Event{Event: "profile_selected", At: p.now, Bot: p.ID, Conversation: id, Profile: profile})
}

// ResumeQueue lets the messages held after a stop or failure run in their order.
func ResumeQueue(ctx context.Context, root string, b bot.Bot, conversation string) error {
	return ownerBatch(root, b).changeChat(ctx, func(q *batch) error {
		c := q.s.Conversations[conversation]
		if c.ID == "" {
			return ErrStale
		}
		if c.PausedAt.IsZero() {
			return nil
		}
		return q.appendChat(ctx, botjournal.Event{Event: "queue_resumed", At: q.now, Bot: q.ID, Conversation: c.ID})
	})
}

func (p *batch) recoverJournal(ctx context.Context) error {
	return p.changeChat(ctx, func(q *batch) error {
		id := q.s.MainConversation
		if id == "" {
			id = bot.UUID()
		}
		return q.conversation(ctx, id, bot.UUID(), "", q.Agent, false)
	})
}

// Reservation precedes message so a crash cannot leave a message for an unnumbered run.
func (p *batch) reserve(ctx context.Context, r *botrun.Run, runs []botrun.Run) error {
	if r.RunsIn == "new" {
		if err := p.conversation(ctx, r.Conversation, r.Segment, r.AutomationName, r.Agent, true); err != nil {
			return err
		}
	}
	if c := p.s.Conversations[r.Conversation]; c.CurrentSegment.ID != r.Segment {
		e := botjournal.Event{Event: "segment_started", At: p.now, Bot: p.ID, Conversation: c.ID, Segment: r.Segment, Profile: r.Agent, Agent: r.Agent.Agent}
		if r.Fresh {
			e.Reason = "fresh"
		}
		if err := p.appendChat(ctx, e); err != nil {
			return err
		}
	}
	if err := r.SaveLocked(p.Root, p.Bot, runs); err != nil {
		return err
	}
	if r.Attempt == 1 {
		if err := p.appendChat(ctx, botjournal.RunEvent(*r, "message", p.now)); err != nil {
			return err
		}
	}
	return p.saveChat()
}

func (t *chatTurn) current(q *batch) (botrun.Run, error) {
	r, err := botrun.Load(q.Root, t.address.Run)
	if err != nil {
		return r, err
	}
	if r.Address() != t.address || r.Number != t.run.Number || r.Segment != t.run.Segment {
		return r, ErrStale
	}
	return r, nil
}

func (p *batch) intent(r botrun.Run, ref agent.SessionRef, limits map[string]botrun.Limit) (botrun.Decision, error) {
	rules, err := automation.List(p.Bot)
	if err != nil {
		return botrun.Decision{}, err
	}
	var rule *automation.Rule
	for _, a := range rules {
		if a.ID == r.Automation {
			rule = &a
			break
		}
	}
	var i botitem.Item
	if r.Item != 0 {
		i, err = botitem.Show(p.Root, p.ID, r.Item)
		if err != nil {
			return botrun.Decision{}, err
		}
	}
	p.runs, err = botrun.List(p.Root)
	if err != nil {
		return botrun.Decision{}, err
	}
	g := p.chatGate(r, rule, i, limits)
	g.Session = ref.ID
	if r.Via == "telegram" && r.OwnerEvent == nil && !r.Delivery.Bound(p.Telegram) {
		r.Reason = "canceled"
	}
	return r.Intent(g), nil
}

// Keep the current fact until its journal, run and state agree on disk.
func (t *chatTurn) persist(ctx context.Context, save func() error) error {
	for notified := false; ; {
		err := save()
		if err == nil || ctx.Err() != nil || errors.Is(err, ErrStale) {
			return err
		}
		if !notified {
			t.warn(err)
			access := t.access
			t.access = agent.Diagnosis{Stage: "journal", Code: "write", Message: err.Error(), Action: "Check the bot files."}
			t.publish(ctx, "error", false, false)
			t.access = access
			notified, t.dirty = true, true
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// Commit facts before authorizing any writes to stdin.
func (t *chatTurn) transition(ctx context.Context, f botrun.Fact) (botrun.Decision, error) {
	var d botrun.Decision
	f.Address = t.address
	written := 0
	err := t.persist(ctx, func() error {
		return t.changeChat(ctx, func(q *batch) error {
			r, err := t.current(q)
			if err != nil {
				return err
			}
			c := q.s.Conversations[r.Conversation]
			if r.Status == "running" && r.Phase == "preparing" && r.Attempt == 1 && (c.Run != r.ID || c.Number != r.Number) {
				if err := q.appendChat(ctx, botjournal.RunEvent(r, "message", q.now)); err != nil {
					return err
				}
			}
			if written == 0 {
				if f.At.IsZero() {
					f.At = q.now
				}
				if f.Kind == "intent" {
					d, err = q.intent(r, t.ref, t.limits)
					if err != nil {
						return err
					}
				} else {
					if f.Kind == "completed" && f.Text != "NO_REPLY" {
						f.Files, err = r.AttemptFiles(q.Root)
						if err != nil {
							return err
						}
					}
					if f.Kind == "limit" && r.Item != 0 {
						i, err := botitem.Show(q.Root, q.ID, r.Item)
						if err != nil {
							return err
						}
						f.ItemWorking = i.Status == "working"
					}
					d = r.AdvanceAttempt(f)
				}
			}
			for _, a := range d.Actions[written:] {
				switch a {
				case botrun.WriteIntent, botrun.WriteAccepted, botrun.WriteStop, botrun.WriteFinal:
					e := botjournal.RunEvent(d.Run, string(a), f.At)
					switch a {
					case botrun.WriteIntent:
						e.LastNativeTurn = c.CurrentSegment.LastNativeTurn
						e.SessionPath, e.Provider = t.ref.Path, t.ref.Provider
					case botrun.WriteAccepted:
						e.ContextDigest, e.Handoff = t.digest, t.handoff
					case botrun.WriteFinal:
						e.ItemID = t.finalItem
						e.Partial = t.partial && d.Status != "done"
					}
					if err := q.appendChat(ctx, e); err != nil {
						return err
					}
				case botrun.SaveRecord:
					if err := d.Run.SaveLocked(q.Root, q.Bot, q.runs); err != nil {
						return err
					}
				}
				written++
			}
			t.group = q.s.Groups[r.Conversation]
			t.conversation = q.s.Conversations[r.Conversation]
			return nil
		})
	})
	if err != nil {
		return botrun.Decision{}, err
	}
	t.run = d.Run
	return d, nil
}

func (t *chatTurn) write(ctx context.Context, e botjournal.Event) error {
	appended := false
	return t.persist(ctx, func() error {
		if e.Event == "tool_finished" && len(e.Output) > 4096 {
			work, err := t.work(ctx)
			if err != nil {
				return err
			}
			path, err := botjournal.ToolDetail(t.Root, e.Run, []byte(e.Output))
			work.Close()
			if err != nil {
				return err
			}
			e.Detail, e.Output, e.Truncated = path, clip(e.Output, 1024), true
		}
		return t.changeChat(ctx, func(q *batch) error {
			if !appended {
				if err := q.appendChat(ctx, e); err != nil {
					return err
				}
				appended = true
			}
			t.conversation = q.s.Conversations[e.Conversation]
			return nil
		})
	})
}

func (t *chatTurn) effects(ctx context.Context, d botrun.Decision) error {
	d.Actions = slices.DeleteFunc(slices.Clone(d.Actions), func(a botrun.Action) bool {
		switch a {
		case botrun.RemoveOnce, botrun.DisableOnce, botrun.PostCard, botrun.PostItem, botrun.SyncWait:
			return false
		}
		return true
	})
	q := batch{Config: t.Config, Bot: t.Bot, h: &home{}}
	q.apply(d)
	if len(q.steps) == 0 {
		return nil
	}
	return t.persist(ctx, func() error { return q.execute(ctx) })
}
