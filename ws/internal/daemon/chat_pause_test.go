package daemon

import (
	"context"
	"strings"
	"testing"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botjournal"
	"herdr-tools/ws/internal/botrun"
)

func (r *chatRig) stopTurn() {
	r.Helper()
	v := r.phase("running")
	mustChat(r.T, Stop(r.Context(), r.Root, botrun.Address{Bot: r.ID, Conversation: v.Conversation, Run: v.Run, Attempt: v.Attempt}))
}

func (r *chatRig) resume() {
	r.Helper()
	mustChat(r.T, ResumeQueue(r.Context(), r.Root, r.Bot, r.stateFile().MainConversation))
	mustChat(r.T, Wake(r.Context(), r.Root))
}

// expect takes the next turn, checks its request and finishes it.
func (r *chatRig) expect(text string) {
	r.Helper()
	p, in := r.next()
	if !strings.Contains(in.Message, text) {
		r.Fatalf("want %q, got %q", text, in.Message)
	}
	p.accept(text)
	p.complete(text, "OK")
}

func TestServeChatPause(t *testing.T) {
	r := newChatRig(t, bot.TrustHome)
	r.welcome()
	running := func(id string) *chatCLI {
		r.enqueue(id, id)
		p, _ := r.next()
		p.accept(id)
		return p
	}
	// After Stop the whole queue waits, whatever channel it came from.
	p := running("First")
	r.enqueue("Second", "2")
	terminal := botrun.Request{Bot: r.ID, Profile: r.Agent, Conversation: r.stateFile().MainConversation, Via: "terminal", Text: "Third", UUID: "3", Now: r.Now()}.Queue().Run
	_, _, err := botrun.Enqueue(t.Context(), r.Bot, terminal)
	mustChat(t, err)
	r.stopTurn()
	take(t, p.interrupt)
	p.emit(agent.ChatEvent{Kind: agent.Interrupted, NativeTurn: "First"})
	if v := r.phase("paused"); !v.Paused || v.Queued != 2 || len(r.adapter.launches) != 0 {
		t.Fatal(v)
	}
	// The pause is in the journal, so a restart keeps it.
	r.shutdown()
	r.start()
	r.phase("paused")
	r.resume()
	r.expect("Second")
	r.expect("Third")
	if v := r.phase("idle"); v.Paused {
		t.Fatal(v)
	}
	// A failure pauses too. A new window message runs first and lifts the pause.
	p = running("Fourth")
	r.enqueue("Fifth", "5")
	p.emit(agent.ChatEvent{Kind: agent.Failed, NativeTurn: "Fourth", Text: "broken"})
	r.view(func(v chatSnapshot) bool { return v.State == "error" && v.Paused })
	r.enqueue("Instead", "6")
	r.expect("Instead")
	r.expect("Fifth")
	r.phase("idle")
	// An empty queue is not blocked: the next request runs at once.
	p = running("Seventh")
	p.emit(agent.ChatEvent{Kind: agent.Failed, NativeTurn: "Seventh", Text: "broken"})
	if v := r.phase("error"); v.Paused {
		t.Fatal(v)
	}
	later := botrun.Request{Bot: r.ID, Profile: r.Agent, Conversation: terminal.Conversation, Via: "terminal", Text: "Eighth", UUID: "8", Now: r.Now()}.Queue().Run
	_, _, err = botrun.Enqueue(t.Context(), r.Bot, later)
	mustChat(t, err)
	mustChat(t, Wake(t.Context(), r.Root))
	r.expect("Eighth")
}

func TestTelegramPausedQueue(t *testing.T) {
	f := setup(t, "codex")
	f.channel("one")
	f.ready()
	f.queue("")
	s := f.state()
	c := s.Conversations[s.MainConversation]
	mustChat(t, (&batch{Config: f.Config, Bot: f.Bot}).changeChat(t.Context(), func(q *batch) error {
		run := botrun.Run{Bot: f.ID, Conversation: c.ID, ID: "stopped", Number: 90, Attempt: 1, Status: "canceled"}
		for _, kind := range []string{"message", "stop_requested", "final"} {
			if err := q.appendChat(t.Context(), botjournal.RunEvent(run, kind, f.now)); err != nil {
				return err
			}
		}
		return nil
	}))
	f.restart()
	f.pulse()
	var sent []string
	mockSignals(t, func(_ context.Context, method string, r signalRequest) string {
		if method == "sendMessage" {
			sent = append(sent, r.Text)
		}
		return `{"ok":true,"result":{"message_id":42}}`
	})
	f.poll(0, message(1, 41, "Later", ""))
	f.signals()
	if len(sent) != 1 || !strings.Contains(sent[0], "paused") {
		t.Fatal(sent)
	}
}
