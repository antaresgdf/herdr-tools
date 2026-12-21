package daemon

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botjournal"
	"herdr-tools/ws/internal/botrun"
)

func (r *chatRig) chat() string {
	r.Helper()
	id, err := NewConversation(r.Context(), r.Root, r.Bot)
	mustChat(r.T, err)
	mustChat(r.T, Wake(r.Context(), r.Root))
	return id
}

func (r *chatRig) say(conversation, text string, choice *agent.Profile) {
	r.Helper()
	run := botrun.Request{Bot: r.ID, Profile: r.reload().Agent, Conversation: conversation, Via: "panel", Text: text, MessageID: text, Choice: choice, Now: r.Now()}.Queue().Run
	_, _, err := botrun.Enqueue(r.Context(), r.Bot, run)
	mustChat(r.T, err)
	mustChat(r.T, Wake(r.Context(), r.Root))
}

func (r *chatRig) state(conversation, want string) chatSnapshot {
	r.Helper()
	var v chatSnapshot
	for until := time.Now().Add(8 * time.Second); time.Now().Before(until); time.Sleep(10 * time.Millisecond) {
		data, _ := os.ReadFile(filepath.Join(r.Root, "state/pub", "chat-"+r.ID+"-"+conversation+".json"))
		if json.Unmarshal(data, &v) == nil && v.State == want {
			return v
		}
	}
	r.Fatalf("want %s, last %+v", want, v)
	return v
}

// turn takes the next launch and checks who answers where.
func (r *chatRig) turn(conversation, key, text string) *chatCLI {
	r.Helper()
	p, in := r.next()
	if p.ConversationID != conversation || p.Profile.Agent != key || !strings.Contains(in.Message, text) {
		r.Fatalf("want %s from %s in %s, got %+v %q", text, key, conversation, p.Launch, in.Message)
	}
	p.accept(text)
	return p
}

func TestServeChats(t *testing.T) {
	r := newChatRig(t, bot.TrustHome)
	r.welcome()
	home, claude := r.stateFile().MainConversation, &agent.Profile{Agent: "claude", Model: "opus"}
	side := r.chat()
	if side == home || r.chat() != side {
		t.Fatal("an unused chat must be offered again")
	}
	r.state(side, "idle")

	// A long turn in Home Chat does not hold the other chat, only its own queue.
	r.say(home, "Long work", nil)
	long := r.turn(home, "codex", "Long work")
	r.say(home, "After it", nil)
	r.say(side, "\n  Side question\nwith details", claude)
	p := r.turn(side, "claude", "Side question")
	p.complete("Side question", "Side answer")
	if v := r.state(side, "idle"); v.Title != "Side question" || v.Profile != *claude {
		t.Fatal(v)
	}
	if b := r.reload(); b.Agent.Agent != "codex" {
		t.Fatal("a separate chat changed the bot's agent", b.Agent)
	}
	if v := r.phase("running"); v.Queued != 1 || len(r.adapter.launches) != 0 {
		t.Fatal(v)
	}
	// The chat keeps its agent and session for the next message.
	r.say(side, "And more", nil)
	p = r.turn(side, "claude", "And more")
	if p.Resume.ID != "s-"+side {
		t.Fatal(p.Resume)
	}

	// What waits in the old Home Chat stays there. New messages go to the new one.
	mustChat(t, SelectMain(t.Context(), r.Root, r.Bot, side))
	if main, err := ResolveConversation(t.Context(), r.Root, r.Bot, ""); err != nil || main.ID != side {
		t.Fatal(main, err)
	}
	p.complete("And more", "OK")
	r.say(side, "To the new home", nil)
	p = r.turn(side, "codex", "To the new home")
	long.complete("Long work", "OK")
	r.turn(home, "codex", "After it").complete("After it", "OK")
	p.complete("To the new home", "OK")
	r.state(home, "idle")
	r.state(side, "idle")

	r.shutdown()
	r.start()
	r.say(home, "Once more", nil)
	r.turn(home, "codex", "Once more").complete("Once more", "OK")
	r.state(home, "idle")
	chats := r.stateFile().Chats(r.Bot)
	if len(chats) != 2 || chats[0].ID != side || !chats[0].Main || chats[1].Title != "Long work" {
		t.Fatal(chats)
	}
	// The journal alone restores the same list.
	if s := (botjournal.Snapshot{}).Advance(r.events(), botjournal.Position{}); s.MainConversation != side || !slices.Equal(s.Chats(r.Bot), chats) {
		t.Fatal(s.Chats(r.Bot), chats)
	}
}

func TestServeChatsAccess(t *testing.T) {
	r := newChatRig(t, bot.TrustHome)
	r.welcome()
	home, side := r.stateFile().MainConversation, r.chat()
	mustChat(t, SelectAgent(t.Context(), r.Root, r.Bot, side, agent.Profile{Agent: "claude"}))
	if err := SelectAgent(t.Context(), r.Root, r.Bot, home, agent.Profile{Agent: "claude"}); !errors.Is(err, ErrStale) {
		t.Fatal(err)
	}
	// The other agent's sign-in concerns only this chat.
	r.adapter.refuse.Store(new("claude"))
	r.say(side, "Waits", nil)
	r.state(side, "waiting_login")
	r.say(home, "Works", nil)
	p := r.turn(home, "codex", "Works")
	// A waiting change of agent was meant for Home Chat, so that stays in place.
	r.say(home, "Switch", &agent.Profile{Agent: "codex", Model: "x"})
	if _, usage := errors.AsType[bot.ArgumentError](SelectMain(t.Context(), r.Root, r.Bot, side)); !usage {
		t.Fatal("Home Chat moved under a waiting change of agent")
	}
	p.complete("Works", "OK")
	r.turn(home, "codex", "Switch").complete("Switch", "OK")
	r.state(home, "idle")
	// And the bot's own agent does not hold it.
	r.adapter.refuse.Store(new("codex"))
	_, err := r.Set(bot.Change{Model: new("other")}) // Force a new check.
	mustChat(t, err)
	mustChat(t, Wake(t.Context(), r.Root))
	r.turn(side, "claude", "Waits").complete("Waits", "OK")
	r.state(side, "idle")
	r.state(home, "waiting_login")

	if err := SelectMain(t.Context(), r.Root, r.Bot, "gone"); !errors.Is(err, ErrStale) {
		t.Fatal(err)
	}
}
