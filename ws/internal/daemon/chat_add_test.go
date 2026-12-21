package daemon

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botjournal"
	"herdr-tools/ws/internal/botrun"
)

// add hands the queued message to the running turn, as the window does.
func (r *chatRig) add(key string) error {
	r.Helper()
	v := r.view(func(v chatSnapshot) bool { return v.CanAdd })
	return Add(r.Context(), r.Root, botrun.Address{Bot: r.ID, Conversation: v.Conversation, Run: v.Run, Attempt: v.Attempt}, key)
}

func (r *chatRig) queued(want func(queuedMessage) bool) chatSnapshot {
	r.Helper()
	return r.view(func(v chatSnapshot) bool { return len(v.Queue) == 1 && want(v.Queue[0]) })
}

// busy starts a capable agent on a new message while another one waits.
func (r *chatRig) busy(id string) *chatCLI {
	r.Helper()
	r.enqueue(id, id)
	p, _ := r.next()
	p.accept(id)
	r.enqueue(id+" more", id+"-more")
	r.queued(func(q queuedMessage) bool { return q.Addable && q.Editable })
	return p
}

func TestServeChatAdd(t *testing.T) {
	r := newChatRig(t, bot.TrustHome)
	r.adapter.capable.Store(true)
	r.welcome()

	p := r.busy("First")
	mustChat(t, r.add("First-more"))
	sent := take(t, p.added)
	if !strings.Contains(sent[1], "First more") {
		t.Fatal(sent)
	}
	// Until the agent reads it, the message stays in the queue and nobody changes it.
	r.queued(func(q queuedMessage) bool { return q.Adding && !q.Editable && !q.Addable })
	chat := r.stateFile().MainConversation
	if err := botrun.EditQueued(t.Context(), r.Bot, chat, "First-more", new("Other")); !errors.Is(err, botrun.ErrTaken) {
		t.Fatal(err)
	}
	if err := r.add("First-more"); !errors.Is(err, ErrStale) {
		t.Fatal("added twice", err)
	}
	p.emit(agent.ChatEvent{Kind: agent.TextDelta, ItemID: "t", NativeTurn: "First", Text: "Before"})
	p.emit(agent.ChatEvent{Kind: agent.Added, ItemID: sent[0], NativeTurn: "First"})
	r.view(func(v chatSnapshot) bool { return v.Queued == 0 })
	p.complete("First", "Both")
	r.phase("idle")
	var log []string
	var added botjournal.Event
	for _, e := range r.events() {
		if e.MessageID == "First-more" || e.Event == "text" || e.Event == "final" {
			log = append(log, e.Event)
		}
		if e.Event == "message_added" {
			added = e
		}
	}
	if !slices.Equal(log, []string{"final", "text", "message_added", "final"}) || len(r.adapter.launches) != 0 {
		t.Fatal(log)
	}
	run, err := botrun.Load(r.Root, added.Added)
	mustChat(t, err)
	if *added.Text != "First more" || added.Run == run.ID || run.Status != "done" || run.Reason != "added" || run.EndedAt.IsZero() {
		t.Fatal(added, run)
	}

	// A turn that ends first leaves the message for a turn of its own.
	p = r.busy("Second")
	mustChat(t, r.add("Second-more"))
	take(t, p.added)
	p.complete("Second", "Done")
	r.expect("Second more")
	r.phase("idle")

	// So does an agent that refuses it.
	r.adapter.deaf.Store(true)
	p = r.busy("Third")
	if err := r.add("Third-more"); !errors.Is(err, ErrStale) {
		t.Fatal(err)
	}
	r.queued(func(q queuedMessage) bool { return q.Editable && !q.Adding })
	r.adapter.deaf.Store(false)

	// After Stop the message waits with the rest of the queue.
	mustChat(t, r.add("Third-more"))
	r.stopTurn()
	take(t, p.interrupt)
	p.emit(agent.ChatEvent{Kind: agent.Interrupted, NativeTurn: "Third"})
	r.view(func(v chatSnapshot) bool { return v.Paused && v.Queued == 1 && v.Queue[0].Editable })
	r.resume()
	r.expect("Third more")
}

func TestServeChatAddRecovery(t *testing.T) {
	for _, fault := range []string{"read", "unread", "recorded", "settled", "transport", "unknown"} {
		t.Run(fault, func(t *testing.T) {
			r := newChatRig(t, bot.TrustHome)
			r.adapter.capable.Store(true)
			r.welcome()
			p := r.busy("First")
			mustChat(t, r.add("First-more"))
			id := take(t, p.added)[0]
			r.queued(func(q queuedMessage) bool { return q.Adding })
			if fault == "settled" || fault == "transport" {
				p.emit(agent.ChatEvent{Kind: agent.Added, ItemID: id, NativeTurn: "First"})
				r.view(func(v chatSnapshot) bool { return v.Queued == 0 })
			}
			if fault != "transport" {
				r.shutdown()
			}
			if fault == "recorded" {
				// The journal got the message, its run did not.
				runs, err := botrun.List(r.Root)
				mustChat(t, err)
				find := func(text string) botrun.Run {
					return runs[slices.IndexFunc(runs, func(r botrun.Run) bool { return r.Prompt == text })]
				}
				q := &batch{Config: r.Config, Bot: r.Bot}
				mustChat(t, q.changeChat(t.Context(), func(q *batch) error {
					return q.appendChat(t.Context(), botjournal.AddedEvent(find("First"), find("First more"), r.Now()))
				}))
			}
			proof := p.proof("First")
			if fault != "unread" && fault != "unknown" {
				proof.Added = []string{id}
			}
			if fault != "unknown" {
				r.adapter.history.Store(&agent.HistoryPage{Turns: []agent.HistoryTurn{proof}})
			}
			if fault == "transport" {
				p.emit(agent.ChatEvent{Kind: agent.TransportError})
				p.finish()
			} else {
				r.start()
			}
			h := take(t, r.adapter.launches)
			if !h.HistoryOnly || !slices.Equal(h.Added, []string{id}) {
				t.Fatal(h.Launch)
			}
			switch fault {
			case "unread":
				r.expect("First more")
				r.phase("idle")
			case "unknown":
				// The owner decides: the agent may have read it.
				v := r.view(func(v chatSnapshot) bool { return v.Paused && v.Queued == 1 && v.Queue[0].Editable })
				if v.State != "error" || r.count("warning") != 2 {
					t.Fatal(v, r.count("warning"))
				}
			default:
				r.view(func(v chatSnapshot) bool { return v.State == "idle" && v.Queued == 0 })
			}
			if r.count("message_added") != len(proof.Added) || len(r.adapter.launches) != 0 {
				t.Fatal(r.count("message_added"), len(r.adapter.launches))
			}
		})
	}
}

func TestAddNeedsOwnersTurn(t *testing.T) {
	message := botrun.Request{Via: "panel", MessageID: "first"}.Queue().Run
	run := message
	run.Status, run.Phase = "running", "accepted"
	if !run.TakesMessages() {
		t.Fatal("refused the owner's turn")
	}
	for name, change := range map[string]func(*botrun.Run){
		"automation": func(r *botrun.Run) { r.Source = "schedule" },
		"item":       func(r *botrun.Run) { r.Action = "comment" },
		"not sent":   func(r *botrun.Run) { r.Phase = "intent" },
		"stopping":   func(r *botrun.Run) { r.StopAt = r.StopAt.AddDate(1, 0, 0) },
	} {
		r := run
		change(&r)
		if r.TakesMessages() {
			t.Error(name)
		}
	}
	if !message.Addable() {
		t.Fatal("refused a plain message")
	}
	for name, change := range map[string]func(*botrun.Run){
		"agent":       func(r *botrun.Run) { r.Choice = &agent.Profile{Agent: "claude"} },
		"new session": func(r *botrun.Run) { r.Fresh = true },
		"telegram":    func(r *botrun.Run) { r.Via = "telegram" },
	} {
		r := message
		change(&r)
		if r.Addable() {
			t.Error(name)
		}
	}
	for _, via := range []string{"telegram", "terminal"} {
		r := botrun.Request{Via: via, UUID: via}.Queue().Run
		if r.Addable() {
			t.Error("would lose the reply to", via)
		}
		r.Status, r.Phase = "running", "accepted"
		if r.TakesMessages() {
			t.Error("would send the chat's reply to", via)
		}
	}
}

func TestSendNowKeepsInboxDeliverySeparate(t *testing.T) {
	r := newChatRig(t, bot.TrustHome)
	r.adapter.capable.Store(true)
	r.welcome()
	chat := r.stateFile().MainConversation
	r.enqueue("Chat", "1")
	p := r.turn(chat, "codex", "Chat")
	req := botrun.Request{Bot: r.ID, Profile: r.Agent, Conversation: chat, Via: "terminal", Text: "Inbox", UUID: "2", Now: r.Now()}
	id, _, err := botrun.Enqueue(t.Context(), r.Bot, req.Queue().Run)
	mustChat(t, err)
	mustChat(t, Wake(t.Context(), r.Root))
	v := r.queued(func(q queuedMessage) bool { return q.Editable })
	if v.Queue[0].Addable || !errors.Is(r.add(id), ErrStale) {
		t.Fatal("Inbox message joined the chat turn")
	}
	p.complete("Chat", "First")
	p = r.turn(chat, "codex", "Inbox")
	r.enqueue("Next", "3")
	v = r.queued(func(q queuedMessage) bool { return q.Addable })
	if v.CanAdd || !errors.Is(Add(t.Context(), r.Root, p.address(), "3"), ErrStale) {
		t.Fatal("chat message joined the Inbox turn")
	}
	p.complete("Inbox", "Second")
	r.expect("Next")
	r.phase("idle")
	r.inbox(id)
	if got := r.run(id).Result.Text; got != "Second" {
		t.Fatal(got)
	}
}

func TestAddedFilesStayReadable(t *testing.T) {
	r := newChatRig(t, bot.TrustHome)
	r.adapter.capable.Store(true)
	r.welcome()
	r.enqueue("First", "1")
	p, _ := r.next()
	p.accept("1")
	path := filepath.Join(t.TempDir(), "note.txt")
	mustChat(t, os.WriteFile(path, []byte("note"), 0600))
	req := botrun.Request{Bot: r.ID, Profile: r.Agent, Conversation: r.stateFile().MainConversation, Via: "panel", Text: "See file", MessageID: "2", Now: r.Now()}
	_, _, err := botrun.Enqueue(t.Context(), r.Bot, req.Queue().Run, path)
	mustChat(t, err)
	mustChat(t, Wake(t.Context(), r.Root))
	r.queued(func(q queuedMessage) bool { return q.Addable })
	mustChat(t, r.add("2"))
	sent := take(t, p.added)
	if !strings.Contains(sent[1], "Attached files:") || !strings.Contains(sent[1], "note.txt") {
		t.Fatal(sent)
	}
	p.emit(agent.ChatEvent{Kind: agent.Added, ItemID: sent[0], NativeTurn: "1"})
	p.complete("1", "Seen")
	r.phase("idle")
	page, err := botjournal.ReadPage(r.Bot, botjournal.PageRequest{Conversation: req.Conversation})
	mustChat(t, err)
	for _, e := range page.Events {
		if e.Event.Event == "message_added" {
			if e.FilesUnavailable || len(e.Event.Files) != 1 {
				t.Fatal(e)
			}
			return
		}
	}
	t.Fatal("no added message")
}
